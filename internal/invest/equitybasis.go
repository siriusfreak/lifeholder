package invest

import (
	"context"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/invest/port"
	payrollport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RSU cost basis facts for tax (R133, port.EquityBasisReader): every vesting tranche a payslip of
// the year taxed, with what the person's depots hold of it — the plan's vest lot (EquatePlus), the
// acquisition lots of a depot transfer, a transfer booked at the receiving broker's value, and the
// sales around the vest. Matching only; tax decides what is wrong.

var _ port.EquityBasisReader = (*Service)(nil)

// Matching windows around a vest: the plan's confirmation and the lots of a known vest date lie
// within vestWindow of it; without a date, from monthLead before the payslip month to monthLag
// after its end (the payroll month may follow the vest).
const (
	vestWindow = 10 * 24 * time.Hour
	monthLead  = 20 * 24 * time.Hour
	monthLag   = 10 * 24 * time.Hour
)

// accountData is one account with its events, for the pure matching.
type accountData struct {
	acct   Account
	events []Event
}

// EquityBasis implements port.EquityBasisReader.
func (s *Service) EquityBasis(ctx context.Context, sc scope.Scope, year int) (port.EquityBasis, error) {
	out := port.EquityBasis{Year: year, Available: s.equity != nil}
	if s.equity == nil || year < 2000 || year > 2100 {
		return out, nil
	}
	from := time.Date(year-equityLookback/12, time.January, 1, 0, 0, 0, 0, time.UTC)
	vests, err := s.equity.EquityVests(ctx, sc, from, time.Date(year, time.December, 31, 0, 0, 0, 0, time.UTC))
	if err != nil {
		return port.EquityBasis{}, err
	}
	if len(vests) == 0 {
		return out, nil
	}
	var data []accountData
	var prices PriceBook
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		accounts, err := listAccounts(ctx, tx, ListAll)
		if err != nil {
			return err
		}
		var ids []uuid.UUID
		for _, a := range accounts {
			evs, err := accountEvents(ctx, tx, a.ID)
			if err != nil {
				return err
			}
			for _, e := range evs {
				if e.Instrument != nil && !slices.Contains(ids, e.Instrument.ID) {
					ids = append(ids, e.Instrument.ID)
				}
			}
			data = append(data, accountData{acct: a, events: evs})
		}
		prices, err = loadPrices(ctx, tx, ids)
		return err
	})
	if err != nil {
		return port.EquityBasis{}, err
	}
	b := equityBasis(year, vests, data, prices)
	b.Available = true
	return b, nil
}

// equityBasis matches vests to depot records (pure).
func equityBasis(year int, vests []payrollport.EquityVest, data []accountData, prices PriceBook) port.EquityBasis {
	out := port.EquityBasis{Year: year}
	for _, v := range vests {
		if v.Period.Year() != year || v.Kind == payrollport.EquityPurchase || !v.Amount.IsPositive() {
			continue
		}
		out.Tranches = append(out.Tranches, matchTranche(v, data, prices))
	}
	out.Transfers = brokerTransfers(year, vests, data, prices)
	return out
}

// employerInstrument reports whether inst in account a is the employer's security for a vest of
// employer: every security of a share plan account is, elsewhere the name must match.
func employerInstrument(employer string, a Account, inst *Instrument) bool {
	return inst != nil && (a.Broker == BrokerEquatePlus || employerMatches(employer, *inst))
}

func within(d, lo, hi time.Time) bool { return !d.Before(lo) && !d.After(hi) }

// monthWindow is the search window of a vest known only by its payslip month.
func monthWindow(period time.Time) (time.Time, time.Time) {
	end := time.Date(period.Year(), period.Month()+1, 0, 0, 0, 0, 0, time.UTC)
	return period.Add(-monthLead), end.Add(monthLag)
}

func lessPrivate(v scope.Visibility, more scope.Visibility) scope.Visibility {
	if v == scope.Private || more == scope.Private {
		return scope.Private
	}
	return scope.Household
}

