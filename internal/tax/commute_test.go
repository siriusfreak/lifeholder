package tax

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func pass(owner uuid.UUID, on time.Time, amount string, shared bool) Outflow {
	return Outflow{ID: uuid.New(), OwnerID: owner, Shared: shared, BookingDate: on, Amount: dec(amount).Neg(),
		Currency: "EUR", Name: "Synthetic Verkehrsbetrieb", CategoryKey: "mobility.public_transport"}
}

// monthlyPasses is a monthly pass of amount on the viewer's own account for months 1..n.
func monthlyPasses(year, n int, amount string) []TicketCharge {
	var os []Outflow
	for m := 1; m <= n; m++ {
		os = append(os, pass(ownerID, day(year, time.Month(m), 3), amount, false))
	}
	return passCharges(ownerID, year, os)
}

// §9 Abs. 2 S. 2 EStG: the year's pass costs replace the Pauschale when higher, only with office days;
// the employer's payments reduce either.
func TestTransitCostBeatsPauschale(t *testing.T) {
	p := mustParams(t, 2026)
	in := PersonInput{Gross: dec("50000"), OfficeDays: 100, CommuteKm: dec("10"), TransitCost: dec("756")} // 380 vs 756
	if r := personBase(p, in); !r.Entfernung.Equal(dec("756")) || !r.Transit {
		t.Fatalf("transit = %s %v", r.Entfernung, r.Transit)
	}
	in.TaxFreeCommute = dec("100")
	if r := personBase(p, in); !r.Entfernung.Equal(dec("656")) {
		t.Errorf("after line 17 = %s", r.Entfernung)
	}
	in.TaxFreeCommute, in.TransitCost = decimal.Zero, dec("200")
	if r := personBase(p, in); !r.Entfernung.Equal(dec("380")) || r.Transit {
		t.Errorf("Pauschale higher = %s %v", r.Entfernung, r.Transit)
	}
	in.OfficeDays, in.TransitCost = 0, dec("756")
	if r := personBase(p, in); !r.Entfernung.IsZero() {
		t.Errorf("no office days: %s", r.Entfernung)
	}
}

func TestPassCharges(t *testing.T) {
	os := []Outflow{
		pass(ownerID, day(2026, 1, 2), "63", false),
		pass(ownerID, day(2026, 1, 15), "3.80", false), // a single fare
		pass(spouseID, day(2026, 1, 2), "63", false),   // the spouse's own account
		pass(spouseID, day(2026, 2, 2), "63", true),    // a household account
		pass(ownerID, day(2026, 2, 3), "63", false),    // a second pass in February
		pass(ownerID, day(2025, 12, 30), "58", false),  // last year
		{ID: uuid.New(), OwnerID: ownerID, BookingDate: day(2026, 3, 1), Amount: dec("-63"), Currency: "EUR",
			Name: "DB Vertrieb Deutschlandticket", CategoryKey: "mobility.rail"},
		{ID: uuid.New(), OwnerID: ownerID, BookingDate: day(2026, 3, 9), Amount: dec("-120"), Currency: "EUR",
			Name: "Synthetic Fernverkehr", CategoryKey: "mobility.rail"}, // a long-distance trip
		{ID: uuid.New(), OwnerID: ownerID, BookingDate: day(2026, 4, 1), Amount: dec("63"), Currency: "EUR",
			CategoryKey: "mobility.public_transport"}, // a refund
	}
	cs := passCharges(ownerID, 2026, os)
	if len(cs) != 4 {
		t.Fatalf("charges = %+v", cs)
	}
	tc := transitCost(cs, nil)
	if !tc.Total.Equal(dec("189")) || tc.Months != 3 || len(tc.Doubled) != 1 || tc.Doubled[0] != 2 || !tc.Extra.Equal(dec("63")) {
		t.Errorf("cost = %+v", tc)
	}
}

// A monthly debit booked a few days before (or after) its month leaves a neighbour empty: it moves
// there instead of reading as a second pass and dropping a month.
func TestTransitCostBookingDrift(t *testing.T) {
	ch := func(on time.Time) TicketCharge { return TicketCharge{ID: uuid.New(), On: on, Amount: dec("63")} }
	cs := []TicketCharge{ch(day(2026, 1, 2)), ch(day(2026, 1, 30)), ch(day(2026, 3, 2)), ch(day(2026, 4, 1)),
		ch(day(2026, 5, 4)), ch(day(2026, 5, 15))}
	tc := transitCost(cs, nil)
	// Jan 30 is February's; Mar 2 and Apr 1 stay; May 15 is mid-month with April taken: a second pass.
	if tc.Months != 5 || !tc.Total.Equal(dec("315")) || len(tc.Doubled) != 1 || tc.Doubled[0] != 5 {
		t.Errorf("cost = %+v", tc)
	}
	// A real second pass in a month whose neighbours both have one stays doubled.
	tc = transitCost([]TicketCharge{ch(day(2026, 6, 1)), ch(day(2026, 7, 1)), ch(day(2026, 7, 29)), ch(day(2026, 8, 1))}, nil)
	if tc.Months != 3 || len(tc.Doubled) != 1 || tc.Doubled[0] != 7 {
		t.Errorf("cost = %+v", tc)
	}
}

