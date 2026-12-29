package tax

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Worked examples of the trips register against the sources (§9.38): §9 Abs. 4a EStG, the BMF
// letter of 25.11.2020 (Rz. 73, 118 and Beispiel 65), the BMF Auslandsreisekosten letters of
// 02.12.2024 / 05.12.2025, §5 Abs. 2 BRKG and the Umzugskosten Pauschale of BMF 28.12.2023.

func tp(t *testing.T, year int) (TripParams, ExtraParams) {
	t.Helper()
	p, ok := TripParamsFor(year)
	x, ok2 := ExtraParamsFor(year)
	if !ok || !ok2 {
		t.Fatalf("no trip params for %d", year)
	}
	return p, x
}

func mkTrip(from, to time.Time, mod ...func(*Trip)) Trip {
	t := Trip{ID: uuid.New(), Year: from.Year(), Kind: TripBusiness, StartOn: from, EndOn: to, Status: TripAccepted,
		CarKm: decimal.Zero, ReimbursedTravel: decimal.Zero, ReimbursedMeals: decimal.Zero}
	for _, m := range mod {
		m(&t)
	}
	for i := range t.Costs {
		if t.Costs[i].On.IsZero() {
			t.Costs[i].On = t.StartOn // paid on the trip's first day unless a test says otherwise
		}
	}
	return t
}

func cost(kind CostKind, amount string, mod ...func(*TripCost)) TripCost {
	c := TripCost{ID: uuid.New(), Kind: kind, SourceKind: CostSourceManual, Amount: dec(amount), Status: CostLinked}
	for _, m := range mod {
		m(&c)
	}
	return c
}

