package tax

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// azParams25 is the 2025 parameter set.
func azParams25(t *testing.T) AZParams {
	t.Helper()
	p, ok := AZParamsFor(2025)
	if !ok {
		t.Fatal("no 2025 Arbeitszimmer parameters")
	}
	return p
}

// readySetup is a setup with every answer given (the room counts) and one period.
func readySetup(periods ...AZPeriod) *AZSetup {
	s := NewAZSetup(2025)
	s.Periods = periods
	s.ExclusiveUse, s.NotPassage, s.SameWork = ptr(true), ptr(true), ptr(true)
	s.Mittelpunkt = AZMittelpunktYes
	return &s
}

func period(from, to int, room, flat string) AZPeriod {
	return AZPeriod{FromMonth: from, ToMonth: to, RoomM2: dec(room), FlatM2: dec(flat)}
}

// homeYear spreads days per month: home and office each month.
func homeYear(home, office int) *WorkdaySummary {
	w := &WorkdaySummary{UserID: ownerID, Visibility: scope.Private}
	for m := range 12 {
		w.Months[m] = WorkMonth{Home: home, Office: office}
		w.HomeofficeDays += home
		w.OfficeDays += office
	}
	return w
}

func rentLine(m time.Month, amount string) AZLine {
	d := day(2025, m, 1)
	id := uuid.New()
	return AZLine{Key: "transaction:" + id.String(), Source: AZSourceTransaction, SourceID: id, Kind: AZKindRent, Date: &d,
		Amount: dec(amount), Default: true}
}

func eqDec(t *testing.T, what string, got decimal.Decimal, want string) {
	t.Helper()
	if !got.Equal(dec(want)) {
		t.Errorf("%s = %s, want %s", what, got, want)
	}
}

// The Mittelpunkt answer decides: «no» or unanswered keeps the Tagespauschale, «yes» with the
// other answers lets the room count.
func TestAZMittelpunkt(t *testing.T) {
	p := azParams25(t)
	wd := homeYear(15, 4) // 180 home days, 48 office days
	var lines []AZLine
	for m := time.January; m <= time.December; m++ {
		lines = append(lines, rentLine(m, "1200"))
	}
	yes := readySetup(period(1, 12, "12", "60"))
	e := EvaluateArbeitszimmer(p, ownerID, yes, wd, lines)
	if !e.Ready || !e.Applies() || e.Chosen.Key != AZVariantActual {
		t.Fatalf("yes: ready %v chosen %s blockers %v", e.Ready, e.Chosen.Key, e.Blockers)
	}
	eqDec(t, "actual", e.Actual, "2880") // 14,400 rent × 12/60
	if !e.EvidenceSupports || e.HomeDays != 180 {
		t.Errorf("evidence %v %d", e.EvidenceSupports, e.HomeDays)
	}
	no := readySetup(period(1, 12, "12", "60"))
	no.Mittelpunkt = AZMittelpunktNo
	e = EvaluateArbeitszimmer(p, ownerID, no, wd, lines)
	if e.Ready || e.Applies() || e.Chosen.Key != AZVariantTages {
		t.Fatalf("no: ready %v chosen %s", e.Ready, e.Chosen.Key)
	}
	eqDec(t, "tages", e.Chosen.Total, "1080") // 180 × 6
	// The options are still shown, not allowed.
	if len(e.Variants) != 3 || e.Variants[1].Allowed {
		t.Errorf("variants %+v", e.Variants)
	}
	unsure := readySetup(period(1, 12, "12", "60"))
	unsure.Mittelpunkt, unsure.ExclusiveUse = "", nil
	e = EvaluateArbeitszimmer(p, ownerID, unsure, wd, lines)
	if e.Ready || len(e.Blockers) != 2 {
		t.Errorf("unsure: blockers %v", e.Blockers)
	}
}

// A room for part of the year: the Jahrespauschale is cut by a twelfth per month (BMF Rn. 21:
// from June 7/12 × 1,260 = 735 €) and the months before keep the Tagespauschale (Rn. 39).
func TestAZMonthsProRata(t *testing.T) {
	p := azParams25(t)
	wd := homeYear(10, 8) // 120 home days, 10 a month
	s := readySetup(period(6, 12, "10", "70"))
	e := EvaluateArbeitszimmer(p, ownerID, s, wd, nil)
	eqDec(t, "pauschale", e.Pauschale, "735")
	if e.MonthsCount != 7 || e.InMonthsDays != 70 {
		t.Fatalf("months %d, days in months %d", e.MonthsCount, e.InMonthsDays)
	}
	if e.Chosen.Key != AZVariantPauschale || e.Chosen.TagesDays != 50 {
		t.Fatalf("chosen %+v", e.Chosen)
	}
	eqDec(t, "total", e.Chosen.Total, "1035") // 735 + 50 × 6
	// Without the room: 120 × 6 = 720.
	eqDec(t, "tages only", e.Variants[0].Total, "720")
}

