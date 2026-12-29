package tax

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Synthetic cases for the commute review: household-account passes count once, the 4 500 € cap,
// per-employer vacation counters and one message about the day count.

// sharedPasses is one household-account pass per month for months 1..n, perMonth of them.
func sharedPasses(n, perMonth int, amounts ...string) []TicketCharge {
	var cs []TicketCharge
	for m := 1; m <= n; m++ {
		for k := range perMonth {
			a := "63"
			if k < len(amounts) {
				a = amounts[k]
			}
			cs = append(cs, TicketCharge{ID: uuid.New(), On: day(2026, time.Month(m), 3+k), Amount: dec(a), Shared: true})
		}
	}
	return cs
}

// officeEvery spreads office days evenly over all months.
func officeEvery(user uuid.UUID, perMonth int) WorkdaySummary {
	w := WorkdaySummary{UserID: user, OfficeDays: perMonth * 12, CommuteKm: dec("10"), Visibility: scope.Private}
	for m := range w.Months {
		w.Months[m].Office = perMonth
	}
	return w
}

// viewTransit is the pass cost a viewer's evaluation counts for themselves.
func viewTransit(viewer uuid.UUID, charges []TicketCharge, persons func([]Person)) TransitCost {
	s := snapshot(2026)
	if persons != nil {
		persons(s.Persons)
	}
	s.Facts.Workdays = []WorkdaySummary{officeEvery(viewer, 10)}
	s.Facts.Commute = &CommuteFacts{UserID: viewer, Charges: charges}
	return s.transit(viewer)
}

// A household-account pass is counted in one spouse's evaluation only: both views rank alike.
func TestSharedPassCountedOnce(t *testing.T) {
	t.Run("two passes a month, one each", func(t *testing.T) {
		cs := sharedPasses(12, 2)
		a, b := viewTransit(ownerID, cs, nil), viewTransit(spouseID, cs, nil)
		if !a.Total.Equal(dec("756")) || !b.Total.Equal(dec("756")) || len(a.Doubled) != 0 || len(a.Mine)+len(a.Theirs) != 0 {
			t.Fatalf("owner %+v spouse %+v", a, b)
		}
		for i := range a.Counted {
			if a.Counted[i].ID == b.Counted[i].ID {
				t.Fatalf("month %d: the same pass counted twice", i+1)
			}
		}
	})
	t.Run("one pass, two commuters: one of them, with a question", func(t *testing.T) {
		cs := sharedPasses(12, 1)
		a, b := viewTransit(ownerID, cs, nil), viewTransit(spouseID, cs, nil)
		if !a.Total.Equal(dec("756")) || len(a.Mine) != 12 || !b.Total.IsZero() || len(b.Theirs) != 12 {
			t.Fatalf("owner %+v spouse %+v", a, b)
		}
	})
	t.Run("different prices are a question too", func(t *testing.T) {
		cs := sharedPasses(3, 2, "63", "49")
		a, b := viewTransit(ownerID, cs, nil), viewTransit(spouseID, cs, nil)
		if !a.Total.Equal(dec("189")) || !b.Total.Equal(dec("147")) || len(a.Mine) != 3 || len(b.Mine) != 3 {
			t.Fatalf("owner %+v spouse %+v", a, b)
		}
	})
	t.Run("own-account pass leaves the household one to the other", func(t *testing.T) {
		cs := append(sharedPasses(12, 1), monthlyPasses(2026, 12, "63")...)
		a := viewTransit(ownerID, cs, nil)
		// The spouse's view cannot see the owner's own account: the household pass is a question.
		if !a.Total.Equal(dec("756")) || len(a.Doubled) != 0 || len(a.Mine) != 0 || len(a.Theirs) != 12 {
			t.Fatalf("owner %+v", a)
		}
		for _, ch := range a.Counted {
			if ch.Shared {
				t.Fatal("the household pass counted next to the own one")
			}
		}
	})
	t.Run("the only one employed takes them all", func(t *testing.T) {
		cs := sharedPasses(12, 2)
		notEmployed := func(ps []Person) { ps[1].Employed = false }
		a := viewTransit(ownerID, cs, notEmployed)
		if !a.Total.Equal(dec("756")) || len(a.Doubled) != 12 { // the old reading: a second pass is a hint
			t.Fatalf("owner %+v", a)
		}
		if b := viewTransit(spouseID, cs, notEmployed); !b.Total.IsZero() {
			t.Fatalf("not employed spouse %+v", b)
		}
	})
	t.Run("no office day in the month: not the viewer's commute", func(t *testing.T) {
		s := snapshot(2026)
		w := officeEvery(ownerID, 10)
		w.Months[5].Office = 0
		s.Facts.Workdays = []WorkdaySummary{w}
		s.Facts.Commute = &CommuteFacts{UserID: ownerID, Charges: sharedPasses(12, 1)}
		if tc := s.transit(ownerID); tc.Months != 11 || len(tc.Theirs) != 1 || tc.Theirs[0] != 6 {
			t.Fatalf("%+v", tc)
		}
	})
	t.Run("R010 asks whose pass it is", func(t *testing.T) {
		s := withWages(snapshot(2026), employee(ownerID, "50000", scope.Household))
		s.Facts.Workdays = []WorkdaySummary{officeEvery(ownerID, 10)}
		s.Facts.Commute = &CommuteFacts{UserID: ownerID, Charges: sharedPasses(12, 1)}
		ds := run(ruleCommute, s)
		var got *Draft
		for i := range ds {
			if ds[i].Variant == "shared_pass" {
				got = &ds[i]
			}
		}
		if got == nil || got.Params["mine"] != "01–12" || got.Params["theirs"] != "-" || got.Params["other"] != "Oleg" || !got.Private {
			t.Fatalf("%+v", ds)
		}
	})
}

