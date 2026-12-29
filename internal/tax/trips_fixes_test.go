package tax

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// Regression tests of the review of the trips register (f870d92).

// oneDayTrips are one-day trips at place on the given weekdays (Monday = 1) of the weeks from monday
// on.
func oneDayTrips(place string, monday time.Time, weeks int, weekdays ...int) []Trip {
	var out []Trip
	for w := range weeks {
		for _, wd := range weekdays {
			d := monday.AddDate(0, 0, 7*w+wd-1)
			out = append(out, mkTrip(d, d, func(t *Trip) { t.Destination = place }))
		}
	}
	return out
}

func limitedDays(limits map[uuid.UUID]map[time.Time]bool) []time.Time {
	var out []time.Time
	for _, m := range limits {
		for d := range m {
			out = append(out, d)
		}
	}
	return out
}

// Rz. 55 BMF 25.11.2020: the three-month period does not begin while the place is visited on no more
// than two days a week; it begins with the first week of three or more days, not at the run's start,
// and a low average over the run's first three months does not skip it.
func TestThreeMonthStartsAtFirstLongWeek(t *testing.T) {
	p, _ := tp(t, 2025)
	start := day(2025, 1, 6) // a Monday
	trips := oneDayTrips("Hamburg", start, 13, 1, 2)
	trips = append(trips, oneDayTrips("Hamburg", start.AddDate(0, 0, 13*7), 26, 1, 2, 3, 4)...)
	days := limitedDays(threeMonthLimits(p, trips))
	// The period starts Monday 7.4.2025 (week 14) and ends 7.7.2025: weeks 27–39 at four days = 52 days.
	if len(days) != 52 {
		t.Fatalf("limited days = %d, want 52", len(days))
	}
	first := days[0]
	for _, d := range days {
		if d.Before(first) {
			first = d
		}
	}
	if !first.Equal(day(2025, 7, 7)) {
		t.Errorf("first limited day = %s, want 2025-07-07", first.Format(time.DateOnly))
	}
	// Two days a week all year long never start the period.
	if n := len(limitedDays(threeMonthLimits(p, oneDayTrips("Köln", start, 50, 2, 4)))); n != 0 {
		t.Errorf("two days a week: %d limited days", n)
	}
}

// §9 Abs. 4a Satz 7 EStG: only an interruption of four weeks restarts the period, not 1 January. The
// year before's trips (TripFacts.Context) carry it over.
func TestThreeMonthAcrossYearEnd(t *testing.T) {
	p, x := tp(t, 2026)
	all := oneDayTrips("München", day(2025, 10, 6), 25, 1, 2, 3) // 6.10.2025 – end of March 2026
	var prev, cur []Trip
	for _, tr := range all {
		if tr.StartOn.Year() == 2025 {
			prev = append(prev, tr)
		} else {
			cur = append(cur, tr)
		}
	}
	calcs := TripCalcs(p, x, cur, prev...)
	limited := map[time.Time]bool{}
	for _, c := range calcs {
		for _, d := range c.Days {
			if d.Limited {
				limited[d.Date] = true
			}
		}
	}
	if limited[day(2026, 1, 5)] || !limited[day(2026, 1, 6)] || !limited[day(2026, 3, 25)] {
		t.Errorf("limited 5.1=%v 6.1=%v 25.3=%v, want false true true", limited[day(2026, 1, 5)], limited[day(2026, 1, 6)],
			limited[day(2026, 3, 25)])
	}
	// Without the year before, 2026 alone would wrongly start a new period on 5.1.2026.
	none := 0
	for _, c := range TripCalcs(p, x, cur) {
		none += c.Limited
	}
	if none != 0 {
		t.Errorf("2026 alone: %d limited days (the old behaviour) — test premise broken", none)
	}
}