func TestLeaseMoves(t *testing.T) {
	start, end := day(2026, 4, 1), day(2026, 3, 31)
	before := day(2020, 5, 1)
	got := leaseMoves(2026, []HousingLease{{StartOn: &before, EndOn: &end}, {StartOn: &start}})
	if len(got) != 1 || !got[0].Equal(start) {
		t.Errorf("one move: %v", got)
	}
	if got := leaseMoves(2026, []HousingLease{{StartOn: &before}}); len(got) != 0 {
		t.Errorf("no move: %v", got)
	}
}

func TestR010Transit(t *testing.T) {
	commute := func(office int, charges []TicketCharge, moves ...time.Time) func() Snapshot {
		return func() Snapshot {
			s := withWorkdays(withWages(snapshot(2026), employee(ownerID, "50000", scope.Household)), office, 50, "10")
			s.Facts.Commute = &CommuteFacts{UserID: ownerID, Charges: charges, Moves: moves}
			return s
		}
	}
	runRuleCases(t, ruleCommute, []ruleCase{
		{"passes beat the Pauschale", commute(100, monthlyPasses(2026, 12, "63")), []string{"transit"},
			func(t *testing.T, ds []Draft) {
				p := ds[0].Params
				if p["pauschale_eur"] != "380.00" || p["transit_eur"] != "756.00" || p["amount_eur"] != "756.00" ||
					p["months"] != "12" || !ds[0].Private {
					t.Errorf("%+v", ds[0])
				}
			}},
		{"Pauschale higher", commute(220, monthlyPasses(2026, 2, "63")), []string{""}, func(t *testing.T, ds []Draft) {
			if ds[0].Params["amount_eur"] != "836.00" {
				t.Errorf("%v", ds[0].Params)
			}
		}},
		{"two passes a month", func() Snapshot {
			cs := monthlyPasses(2026, 12, "63")
			cs = append(cs, TicketCharge{ID: uuid.New(), On: day(2026, 5, 4), Amount: dec("63")}) // a second own-account pass
			return commute(100, cs)()
		}, []string{"transit", "two_tickets"}, func(t *testing.T, ds []Draft) {
			if p := ds[1].Params; p["months"] != "05" || p["extra_eur"] != "63.00" || p["counted_eur"] != "756.00" {
				t.Errorf("%v", p)
			}
		}},
		{"moved in the year", commute(100, nil, day(2026, 4, 1)), []string{"", "moved"}, func(t *testing.T, ds []Draft) {
			if ds[1].Params["dates"] != "01.04.2026" || ds[1].Params["km"] != "10" {
				t.Errorf("%v", ds[1].Params)
			}
		}},
		{"no office days: passes are private", commute(0, monthlyPasses(2026, 12, "63")), nil, nil},
	})
}

