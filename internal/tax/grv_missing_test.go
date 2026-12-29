package tax

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// svHoleWage is a payslip year above the BBG RV, months 1..last, whose month hole was read without
// its SV block (gross and Lohnsteuer, no KV/PV/RV/AV): payroll sums it as a month with zero GRV.
// Synthetic figures.
func svHoleWage(user uuid.UUID, last, hole int) WageSummary {
	var months []int
	for m := 1; m <= last; m++ {
		if m != hole {
			months = append(months, m)
		}
	}
	w := slipWage(user, "Beispiel GmbH", months, "11000", "2200", "508.41", "104.63", "785.85", "109.85")
	h := slipWage(user, "Beispiel GmbH", []int{hole}, "11000", "2200", "", "", "", "")
	w.SlipMonths = append(w.SlipMonths, h.SlipMonths...)
	slices.SortFunc(w.SlipMonths, func(a, b SlipMonth) int { return a.Month - b.Month })
	w.PayslipMonths = append(w.PayslipMonths, hole)
	slices.Sort(w.PayslipMonths)
	w.Gross, w.Lohnsteuer = w.Gross.Add(h.Gross), w.Lohnsteuer.Add(h.Lohnsteuer)
	for _, m := range months {
		w.RVByMonth[m] = dec("785.85")
	}
	w.RVEmployerEstimate = w.RVEmployee
	return w
}

// dropMonths removes months from a payslipWages year (no payslip on file for them).
func dropMonths(w WageSummary, months ...int) WageSummary {
	w.PayslipMonths = slices.DeleteFunc(slices.Clone(w.PayslipMonths), func(m int) bool { return slices.Contains(months, m) })
	for _, m := range months {
		w.RVEmployee = w.RVEmployee.Sub(w.RVByMonth[m])
		w.RVEmployerEstimate = w.RVEmployerEstimate.Sub(w.RVByMonth[m])
		w.RVByMonth[m] = decimal.Zero
	}
	return w
}

// The bug: a salary above the BBG RV all year, payslips Jan–Oct, the September one read without
// its contributions. The year-end GRV came out as 11 × 785.85 × 2 = 17,288.70 with two months
// projected and the cap not reached, so the Basisrente room was overstated by 1,571.70. The month
// without a figure is estimated like the months to come: 12 × 785.85 × 2 = 18,860.40, capped.
func TestGRVYearEstimatesMonthWithoutFigure(t *testing.T) {
	s := single(withWages(snapshot(2026), svHoleWage(ownerID, 10, 9)))
	g := NewRuleContext(s).grvYear(0)
	if !g.Total().Equal(dec("18860.40")) || !g.Capped || g.Projected != 2 || !slices.Equal(g.Missing, []int{9}) {
		t.Fatalf("%+v", g)
	}
	r := toolRuerupRoom(NewRuleContext(s), displayNames(s.Persons))
	if r.GRV != "18860.40" || !r.Persons[0].CappedByBBG || !slices.Equal(r.Persons[0].MissingMonths, []int{9}) {
		t.Errorf("tool %+v", r.Persons[0])
	}
	// The same hole in a year complete on payslips (last month December): still estimated.
	g = NewRuleContext(single(withWages(snapshot(2026), svHoleWage(ownerID, 12, 5)))).grvYear(0)
	if !g.Total().Equal(dec("18860.40")) || g.Projected != 0 || !slices.Equal(g.Missing, []int{5}) {
		t.Errorf("december %+v", g)
	}
	// A month with no payslip at all inside the employment (R132's gap) counts the same way.
	w := dropMonths(payslipWages(ownerID, "11000", repeat("785.85", 10)...), 4)
	g = NewRuleContext(single(withWages(snapshot(2026), w))).grvYear(0)
	if !g.Total().Equal(dec("18860.40")) || !slices.Equal(g.Missing, []int{4}) {
		t.Errorf("gap %+v", g)
	}
	// Months before the first payslip are not a gap: a job that started in May (6 months on file
	// + 2 projected).
	late := dropMonths(payslipWages(ownerID, "11000", repeat("785.85", 10)...), 1, 2, 3, 4)
	g = NewRuleContext(single(withWages(snapshot(2026), late))).grvYear(0)
	if len(g.Missing) != 0 || !g.Employee.Equal(dec("6286.80")) {
		t.Errorf("late start %+v", g)
	}
	// Between two jobs there may have been none: employer A Jan–Mar, employer B from June.
	a := payslipWages(ownerID, "11000", repeat("785.85", 3)...)
	b := dropMonths(payslipWages(ownerID, "11000", repeat("785.85", 10)...), 1, 2, 3, 4, 5)
	b.Employer = "Andere GmbH"
	g = NewRuleContext(single(withWages(snapshot(2026), a, b))).grvYear(0)
	if len(g.Missing) != 0 || g.Projected != 2 {
		t.Errorf("between jobs %+v", g)
	}
	// A Minijob exempt from RV running all year beside a job that ended in June: its months are
	// not GRV months to fill.
	mini := slipWage(ownerID, "Nebenjob GmbH", allMonths, "556", "0", "", "", "", "")
	job := payslipWages(ownerID, "11000", repeat("785.85", 6)...)
	g = NewRuleContext(single(withWages(snapshot(2026), job, mini))).grvYear(0)
	if len(g.Missing) != 0 || !g.Employee.Equal(dec("4715.10")) {
		t.Errorf("minijob %+v", g)
	}
	// A payslip with no wage (Elternzeit) is a month without GRV, not one to estimate.
	w = svHoleWage(ownerID, 10, 9)
	for i := range w.SlipMonths {
		if w.SlipMonths[i].Month == 9 {
			w.SlipMonths[i].Gross = decimal.Zero
		}
	}
	if g := NewRuleContext(single(withWages(snapshot(2026), w))).grvYear(0); len(g.Missing) != 0 {
		t.Errorf("no wage %+v", g)
	}
	// A past year is not estimated: what the sources say.
	s.Today = s.Today.AddDate(1, 0, 0)
	if g := NewRuleContext(s).grvYear(0); g.Estimated() || !g.Total().Equal(dec("14145.30")) {
		t.Errorf("past year %+v", g)
	}
}

// One payslip of ten read without its SV block: the aggregate is still 90 % of the minimum (above
// the 75 % tolerance), but a month above the monthly limit printing nothing while every other month
// prints the contributions is a misread payslip. R131 names the month and the Basisrente rules.
func TestR131SingleMonthWithoutSV(t *testing.T) {
	ds := run(ruleSVPlausibility, withWages(snapshot(2026), svHoleWage(ownerID, 10, 9)))
	if len(ds) != 1 || ds[0].Variant != "missing" || !strings.Contains(ds[0].Params["missing"], "RV: 09") ||
		!strings.Contains(ds[0].Params["affected"], "R130") {
		t.Fatalf("%+v", ds)
	}
	// The same month below the monthly limit (a short month): the wage alone does not say what is due.
	w := svHoleWage(ownerID, 10, 9)
	for i := range w.SlipMonths {
		if w.SlipMonths[i].Month == 9 {
			w.SlipMonths[i].Gross = dec("3000")
		}
	}
	for _, d := range run(ruleSVPlausibility, withWages(snapshot(2026), w)) {
		if strings.Contains(d.Params["missing"], "RV: 09") {
			t.Errorf("short month flagged %+v", d)
		}
	}
}