// §11 Abs. 2 EStG: a cost counts in the year it was paid; a trip's days count in their own year at
// that year's rates; a trip across the year end keeps its day kinds (no extra arrival days).
func TestTripYearAttribution(t *testing.T) {
	p25, x25 := tp(t, 2025)
	p26, x26 := tp(t, 2026)
	ticket := mkTrip(day(2026, 1, 12), day(2026, 1, 13), func(t *Trip) {
		t.Costs = []TripCost{cost(CostTransport, "100", func(c *TripCost) { c.On = day(2025, 12, 1) })}
	})
	if c := ComputeTrip(p25, x25, ticket, nil); !c.Fahrt.Equal(dec("100")) || !c.Meals.IsZero() || !c.Net.Equal(dec("100")) {
		t.Errorf("VZ 2025: fahrt %s meals %s net %s, want 100/0/100", c.Fahrt, c.Meals, c.Net)
	}
	if c := ComputeTrip(p26, x26, ticket, nil); !c.Fahrt.IsZero() || !c.Meals.Equal(dec("28")) {
		t.Errorf("VZ 2026: fahrt %s meals %s, want 0/28", c.Fahrt, c.Meals)
	}
	hotel := mkTrip(day(2025, 12, 29), day(2025, 12, 31), func(t *Trip) {
		t.Costs = []TripCost{cost(CostLodging, "200", func(c *TripCost) { c.On = day(2026, 1, 2) })}
	})
	if c := ComputeTrip(p25, x25, hotel, nil); !c.Lodging.IsZero() {
		t.Errorf("hotel paid in 2026 counts in 2025: %s", c.Lodging)
	}
	if c := ComputeTrip(p26, x26, hotel, nil); !c.Lodging.Equal(dec("200")) || !c.Meals.IsZero() {
		t.Errorf("VZ 2026: lodging %s meals %s, want 200/0", c.Lodging, c.Meals)
	}

	// Domestic 30.12.2025 – 2.1.2026: 14 + 28 | 28 + 14 = 84 €, not 4 × 14 €.
	dom := mkTrip(day(2025, 12, 30), day(2026, 1, 2))
	a, b := ComputeTrip(p25, x25, dom, nil), ComputeTrip(p26, x26, dom, nil)
	if a.DaysArrDep != 1 || a.DaysFull != 1 || b.DaysArrDep != 1 || b.DaysFull != 1 || !a.Meals.Add(b.Meals).Equal(dec("84")) {
		t.Errorf("across the year end: 2025 %d/%d, 2026 %d/%d, meals %s + %s", a.DaysArrDep, a.DaysFull, b.DaysArrDep,
			b.DaysFull, a.Meals, b.Meals)
	}
	// Switzerland 30.12.2025 – 3.1.2026: the January days at the 2026 rates (BMF 05.12.2025).
	ch := mkTrip(day(2025, 12, 30), day(2026, 1, 3), func(t *Trip) { t.RateKey = "Schweiz | im Übrigen" })
	r25, ok1 := ForeignRateFor(2025, ch.RateKey)
	r26, ok2 := ForeignRateFor(2026, ch.RateKey)
	if !ok1 || !ok2 {
		t.Fatal("no Swiss rates")
	}
	if c := ComputeTrip(p25, x25, ch, nil); !c.Meals.Equal(r25.Partial.Value.Add(r25.Full.Value)) {
		t.Errorf("Schweiz 2025 meals %s", c.Meals)
	}
	if c := ComputeTrip(p26, x26, ch, nil); !c.Meals.Equal(r26.Full.Value.Mul(dec("2")).Add(r26.Partial.Value)) {
		t.Errorf("Schweiz 2026 meals %s, want 2 × %s + %s", c.Meals, r26.Full.Value, r26.Partial.Value)
	}
}

