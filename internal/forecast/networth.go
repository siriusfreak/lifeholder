package forecast

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	investport "github.com/siriusfreak/lifeholder/internal/invest/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// MonthDays are the days of the net-worth timeline: the last day of every month from start's
// month on, and today for the running month.
func MonthDays(start, today time.Time) []time.Time {
	start, today = day(start), day(today)
	var out []time.Time
	for m := time.Date(start.Year(), start.Month(), 1, 0, 0, 0, 0, time.UTC); !m.After(today); m = m.AddDate(0, 1, 0) {
		d := monthEnd(m)
		if d.After(today) {
			d = today
		}
		out = append(out, d)
	}
	return out
}

// balanceOn is an account's balance at the end of day d: the reported balance with the bookings
// between its date and d added or taken back. Duplicates (§9.15) count in no balance.
func balanceOn(a finport.AccountBalance, bookings []finport.Booking, d time.Time) decimal.Decimal {
	bal := *a.Balance
	at := d
	if a.BalanceAt != nil {
		at = day(*a.BalanceAt)
	}
	for _, b := range bookings {
		if b.AccountID != a.ID || b.CategoryKey == duplicateCategory {
			continue
		}
		bd := day(b.BookingDate)
		switch {
		case bd.After(d) && !bd.After(at):
			bal = bal.Sub(b.Amount)
		case bd.After(at) && !bd.After(d):
			bal = bal.Add(b.Amount)
		}
	}
	return bal
}

// NetWorthInputs is what the timeline is computed from, read in the viewer's scope.
type NetWorthInputs struct {
	Viewer     uuid.UUID
	Scope      ListScope
	Days       []time.Time
	Accounts   []finport.AccountBalance
	Bookings   []finport.Booking
	Valuations []investport.Valuation
	// FX converts non-EUR accounts at each day's ECB fixing (§9.53); without a rate they stay out.
	FX fxport.Table
}

// ComputeNetWorth sums the bank balances and broker valuations on every day.
func ComputeNetWorth(in NetWorthInputs) NetWorth {
	keep := scopeFilter(in.Scope, in.Viewer)
	var nw NetWorth
	var bank []finport.AccountBalance
	for _, a := range in.Accounts {
		if !keep(a.OwnerID, a.Shared) {
			continue
		}
		if a.Balance != nil && (fxport.IsEUR(a.Currency) || len(in.Days) > 0 &&
			hasRate(in.FX, a.Currency, in.Days[len(in.Days)-1])) {
			bank = append(bank, a)
		} else {
			nw.Excluded++
		}
	}
	nw.BankAccounts = len(bank)
	brokers := map[uuid.UUID]bool{}
	broker := map[time.Time]decimal.Decimal{}
	for _, v := range in.Valuations {
		if !keep(v.OwnerID, v.Visibility == scope.Household) {
			continue
		}
		brokers[v.AccountID] = true
		d := day(v.Day)
		broker[d] = broker[d].Add(v.Securities).Add(v.Cash)
		nw.Estimated = nw.Estimated || v.PriceMissing || !v.Cash.IsZero()
	}
	nw.BrokerAccounts = len(brokers)
	for _, d := range in.Days {
		d = day(d)
		p := NetWorthPoint{Date: d, Broker: broker[d]}
		for _, a := range bank {
			if v, _, ok := in.FX.ToEUR(balanceOn(a, in.Bookings, d), a.Currency, d); ok {
				p.Bank = p.Bank.Add(v)
			}
		}
		p.Total = p.Bank.Add(p.Broker)
		nw.Points = append(nw.Points, p)
	}
	return nw
}

func hasRate(fx fxport.Table, ccy string, d time.Time) bool {
	_, ok := fx.Rate(ccy, day(d))
	return ok
}