func TestComputeTripWorkedExamples(t *testing.T) {
	tests := []struct {
		name string
		year int
		trip Trip
		// expected
		meals, cut, fahrt, lodging, breakfastCut, net string
		over8h, arrdep, full                          int
	}{
		{
			// One day in Hamburg, more than 8 hours away, by own car 2 × 289 km (§9 Abs. 4a S. 3 Nr. 3; §5 Abs. 2
			// BRKG 0.30 €/km): 14 € + 578 km × 0.30 € = 173.40 €.
			name: "one day by car", year: 2025,
			trip:  mkTrip(day(2025, 3, 4), day(2025, 3, 4), func(t *Trip) { t.CarKm = dec("578") }),
			meals: "14", cut: "0", fahrt: "173.40", lodging: "0", breakfastCut: "0", net: "187.40", over8h: 1,
		},
		{
			// BMF 25.11.2020 Beispiel 65 (Rz. 118): two-day trip, hotel 70 € "Pauschalarrangement" with breakfast in
			// one price, the employee pays: Übernachtung 70 − 5.60 = 64.40 €, Verpflegung 14 + 14 = 28 € uncut, in
			// all 92.40 €.
			name: "BMF Beispiel 65 hotel with breakfast", year: 2025,
			trip: mkTrip(day(2025, 5, 12), day(2025, 5, 13), func(t *Trip) {
				t.Costs = []TripCost{cost(CostLodging, "70", func(c *TripCost) { c.Breakfast = true })}
			}),
			meals: "28", cut: "0", fahrt: "0", lodging: "64.40", breakfastCut: "5.60", net: "92.40", arrdep: 2,
		},
		{
			// Beispiel 65, second variant: the employer reimburses the full 70 € (breakfast included), so the
			// breakfast is provided by the employer: the allowance is cut by 5.60 € to 22.40 €; with the 70 €
			// reimbursed (Kz 420) only 22.40 € are Werbungskosten.
			name: "BMF Beispiel 65 employer pays the hotel", year: 2025,
			trip: mkTrip(day(2025, 5, 12), day(2025, 5, 13), func(t *Trip) {
				t.Breakfasts = 1
				t.Costs = []TripCost{cost(CostLodging, "70")}
				t.ReimbursementKnown, t.ReimbursedTravel = true, dec("70")
			}),
			meals: "28", cut: "5.60", fahrt: "0", lodging: "70", breakfastCut: "0", net: "22.40", arrdep: 2,
		},
		{
			// Rz. 73: three days, two breakfasts and one lunch provided: 14 + 28 + 14 = 56 €, cut 2 × 5.60 + 11.20 =
			// 22.40 €, 33.60 € remain; train tickets 2 × 59.90 €.
			name: "three days with meals provided", year: 2026,
			trip: mkTrip(day(2026, 2, 10), day(2026, 2, 12), func(t *Trip) {
				t.Breakfasts, t.Lunches = 2, 1
				t.Costs = []TripCost{cost(CostTransport, "59.90"), cost(CostTransport, "59.90")}
			}),
			meals: "56", cut: "22.40", fahrt: "119.80", lodging: "0", breakfastCut: "0", net: "153.40", arrdep: 2, full: 1,
		},
		{
			// Rz. 73: the cut is per day and at most down to 0 €: a one-day trip with lunch and dinner provided
			// keeps nothing (14 € − 2 × 11.20 € → 0 €, never negative).
			name: "cut never below zero", year: 2025,
			trip:  mkTrip(day(2025, 9, 1), day(2025, 9, 1), func(t *Trip) { t.Lunches, t.Dinners = 1, 1 }),
			meals: "14", cut: "14", fahrt: "0", lodging: "0", breakfastCut: "0", net: "0", over8h: 1,
		},
		{
			// BMF 05.12.2025: Dänemark 75 € (24 h) / 50 € (arrival, departure) in 2026; breakfast provided cuts
			// 20 % of 75 € = 15 € (the letter's Kopenhagen example). Three days, two breakfasts: 50 + 75 + 50 −
			// 2 × 15 = 145 €; flight 289 €.
			name: "Kopenhagen 2026", year: 2026,
			trip: mkTrip(day(2026, 3, 2), day(2026, 3, 4), func(t *Trip) {
				t.RateKey, t.Breakfasts = "Dänemark", 2
				t.Costs = []TripCost{cost(CostTransport, "289")}
			}),
			meals: "175", cut: "30", fahrt: "289", lodging: "0", breakfastCut: "0", net: "434", arrdep: 2, full: 1,
		},
		{
			// Paris 2025 (BMF 02.12.2024): 58 € / 39 €; hotel 2 nights 2 × 180 € with breakfast in one price:
			// 20 % × 58 € = 11.60 € per night → lodging 336.80 €; meals 39 + 58 + 39 = 136 €.
			name: "Paris hotel with breakfast", year: 2025,
			trip: mkTrip(day(2025, 6, 2), day(2025, 6, 4), func(t *Trip) {
				t.RateKey = "Frankreich | Paris sowie die Departments 77, 78, 91 bis 95"
				t.Costs = []TripCost{cost(CostLodging, "360", func(c *TripCost) { c.Breakfast = true })}
			}),
			meals: "136", cut: "0", fahrt: "0", lodging: "336.80", breakfastCut: "23.20", net: "472.80", arrdep: 2, full: 1,
		},
		{
			// A reimbursement credit of 200 € (no figures typed): travel first (150 €), then meals (28 € cap);
			// 22 € of the credit exceed what is deductible and change nothing.
			name: "credits travel first", year: 2025,
			trip: mkTrip(day(2025, 10, 6), day(2025, 10, 7), func(t *Trip) {
				t.Costs = []TripCost{cost(CostTransport, "150"), cost(CostReimbursement, "200")}
			}),
			meals: "28", cut: "0", fahrt: "150", lodging: "0", breakfastCut: "0", net: "0", arrdep: 2,
		},
		{
			// An excluded cost does not count.
			name: "excluded cost", year: 2025,
			trip: mkTrip(day(2025, 10, 6), day(2025, 10, 6), func(t *Trip) {
				t.Costs = []TripCost{cost(CostTransport, "80", func(c *TripCost) { c.Status = CostExcluded })}
			}),
			meals: "14", cut: "0", fahrt: "0", lodging: "0", breakfastCut: "0", net: "14", over8h: 1,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p, x := tp(t, tc.year)
			c := ComputeTrip(p, x, tc.trip, nil)
			check := func(name string, got decimal.Decimal, want string) {
				t.Helper()
				if !got.Equal(dec(want)) {
					t.Errorf("%s = %s, want %s", name, got, want)
				}
			}
			check("meals", c.Meals, tc.meals)
			check("cut", c.MealCut, tc.cut)
			check("fahrt", c.Fahrt, tc.fahrt)
			check("lodging", c.Lodging, tc.lodging)
			check("breakfast cut", c.BreakfastCut, tc.breakfastCut)
			check("net", c.Net, tc.net)
			if c.DaysOver8h != tc.over8h || c.DaysArrDep != tc.arrdep || c.DaysFull != tc.full {
				t.Errorf("days %d/%d/%d, want %d/%d/%d", c.DaysOver8h, c.DaysArrDep, c.DaysFull, tc.over8h, tc.arrdep, tc.full)
			}
		})
	}
}

