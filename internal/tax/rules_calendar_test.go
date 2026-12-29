package tax

import (
	"testing"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// R134's risk counts only the leave of months earning the Tagespauschale (§9.80): an Arbeitszimmer
// from March takes the home days of March–December, so unmarked vacation there costs nothing.
func TestR134RiskOnlyTagespauschaleMonths(t *testing.T) {
	cal := func(counters map[int]string, azFrom int, employers int) func() Snapshot {
		return func() Snapshot {
			w := employee(ownerID, "50000", scope.Household)
			w.VacationTaken, w.VacationMonth = dec("25"), 11
			if counters != nil {
				w.VacationCounters = map[int]decimal.Decimal{}
				for m, v := range counters {
					w.VacationCounters[m] = dec(v)
				}
			}
			s := withWages(snapshot(2025), w)
			if employers == 2 { // a second job's counter: the months cannot be split, one interval
				w2 := employee(ownerID, "1000", scope.Household)
				w2.Employer, w2.VacationTaken, w2.VacationMonth = "Other GmbH", decimal.Zero, 11
				s = withWages(s, w2)
			}
			wd := WorkdaySummary{UserID: ownerID, HomeofficeDays: 210, Through: day(2025, 12, 31), Visibility: scope.Private}
			wd.Months[0].Home, wd.Months[1].Home = 21, 19
			for m := 2; m < 12; m++ {
				wd.Months[m].Home = 17
			}
			s.Facts.Workdays = []WorkdaySummary{wd}
			if azFrom > 0 {
				az := &AZEvaluation{Year: 2025, UserID: ownerID, Ready: true, Chosen: AZVariant{Key: AZVariantPauschale}}
				for m := azFrom - 1; m < 12; m++ {
					az.Months[m] = true
					az.InMonthsDays += wd.Months[m].Home
				}
				s.Facts.AZ = az
			}
			return s
		}
	}
	risk := func(want string) func(*testing.T, []Draft) {
		return func(t *testing.T, ds []Draft) {
			if p := ds[0].Params; p["missing"] != "25" || p["marked"] != "0" || p["risk_eur"] != want {
				t.Errorf("%+v", p)
			}
		}
	}
	runRuleCases(t, ruleCalendarCompleteness, []ruleCase{
		// 8 days by February, all in the Tagespauschale months: 8 × 6 €.
		{"counter by month", cal(map[int]string{2: "8", 6: "15", 11: "25"}, 3, 1), []string{"payslip"}, risk("48.00")},
		// Only November's counter: 25 days pro rata to the home days, 40 of 193 in January–February.
		{"latest counter only", cal(nil, 3, 1), []string{"payslip"}, risk("30.00")},
		{"two employers", cal(map[int]string{2: "8", 11: "25"}, 3, 2), []string{"payslip"}, risk("30.00")},
		{"no Arbeitszimmer", cal(map[int]string{2: "8", 11: "25"}, 0, 1), []string{"payslip"}, risk("150.00")},
		// Room until June, Tagespauschale from July (a move): only July–November's increase counts.
		{"Tagespauschale after the room", func() Snapshot {
			s := cal(map[int]string{6: "20", 11: "25"}, 0, 1)()
			az := &AZEvaluation{Year: 2025, UserID: ownerID, Ready: true, Chosen: AZVariant{Key: AZVariantActual}}
			for m := 0; m < 6; m++ {
				az.Months[m] = true
				az.InMonthsDays += s.Facts.Workdays[0].Months[m].Home
			}
			s.Facts.AZ = az
			return s
		}, []string{"payslip"}, risk("30.00")},
		{"Arbeitszimmer all year", cal(map[int]string{2: "8", 11: "25"}, 1, 1), nil, nil},
		// Not ready (questionnaire open): the Tagespauschale applies all year.
		{"Arbeitszimmer not ready", func() Snapshot {
			s := cal(map[int]string{2: "8", 11: "25"}, 3, 1)()
			s.Facts.AZ.Ready = false
			return s
		}, []string{"payslip"}, risk("150.00")},
	})
	// R011's «too many days» yields only to an R134.payslip that is drafted: not when the room takes
	// all of the unmarked leave (one message, never none).
	if c := NewRuleContext(cal(map[int]string{2: "8", 11: "25"}, 1, 1)()); c.payslipGapShown(ownerID) {
		t.Error("payslip gap shown although R134 stays silent")
	}
	if c := NewRuleContext(cal(map[int]string{2: "8", 11: "25"}, 3, 1)()); !c.payslipGapShown(ownerID) {
		t.Error("payslip gap not shown although R134.payslip is drafted")
	}
}