// A move in July: two flats with their own area shares; each month's rent counts with its flat's.
func TestAZMoveTwoFlats(t *testing.T) {
	p := azParams25(t)
	s := readySetup(period(1, 6, "12", "60"), period(7, 12, "10", "80"))
	var lines []AZLine
	for m := time.January; m <= time.June; m++ {
		lines = append(lines, rentLine(m, "1000"))
	}
	for m := time.July; m <= time.December; m++ {
		lines = append(lines, rentLine(m, "1600"))
	}
	// A yearly amount (Hausrat without bookings) is spread over the months of both flats.
	lines = append(lines, AZLine{Key: "insurance:" + uuid.NewString(), Source: AZSourceInsurance, Kind: AZKindHausrat,
		Amount: dec("120"), Default: true})
	e := EvaluateArbeitszimmer(p, ownerID, s, homeYear(15, 2), lines)
	// 6 × 1000 × 0.2 = 1,200; 6 × 1600 × 0.125 = 1,200; Hausrat 60 × 0.2 + 60 × 0.125 = 19.50.
	eqDec(t, "actual", e.Actual, "2419.50")
	if e.Lines[0].Period != 0 { // the yearly line sorts first (no date) and starts in the first period
		t.Errorf("hausrat period %d", e.Lines[0].Period)
	}
	if e.Chosen.Key != AZVariantActual {
		t.Errorf("chosen %s", e.Chosen.Key)
	}
	// Validation: overlapping periods and a room larger than the flat are refused.
	bad := readySetup(period(1, 7, "12", "60"), period(7, 12, "10", "80"))
	if err := bad.Validate(); err == nil {
		t.Error("overlapping periods accepted")
	}
	bad = readySetup(period(1, 12, "70", "60"))
	if err := bad.Validate(); err == nil {
		t.Error("room > flat accepted")
	}
}

// The comparison picks the largest allowed option, the Tagespauschale on a tie.
func TestAZComparisonPicksMax(t *testing.T) {
	p := azParams25(t)
	s := readySetup(period(1, 12, "10", "100"))
	cheap := []AZLine{rentLine(time.March, "1000")} // 100 € actual
	e := EvaluateArbeitszimmer(p, ownerID, s, homeYear(10, 8), cheap)
	if e.Chosen.Key != AZVariantPauschale {
		t.Fatalf("pauschale should win: %+v", e.Variants)
	}
	// 210+ home days: Tagespauschale 1,260 = Jahrespauschale → the Tagespauschale (tie).
	e = EvaluateArbeitszimmer(p, ownerID, s, homeYear(20, 0), cheap)
	if e.Chosen.Key != AZVariantTages {
		t.Fatalf("tie should keep the Tagespauschale: %+v", e.Variants)
	}
	eqDec(t, "tages capped", e.Chosen.Total, "1260")
	var lines []AZLine
	for m := time.January; m <= time.December; m++ {
		lines = append(lines, rentLine(m, "1500"))
	}
	e = EvaluateArbeitszimmer(p, ownerID, s, homeYear(20, 0), lines)
	if e.Chosen.Key != AZVariantActual {
		t.Fatalf("actual 1,800 should win: %+v", e.Variants)
	}
	eqDec(t, "actual", e.Chosen.Arbeitszimmer, "1800")
	if e.Chosen.TagesDays != 0 {
		t.Errorf("no Tagespauschale days in a full year: %d", e.Chosen.TagesDays)
	}
}