// §9 Abs. 1 S. 3 Nr. 4 S. 2 EStG: 4 500 € a year for the public-transport days, no cap for car days;
// actual pass costs above it still count (§9 Abs. 2 S. 2).
func TestEntfernungspauschaleCap(t *testing.T) {
	p := mustParams(t, 2026) // 0.38 €/km from km 1
	cases := []struct {
		name                         string
		km                           string
		office, transitDays          int
		transit                      string
		entf, pauschale, cut, carOnl string
		isTransit                    bool
	}{
		// 220 × 60 × 0.38 = 5 016.
		{"public transport all year: capped", "60", 220, 220, "756", "4500", "4500", "516", "0", false},
		{"car all year: no cap", "60", 220, 0, "0", "5016", "5016", "0", "516", false},
		{"mixed below the cap per part", "60", 220, 110, "378", "5016", "5016", "0", "516", false},
		// 150 × 100 × 0.38 = 5 700 → 4 500; 50 car days 1 900 on top.
		{"mixed with the public part above the cap", "100", 200, 150, "600", "6400", "6400", "1200", "1900", false},
		{"pass costs above the capped Pauschale", "60", 220, 220, "6000", "6000", "4500", "516", "0", true},
		{"below the cap", "10", 100, 100, "0", "380", "380", "0", "0", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := PersonInput{Gross: dec("80000"), OfficeDays: tc.office, CommuteKm: dec(tc.km), TransitOfficeDays: tc.transitDays,
				TransitCost: dec(tc.transit)}
			r := personBase(p, in)
			if !r.Entfernung.Equal(dec(tc.entf)) || !r.Pauschale.Equal(dec(tc.pauschale)) || !r.Cut.Equal(dec(tc.cut)) ||
				!r.CarOnly.Equal(dec(tc.carOnl)) || r.Transit != tc.isTransit {
				t.Errorf("entf %s pauschale %s cut %s car-only %s transit %v", r.Entfernung, r.Pauschale, r.Cut, r.CarOnly, r.Transit)
			}
		})
	}
}

func TestR010Cap(t *testing.T) {
	commute := func(charges []TicketCharge) func() Snapshot {
		return func() Snapshot {
			s := withWages(snapshot(2026), employee(ownerID, "80000", scope.Household))
			s.Persons[1].Employed = false
			w := officeEvery(ownerID, 18) // 216 days
			w.CommuteKm = dec("60")       // 216 × 22.80 = 4 924.80
			s.Facts.Workdays = []WorkdaySummary{w}
			s.Facts.Commute = &CommuteFacts{UserID: ownerID, Charges: charges}
			return s
		}
	}
	runRuleCases(t, ruleCommute, []ruleCase{
		{"passes all year: the cap cuts", commute(monthlyPasses(2026, 12, "63")), []string{"", "capped"},
			func(t *testing.T, ds []Draft) {
				if ds[0].Params["amount_eur"] != "4500.00" || ds[1].Params["cut_eur"] != "424.80" || ds[1].Params["days"] != "216" {
					t.Errorf("%v %v", ds[0].Params, ds[1].Params)
				}
			}},
		{"no pass: above the cap only by car", commute(nil), []string{"", "car_only"}, func(t *testing.T, ds []Draft) {
			if ds[0].Params["amount_eur"] != "4924.80" || ds[1].Params["over_eur"] != "424.80" {
				t.Errorf("%v %v", ds[0].Params, ds[1].Params)
			}
		}},
		// Passes January–June: 108 public days (2 462.40, under the cap) + 108 car days.
		{"half the year by pass", commute(monthlyPasses(2026, 6, "63")), []string{"", "car_only"}, func(t *testing.T, ds []Draft) {
			if ds[0].Params["amount_eur"] != "4924.80" || ds[1].Params["days"] != "108" {
				t.Errorf("%v %v", ds[0].Params, ds[1].Params)
			}
		}},
	})
}

