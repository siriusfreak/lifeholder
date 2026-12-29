package tax

import (
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestR017EmployerCommute(t *testing.T) {
	withCommute := func(l17, l18 string, office int) Snapshot {
		w := employee(ownerID, "60000", scope.Household)
		w.TaxFreeCommute, w.FlatTaxedCommute = dec(l17), dec(l18)
		s := withWages(snapshot(2026), w)
		s.Facts.Workdays = []WorkdaySummary{{UserID: ownerID, OfficeDays: office, CommuteKm: dec("15"), Visibility: scope.Private}}
		return s
	}
	runRuleCases(t, ruleEmployerCommute, []ruleCase{
		{"line 17 and 18 both reduce", func() Snapshot { return withCommute("348", "600", 200) }, []string{""},
			func(t *testing.T, ds []Draft) {
				// 2026: 15 km × 0.38 × 200 days = 1,140; minus 348 + 600 = 192.
				p := ds[0].Params
				if p["amount_eur"] != "948.00" || p["full_eur"] != "1140.00" || p["left_eur"] != "192.00" {
					t.Errorf("params %v", p)
				}
				if !ds[0].Private {
					t.Error("calendar data is private")
				}
			}},
		{"only the flat-taxed line 18", func() Snapshot { return withCommute("0", "600", 200) }, []string{""},
			func(t *testing.T, ds []Draft) {
				if ds[0].Params["left_eur"] != "540.00" {
					t.Errorf("params %v", ds[0].Params)
				}
			}},
		{"no office days", func() Snapshot { return withCommute("348", "0", 0) }, []string{"no_days"},
			func(t *testing.T, ds []Draft) {
				if ds[0].Private {
					t.Error("shared certificate, no calendar: shared finding")
				}
			}},
		{"no employer payments", func() Snapshot { return withCommute("0", "0", 200) }, nil, nil},
	})

	// The calculation subtracts both lines and never goes below zero.
	in := Input{Persons: []PersonInput{{CommuteKm: dec("15"), OfficeDays: 200, TaxFreeCommute: dec("348"),
		FlatTaxedCommute: dec("600"), Gross: dec("60000")}}}
	p, _ := ParamsFor(2026)
	if r := personBase(p, in.Persons[0]); !r.Entfernung.Equal(dec("192")) {
		t.Errorf("Entfernung = %s", r.Entfernung)
	}
	in.Persons[0].FlatTaxedCommute = dec("5000")
	if r := personBase(p, in.Persons[0]); !r.Entfernung.IsZero() {
		t.Errorf("Entfernung below zero: %s", r.Entfernung)
	}
}