// Collection: a Kaution is never a cost, a large one-off rent payment is left out unless a
// statement explains it, a Betriebskosten refund reduces the costs, rent paid in late December
// for January counts in the next year, a transfer never counts.
func TestAZCollect(t *testing.T) {
	landlord := "DE89 3704 0044 0532 0130 00"
	lease := HousingLease{ID: uuid.New(), Title: "Wohnung", LandlordIBAN: landlord,
		Rents: []HousingRent{{From: day(2024, 1, 1), Monthly: dec("1000")}}}
	out := func(d time.Time, amount, cat, purpose string) Outflow {
		return Outflow{ID: uuid.New(), BookingDate: d, Amount: dec(amount), Currency: "EUR", CategoryKey: cat,
			Purpose: purpose, CounterpartyIBAN: "DE89370400440532013000"}
	}
	jan := out(day(2025, 1, 1), "-1000", "housing.rent", "Miete Januar")
	dec24 := out(day(2024, 12, 29), "-1000", "housing.rent", "Miete Januar 2025")
	dec25 := out(day(2025, 12, 29), "-1000", "housing.rent", "Miete Januar 2026")
	kaution := out(day(2025, 2, 3), "-3000", "housing.rent", "Mietkaution Wohnung")
	oneOff := out(day(2025, 3, 10), "-2500", "", "Zahlung")
	refund := out(day(2025, 5, 20), "84.20", "", "Guthaben Betriebskosten 2024")
	nach := out(day(2025, 9, 2), "-310.00", "", "Nachzahlung BK 2024")
	transfer := out(day(2025, 4, 1), "-1000", "housing.rent", "Umbuchung")
	transfer.IsTransfer = true
	energy := Outflow{ID: uuid.New(), BookingDate: day(2025, 6, 15), Amount: dec("-90"), Currency: "EUR",
		CategoryKey: "housing.energy", Name: "Stadtwerke", Shared: true}
	housing := Housing{Leases: []HousingLease{lease}, Statements: []HousingStatement{
		{ID: uuid.New(), LeaseID: &lease.ID, Title: "BK 2024", ReceivedOn: ptr(day(2025, 5, 2)), Balance: ptr(dec("-84.20"))},
		{ID: uuid.New(), LeaseID: &lease.ID, Title: "HK 2024", ReceivedOn: ptr(day(2025, 8, 20)), Balance: ptr(dec("310"))},
		{ID: uuid.New(), LeaseID: &lease.ID, Title: "BK 2023", ReceivedOn: ptr(day(2025, 11, 5)), Balance: ptr(dec("-40"))},
	}}
	lines := azCollect(2025, []Outflow{jan, dec24, dec25, kaution, oneOff, refund, nach, transfer, energy}, housing, nil, nil)
	by := map[uuid.UUID]AZLine{}
	var stmt []AZLine
	for _, l := range lines {
		if l.Source == AZSourceStatement {
			stmt = append(stmt, l)
		}
		by[l.SourceID] = l
	}
	if l := by[kaution.ID]; l.Default || l.Reason != AZReasonDeposit {
		t.Errorf("kaution %+v", l)
	}
	if l := by[oneOff.ID]; l.Default || l.Reason != AZReasonOneOff {
		t.Errorf("one-off %+v", l)
	}
	if l := by[refund.ID]; !l.Default || l.Kind != AZKindNebenkosten || !l.Amount.Equal(dec("-84.20")) || len(l.Evidence) != 2 {
		t.Errorf("refund %+v", l)
	}
	if l := by[nach.ID]; !l.Default || l.Kind != AZKindNebenkosten || !l.Amount.Equal(dec("310")) {
		t.Errorf("Nachzahlung %+v", l)
	}
	if _, ok := by[transfer.ID]; ok {
		t.Error("a transfer counted")
	}
	if _, ok := by[dec25.ID]; ok {
		t.Error("rent paid 29.12.2025 for January 2026 counted in 2025")
	}
	if l, ok := by[dec24.ID]; !ok || l.Date.Month() != time.January || l.Date.Year() != 2025 {
		t.Errorf("rent paid 29.12.2024 for January 2025: %+v", l)
	}
	if l := by[energy.ID]; !l.Shared || l.Kind != AZKindEnergy {
		t.Errorf("energy %+v", l)
	}
	// A statement without a found payment is shown but counts only through its payment.
	if len(stmt) != 1 || !stmt[0].Amount.Equal(dec("-40")) || stmt[0].Default || stmt[0].Reason != AZReasonUnpaid {
		t.Fatalf("unmatched statement lines %+v", stmt)
	}
	// The refund lowers the actual costs; the shared booking counts at the person's share.
	s := readySetup(period(1, 12, "10", "50"))
	s.Overrides = []AZOverride{{Key: "transaction:" + oneOff.ID.String(), Include: false}}
	e := EvaluateArbeitszimmer(azParams25(t), ownerID, s, homeYear(15, 2), lines)
	// (1000 + 1000 + 310 − 84.20) × 0.2 + 90 × 0.5 × 0.2 = 445.16 + 9 = 454.16
	eqDec(t, "actual", e.Actual, "454.16")
	// Including the Kaution by hand counts it (the person's decision).
	s.Overrides = append(s.Overrides, AZOverride{Key: "transaction:" + kaution.ID.String(), Include: true})
	e = EvaluateArbeitszimmer(azParams25(t), ownerID, s, homeYear(15, 2), lines)
	eqDec(t, "actual with kaution", e.Actual, "1054.16")
}

