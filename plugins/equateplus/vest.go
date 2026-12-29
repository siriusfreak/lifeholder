package equateplus

import (
	"slices"
	"time"

	"github.com/shopspring/decimal"

	fx "github.com/siriusfreak/lifeholder/sdk/ports/fx"
	invest "github.com/siriusfreak/lifeholder/sdk/ports/invest"
)

// Matching an allocations vest with the owner's payslip vests (§9.75; invest.VestMatcher). The
// download names neither a day nor the security, so it is compared with each payslip vest at the
// ECB rate of a day around the payslip month: when the payslip shows a sell-to-cover, the plan's
// tax against that credit (they agree to the cent: the plan sold for exactly that tax), otherwise
// the gross shares × the market value per share against the payslip's value. Payroll's value of the
// shares and the plan's can differ by several percent (payroll prices them its own way), so the
// value only has to lie within vestValueTolerance, and the match refuses when two vests fit about
// equally well.

// Matching bounds: a vest fits when its score (the tax deviation with a sell-to-cover, else the
// value deviation) is at most vestMatchTolerance and its value deviation at most
// vestValueTolerance; the next vest must score vestMatchMargin worse, else the file is ambiguous.
var (
	vestMatchTolerance = decimal.RequireFromString("0.05")
	vestValueTolerance = decimal.RequireFromString("0.10")
	vestMatchMargin    = decimal.RequireFromString("0.01")
)

var _ invest.VestMatcher = MatchVest

// MatchVest ranks the payslip vests a vest download may be, best first, and settles on one: best is
// the index into vests (-1 when none fits; ambiguous when two fit about equally well). day
// (optional) is the vest's day when known, which only a payslip vest's window may hold.
func MatchVest(a invest.EquatePlusAllocations, vests []invest.PayslipVest, rates fx.Table, day *time.Time) ([]invest.VestFit, int, bool) {
	ranked := rankVests(a, vests, rates, day)
	if len(ranked) == 0 || ranked[0].Score.GreaterThan(vestMatchTolerance) || ranked[0].ValueOff.GreaterThan(vestValueTolerance) {
		return ranked, -1, false
	}
	if len(ranked) > 1 && ranked[1].Score.Sub(ranked[0].Score).LessThan(vestMatchMargin) {
		return ranked, -1, true
	}
	return ranked, ranked[0].Index, false
}

// rankVests scores every payslip vest at its best day, best first.
func rankVests(a invest.EquatePlusAllocations, vests []invest.PayslipVest, rates fx.Table, day *time.Time) []invest.VestFit {
	var out []invest.VestFit
	for i, v := range vests {
		if v.Purchase || !v.Value.IsPositive() {
			continue
		}
		days := []time.Time{}
		if day != nil {
			if day.Before(v.From) || day.After(v.To) {
				continue
			}
			days = append(days, *day)
		} else {
			for d := v.From; !d.After(v.To); d = d.AddDate(0, 0, 1) {
				days = append(days, d)
			}
		}
		var best *invest.VestFit
		for _, d := range days {
			perEUR := decimal.NewFromInt(1)
			if !fx.IsEUR(a.Currency) {
				q, ok := rates.Rate(a.Currency, d)
				if !ok || !q.PerEUR.IsPositive() {
					continue
				}
				perEUR = q.PerEUR
			}
			m := invest.VestFit{Index: i, ValueOff: relOff(a.Value().Div(perEUR), v.Value)}
			m.Score = m.ValueOff
			if v.SoldToCover != nil && v.SoldToCover.IsPositive() && a.Tax.IsPositive() {
				// What the plan sold for the tax is what payroll credits as sell-to-cover, to the
				// cent at the day's rate; payroll's value of the shares often is not (its own
				// price), so the tax decides.
				off := relOff(a.Tax.Div(perEUR), *v.SoldToCover)
				m.TaxOff = &off
				m.Score = off
			}
			if best == nil || m.Score.LessThan(best.Score) {
				best = &m
			}
		}
		if best != nil {
			out = append(out, *best)
		}
	}
	slices.SortStableFunc(out, func(x, y invest.VestFit) int { return x.Score.Cmp(y.Score) })
	return out
}

// relOff is |got − want| / want (1 when want is not positive).
func relOff(got, want decimal.Decimal) decimal.Decimal {
	if !want.IsPositive() {
		return decimal.NewFromInt(1)
	}
	return got.Sub(want).Abs().Div(want)
}
