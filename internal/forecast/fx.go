package forecast

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	recport "github.com/siriusfreak/lifeholder/internal/receivables/port"
	subport "github.com/siriusfreak/lifeholder/internal/subscriptions/port"
)

// Multi-currency (§9.53). Expected payments in another currency (a USD subscription, an invoice in
// CHF, money a relative abroad owes) count in euros at the latest ECB fixing and are marked
// estimated; the native amount stays on the item. A non-EUR account is projected in its own
// currency and enters the total at the latest fixing; without a rate such amounts stay out, as
// before.

// native is what a converted source was in its own currency.
type native struct {
	currency string
	amount   decimal.Decimal
}

// toEURSources converts the foreign subscriptions, invoices and receivables at today's fixing and
// returns them with the native amounts by source id.
func toEURSources(in *Inputs, today time.Time) map[uuid.UUID]native {
	out := map[uuid.UUID]native{}
	conv := func(id uuid.UUID, amount decimal.Decimal, ccy string) (decimal.Decimal, bool) {
		if fxport.IsEUR(ccy) {
			return amount, true
		}
		eur, _, ok := in.FX.ToEUR(amount, ccy, today)
		if ok {
			out[id] = native{currency: fxport.Normalize(ccy), amount: amount}
		}
		return eur, ok
	}
	subs := make([]subport.PlannedSubscription, 0, len(in.Subscriptions))
	for _, s := range in.Subscriptions {
		if v, ok := conv(s.ID, s.Amount, s.Currency); ok {
			s.Amount, s.Currency = v, "EUR"
			subs = append(subs, s)
		}
	}
	in.Subscriptions = subs
	invs := make([]finport.OpenInvoice, 0, len(in.Invoices))
	for _, inv := range in.Invoices {
		if v, ok := conv(inv.ExtractionID, inv.Amount, inv.Currency); ok {
			inv.Amount, inv.Currency = v, "EUR"
			invs = append(invs, inv)
		}
	}
	in.Invoices = invs
	recs := make([]recport.Receivable, 0, len(in.Receivables))
	for _, r := range in.Receivables {
		if r.Outstanding != nil && !fxport.IsEUR(r.Currency) {
			v, ok := conv(r.ID, *r.Outstanding, r.Currency)
			if !ok {
				continue
			}
			r.Outstanding, r.Currency = &v, "EUR"
		}
		recs = append(recs, r)
	}
	in.Receivables = recs
	return out
}

// markForeign puts the native amount on the items of converted sources (estimated: the rate on
// the day it is paid is not known yet).
func markForeign(items []Item, natives map[uuid.UUID]native) {
	for i := range items {
		n, ok := natives[items[i].SourceID]
		if !ok || items[i].SourceID == uuid.Nil {
			continue
		}
		items[i].Currency, items[i].Estimated = n.currency, true
		items[i].Native = n.amount.Abs()
		if items[i].Amount.IsNegative() {
			items[i].Native = items[i].Native.Neg()
		}
	}
}

// inAccountCurrency is an item's amount in the currency of the account it moves: its native
// amount when the currencies agree, else its euros at today's fixing.
func inAccountCurrency(it Item, amount decimal.Decimal, a finport.AccountBalance, fx fxport.Table, today time.Time) (decimal.Decimal, bool) {
	if fxport.IsEUR(a.Currency) {
		return amount, true
	}
	if it.Currency != "" && it.Currency == fxport.Normalize(a.Currency) && amount.Equal(it.Amount) {
		return it.Native, true
	}
	if it.Currency != "" && it.Currency == fxport.Normalize(a.Currency) && amount.Equal(it.Amount.Neg()) {
		return it.Native.Neg(), true
	}
	return fx.FromEUR(amount, a.Currency, today)
}