func matchTranche(v payrollport.EquityVest, data []accountData, prices PriceBook) port.VestTranche {
	t := port.VestTranche{PersonID: v.PersonID, PayslipID: v.PayslipID, DocumentID: v.DocumentID, Employer: v.Employer,
		Label: v.Label, Period: v.Period, Kind: v.Kind, Inferred: v.Inferred, Value: v.Amount, TaxFree: v.TaxFree,
		SoldToCover: v.SoldToCover, Net: v.Net, Payout: v.Payout, Withheld: v.Withheld, Gross: v.Gross, Visibility: v.Visibility}
	if t.Visibility == "" {
		t.Visibility = scope.Private
	}
	lo, hi := monthWindow(v.Period)
	// The plan's own confirmation fixes the vest date (several vest lots of the window add up).
	var rec *port.VestRecord
	var inst *Instrument
	for _, ad := range data {
		if ad.acct.OwnerID != v.PersonID {
			continue
		}
		for _, e := range ad.events {
			if !IsRSUVestEvent(e.Source, e.SourceID, e.Kind) || !employerInstrument(v.Employer, ad.acct, e.Instrument) ||
				!within(e.TradeDate, lo, hi) || !e.Quantity.IsPositive() {
				continue
			}
			if rec == nil {
				rec = &port.VestRecord{EventID: e.ID, Date: e.TradeDate, Currency: e.Currency, AccountID: ad.acct.ID}
				inst = e.Instrument
			}
			rec.Shares = rec.Shares.Add(e.Quantity)
			rec.ValueEUR = rec.ValueEUR.Add(e.AmountEUR.Abs())
			rec.Price = e.Price
			if e.TradeDate.After(rec.Date) {
				rec.Date = e.TradeDate
			}
			t.Visibility = lessPrivate(t.Visibility, ad.acct.Visibility)
		}
	}
	if rec != nil {
		rec.PriceEUR = rec.ValueEUR.Div(rec.Shares).Round(6)
		t.Record = rec
		lo, hi = rec.Date.Add(-vestWindow), rec.Date.Add(vestWindow)
	}
	ids := map[uuid.UUID]bool{v.PayslipID: true}
	for _, id := range v.PayslipIDs {
		ids[id] = true
	}
	for _, ad := range data {
		a := ad.acct
		if a.OwnerID != v.PersonID {
			continue
		}
		for _, e := range ad.events {
			if !employerInstrument(v.Employer, a, e.Instrument) || e.Internal() {
				continue
			}
			add := func(l port.BasisLot) {
				l.AccountID, l.Broker, l.Account = a.ID, string(a.Broker), a.Label
				t.Lots = append(t.Lots, l)
				t.Visibility = lessPrivate(t.Visibility, a.Visibility)
				if inst == nil {
					inst = e.Instrument
				}
			}
			switch {
			case IsRSUVestEvent(e.Source, e.SourceID, e.Kind):
				if within(e.TradeDate, lo, hi) {
					c := e.AmountEUR.Abs()
					add(port.BasisLot{EventID: e.ID, Kind: port.LotVest, Acquired: e.TradeDate, Quantity: e.Quantity, CostEUR: &c})
				}
			case IsVestEvent(e.Source, e.SourceID, e.Kind):
				// An ESPP purchase lot of the plan: shares bought, not this vest (R133 leaves buys out).
				if within(e.TradeDate, lo, hi) {
					c := e.AmountEUR.Abs()
					add(port.BasisLot{EventID: e.ID, Kind: port.LotBuy, Acquired: e.TradeDate, Quantity: e.Quantity, CostEUR: &c})
				}
			case e.Kind == KindTransferIn && e.HasUserLots():
				for _, tl := range e.Lots {
					if tl.Inherited() || !within(tl.AcquiredOn, lo, hi) {
						continue
					}
					l := port.BasisLot{EventID: e.ID, Kind: port.LotTransfer, Acquired: tl.AcquiredOn, Quantity: tl.Quantity,
						FromPayslip: tl.SourcePayslipID != nil && ids[*tl.SourcePayslipID]}
					if tl.CostKnown {
						c := tl.CostEUR
						l.CostEUR = &c
					}
					add(l)
				}
			case e.Kind == KindTransferIn:
				if within(e.TradeDate, lo, hi) && e.Quantity.IsPositive() {
					c := e.AmountEUR.Abs()
					add(port.BasisLot{EventID: e.ID, Kind: port.LotBroker, Acquired: e.TradeDate, Quantity: e.Quantity, CostEUR: &c})
				}
			case e.Kind == KindBuy:
				if within(e.TradeDate, lo, hi) {
					c := e.AmountEUR.Abs().Add(e.FeeEUR)
					add(port.BasisLot{EventID: e.ID, Kind: port.LotBuy, Acquired: e.TradeDate, Quantity: e.Quantity, CostEUR: &c})
				}
			case IsNetSettlementEvent(e.Source, e.SourceID, e.Kind):
				// Shares the plan withheld for the tax (net settlement): no sale, never delivered.
				if within(e.TradeDate, lo, hi) && e.Quantity.IsPositive() {
					t.NetSettled = t.NetSettled.Add(e.Quantity)
					t.Visibility = lessPrivate(t.Visibility, a.Visibility)
				}
			case e.Kind == KindSell:
				if within(e.TradeDate, lo, hi) {
					t.Sales = append(t.Sales, port.BasisSale{EventID: e.ID, AccountID: a.ID, Broker: string(a.Broker),
						Date: e.TradeDate, Quantity: e.Quantity, ProceedsEUR: e.AmountEUR.Abs().Sub(e.FeeEUR),
						SellToCover: IsSellToCoverEvent(e.SourceID, e.Kind), Domestic: a.Domestic})
					t.Visibility = lessPrivate(t.Visibility, a.Visibility)
				}
			}
		}
	}
	if inst == nil {
		// No record of the security around the vest (shares still at the plan, a later transfer):
		// the employer's security from the person's other records, nearest the vest first.
		inst = nearestEmployerInstrument(v, data)
	}
	if inst != nil {
		t.ISIN, t.Name = inst.ISIN, inst.Name
		day := v.Period.AddDate(0, 0, 14)
		if rec != nil {
			day = rec.Date
		}
		if m, ok := prices.Near(inst.ID, day, 20*24*time.Hour, 20*24*time.Hour); ok && m.PriceEUR.IsPositive() {
			p := m.PriceEUR
			t.MarketPrice = &p
		}
	}
	return t
}