func TestR134CalendarCompleteness(t *testing.T) {
	cal := func(office, home, vacation, sick int, counter string, month int) func() Snapshot {
		return func() Snapshot {
			w := employee(ownerID, "50000", scope.Household)
			if counter != "" {
				w.VacationTaken, w.VacationMonth = dec(counter), month
			}
			s := withWages(snapshot(2025), w)
			wd := WorkdaySummary{UserID: ownerID, OfficeDays: office, HomeofficeDays: home, VacationDays: vacation,
				SickDays: sick, Through: day(2025, 12, 31), Visibility: scope.Private}
			for m := range 12 { // the vacation days spread evenly, the rest of a month's leave in December
				wd.Months[m].Vacation = vacation / 12
			}
			wd.Months[11].Vacation += vacation % 12
			s.Facts.Workdays = []WorkdaySummary{wd}
			return s
		}
	}
	runRuleCases(t, ruleCalendarCompleteness, []ruleCase{
		{"payslip counter above the calendar", cal(0, 200, 12, 2, "26.5", 12), []string{"payslip"},
			func(t *testing.T, ds []Draft) {
				p := ds[0].Params
				if p["missing"] != "14" || p["marked"] != "12" || p["month"] != "12/2025" || p["risk_eur"] != "84.00" ||
					!ds[0].Private || ds[0].Severity != SevWarn {
					t.Errorf("%+v", ds[0])
				}
			}},
		// 236 − 14 = 222 days still exceed the 210-day cap: the amount does not change, only the count.
		{"missing days absorbed by the cap", cal(0, 236, 12, 2, "26.5", 12), []string{"payslip_capped"},
			func(t *testing.T, ds []Draft) {
				if p := ds[0].Params; p["missing"] != "14" || p["risk_eur"] != "0.00" {
					t.Errorf("%+v", p)
				}
			}},
		// 215 − 14 = 201: only the 9 days below the cap cost the Tagespauschale.
		{"partly under the cap", cal(0, 215, 12, 2, "26.5", 12), []string{"payslip"}, func(t *testing.T, ds []Draft) {
			if p := ds[0].Params; p["risk_eur"] != "54.00" {
				t.Errorf("%+v", p)
			}
		}},
		{"counter through June", cal(0, 200, 12, 0, "6", 6), nil, nil}, // 6 marked by June
		{"counter matches", cal(0, 210, 26, 3, "26", 12), nil, nil},
		{"no counter, few days marked", cal(0, 225, 3, 1, "", 0), []string{"few_marked"}, func(t *testing.T, ds []Draft) {
			if ds[0].Params["expected"] != "20" {
				t.Errorf("%v", ds[0].Params)
			}
		}},
		{"no counter, leave marked", cal(0, 225, 25, 4, "", 0), nil, nil},
		{"office days and a plausible count", cal(100, 120, 0, 0, "26", 12), nil, nil},
		{"too many home days even with office days", cal(10, 235, 5, 0, "25", 12), []string{"payslip_capped"}, nil},
	})
}

// A person who chose the Entfernungspauschale only (CommutePauschale) never claims the pass costs:
// with few office days a full-year pass would beat the Pauschale, yet the Pauschale counts, the
// sheet has no öffentliche Verkehrsmittel line and R010 names the passes as not claimed.
func TestCommutePauschaleMode(t *testing.T) {
	p := mustParams(t, 2025)
	in := PersonInput{Gross: dec("50000"), OfficeDays: 5, CommuteKm: dec("11"), TransitCost: dec("696")}
	if r := personBase(p, in); !r.Entfernung.Equal(dec("696")) || !r.Transit {
		t.Fatalf("auto: %s %v", r.Entfernung, r.Transit)
	}
	in.CommuteMode = CommutePauschale
	if r := personBase(p, in); !r.Entfernung.Equal(dec("16.50")) || r.Transit || !r.Pauschale.Equal(dec("16.50")) {
		t.Fatalf("pauschale: %s %v", r.Entfernung, r.Transit)
	}

	snap := func(mode CommuteMode) Snapshot {
		s := withWorkdays(withWages(snapshot(2025), employee(ownerID, "50000", scope.Household)), 5, 50, "11")
		s.Persons[0].CommuteMode = mode
		cs := monthlyPasses(2025, 12, "58")                                                   // 696 € for the year
		cs = append(cs, TicketCharge{ID: uuid.New(), On: day(2025, 5, 4), Amount: dec("58")}) // a second pass in May
		s.Facts.Commute = &CommuteFacts{UserID: ownerID, Charges: cs}
		return s
	}
	oepnv := func(sh Sheet) (string, bool) {
		for _, l := range sh.Lines {
			if l.Form == FormN && l.Field == "oepnv_kosten" && l.Person != nil && *l.Person == ownerID {
				return l.Value, true
			}
		}
		return "", false
	}
	auto := NewRuleContext(snap(CommuteAuto))
	if v, ok := oepnv(BuildSheet(auto, nil)); !ok || v != "696.00" {
		t.Errorf("auto sheet oepnv_kosten = %q %v", v, ok)
	}
	c := NewRuleContext(snap(CommutePauschale))
	if c.Input.Persons[0].CommuteMode != CommutePauschale {
		t.Fatalf("input mode = %q", c.Input.Persons[0].CommuteMode)
	}
	if r := c.Result.Persons[0]; !r.Entfernung.Equal(dec("16.50")) || r.Transit {
		t.Errorf("result: %s %v", r.Entfernung, r.Transit)
	}
	if v, ok := oepnv(BuildSheet(c, nil)); ok {
		t.Errorf("pauschale sheet has oepnv_kosten %q", v)
	}
	ds := ruleCommute(c)
	if len(ds) != 1 || ds[0].Variant != "pauschale" || ds[0].Params["amount_eur"] != "16.50" ||
		ds[0].Params["transit_eur"] != "696.00" {
		t.Fatalf("R010 drafts = %+v", ds)
	}
	// The cap still holds for the office days in pass months: they stay public-transport days.
	if c.Input.Persons[0].TransitOfficeDays != 5 {
		t.Errorf("transit office days = %d", c.Input.Persons[0].TransitOfficeDays)
	}
}