// The calendar cuts a trip at 31.12; joinYearEnd joins the parts.
func TestJoinYearEnd(t *testing.T) {
	dec30 := TripSpan{From: day(2025, 12, 30), To: day(2025, 12, 31), Days: 2, Continues: true}
	jan := TripSpan{From: day(2026, 1, 1), To: day(2026, 1, 2), Days: 2}
	later := TripSpan{From: day(2026, 2, 3), To: day(2026, 2, 3), Days: 1}
	cur, tail := joinYearEnd(2025, nil, []TripSpan{dec30}, []TripSpan{jan, later})
	if tail != nil || len(cur) != 1 || !cur[0].To.Equal(day(2026, 1, 2)) || cur[0].Days != 4 {
		t.Errorf("2025 = %+v tail %v", cur, tail)
	}
	cur, tail = joinYearEnd(2026, []TripSpan{dec30}, []TripSpan{jan, later}, nil)
	if tail == nil || !tail.From.Equal(day(2025, 12, 30)) || !tail.To.Equal(day(2026, 1, 2)) || len(cur) != 1 ||
		!cur[0].From.Equal(day(2026, 2, 3)) {
		t.Errorf("2026 = %+v tail %+v", cur, tail)
	}
	// Without an overnight stay on 31.12 the parts are two trips.
	noNight := dec30
	noNight.Continues = false
	if cur, tail := joinYearEnd(2026, []TripSpan{noNight}, []TripSpan{jan}, nil); tail != nil || len(cur) != 1 {
		t.Errorf("no overnight: %+v %+v", cur, tail)
	}
}

// One allowance per day: two trips on the same days are paid once; an accepted trip keeps the day
// before a suggested one, a business trip before an interview trip.
func TestOverlappingTrips(t *testing.T) {
	p, x := tp(t, 2025)
	a := mkTrip(day(2025, 5, 5), day(2025, 5, 7))
	b := mkTrip(day(2025, 5, 5), day(2025, 5, 7))
	trips := []Trip{a, b}
	calcs := TripCalcs(p, x, trips)
	s := SumTrips(x, trips, calcs, func(Trip) bool { return true })
	if s.DaysArrDep != 2 || s.DaysFull != 1 || !s.MealsArrDep.Add(s.MealsFull).Equal(dec("56")) {
		t.Errorf("doubled trip: %d/%d days, %s + %s", s.DaysArrDep, s.DaysFull, s.MealsArrDep, s.MealsFull)
	}
	if calcs[a.ID].Overlap+calcs[b.ID].Overlap != 3 {
		t.Errorf("overlap days %d + %d, want 3", calcs[a.ID].Overlap, calcs[b.ID].Overlap)
	}
	sug := mkTrip(day(2025, 5, 4), day(2025, 5, 8), func(t *Trip) { t.Status = TripSuggested })
	calcs = TripCalcs(p, x, []Trip{sug, a})
	if calcs[a.ID].Overlap != 0 || calcs[sug.ID].Overlap != 3 {
		t.Errorf("accepted keeps: accepted %d, suggested %d overlap days", calcs[a.ID].Overlap, calcs[sug.ID].Overlap)
	}
	iv := mkTrip(day(2025, 5, 6), day(2025, 5, 6), func(t *Trip) { t.Kind = TripInterview })
	calcs = TripCalcs(p, x, []Trip{iv, a})
	if calcs[iv.ID].Overlap != 1 || !calcs[iv.ID].Meals.IsZero() {
		t.Errorf("interview on a business day: %+v", calcs[iv.ID])
	}
}

// A breakfast is cut once: from the hotel bill when the owner paid it with the room (Rz. 118), from
// the allowance when the employer provided it (§9 Abs. 4a Satz 8) — never both for one morning.
func TestHotelBreakfastCutOnce(t *testing.T) {
	p, x := tp(t, 2025)
	mk := func(breakfasts int) TripCalc {
		return ComputeTrip(p, x, mkTrip(day(2025, 3, 3), day(2025, 3, 5), func(t *Trip) {
			t.Breakfasts = breakfasts
			t.Costs = []TripCost{cost(CostLodging, "300", func(c *TripCost) { c.Breakfast = true })}
		}), nil)
	}
	if c := mk(2); !c.MealCut.Equal(dec("11.20")) || !c.BreakfastCut.IsZero() {
		t.Errorf("both mornings provided: meal cut %s, hotel cut %s, want 11.20/0", c.MealCut, c.BreakfastCut)
	}
	if c := mk(1); !c.MealCut.Equal(dec("5.60")) || !c.BreakfastCut.Equal(dec("5.60")) {
		t.Errorf("one provided: meal cut %s, hotel cut %s, want 5.60/5.60", c.MealCut, c.BreakfastCut)
	}
}

