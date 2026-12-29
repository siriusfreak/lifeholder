package server

import (
	"context"
	"strings"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/dunning"
	"github.com/siriusfreak/lifeholder/internal/fees"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	invport "github.com/siriusfreak/lifeholder/internal/invest/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// wireFees builds the fee audit «Комиссии» (§9.46):
//   - bookings: finance/port.FeeBookings (payments with account kind and the bank's FX record);
//   - brokers: invest/port.FeeReader (commissions and fee events);
//   - subs: subscriptions/port.Reviewer + Planner (price rises, insurances paid in instalments);
//   - letters: the caller's own dunning letters (dunning.Service, private §9.42);
//   - rates: the ECB euro reference rates stored by the fx module (§9.53, fx.Service.Rates);
//     FEES_ECB_URL=off still disables the FX markup check;
//   - tasks: to-dos for the biggest hints (tasks/port Creator + Closer).
//
// Its component registers Module.EventHandler() with the dispatcher.
func wireFees(d wireDeps, bookings finport.FeeBookings, brokers invport.FeeReader, subs fees.Subscriptions,
	letters *dunning.Service, tasks fees.Tasks, rates fees.Rates) (*fees.Module, error) {
	deps := fees.Deps{DB: d.Pools.ForModule(), Publisher: d.Publisher, Jobs: d.Jobs, Bookings: bookings, Brokers: brokers,
		Subscriptions: subs, Tasks: tasks, Clock: clockFunc(d.Now), Location: d.Loc, Logger: d.Logger}
	if letters != nil {
		deps.Dunning = feesDunning{svc: letters}
	}
	off := d.Getenv != nil && strings.TrimSpace(d.Getenv("FEES_ECB_URL")) == "off"
	if rates != nil && !off {
		deps.Rates = rates
	}
	return fees.New(deps)
}

// feesDunning hands the fee audit the fees of the newest letter of each case (earlier letters'
// fees are repeated in it); dismissed letters are not letters, disputed, resolved and stale ones
// are marked contested.
type feesDunning struct{ svc *dunning.Service }

func (a feesDunning) DunningFees(ctx context.Context, s scope.Scope) ([]fees.DunningFee, error) {
	l, err := a.svc.List(ctx, s, dunning.GroupAll)
	if err != nil {
		return nil, err
	}
	var out []fees.DunningFee
	for _, v := range l.Items {
		if !v.Latest || v.Status == dunning.StatusDismissed {
			continue
		}
		var sum decimal.Decimal
		for _, p := range []*decimal.Decimal{v.DunningFees, v.CollectionFees, v.OtherFees} {
			if p != nil {
				sum = sum.Add(*p)
			}
		}
		day := v.CreatedAt
		switch {
		case v.LetterDate != nil:
			day = *v.LetterDate
		case v.ReceivedOn != nil:
			day = *v.ReceivedOn
		}
		f := fees.DunningFee{LetterID: v.ID, Creditor: v.Creditor, Day: day, Fees: sum, Paid: v.Status == dunning.StatusPaid,
			Contested: dunningContested(v.Status)}
		if f.Creditor == "" {
			f.Creditor = v.Collector
		}
		for _, lk := range v.Links {
			if lk.Role == dunning.RolePayment && lk.ToKind == "transaction" {
				id := lk.ToID
				f.PaymentTxID = &id
			}
		}
		out = append(out, f)
	}
	return out, nil
}

// dunningContested: a disputed letter («bereits bezahlt», Verjährung), one settled otherwise
// (withdrawn, agreed) or one the dunning run archived as stale (time-barred, or 12 months quiet
// with nobody paying, §9.42) claims no fees the household owes or paid.
func dunningContested(status string) bool {
	return status == dunning.StatusDisputed || status == dunning.StatusResolved || status == dunning.StatusStale
}

var _ fees.Dunning = feesDunning{}