func TestForeignRates(t *testing.T) {
	tests := []struct {
		year          int
		key           string
		full, partial string
		fallback      bool
		gotKey        string
	}{
		{2025, "Österreich", "50", "33", false, "Österreich"},
		{2026, "Niederlande", "58", "39", false, "Niederlande"}, // changed 2026 (2025: 47/32)
		{2025, "Niederlande", "47", "32", false, "Niederlande"},
		{2026, "Schweiz | Bern", "82", "55", false, "Schweiz | Bern"}, // new city 2026
		{2025, "Schweiz | Bern", "64", "43", false, "Schweiz | im Übrigen"},
		{2026, "Frankreich", "53", "36", false, "Frankreich | im Übrigen"},
		{2025, "Rumänien | Bukarest", "32", "21", false, "Rumänien | Bukarest"},
		{2026, "Rumänien | Bukarest", "38", "25", false, "Rumänien"}, // one rate for the whole country in 2026
		{2026, "Afghanistan", "63", "42", true, "Luxemburg"},         // dropped in 2026: Luxembourg applies
		{2026, "Atlantis", "63", "42", true, "Luxemburg"},
		{2026, "Vereinigte Staaten von Amerika (USA) | New York City", "66", "44", false, "Vereinigte Staaten von Amerika (USA) | New York City"},
		{2026, "Ukraine", "33", "22", false, "Ukraine"},
		{2026, "Vereinigte Arabische Emirate", "81", "54", false, "Vereinigte Arabische Emirate"},
	}
	for _, tc := range tests {
		r, ok := ForeignRateFor(tc.year, tc.key)
		if !ok {
			t.Fatalf("%d %s: no rate", tc.year, tc.key)
		}
		if !r.Full.Value.Equal(dec(tc.full)) || !r.Partial.Value.Equal(dec(tc.partial)) || r.Fallback != tc.fallback || r.Key != tc.gotKey {
			t.Errorf("%d %s = %s %s/%s fallback %v, want %s %s/%s %v", tc.year, tc.key, r.Key, r.Full.Value, r.Partial.Value,
				r.Fallback, tc.gotKey, tc.full, tc.partial, tc.fallback)
		}
	}
	if _, ok := ForeignRateFor(2019, "Österreich"); ok {
		t.Error("a year without a table must not have rates")
	}
	for _, y := range []int{2025, 2026} {
		keys := ForeignRateKeys(y)
		if len(keys) < 200 {
			t.Errorf("%d: %d rates, the BMF table has over 200", y, len(keys))
		}
		for _, r := range keys {
			if !r.Partial.Value.LessThan(r.Full.Value) || !r.Full.Value.IsPositive() {
				t.Errorf("%d %s: implausible %s/%s", y, r.Key, r.Full.Value, r.Partial.Value)
			}
		}
	}
}

func TestThreeMonthLimit(t *testing.T) {
	p, x := tp(t, 2025)
	weekly := func(dest string, from time.Time, weeks, daysPerWeek int) []Trip {
		var out []Trip
		for w := range weeks {
			for d := range daysPerWeek {
				day := from.AddDate(0, 0, 7*w+d)
				out = append(out, mkTrip(day, day, func(t *Trip) { t.Destination = dest }))
			}
		}
		return out
	}
	count := func(trips []Trip) (limited int, first time.Time) {
		for _, c := range TripCalcs(p, x, trips) {
			limited += c.Limited
			for _, d := range c.Days {
				if d.Limited && (first.IsZero() || d.Date.Before(first)) {
					first = d.Date
				}
			}
		}
		return limited, first
	}
	// Mondays to Wednesdays at the same customer from 6.1.2025 for 20 weeks: three days a week is
	// längerfristig (Rz. 55); from 6.4.2025 on no allowance (weeks 14–20: 7 weeks × 3 days, minus the days
	// before 6.4. in week 13? week 13 starts 31.3., its days are before 6.4.).
	trips := weekly("Kunde Hamburg", day(2025, 1, 6), 20, 3)
	n, first := count(trips)
	if n != 21 || !first.Equal(day(2025, 4, 7)) {
		t.Errorf("3 days/week: %d limited days from %s, want 21 from 2025-04-07", n, date(first))
	}
	// Two days a week never starts the period.
	if n, _ := count(weekly("Kunde Hamburg", day(2025, 1, 6), 20, 2)); n != 0 {
		t.Errorf("2 days/week: %d limited days, want 0", n)
	}
	// A break of four weeks restarts it: 10 weeks, four weeks off, 10 weeks.
	restart := append(weekly("Werk Köln", day(2025, 1, 6), 10, 3), weekly("Werk Köln", day(2025, 4, 14), 10, 3)...)
	if n, _ := count(restart); n != 0 {
		t.Errorf("with a four-week break: %d limited days, want 0", n)
	}
	// Another destination is another place; an excluded trip does not count.
	other := weekly("Kunde Hamburg", day(2025, 1, 6), 20, 3)
	for i := range other {
		if i%3 == 0 {
			other[i].Destination = "Kunde München"
		}
	}
	if n, _ := count(other); n != 0 {
		t.Errorf("alternating places: %d limited days, want 0", n)
	}
}