// No double counting: with the room, the Tagespauschale of its months is gone from Anlage N
// (§4 Abs. 5 Nr. 6c S. 3), only the other months' days keep it; R011 stays quiet when the room
// covers every home day.
func TestAZNoDoubleCountingWithHomeoffice(t *testing.T) {
	s := snapshot(2025)
	s.Viewer = ownerID
	s.Facts.Wages = []WageSummary{employee(ownerID, "60000", scope.Private), employee(spouseID, "40000", scope.Private)}
	wd := homeYear(10, 8)
	wd.CommuteKm = dec("30") // 96 office days × 9.80 € = 940.80 €: above the Pauschbetrag together
	s.Facts.Workdays = []WorkdaySummary{*wd}
	setup := readySetup(period(6, 12, "10", "70"))
	e := EvaluateArbeitszimmer(azParams25(t), ownerID, setup, wd, nil)
	s.Facts.Arbeitszimmer, s.Facts.AZ = setup, &e
	c := NewRuleContext(s)
	r := c.Result.Persons[0]
	eqDec(t, "arbeitszimmer", r.Arbeitszimmer, "735")
	if r.HomeofficeDays != 50 {
		t.Fatalf("Tagespauschale days = %d, want 50 (months 1–5)", r.HomeofficeDays)
	}
	eqDec(t, "homeoffice", r.Homeoffice, "300")
	// Werbungskosten: Entfernung 940.80 + 300 + 735.
	eqDec(t, "WK actual", r.WKActual, "1975.80")
	if s.Shared() {
		t.Error("a private Arbeitszimmer makes the calculation private")
	}
	// R122 tells the choice; R011 still reports the remaining days.
	if d, ok := findDraft(Evaluate(c), "R122"); !ok || d.Variant != AZVariantPauschale || !d.Private || d.Effect == nil {
		t.Errorf("R122 %+v", d)
	}
	full := readySetup(period(1, 12, "10", "70"))
	e = EvaluateArbeitszimmer(azParams25(t), ownerID, full, wd, nil)
	s.Facts.Arbeitszimmer, s.Facts.AZ = full, &e
	c = NewRuleContext(s)
	if c.Result.Persons[0].HomeofficeDays != 0 || !c.Result.Persons[0].Homeoffice.IsZero() {
		t.Fatalf("full year: homeoffice %+v", c.Result.Persons[0])
	}
	if _, ok := findDraft(Evaluate(c), "R011"); ok {
		t.Error("R011 reports a Tagespauschale the room replaced")
	}
	sheet := BuildSheet(c, nil)
	var az, ho string
	for _, l := range sheet.Lines {
		if l.Person != nil && *l.Person == ownerID {
			switch l.Field {
			case "arbeitszimmer":
				az = l.Value
				if l.Kz != "325" || !l.KzVerified {
					t.Errorf("Kz %s verified %v", l.Kz, l.KzVerified)
				}
			case "homeoffice_tage":
				ho = l.Value
			}
		}
	}
	if az != "1260.00" || ho != "0" {
		t.Errorf("sheet: arbeitszimmer %q, homeoffice_tage %q", az, ho)
	}
}

// Spouse isolation in the pure layer: the evaluation belongs to the viewer; another viewer's
// snapshot (the spouse) never applies it, and the rules stay silent for a foreign evaluation.
func TestAZSpouseIsolationPure(t *testing.T) {
	s := snapshot(2025)
	s.Viewer = spouseID
	s.Facts.Wages = []WageSummary{employee(ownerID, "60000", scope.Private), employee(spouseID, "40000", scope.Private)}
	setup := readySetup(period(1, 12, "10", "70"))
	e := EvaluateArbeitszimmer(azParams25(t), ownerID, setup, homeYear(10, 8), nil)
	s.Facts.AZ = &e // not the viewer's: the service never attaches one, but the rules must not use it
	c := NewRuleContext(s)
	for _, d := range Evaluate(c) {
		if d.RuleID == "R120" || d.RuleID == "R121" || d.RuleID == "R122" {
			t.Errorf("finding %s for another person's Arbeitszimmer", d.RuleID)
		}
	}
}