// nearestEmployerInstrument is the employer's security among the person's depot records for a
// vest without one in its window: the plan's own records (vest lots, a share plan account) before
// any other depot's, then the record nearest the vest month (a transfer's acquisition lots count at
// their acquisition day). Nil when the person's depots never held it.
func nearestEmployerInstrument(v payrollport.EquityVest, data []accountData) *Instrument {
	var best *Instrument
	bestPlan, bestDist := false, time.Duration(0)
	consider := func(inst *Instrument, plan bool, day time.Time) {
		dist := day.Sub(v.Period).Abs()
		if best == nil || (plan && !bestPlan) || (plan == bestPlan && dist < bestDist) {
			best, bestPlan, bestDist = inst, plan, dist
		}
	}
	for _, ad := range data {
		if ad.acct.OwnerID != v.PersonID {
			continue
		}
		for _, e := range ad.events {
			if !employerInstrument(v.Employer, ad.acct, e.Instrument) || e.Internal() {
				continue
			}
			plan := ad.acct.Broker == BrokerEquatePlus || IsVestEvent(e.Source, e.SourceID, e.Kind)
			consider(e.Instrument, plan, e.TradeDate)
			if e.Kind == KindTransferIn {
				for _, tl := range e.Lots {
					if !tl.Inherited() {
						consider(e.Instrument, plan, tl.AcquiredOn)
					}
				}
			}
		}
	}
	return best
}

// brokerTransfers lists the year's incoming depot transfers of an employer's shares that carry no
// acquisition lots, with the vests before them (R133 (d)).
func brokerTransfers(year int, vests []payrollport.EquityVest, data []accountData, prices PriceBook) []port.EquityTransfer {
	var out []port.EquityTransfer
	for _, ad := range data {
		a := ad.acct
		if a.Broker == BrokerEquatePlus {
			continue // the plan's own depot: its vest lots are the source
		}
		for _, e := range ad.events {
			if e.Kind != KindTransferIn || e.Internal() || e.HasUserLots() || e.TradeDate.Year() != year ||
				IsVestEvent(e.Source, e.SourceID, e.Kind) || e.Instrument == nil || !e.Quantity.IsPositive() {
				continue
			}
			var refs []port.VestRef
			for _, v := range vests {
				if v.PersonID != a.OwnerID || v.Kind == payrollport.EquityPurchase || !v.Amount.IsPositive() ||
					!employerMatches(v.Employer, *e.Instrument) || v.Period.After(e.TradeDate) ||
					v.Period.Before(e.TradeDate.AddDate(0, -equityLookback, 0)) {
					continue
				}
				refs = append(refs, port.VestRef{PayslipID: v.PayslipID, Period: v.Period, PriceEUR: vestPrice(v, data, prices, e.Instrument)})
			}
			if len(refs) == 0 {
				continue
			}
			tr := port.EquityTransfer{EventID: e.ID, PersonID: a.OwnerID, AccountID: a.ID, Broker: string(a.Broker), Account: a.Label,
				ISIN: e.Instrument.ISIN, Name: e.Instrument.Name, Date: e.TradeDate, Quantity: e.Quantity,
				CostEUR: e.AmountEUR.Abs(), Vests: refs, Visibility: a.Visibility}
			if m, ok := prices.Near(e.Instrument.ID, e.TradeDate, 5*24*time.Hour, 5*24*time.Hour); ok && m.PriceEUR.IsPositive() {
				p := m.PriceEUR
				tr.MarketPrice = &p
			}
			if tr.Visibility == "" {
				tr.Visibility = scope.Private
			}
			out = append(out, tr)
		}
	}
	return out
}

// vestPrice is a vest's value per share: the payslip's value ÷ the shares the plan confirmed, else
// a price mark of the vest month (nil: unknown).
func vestPrice(v payrollport.EquityVest, data []accountData, prices PriceBook, inst *Instrument) *decimal.Decimal {
	t := matchTranche(v, data, prices)
	switch {
	case t.Record != nil && t.Record.Shares.IsPositive():
		p := v.Amount.Div(t.Record.Shares).Round(6)
		return &p
	case t.MarketPrice != nil:
		return t.MarketPrice
	}
	mid := v.Period.AddDate(0, 0, 14)
	if m, ok := prices.Near(inst.ID, mid, 20*24*time.Hour, 20*24*time.Hour); ok && m.PriceEUR.IsPositive() {
		p := m.PriceEUR
		return &p
	}
	return nil
}