func TestMovePauschale(t *testing.T) {
	two := 2
	tests := []struct {
		day      time.Time
		persons  int
		amount   string
		verified bool
		ok       bool
	}{
		{day(2025, 6, 1), 2, "1607", true, true}, // 964 + 643 (BMF 28.12.2023)
		{day(2025, 6, 1), 1, "964", true, true},
		{day(2024, 3, 1), 3, "2250", true, true}, // first day of the period
		{day(2026, 4, 1), 2, "1607", false, true},
		{day(2024, 2, 29), 2, "", false, false},
	}
	for _, tc := range tests {
		m, ok := MovePauschaleFor(tc.day)
		if ok != tc.ok {
			t.Fatalf("%s: ok %v", date(tc.day), ok)
		}
		if !ok {
			continue
		}
		got := m.MoveAmount(tc.persons)
		if !got.Value.Equal(dec(tc.amount)) || got.Source.Verified != tc.verified {
			t.Errorf("%s × %d = %s (verified %v), want %s (%v)", date(tc.day), tc.persons, got.Value, got.Source.Verified, tc.amount, tc.verified)
		}
	}
	d := day(2025, 8, 15)
	claim := WorkClaim{Kind: ClaimMove, Key: "2025-08-15", MoveOn: &d, Persons: &two, Extra: dec("40"),
		Costs: []TripCost{cost(CostRemoval, "1250"), cost(CostRemoval, "99", func(c *TripCost) { c.Status = CostExcluded })}}
	_, removal, amount, ok := MoveAmount(claim)
	if !ok || !removal.Equal(dec("1250")) || !amount.Equal(dec("2897")) {
		t.Errorf("move = %s (removal %s), want 2897 (1250)", amount, removal)
	}
}

func TestApplicationAmount(t *testing.T) {
	p, _ := tp(t, 2025)
	apps := []Application{{Kind: ApplicationSent}, {Kind: ApplicationSent}, {Kind: ApplicationSent, Excluded: true},
		{Kind: ApplicationInterview}}
	for i := range 10 {
		_ = i
		apps = append(apps, Application{Kind: ApplicationSent})
	}
	n, rate, amount := ApplicationAmount(p, WorkClaim{Extra: dec("12.50")}, apps)
	if n != 12 || !rate.Equal(dec("2.50")) || !amount.Equal(dec("42.50")) {
		t.Errorf("detected: %d × %s = %s, want 12 × 2.50 + 12.50 = 42.50", n, rate, amount)
	}
	five, r := 5, dec("8.50")
	n, _, amount = ApplicationAmount(p, WorkClaim{Count: &five, Rate: &r}, apps)
	if n != 5 || !amount.Equal(dec("42.50")) {
		t.Errorf("by hand: %d → %s, want 5 × 8.50 = 42.50", n, amount)
	}
	if p.ApplicationFlat.Source.Verified {
		t.Error("the per-application amount is administrative practice and must stay marked unverified")
	}
}

func TestGuessPlace(t *testing.T) {
	tests := []struct {
		title, location string
		dest, key       string
	}{
		{"Kundentermin", "Avenue des Champs-Élysées 1, 75008 Paris, France", "Paris", "Frankreich | Paris sowie die Departments 77, 78, 91 bis 95"},
		{"Messe", "Messegelände, 81823 München", "München", ""},
		{"Workshop Vienna", "", "Workshop Vienna", "Österreich"},
		{"Командировка в Москву", "Москва", "Москва", "Russische Föderation | Moskau"},
		{"Dienstreise", "Hamburg, Germany", "Hamburg", ""},
		{"Konferenz", "Moscone Center, San Francisco, USA", "San Francisco", "Vereinigte Staaten von Amerika (USA) | San Francisco"},
		{"Offsite", "Bern, Switzerland", "Bern", "Schweiz | Bern"},
		{"Romantik", "Rombergstr. 3, 44135 Dortmund", "Dortmund", ""}, // "rom" inside a word is not Rome
	}
	for _, tc := range tests {
		dest, key := guessPlace(tc.title, tc.location)
		if dest != tc.dest || key != tc.key {
			t.Errorf("%q/%q = %q %q, want %q %q", tc.title, tc.location, dest, key, tc.dest, tc.key)
		}
	}
}