// R120 suggests the room for many home days without a setup; R121 asks for the missing answers
// and flags workdays that do not back the Mittelpunkt.
func TestAZFindings(t *testing.T) {
	base := func() Snapshot {
		s := snapshot(2025)
		s.Viewer = ownerID
		s.Facts.Wages = []WageSummary{employee(ownerID, "60000", scope.Private)}
		s.Persons = s.Persons[:1]
		return s
	}
	s := base()
	wd := homeYear(12, 4) // 144 home days
	s.Facts.Workdays = []WorkdaySummary{*wd}
	e := EvaluateArbeitszimmer(azParams25(t), ownerID, nil, wd, nil)
	s.Facts.AZ = &e
	d, ok := findDraft(Evaluate(NewRuleContext(s)), "R120")
	if !ok || d.Variant != "" || d.Effect == nil || !d.Private || d.Params["home_days"] != "144" {
		t.Fatalf("R120 %+v", d)
	}
	// 240 home days: the Tagespauschale already gives 1,260.
	wd = homeYear(20, 0)
	e = EvaluateArbeitszimmer(azParams25(t), ownerID, nil, wd, nil)
	s.Facts.Workdays, s.Facts.AZ = []WorkdaySummary{*wd}, &e
	if d, _ := findDraft(Evaluate(NewRuleContext(s)), "R120"); d.Variant != "actual_only" {
		t.Errorf("R120 variant %q", d.Variant)
	}
	// Incomplete setup.
	s = base()
	wd = homeYear(12, 4)
	inc := NewAZSetup(2025)
	inc.Periods = []AZPeriod{period(1, 12, "10", "60")}
	e = EvaluateArbeitszimmer(azParams25(t), ownerID, &inc, wd, nil)
	s.Facts.Workdays, s.Facts.Arbeitszimmer, s.Facts.AZ = []WorkdaySummary{*wd}, &inc, &e
	ds := Evaluate(NewRuleContext(s))
	if d, ok := findDraft(ds, "R121"); !ok || d.Variant != "incomplete" || d.Severity != SevAction || d.Effect == nil {
		t.Errorf("R121 %+v", d)
	}
	if _, ok := findDraft(ds, "R120"); ok {
		t.Error("R120 with a setup")
	}
	// Same work at home and at the office, but most days at the office.
	s = base()
	wd = homeYear(5, 15)
	ready := readySetup(period(1, 12, "10", "60"))
	e = EvaluateArbeitszimmer(azParams25(t), ownerID, ready, wd, nil)
	s.Facts.Workdays, s.Facts.Arbeitszimmer, s.Facts.AZ = []WorkdaySummary{*wd}, ready, &e
	if d, ok := findDraft(Evaluate(NewRuleContext(s)), "R121"); !ok || d.Variant != "evidence" || d.Severity != SevWarn {
		t.Errorf("R121 evidence %+v", d)
	}
}

