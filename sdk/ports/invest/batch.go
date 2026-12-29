package invest

import (
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

func truncate(s string, n int) string {
	r := []rune(strings.ToValidUTF8(strings.TrimSpace(s), ""))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n])
}

// Batch is what one importer produced for one broker account: the securities it mentions, the
// events in chronological order and any price marks. Importers are pure parsers; Service.apply
// stores a batch idempotently.
type Batch struct {
	Broker     Broker
	AccountRef string // broker account number; "" when the broker has one account per person
	// BaseCurrency is the account's reporting currency (IBKR); amounts are converted to EUR by the
	// importer, so a non-EUR base is rejected there.
	BaseCurrency string
	Instruments  map[string]InstrumentInfo // by ISIN
	Events       []NewEvent
	Prices       []NewPrice
	// Skipped counts source records that are not investment events (card payments, FX
	// conversions, options) or could not be read.
	Skipped int
}

// InstrumentInfo describes a security as the source names it.
type InstrumentInfo struct {
	ISIN     string
	Symbol   string
	Name     string
	Currency string
	Kind     InstrumentKind
}

// NewEvent is one event before storage. Amounts are signed cash effects (buy < 0); EUR values are
// computed by the importer, which knows the source's exchange-rate convention.
type NewEvent struct {
	ISIN        string // "" for cash events without a security
	Kind        EventKind
	TradeDate   time.Time
	Quantity    decimal.Decimal
	Price       decimal.Decimal
	Currency    string
	Amount      decimal.Decimal
	Fee         decimal.Decimal // >= 0
	FXRate      decimal.Decimal // EUR per unit of Currency
	AmountEUR   decimal.Decimal
	FeeEUR      decimal.Decimal
	TaxEUR      decimal.Decimal // German tax withheld on this event, negative = paid
	KapEStEUR   *decimal.Decimal
	SoliEUR     *decimal.Decimal
	KiStEUR     *decimal.Decimal
	Description string
	SourceID    string
	Raw         map[string]string
}

// NewPrice is a unit price in EUR on a day.
type NewPrice struct {
	ISIN     string
	AsOf     time.Time
	PriceEUR decimal.Decimal
}

// AddInstrument records a security the source mentions, keeping the most specific description of
// every mention (a broker plugin's readers call it for each row).
func (b *Batch) AddInstrument(info InstrumentInfo) { b.instrument(info) }

func (b *Batch) instrument(info InstrumentInfo) {
	info.Name = instrumentName(info.Name)
	if b.Instruments == nil {
		b.Instruments = map[string]InstrumentInfo{}
	}
	cur, ok := b.Instruments[info.ISIN]
	if !ok {
		b.Instruments[info.ISIN] = info
		return
	}
	// Keep the most specific description the source gave anywhere.
	if cur.Name == "" {
		cur.Name = info.Name
	}
	if cur.Symbol == "" {
		cur.Symbol = info.Symbol
	}
	if cur.Currency == "" {
		cur.Currency = info.Currency
	}
	if cur.Kind == "" || cur.Kind == InstrumentOther {
		cur.Kind = info.Kind
	}
	b.Instruments[info.ISIN] = cur
}
