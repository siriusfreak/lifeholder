package invest

import (
	"context"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/invest/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var _ port.ValuationReader = (*Service)(nil)

// Valuations implements port.ValuationReader: each visible broker account replayed up to every
// day and valued with the prices known on that day.
func (s *Service) Valuations(ctx context.Context, sc scope.Scope, days []time.Time) ([]port.Valuation, error) {
	days = slices.Clone(days)
	slices.SortFunc(days, func(a, b time.Time) int { return a.Compare(b) })
	var out []port.Valuation
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		accts, err := listAccounts(ctx, tx, ListAll)
		if err != nil {
			return err
		}
		for _, a := range accts {
			evs, err := accountEvents(ctx, tx, a.ID)
			if err != nil {
				return err
			}
			var ids []uuid.UUID
			for _, e := range evs {
				if e.Instrument != nil && !slices.Contains(ids, e.Instrument.ID) {
					ids = append(ids, e.Instrument.ID)
				}
			}
			prices, err := loadPrices(ctx, tx, ids)
			if err != nil {
				return err
			}
			out = append(out, valueAccount(a, evs, prices, days)...)
		}
		return nil
	})
	return out, err
}

// valueAccount values one account on each day (days sorted); evs in (trade_date, seq) order.
func valueAccount(a Account, evs []Event, prices PriceBook, days []time.Time) []port.Valuation {
	var out []port.Valuation
	for _, day := range days {
		n := 0
		for n < len(evs) && !evs[n].TradeDate.After(day) {
			n++
		}
		if n == 0 {
			continue
		}
		v := port.Valuation{AccountID: a.ID, OwnerID: a.OwnerID, Visibility: a.Visibility, Broker: string(a.Broker),
			Label: a.Label, Day: day}
		v.Cash, v.CashUnknown = accountCash(a, evs[:n])
		l := Replay(a, evs[:n], prices, day)
		for _, id := range l.order {
			h := l.holdings[id]
			q := h.qty()
			if !q.IsPositive() {
				continue
			}
			if m, ok := markOnOrBefore(prices[id], day); ok && (h.lastPrice == nil || !m.AsOf.Before(h.lastPrice.AsOf)) {
				v.Securities = v.Securities.Add(q.Mul(m.PriceEUR))
			} else if h.lastPrice != nil {
				v.Securities = v.Securities.Add(q.Mul(h.lastPrice.PriceEUR))
			} else {
				v.Securities = v.Securities.Add(h.cost())
				v.PriceMissing = true
			}
		}
		v.Securities, v.Cash = v.Securities.Round(2), v.Cash.Round(2)
		out = append(out, v)
	}
	return out
}

// accountCash is the cash an account holds after evs, derived from its events, and whether it was
// left out as unknown:
//   - a share plan (EquatePlus) holds no cash: a sell-to-cover pays the wage tax, other proceeds
//     and dividends are paid out to the owner's bank;
//   - otherwise the events add up to the cash only when they carry the account's cash flows (a
//     deposit or a withdrawal): a history without them (a Trade Republic export of trades only, an
//     IBKR account that received shares by transfer) would turn every purchase into negative cash.
//     Such cash is left out (zero) and marked unknown when the events moved any cash at all;
//   - a broker without margin (all but IBKR) cannot hold negative cash: when its events add up to
//     less than zero they miss cash flows too, and the cash is left out and marked unknown.
func accountCash(a Account, evs []Event) (decimal.Decimal, bool) {
	if a.Broker == BrokerEquatePlus {
		return decimal.Zero, false
	}
	cash, flows, moved := decimal.Zero, false, false
	for _, e := range evs {
		c := cashEffect(e)
		cash = cash.Add(c)
		moved = moved || !c.IsZero()
		flows = flows || e.Kind == KindDeposit || e.Kind == KindWithdrawal
	}
	if !flows {
		return decimal.Zero, moved
	}
	if cash.IsNegative() && a.Broker != BrokerIBKR {
		return decimal.Zero, true
	}
	return cash, false
}

// cashEffect is what an event does to the account's cash in EUR: its amount less fees plus the
// taxes booked on it (negative = paid). Units moving without a trade and the Vorabpauschale (a
// taxable figure, no payment) leave the cash alone, as does a share plan's sell-to-cover: its
// proceeds pay the wage tax of the vest and never stay in the account.
func cashEffect(e Event) decimal.Decimal {
	switch e.Kind {
	case KindTransferIn, KindTransferOut, KindVorabpauschale, KindCorporateAction:
		return decimal.Zero
	}
	if IsSellToCoverEvent(e.SourceID, e.Kind) {
		return decimal.Zero
	}
	return e.AmountEUR.Sub(e.FeeEUR).Add(e.TaxEUR)
}

// markOnOrBefore is the newest mark not after day.
func markOnOrBefore(marks []PriceMark, day time.Time) (PriceMark, bool) {
	for i := len(marks) - 1; i >= 0; i-- {
		if !marks[i].AsOf.After(day) {
			return marks[i], true
		}
	}
	return PriceMark{}, false
}