// Each employer's counter counts its own days: parallel jobs share their days off, jobs one after
// the other add up.
func TestR134PerEmployerCounters(t *testing.T) {
	slips := func(from, to int) []SlipMonth {
		var out []SlipMonth
		for m := from; m <= to; m++ {
			out = append(out, SlipMonth{Month: m, Summed: true})
		}
		return out
	}
	job := func(name string, from, to int, counter string, month int) WageSummary {
		w := employee(ownerID, "30000", scope.Household)
		w.Employer, w.Certificate, w.SlipMonths = name, false, slips(from, to)
		w.VacationTaken, w.VacationMonth = dec(counter), month
		return w
	}
	cal := func(perMonth int, jobs ...WageSummary) func() Snapshot {
		return func() Snapshot {
			s := withWages(snapshot(2025), jobs...)
			wd := WorkdaySummary{UserID: ownerID, HomeofficeDays: 200, Through: day(2025, 12, 31), Visibility: scope.Private}
			for m := range wd.Months {
				wd.Months[m].Vacation = perMonth
			}
			wd.VacationDays = perMonth * 12
			s.Facts.Workdays = []WorkdaySummary{wd}
			return s
		}
	}
	runRuleCases(t, ruleCalendarCompleteness, []ruleCase{
		{"parallel jobs: the larger gap, not the sum", cal(1, job("Main GmbH", 1, 12, "20", 12), job("Side UG", 1, 12, "18", 12)),
			[]string{"payslip"}, func(t *testing.T, ds []Draft) {
				if p := ds[0].Params; p["missing"] != "8" || p["taken"] != "20" || p["marked"] != "12" {
					t.Errorf("%v", p)
				}
			}},
		{"parallel jobs both matched by the calendar", cal(2, job("Main GmbH", 1, 12, "20", 12), job("Side UG", 1, 12, "18", 12)),
			nil, nil},
		// 10 taken by June against 6 marked, 12 from July against 6 marked.
		{"one job after the other: the gaps add up", cal(1, job("First GmbH", 1, 6, "10", 6), job("Second AG", 7, 12, "12", 12)),
			[]string{"payslip"}, func(t *testing.T, ds []Draft) {
				if p := ds[0].Params; p["missing"] != "10" || p["taken"] != "22" || p["marked"] != "12" || p["month"] != "12/2025" {
					t.Errorf("%v", p)
				}
			}},
	})
}

// One message about an implausible day count: R134 with the payslips' counter, R011 without.
func TestDayCountOneMessage(t *testing.T) {
	days := func(counter string) func() Snapshot {
		return func() Snapshot {
			w := employee(ownerID, "50000", scope.Household)
			if counter != "" {
				w.VacationTaken, w.VacationMonth = dec(counter), 12
			}
			s := withWages(snapshot(2025), w)
			wd := WorkdaySummary{UserID: ownerID, HomeofficeDays: 250, Through: day(2025, 12, 31), Visibility: scope.Private}
			s.Facts.Workdays = []WorkdaySummary{wd}
			return s
		}
	}
	both := func(c *RuleContext) []Draft { return append(ruleHomeoffice(c), ruleCalendarCompleteness(c)...) }
	runRuleCases(t, both, []ruleCase{
		{"payslip counter: R134 only", days("25"), []string{"capped", "payslip_capped"}, nil},
		{"no counter: R011 only", days(""), []string{"capped", "too_many"}, nil},
		{"counter matched by the calendar: R011 still checks the count", days("0"), []string{"capped", "too_many"}, nil},
	})
	// Office days and home office over 230 without the R134 pattern: R011 alone, as before.
	s := withWages(snapshot(2025), employee(ownerID, "50000", scope.Household))
	s.Facts.Workdays = []WorkdaySummary{{UserID: ownerID, OfficeDays: 100, HomeofficeDays: 140, CommuteKm: dec("5")}}
	if ds := run(both, s); len(ds) != 2 || ds[1].Variant != "too_many" {
		t.Errorf("%+v", ds)
	}
	// All home office in Arbeitszimmer months: R011 is silent, so R134 still says few days are marked.
	s.Facts.Workdays = []WorkdaySummary{{UserID: ownerID, HomeofficeDays: 240, Through: day(2025, 12, 31)}}
	c := NewRuleContext(s)
	c.Input.Persons[0].ArbeitszimmerDays = 240
	if ds := both(c); len(ds) != 1 || ds[0].Variant != "few_marked" {
		t.Errorf("%+v", ds)
	}
}