func TestTravelKind(t *testing.T) {
	tests := map[string]CostKind{
		"DB Fernverkehr AG ICE 1234":   CostTransport,
		"Deutsche Bahn":                CostTransport,
		"Lufthansa LH 123 BER-MUC":     CostTransport,
		"Motel One Hamburg-Alster":     CostLodging,
		"Booking.com B.V.":             CostLodging,
		"APCOA Parking Germany":        CostOther,
		"REWE Markt GmbH":              "",
		"Amazon EU S.a.r.l.":           "",
		"Hotel Adlon, inkl. Frühstück": CostLodging,
		"ÖBB-Personenverkehr AG":       CostTransport, // \b is ASCII-only in Go: "ö" needs its own boundary
		"Ticket ÖBB Railjet":           CostTransport,
		"Möbb Shop":                    "",
	}
	for text, want := range tests {
		if got := travelKind(text); got != want {
			t.Errorf("travelKind(%q) = %q, want %q", text, got, want)
		}
	}
	c, ok := candidate(CostSourceMail, uuid.New(), "Hotel Adlon", day(2025, 1, 1), dec("200"), "Hotel Adlon Übernachtung inkl. Frühstück")
	if !ok || c.Kind != CostLodging || !c.Breakfast {
		t.Errorf("hotel with breakfast = %+v", c)
	}
	if c, ok := candidate(CostSourceTransaction, uuid.New(), "Umzüge Schmidt", day(2025, 1, 1), dec("900"), "Umzug Schmidt GmbH Rechnung"); !ok || c.Kind != CostRemoval {
		t.Errorf("removal = %+v %v", c, ok)
	}
}

func TestMatchCosts(t *testing.T) {
	trip := mkTrip(day(2025, 5, 12), day(2025, 5, 14), func(t *Trip) { t.Destination = "Hamburg" })
	other := mkTrip(day(2025, 9, 1), day(2025, 9, 1), func(t *Trip) { t.Destination = "Leipzig" })
	c := func(kind CostKind, on time.Time, text string) CostCandidate {
		return CostCandidate{SourceKind: CostSourceMail, SourceID: uuid.New(), On: on, Amount: dec("100"), Kind: kind, Text: text}
	}
	hotel := c(CostLodging, day(2025, 5, 14), "motel one hamburg")
	earlyNamed := c(CostTransport, day(2025, 4, 10), "db fernverkehr berlin hbf - hamburg hbf")
	earlyOther := c(CostTransport, day(2025, 4, 10), "db fernverkehr berlin - köln")
	parkingOutside := c(CostOther, day(2025, 5, 20), "apcoa parking")
	credit := c(CostReimbursement, day(2025, 6, 2), "reisekostenabrechnung mai")
	tooLate := c(CostReimbursement, day(2025, 8, 30), "reisekosten")
	got := MatchCosts([]Trip{trip, other}, []CostCandidate{hotel, earlyNamed, earlyOther, parkingOutside, credit, tooLate})
	ids := func(cs []CostCandidate) map[uuid.UUID]bool {
		m := map[uuid.UUID]bool{}
		for _, x := range cs {
			m[x.SourceID] = true
		}
		return m
	}
	first := ids(got[0])
	for name, want := range map[string]struct {
		c  CostCandidate
		in bool
	}{"hotel": {hotel, true}, "ticket naming Hamburg": {earlyNamed, true}, "ticket elsewhere": {earlyOther, false},
		"parking after": {parkingOutside, false}, "credit": {credit, true}, "credit too late": {tooLate, false}} {
		if first[want.c.SourceID] != want.in {
			t.Errorf("%s matched = %v, want %v", name, first[want.c.SourceID], want.in)
		}
	}
	if len(got[1]) != 0 {
		t.Errorf("the September trip got %d costs", len(got[1]))
	}
	// The same payment as a receipt and a booking counts once (the receipt).
	bank := CostCandidate{SourceKind: CostSourceTransaction, SourceID: uuid.New(), On: day(2025, 5, 15), Amount: dec("100"),
		Kind: CostLodging, Text: "motel one"}
	if got := MatchCosts([]Trip{trip}, []CostCandidate{hotel, bank}); len(got[0]) != 1 || got[0][0].SourceKind != CostSourceMail {
		t.Errorf("duplicate payment: %+v", got[0])
	}
}

func TestDetectMoves(t *testing.T) {
	oldEnd, newStart := day(2025, 3, 31), day(2025, 4, 1)
	rents := []RentContract{{ID: uuid.New(), FirstCharge: ptr(day(2021, 1, 1)), LastCharge: &oldEnd},
		{ID: uuid.New(), FirstCharge: &newStart, LastCharge: ptr(day(2025, 12, 1))}}
	job := []EmployerStart{{Employer: "Neue Firma GmbH", Start: day(2025, 5, 1), New: true}}
	if got := DetectMoves(2025, rents, job); len(got) != 1 || !got[0].Equal(newStart) {
		t.Errorf("move with a new job = %v", got)
	}
	if got := DetectMoves(2025, rents, []EmployerStart{{Employer: "Alt", Start: day(2025, 1, 1)}}); len(got) != 0 {
		t.Errorf("same employer: %v", got)
	}
	if got := DetectMoves(2025, rents, []EmployerStart{{Employer: "Neu", Start: day(2025, 12, 1), New: true}}); len(got) != 0 {
		t.Errorf("a job eight months later: %v", got)
	}
	if got := DetectMoves(2025, rents[1:], job); len(got) != 0 {
		t.Errorf("a first flat without an old one: %v", got)
	}
	wages := []WageSummary{{UserID: ownerID, Employer: "Neue Firma GmbH", PayslipMonths: []int{5, 6, 7}},
		{UserID: ownerID, Employer: "Alte AG", CertificateSpans: []MonthSpan{{From: 1, To: 4}}},
		{UserID: spouseID, Employer: "Spouse GmbH", PayslipMonths: []int{1}}}
	prev := []WageSummary{{UserID: ownerID, Employer: "ALTE  AG"}}
	es := employerStarts(ownerID, 2025, wages, prev)
	if len(es) != 2 || !es[0].New || !es[0].Start.Equal(day(2025, 5, 1)) || es[1].New {
		t.Errorf("employer starts = %+v", es)
	}
}

