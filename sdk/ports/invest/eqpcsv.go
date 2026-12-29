package invest

import (
	"slices"
	"time"

	"github.com/shopspring/decimal"

	fxport "github.com/siriusfreak/lifeholder/sdk/ports/fx"
)

// Source id prefixes of EquatePlus events: a vest lot, an ESPP purchase lot, a sell-to-cover sale.
const (
	VestSourcePrefix        = "vest:"
	PurchaseSourcePrefix    = "purchase:"
	SellToCoverSourcePrefix = "sell_to_cover:"
	// WithholdSourcePrefix marks shares the plan withheld at vest for the tax instead of selling
	// them (net settlement / share withholding): a transfer_out without proceeds — the employee
	// never received them, so there is no sale for Anlage KAP and they carry no cost basis.
	WithholdSourcePrefix = "withhold:"
)

// EquatePlusOptions fill in what an export may leave out: the security (EquatePlus names the
// company, rarely its ISIN), the currency of rows without one, and the order of day and month in
// slash dates (DateDMY, DateMDY; "" = from the file, see slashOrder).
type EquatePlusOptions struct {
	ISIN      string
	Name      string
	Currency  string
	DateOrder string
}

// Orders of day and month in a slash date (03/04/2026).
const (
	DateDMY = "dmy" // 03/04/2026 is 3 April (German and UK locales)
	DateMDY = "mdy" // 03/04/2026 is 4 March (US locale)
)

// PlanRowKind is what a row of a share plan's file is.
type PlanRowKind string

const (
	PlanVest        PlanRowKind = "vest"
	PlanPurchase    PlanRowKind = "purchase"
	PlanSellToCover PlanRowKind = "sell_to_cover"
	PlanWithhold    PlanRowKind = "withhold"
	PlanSell        PlanRowKind = "sell"
	PlanTransferOut PlanRowKind = "transfer_out"
	PlanDividend    PlanRowKind = "dividend"
)

// SourcePrefix is the prefix of the source ids of a row of kind k: VestSourcePrefix and the other
// prefixes above, else the kind and a colon.
func (k PlanRowKind) SourcePrefix() string {
	switch k {
	case PlanWithhold:
		return WithholdSourcePrefix
	case PlanVest:
		return VestSourcePrefix
	case PlanPurchase:
		return PurchaseSourcePrefix
	case PlanSellToCover:
		return SellToCoverSourcePrefix
	}
	return string(k) + ":"
}

// EquatePlusRow is one transaction of the file in its own currency.
type EquatePlusRow struct {
	Kind     PlanRowKind
	Date     time.Time
	ISIN     string
	Name     string
	Plan     string
	Quantity decimal.Decimal
	Price    decimal.Decimal // per share: the market value at vest, the sale price
	Currency string
	Amount   decimal.Decimal // positive: value at vest, proceeds, dividend
	// AmountEUR, when set, is the EUR amount instead of Amount at the ECB rate (a vest's cost
	// basis from the payslip).
	AmountEUR *decimal.Decimal
	Fee       decimal.Decimal
	SourceID  string
	Raw       map[string]string
}

// EquatePlusFile is a parsed export: its rows oldest first (on one day a vest before the sales of
// its shares), and the records that are no event of the depot or could not be read.
type EquatePlusFile struct {
	Rows    []EquatePlusRow
	Skipped int
}

// Currencies lists the foreign currencies of the rows.
func (f EquatePlusFile) Currencies() []string {
	var out []string
	for _, r := range f.Rows {
		if !fxport.IsEUR(r.Currency) && !slices.Contains(out, r.Currency) {
			out = append(out, r.Currency)
		}
	}
	return out
}

// Span is the first and last day of the rows.
func (f EquatePlusFile) Span() (time.Time, time.Time) {
	var from, to time.Time
	for _, r := range f.Rows {
		if from.IsZero() || r.Date.Before(from) {
			from = r.Date
		}
		if r.Date.After(to) {
			to = r.Date
		}
	}
	return from, to
}

// EquatePlusBatch converts a parsed export into a batch in EUR with the ECB rates in rates. A row
// in a currency without a rate of its day is skipped (counted in Batch.Skipped and in noRate): an
// acquisition cost must not be guessed.
func EquatePlusBatch(f EquatePlusFile, rates fxport.Table) (b Batch, noRate int) {
	b = Batch{Broker: BrokerEquatePlus, BaseCurrency: "EUR", Skipped: f.Skipped}
	for _, r := range f.Rows {
		rate := decimal.NewFromInt(1)
		rateDay := ""
		if !fxport.IsEUR(r.Currency) {
			q, ok := rates.Rate(r.Currency, r.Date)
			if !ok || !q.PerEUR.IsPositive() {
				b.Skipped++
				noRate++
				continue
			}
			rate = decimal.NewFromInt(1).Div(q.PerEUR).Round(10)
			rateDay = q.Day.Format(time.DateOnly)
		}
		toEUR := func(d decimal.Decimal) decimal.Decimal {
			if fxport.IsEUR(r.Currency) {
				return d.Round(2)
			}
			q, _ := rates.Rate(r.Currency, r.Date)
			return d.Div(q.PerEUR).Round(2)
		}
		raw := maps2(r.Raw)
		if rateDay != "" {
			raw["ecb_rate_day"] = rateDay
		}
		e := NewEvent{ISIN: r.ISIN, TradeDate: r.Date, Quantity: r.Quantity, Price: r.Price, Currency: r.Currency,
			Fee: r.Fee, FXRate: rate, FeeEUR: toEUR(r.Fee), SourceID: truncate(r.SourceID, 200), Raw: raw}
		desc := ""
		switch r.Kind {
		case PlanVest:
			e.Kind, e.Amount, desc = KindTransferIn, r.Amount, "RSU vest (EquatePlus)"
		case PlanPurchase:
			e.Kind, e.Amount, desc = KindTransferIn, r.Amount, "ESPP purchase (EquatePlus)"
		case PlanSellToCover:
			e.Kind, e.Amount, desc = KindSell, r.Amount, "Sell to cover (EquatePlus)"
		case PlanWithhold:
			e.Kind, e.Amount, desc = KindTransferOut, decimal.Zero, "Shares withheld for tax, net settlement (EquatePlus)"
		case PlanSell:
			e.Kind, e.Amount, desc = KindSell, r.Amount, "Sale (EquatePlus)"
		case PlanTransferOut:
			e.Kind, e.Amount, desc = KindTransferOut, r.Amount, "Transfer out (EquatePlus)"
		case PlanDividend:
			e.Kind, e.Amount, e.Quantity, desc = KindDividend, r.Amount, decimal.Zero, "Dividend (EquatePlus)"
		default:
			b.Skipped++
			continue
		}
		if r.Plan != "" {
			desc += " · " + r.Plan
		}
		e.Description = truncate(desc, 300)
		e.AmountEUR = toEUR(e.Amount)
		if r.AmountEUR != nil {
			e.AmountEUR = r.AmountEUR.Round(2)
		}
		b.instrument(InstrumentInfo{ISIN: r.ISIN, Name: r.Name, Currency: r.Currency, Kind: InstrumentStock})
		b.Events = append(b.Events, e)
	}
	return b, noRate
}

func maps2(m map[string]string) map[string]string {
	out := make(map[string]string, len(m)+1)
	for k, v := range m {
		if v != "" {
			out[k] = v
		}
	}
	return out
}