// A mail receipt and the PDF made from its attachment, or a booking confirmation and its invoice,
// are one payment.
func TestDedupeReceipts(t *testing.T) {
	trip := mkTrip(day(2025, 5, 12), day(2025, 5, 14), func(t *Trip) { t.Destination = "Hamburg" })
	doc := uuid.New()
	mail, ok := CandidateFromMail(MailPurchase{ID: uuid.New(), Merchant: "Motel One", Currency: "EUR", Total: ptr(dec("240")),
		Date: ptr(day(2025, 5, 14)), DocumentIDs: []uuid.UUID{doc}})
	if !ok {
		t.Fatal("mail not a candidate")
	}
	pdf, ok := CandidateFromDocument(DocumentPurchase{ID: doc, IssuerName: "Motel One GmbH", Currency: "EUR", Total: ptr(dec("240")),
		IssuedOn: ptr(day(2025, 5, 14))})
	if !ok {
		t.Fatal("document not a candidate")
	}
	if got := MatchCosts([]Trip{trip}, []CostCandidate{mail, pdf}); len(got[0]) != 1 || got[0][0].SourceID != mail.SourceID {
		t.Errorf("mail + attachment = %d costs", len(got[0]))
	}
	confirm := mail
	confirm.SourceID, confirm.Docs = uuid.New(), nil
	confirm.On = day(2025, 5, 13)
	if got := MatchCosts([]Trip{trip}, []CostCandidate{mail, confirm}); len(got[0]) != 1 {
		t.Errorf("confirmation + invoice = %d costs", len(got[0]))
	}
	// Two tickets of one price without a known merchant stay two.
	t1 := CostCandidate{SourceKind: CostSourceMail, SourceID: uuid.New(), On: day(2025, 5, 12), Amount: dec("49.90"), Kind: CostTransport}
	t2 := t1
	t2.SourceID = uuid.New()
	if got := MatchCosts([]Trip{trip}, []CostCandidate{t1, t2}); len(got[0]) != 2 {
		t.Errorf("two tickets = %d costs", len(got[0]))
	}
}

func TestTravelKindNotTravel(t *testing.T) {
	for text, want := range map[string]CostKind{
		"Allianz Pensionskasse AG Beitrag bAV": "",
		"Uber Eats Order":                      "",
		"Uber BV Trip Hamburg":                 CostTransport,
		"Pension Müller Übernachtung":          CostLodging,
		"Lieferando Taxi Pizza":                "",
	} {
		if got := travelKind(text); got != want {
			t.Errorf("travelKind(%q) = %q, want %q", text, got, want)
		}
	}
}

// A shared Bewerbungskosten item carries the register's general origin, never R103; its items need
// no receipt (R005).
func TestSharedApplicationItemOrigin(t *testing.T) {
	p, x := tp(t, 2025)
	owner := uuid.New()
	apps := []Application{{ID: uuid.New(), Kind: ApplicationSent}, {ID: uuid.New(), Kind: ApplicationSent}}
	for _, share := range []bool{false, true} {
		f := TripFacts{Applications: apps, Claims: []WorkClaim{{Kind: ClaimApplication, Status: ClaimAccepted, Share: share,
			Extra: decimal.Zero}}}
		w := wantedItems(p, x, owner, f)
		if len(w) != 1 {
			t.Fatalf("items = %+v", w)
		}
		want := originApplication
		if share {
			want = originTrips
		}
		if w[0].Origin != want {
			t.Errorf("share=%v: origin %s, want %s", share, w[0].Origin, want)
		}
		if !noProofNeeded(Item{Origin: w[0].Origin, OriginKey: w[0].Key}) {
			t.Errorf("share=%v: R005 asks a receipt", share)
		}
	}
	if noProofNeeded(Item{Origin: originTrips, OriginKey: "purchase:x"}) || noProofNeeded(Item{Origin: "manual", OriginKey: "trips:x"}) {
		t.Error("noProofNeeded too broad")
	}
}