func TestWantedItems(t *testing.T) {
	p, x := tp(t, 2025)
	domestic := mkTrip(day(2025, 3, 3), day(2025, 3, 5), func(t *Trip) {
		t.Breakfasts = 2
		t.Costs = []TripCost{cost(CostTransport, "120"), cost(CostLodging, "198"), cost(CostOther, "24")}
		t.ReimbursementKnown, t.ReimbursedTravel = true, dec("100")
	})
	oneDay := mkTrip(day(2025, 4, 8), day(2025, 4, 8))
	abroad := mkTrip(day(2025, 6, 2), day(2025, 6, 3), func(t *Trip) { t.RateKey = "Österreich" })
	pending := mkTrip(day(2025, 7, 1), day(2025, 7, 1), func(t *Trip) { t.Status = TripSuggested })
	// An interview trip by car (2 × 150 km = 90 €, 14 € meals) is Bewerbungskosten, not Reisekosten.
	interview := mkTrip(day(2025, 8, 4), day(2025, 8, 4), func(t *Trip) { t.Kind, t.CarKm = TripInterview, dec("300") })
	n := 20
	f := TripFacts{Trips: []Trip{domestic, oneDay, abroad, pending, interview},
		Claims: []WorkClaim{{Kind: ClaimTrips, Status: ClaimAccepted, Share: true},
			{Kind: ClaimApplication, Status: ClaimAccepted, Count: &n, Share: true}}}
	got := map[string]wantItem{}
	for _, w := range wantedItems(p, x, ownerID, f) {
		got[w.Key] = w
	}
	want := map[string]string{"fahrt": "120", "uebernachtung": "198", "neben": "24", "ag_reise": "-100", "vma8": "14",
		"vma_anab": "28", "vma24": "28", "kuerzung": "-11.20", "ausland": "66"}
	for part, amount := range want {
		w, ok := got[TripItemKey(ownerID, part)]
		if !ok || !w.Amount.Equal(dec(amount)) || w.Visibility != scope.Household {
			t.Errorf("%s = %+v, want %s household", part, w, amount)
		}
	}
	if _, ok := got[TripItemKey(ownerID, "ag_vma")]; ok {
		t.Error("no meal reimbursement, no item")
	}
	if w := got[TripItemKey(ownerID, "vma_anab")]; !strings.Contains(w.Desc, "(2 Tage)") || w.Kz != "471" {
		t.Errorf("vma_anab = %+v", w)
	}
	app := got["application:"+ownerID.String()]
	if !app.Amount.Equal(dec("154")) || app.Desc != "Weitere Werbungskosten" || app.Kz != "380" {
		t.Errorf("shared application item = %+v (the spouse must not read «Bewerbung»)", app)
	}
	// Not accepted as a whole: no trips items; private claims give private items.
	f.Claims[0].Status = ClaimSuggested
	f.Claims[1].Share = false
	for _, w := range wantedItems(p, x, ownerID, f) {
		if w.Origin == originTrips {
			t.Errorf("trips item without an accepted claim: %+v", w)
		}
		if w.Origin == originApplication && (w.Visibility != scope.Private || !strings.Contains(w.Desc, "Bewerbung")) {
			t.Errorf("private application item = %+v", w)
		}
	}
}

// tripsSnapshot is a household where the viewer (Vera) has a trips register.
func tripsSnapshot(year int, f TripFacts, items ...Item) Snapshot {
	s := snapshot(year)
	s.Viewer = ownerID
	s.Facts.Wages = []WageSummary{employee(ownerID, "72000", scope.Household), employee(spouseID, "48000", scope.Household)}
	s.Facts.Trips = f
	s.Items = items
	return s
}