// Rent is paid in advance: a rent payment late in a month is the next month's rent, and a typed
// cost's for_month puts it in that month's period (the first month's rent paid the month before).
func TestAZRentForMonth(t *testing.T) {
	p := azParams25(t)
	late := func(m time.Month, dd int, amount string) AZLine {
		l := rentLine(m, amount)
		d := day(2025, m, dd)
		l.Date = &d
		return l
	}
	s := readySetup(period(3, 12, "10", "100"))
	// Paid on the 26th of February, March to November: ten months of rent with the room, the
	// December payment is January's (next year: outside).
	var lines []AZLine
	for m := time.February; m <= time.December; m++ {
		lines = append(lines, late(m, 26, "1000"))
	}
	e := EvaluateArbeitszimmer(p, ownerID, s, homeYear(15, 2), lines)
	eqDec(t, "actual (late payments)", e.Actual, "1000") // 10 × 1000 × 0.1
	if last := e.Lines[len(e.Lines)-1]; last.Period >= 0 || last.Reason != AZReasonOutside {
		t.Errorf("December's payment (January's rent) counted: %+v", last)
	}
	// A rent payment at the start of the month is that month's rent.
	e = EvaluateArbeitszimmer(p, ownerID, s, homeYear(15, 2), []AZLine{late(time.February, 2, "1000"), late(time.March, 3, "1000")})
	eqDec(t, "actual (early payments)", e.Actual, "100")
	// A typed cost paid in February for March counts; without for_month it would be outside.
	feb := day(2025, time.February, 10)
	s.Costs = []AZCost{{ID: "rent-mar", Kind: AZKindRent, Description: "Miete März", Amount: dec("1000"), PaidOn: &feb, ForMonth: 3}}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	e = EvaluateArbeitszimmer(p, ownerID, s, homeYear(15, 2), nil)
	eqDec(t, "actual (for_month)", e.Actual, "100")
	s.Costs[0].ForMonth = 0
	e = EvaluateArbeitszimmer(p, ownerID, s, homeYear(15, 2), nil)
	eqDec(t, "actual (paid month)", e.Actual, "0")
	s.Costs[0].ForMonth = 13
	if err := s.Validate(); err == nil {
		t.Error("for_month 13 accepted")
	}
	s.Costs[0].ForMonth, s.Costs[0].PaidOn = 3, nil
	if err := s.Validate(); err == nil {
		t.Error("for_month without paid_on accepted")
	}
}

// R011's title and detail give the days the Tagespauschale counts (Kz 335), and with an
// Arbeitszimmer they say how many home days its months took (§4 Abs. 5 Nr. 6c S. 3), so the title
// never shows the raw home days next to a smaller count.
func TestR011DaysWithArbeitszimmer(t *testing.T) {
	for _, tc := range []struct {
		name             string
		home, office     int
		from             int
		variant          string
		counted, az, all string
	}{
		{"room from June", 10, 8, 6, "arbeitszimmer", "50", "70", "120"},
		{"room in December, rest capped", 25, 0, 12, "capped_arbeitszimmer", "210", "25", "300"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := snapshot(2025)
			s.Viewer = ownerID
			s.Facts.Wages = []WageSummary{employee(ownerID, "60000", scope.Private)}
			wd := homeYear(tc.home, tc.office)
			wd.CommuteKm = dec("30")
			s.Facts.Workdays = []WorkdaySummary{*wd}
			setup := readySetup(period(tc.from, 12, "10", "70"))
			e := EvaluateArbeitszimmer(azParams25(t), ownerID, setup, wd, nil)
			s.Facts.Arbeitszimmer, s.Facts.AZ = setup, &e
			c := NewRuleContext(s)
			d, ok := findDraft(Evaluate(c), "R011")
			if !ok || d.Variant != tc.variant || d.Params["counted"] != tc.counted || d.Params["az_days"] != tc.az ||
				d.Params["days"] != tc.all {
				t.Fatalf("R011 %+v", d)
			}
			if got := strconv.Itoa(c.Result.Persons[0].HomeofficeDays); got != tc.counted {
				t.Fatalf("Kz 335 days %s, want %s", got, tc.counted)
			}
			for _, loc := range []Locale{LocaleRU, LocaleEN} {
				title, detail := RenderFinding(Finding{RuleID: "R011", Variant: d.Variant, Params: d.Params}, loc)
				if strings.Contains(title+detail, "{") || !strings.Contains(title, tc.az) || !strings.Contains(title, tc.all) ||
					!strings.Contains(detail, tc.counted) || !strings.Contains(detail, tc.az) {
					t.Errorf("%s: %q / %q", loc, title, detail)
				}
				if tc.variant == "arbeitszimmer" && !strings.Contains(title, tc.counted+" ") {
					t.Errorf("%s: title lacks the counted days: %q", loc, title)
				}
			}
		})
	}
	// Without a room the title shows the counted days, the same as the detail.
	s := withWages(snapshot(2025), employee(ownerID, "60000", scope.Household))
	wd := homeYear(10, 8)
	wd.Visibility = scope.Household
	s.Facts.Workdays = []WorkdaySummary{*wd}
	d, ok := findDraft(Evaluate(NewRuleContext(s)), "R011")
	if !ok || d.Variant != "" {
		t.Fatalf("R011 %+v", d)
	}
	if title, _ := RenderFinding(Finding{RuleID: "R011", Params: d.Params}, LocaleRU); !strings.Contains(title, "120 дн.") {
		t.Errorf("title %q", title)
	}
}
