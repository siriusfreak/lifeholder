package budget

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	budgetport "github.com/siriusfreak/lifeholder/internal/budget/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var _ budgetport.Planner = (*Service)(nil)

// planStep is how the planned spending of an envelope is spread: one item a week.
const planStep = 7

// PlannedSpend implements budget/port.Planner for the forecast, in the caller's scope: what each
// visible envelope and the caller's allowance still allow in the current period (from today) and
// their full amounts in later periods, spread weekly on the account the spending usually comes from;
// and the monthly need of every active pot linked to an account, at each later period start, as a
// move from the owner's main account (AccountID nil) to the pot's account.
func (s *Service) PlannedSpend(ctx context.Context, sc scope.Scope, from, until time.Time) ([]budgetport.PlannedSpend, error) {
	from, until = civil(from), civil(until)
	if until.Before(from) {
		return nil, nil
	}
	o, err := s.Overview(ctx, sc, nil)
	if err != nil {
		return nil, err
	}
	locale := "en"
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		locale, err = userLocale(ctx, tx)
		return err
	}); err != nil {
		return nil, err
	}
	rule := o.Settings.Rule(s.calendar(ctx, sc))
	today := o.Today
	var out []budgetport.PlannedSpend
	spread := func(base budgetport.PlannedSpend, remaining, amount decimal.Decimal) {
		if remaining.IsPositive() {
			for _, c := range chunks(today, o.Period.End, from, until, remaining) {
				it := base
				it.Date, it.Amount = c.day, c.amount.Neg()
				out = append(out, it)
			}
		}
		for p := rule.Next(o.Period); !p.Start.After(until); p = rule.Next(p) {
			for _, c := range chunks(p.Start, p.End, from, until, amount) {
				it := base
				it.Date, it.Amount = c.day, c.amount.Neg()
				out = append(out, it)
			}
		}
	}
	for _, e := range o.Envelopes {
		label := e.CategoryKey
		if s.names != nil {
			label = s.names(e.CategoryKey, locale)
		}
		spread(budgetport.PlannedSpend{AccountID: e.PayingAccount, Kind: budgetport.KindEnvelope, Label: label,
			SourceKind: "budget_envelope", SourceID: e.ID, OwnerID: e.OwnerID, Shared: e.Visibility == scope.Household},
			e.Remaining, e.Amount)
	}
	if a := o.Allowance; a != nil {
		spread(budgetport.PlannedSpend{AccountID: a.PayingAccount, Kind: budgetport.KindEnvelope, Label: allowanceLabel(locale),
			SourceKind: "budget_allowance", SourceID: sc.UserID, OwnerID: sc.UserID}, a.Remaining, a.Amount)
	}
	for _, p := range o.Pots {
		if p.Archived || p.AccountID == nil || !p.MonthlyNeed.IsPositive() {
			continue
		}
		base := budgetport.PlannedSpend{Kind: budgetport.KindPot, Label: p.Name, SourceKind: "budget_pot",
			SourceID: p.ID, OwnerID: p.OwnerID, Shared: p.Visibility == scope.Household}
		for _, c := range potPlan(p, rule, o.Period, today) {
			if c.day.Before(from) || c.day.After(until) {
				continue
			}
			out1, in1 := base, base
			out1.Date, out1.Amount = c.day, c.amount.Neg()
			acc := *p.AccountID
			in1.Date, in1.AccountID, in1.Amount = c.day, &acc, c.amount
			out = append(out, out1, in1)
		}
	}
	return out, nil
}

func allowanceLabel(locale string) string {
	if locale != "ru" {
		return "Allowance"
	}
	return "Карманные деньги"
}

// potPlan is a linked pot's planned contributions at the later period starts: never more than what
// is still missing to the target in all, and for a pot with a target date only at the period starts
// up to that date, the rest spread evenly over them (when none is left before the date, the rest is
// planned today).
func potPlan(p PotStatus, rule Rule, cur Period, today time.Time) []chunk {
	rest := p.Target.Sub(p.Saved)
	if !rest.IsPositive() {
		return nil
	}
	var out []chunk
	if p.TargetDate != nil {
		if !p.SavedKnown {
			return nil
		}
		target := civil(*p.TargetDate)
		var starts []time.Time
		for q := rule.Next(cur); !q.Start.After(target); q = rule.Next(q) {
			starts = append(starts, q.Start)
		}
		if len(starts) == 0 {
			if target.Before(today) {
				return nil
			}
			return []chunk{{day: today, amount: rest}}
		}
		each := rest.Div(decimal.NewFromInt(int64(len(starts)))).RoundUp(2)
		for _, d := range starts {
			amt := decimal.Min(each, rest)
			if !amt.IsPositive() {
				break
			}
			out = append(out, chunk{day: d, amount: amt})
			rest = rest.Sub(amt)
		}
		return out
	}
	if p.Monthly == nil || !p.Monthly.IsPositive() {
		return nil
	}
	for q := rule.Next(cur); rest.IsPositive() && !q.Start.After(today.AddDate(planHorizonYears, 0, 0)); q = rule.Next(q) {
		amt := decimal.Min(*p.Monthly, rest)
		out = append(out, chunk{day: q.Start, amount: amt})
		rest = rest.Sub(amt)
	}
	return out
}

// planHorizonYears bounds a fixed-monthly pot's plan (the forecast reads a year at most).
const planHorizonYears = 2

type chunk struct {
	day    time.Time
	amount decimal.Decimal
}

// chunks spreads amount evenly over the days of [start, end), one chunk a week from start, and
// keeps those dated within [from, until]. The chunks of the whole range add up to amount exactly.
func chunks(start, end, from, until time.Time, amount decimal.Decimal) []chunk {
	n := int(end.Sub(start).Hours()/24 + 0.5)
	if n <= 0 || !amount.IsPositive() {
		return nil
	}
	var out []chunk
	left := amount
	for d := start; d.Before(end); d = d.AddDate(0, 0, planStep) {
		w := min(planStep, int(end.Sub(d).Hours()/24+0.5))
		amt := amount.Mul(decimal.NewFromInt(int64(w))).Div(decimal.NewFromInt(int64(n))).Round(2)
		if !d.AddDate(0, 0, planStep).Before(end) {
			amt = left
		}
		left = left.Sub(amt)
		if !d.Before(from) && !d.After(until) && amt.IsPositive() {
			out = append(out, chunk{day: d, amount: amt})
		}
	}
	return out
}