func TestTripRules(t *testing.T) {
	trip := mkTrip(day(2025, 3, 3), day(2025, 3, 7), func(t *Trip) {
		t.Status = TripSuggested
		t.Destination = "Hamburg"
		t.Costs = []TripCost{cost(CostTransport, "180", func(c *TripCost) {
			c.SourceKind, c.SourceID = CostSourceTransaction, ptr(uuid.New())
		}), cost(CostLodging, "480")}
	})
	f := TripFacts{Trips: []Trip{trip}, Claims: []WorkClaim{{Kind: ClaimTrips, Status: ClaimSuggested}}}
	// Other Werbungskosten above the Pauschbetrag already, so the trips save tax.
	laptop := Item{ID: uuid.New(), PersonUserID: ptr(ownerID), Category: CatArbeitsmittel, Amount: dec("1500"),
		DeductibleShare: decimal.NewFromInt(1), Status: ItemConfirmed, Visibility: scope.Household}
	ds := Evaluate(NewRuleContext(tripsSnapshot(2025, f, laptop)))
	r100, ok := findDraft(ds, "R100")
	if !ok || r100.Variant != "review" || !r100.Private || r100.Effect == nil || !r100.Effect.IsPositive() {
		t.Fatalf("R100 = %+v", r100)
	}
	// 14 + 28×3 + 14 = 112 € meals, 660 € travel: 772 €.
	if r100.Params["amount_eur"] != "772.00" || r100.Params["trips"] != "1" {
		t.Errorf("R100 params = %v", r100.Params)
	}
	if !hasEvidence(r100.Cites, "transaction") {
		t.Errorf("R100 cites no booking: %+v", r100.Cites)
	}
	r101, ok := findDraft(ds, "R101")
	if !ok || r101.Variant != "unknown" || r101.Severity != SevWarn || !r101.Private {
		t.Errorf("R101 = %+v", r101)
	}
	if _, ok := findDraft(ds, "R065"); ok {
		t.Error("R065 must stay silent next to the trips register")
	}
	for _, d := range ds {
		if strings.HasPrefix(d.RuleID, "R10") && d.RuleID != "R100" && d.RuleID != "R101" {
			t.Errorf("unexpected %s %s", d.RuleID, d.Variant)
		}
	}
	// The spouse's view has no register: no trip findings at all.
	s := tripsSnapshot(2025, TripFacts{})
	s.Viewer = spouseID
	for _, d := range Evaluate(NewRuleContext(s)) {
		if d.RuleID >= "R100" && d.RuleID <= "R104" {
			t.Errorf("spouse got %s", d.RuleID)
		}
	}
}

func hasEvidence(cs []Citation, kind string) bool {
	for _, c := range cs {
		if c.Kind == "evidence" && strings.HasPrefix(c.Ref, kind+":") {
			return true
		}
	}
	return false
}

func TestApplicationAndMoveRules(t *testing.T) {
	apps := make([]Application, 0, 15)
	for range 14 {
		apps = append(apps, Application{Kind: ApplicationSent, EmailID: uuid.New(), Portal: "stepstone.de", ReceivedOn: day(2025, 2, 3)})
	}
	apps = append(apps, Application{Kind: ApplicationInterview, EmailID: uuid.New(), ReceivedOn: day(2025, 3, 1)})
	moveDay := day(2025, 4, 1)
	two := 2
	f := TripFacts{Applications: apps, Claims: []WorkClaim{{Kind: ClaimApplication, Status: ClaimSuggested},
		{Kind: ClaimMove, Key: "2025-04-01", Status: ClaimSuggested, MoveOn: &moveDay, Persons: &two,
			Costs: []TripCost{cost(CostRemoval, "1400", func(c *TripCost) { c.SourceKind, c.SourceID = CostSourceDocument, ptr(uuid.New()) })}}}}
	ds := Evaluate(NewRuleContext(tripsSnapshot(2025, f)))
	r103, ok := findDraft(ds, "R103")
	if !ok || r103.Variant != "review" || !r103.Private || r103.Params["count"] != "14" || r103.Params["amount_eur"] != "35.00" ||
		r103.Params["interviews"] != "1" || !hasEvidence(r103.Cites, "email") {
		t.Errorf("R103 = %+v", r103)
	}
	r104, ok := findDraft(ds, "R104")
	if !ok || r104.Variant != "review" || !r104.Private || r104.Params["amount_eur"] != "3007.00" ||
		r104.Params["pauschale_eur"] != "1607.00" || r104.Effect == nil || !hasEvidence(r104.Cites, "document") {
		t.Errorf("R104 = %+v", r104)
	}
	// Accepted but not shared: an info that it counts only for the owner.
	f.Claims[0].Status, f.Claims[1].Status = ClaimAccepted, ClaimAccepted
	ds = Evaluate(NewRuleContext(tripsSnapshot(2025, f)))
	if d, _ := findDraft(ds, "R103"); d.Variant != "private" {
		t.Errorf("accepted R103 = %+v", d)
	}
	if d, _ := findDraft(ds, "R104"); d.Variant != "private" {
		t.Errorf("accepted R104 = %+v", d)
	}
	// Dismissed: silent.
	f.Claims[0].Status, f.Claims[1].Status = ClaimDismissed, ClaimDismissed
	for _, d := range Evaluate(NewRuleContext(tripsSnapshot(2025, f))) {
		if d.RuleID == "R103" || d.RuleID == "R104" {
			t.Errorf("dismissed still raises %s", d.RuleID)
		}
	}
}

func TestThreeMonthRuleFinding(t *testing.T) {
	var trips []Trip
	for w := range 18 {
		for d := range 3 {
			on := day(2025, 1, 6).AddDate(0, 0, 7*w+d)
			trips = append(trips, mkTrip(on, on, func(t *Trip) { t.Destination = "Werk Ingolstadt" }))
		}
	}
	ds := Evaluate(NewRuleContext(tripsSnapshot(2025, TripFacts{Trips: trips})))
	d, ok := findDraft(ds, "R102")
	// Weeks 14–18 after 6.4.: 5 weeks × 3 days = 15 days × 14 € = 210 €.
	if !ok || d.Params["days"] != "15" || d.Params["amount_eur"] != "210.00" || d.Params["date"] != "2025-04-07" {
		t.Errorf("R102 = %+v", d)
	}
}

func TestTripSheetLines(t *testing.T) {
	mk := func(part, kz, amount string, adj bool, st ItemStatus) Item {
		return Item{ID: uuid.New(), PersonUserID: ptr(ownerID), Category: CatWKOther, Amount: dec(amount),
			DeductibleShare: decimal.NewFromInt(1), Status: st, Origin: originTrips, OriginKey: TripItemKey(ownerID, part),
			Kz: kz, Adjustment: adj, Visibility: scope.Household, Description: part}
	}
	items := []Item{
		mk("fahrt", "410", "120", false, ItemConfirmed), mk("uebernachtung", "410", "198", false, ItemConfirmed),
		mk("ag_reise", "420", "-100", true, ItemConfirmed), mk("vma8", "470", "42", false, ItemConfirmed),
		mk("vma_anab", "471", "28", false, ItemConfirmed), mk("vma24", "472", "56", false, ItemConfirmed),
		mk("kuerzung", "473", "-11.20", true, ItemConfirmed), mk("ausland", "474", "66", false, ItemConfirmed),
		mk("neben", "410", "50", false, ItemSuggested),
		{ID: uuid.New(), PersonUserID: ptr(ownerID), Category: CatWKOther, Amount: dec("16"), DeductibleShare: decimal.NewFromInt(1),
			Status: ItemConfirmed, Kz: "380", Visibility: scope.Household, Description: "Kontoführung"},
	}
	sh := BuildSheet(NewRuleContext(tripsSnapshot(2025, TripFacts{}, items...)), nil)
	got := map[string]SheetLine{}
	for _, l := range sh.Lines {
		if l.Person != nil && *l.Person == ownerID && l.Form == FormN {
			got[l.Field] = l
		}
	}
	want := map[string]string{"reise_fahrt": "120.00", "reise_uebernachtung": "198.00", "reise_neben": "0.00",
		"reise_summe": "318.00", "reise_ag_ersatz": "100.00", "vma_8h": "3", "vma_anab": "2", "vma_24h": "2",
		"vma_kuerzung": "11.20", "vma_ausland": "66.00", "weitere_wk": "16.00"}
	for k, v := range want {
		if got[k].Value != v {
			t.Errorf("%s = %q, want %q", k, got[k].Value, v)
		}
	}
	if got["reise_summe"].Kz != "410" || got["vma_ausland"].Kz != "474" || got["vma_ag_ersatz"].Kz != "490" {
		t.Errorf("Kennzahlen: %+v %+v", got["reise_summe"], got["vma_ag_ersatz"])
	}
	// The calculation counts every confirmed trips item once: 120+198−100+42+28+56−11.20+66+16 = 414.80 €.
	in := tripsSnapshot(2025, TripFacts{}, items...).Input()
	if !in.Persons[0].WorkExpenses.Equal(dec("414.80")) {
		t.Errorf("work expenses = %s, want 414.80", in.Persons[0].WorkExpenses)
	}
	// Without trips items there are no Reisekosten lines.
	sh = BuildSheet(NewRuleContext(tripsSnapshot(2025, TripFacts{})), nil)
	for _, l := range sh.Lines {
		if strings.HasPrefix(l.Field, "reise_") || strings.HasPrefix(l.Field, "vma_") {
			t.Errorf("unexpected line %s", l.Field)
		}
	}
}
