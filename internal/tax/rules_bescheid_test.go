package tax

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// bescheidSnapshot: VZ 2025, both employed (62,000 / 41,500 €), the spouse with 2,140 € confirmed
// Arbeitsmittel (above the 1,230 € Pauschbetrag).
func bescheidSnapshot() Snapshot {
	s := withWages(snapshot(2025), employee(ownerID, "62000", scope.Household), employee(spouseID, "41500", scope.Household))
	s.Items = []Item{{ID: uuid.New(), Category: CatArbeitsmittel, PersonUserID: uid(spouseID), Amount: d("2140"),
		DeductibleShare: d("1"), Status: ItemConfirmed, Visibility: scope.Household}}
	return s
}

// assessmentNotice dated 02.11.2026: Bekanntgabe Friday 06.11.2026 (§122 Abs. 2 Nr. 1 AO, + 4 days),
// Einspruch until 06.12.2026 — a Sunday, so Monday 07.12.2026 (§108 Abs. 3 AO).
func assessmentNotice(figs map[string][]decimal.Decimal) TaxNotice {
	p := ParsedNotice{Kind: NoticeAssessment, TaxYear: 2025, IssuedOn: ptr(day(2026, 11, 2)), Joint: ptr(true), Figures: figs,
		Finanzamt: "Finanzamt Musterstadt", Steuernummer: "13/456/78901"}
	n := NoticeFromParsed(uuid.New(), "Bescheid 2025", scope.Household, p, nil)
	n.ID, n.OwnerID = uuid.New(), ownerID
	return n
}

func TestNoticeDeadlines(t *testing.T) {
	n := assessmentNotice(nil)
	if !n.Bekanntgabe.Equal(day(2026, 11, 6)) || !n.AppealUntil.Equal(day(2026, 12, 7)) {
		t.Errorf("Bekanntgabe %s, Einspruch until %s", n.Bekanntgabe, n.AppealUntil)
	}
	// Posted on Wednesday 24.12.2025: +4 = Sunday 28.12. → Monday 29.12.2025; + 1 month = 29.01.2026.
	n2 := NoticeFromParsed(uuid.New(), "", scope.Private, ParsedNotice{Kind: NoticeAssessment, IssuedOn: ptr(day(2025, 12, 24))}, nil)
	if !n2.Bekanntgabe.Equal(day(2025, 12, 29)) || !n2.AppealUntil.Equal(day(2026, 1, 29)) {
		t.Errorf("Christmas: %s %s", n2.Bekanntgabe, n2.AppealUntil)
	}
}

func TestCompareNoticeAndR095R096(t *testing.T) {
	s := bescheidSnapshot()
	rc := NewRuleContext(s)
	v := rc.Result.Chosen("")
	if v.Kind != AssessJoint {
		t.Fatalf("expected joint, got %s", v.Kind)
	}
	ours := v.ESt.Add(v.Soli).Add(v.KiSt)
	n := assessmentNotice(map[string][]decimal.Decimal{
		// Columns swapped (the spouse is Person A): the mapping follows the Bruttoarbeitslohn.
		FigBrutto:         {d("41500"), d("62000")},
		FigWerbungskosten: {d("1230"), d("1230")},
		FigFestgesetzt:    {ours.Add(d("300")), d("0"), d("0")},
	})
	cmp := CompareNotice(n, rc)
	if len(cmp.Rows) != 1 {
		t.Fatalf("rows %+v", cmp.Rows)
	}
	r := cmp.Rows[0]
	if r.Key != FigWerbungskosten || *r.Person != spouseID || !r.Ours.Equal(d("2140")) || !r.Theirs.Equal(d("1230")) || !r.Unfavourable {
		t.Fatalf("row %+v", r)
	}
	// Effect = 910 € × the couple's marginal rate.
	if want := d("910").Mul(v.MarginalRate).Round(0); !r.Effect.Equal(want) || !r.Effect.IsPositive() {
		t.Errorf("effect %s want %s", r.Effect, want)
	}
	if !cmp.TaxDiff().Equal(d("300")) {
		t.Errorf("tax diff %s", cmp.TaxDiff())
	}

	s.Notices = []TaxNotice{n}
	rc = NewRuleContext(s)
	ds := ruleBescheidCompare(rc)
	var row, tax *Draft
	for i := range ds {
		switch ds[i].Variant {
		case "row_worse":
			row = &ds[i]
		case "tax_higher":
			tax = &ds[i]
		}
	}
	if row == nil || tax == nil {
		t.Fatalf("drafts %+v", ds)
	}
	if row.Severity != SevAction || row.Deadline == nil || !row.Deadline.Equal(day(2026, 12, 7)) || row.Private {
		t.Errorf("row draft %+v", row)
	}
	// The Festsetzung is printed: tax_higher carries the euros, the row none (no double count).
	if row.Effect != nil {
		t.Errorf("row effect %v counted twice with tax_higher", row.Effect)
	}
	if !tax.Effect.Equal(d("300")) || tax.Cites[0].Ref != "document:"+n.DocumentID.String() {
		t.Errorf("tax draft effect %v cites %+v", tax.Effect, tax.Cites)
	}
	proc := ruleBescheidProcedure(rc)
	if len(proc) != 1 || proc[0].Variant != "appeal_action" || proc[0].Params["date"] != "2026-11-06" {
		t.Errorf("procedure %+v", proc)
	}

	// A private notice keeps every finding private.
	n.Visibility = scope.Private
	s.Notices = []TaxNotice{n}
	for _, d := range ruleBescheidCompare(NewRuleContext(s)) {
		if !d.Private {
			t.Errorf("finding of a private notice is household: %+v", d)
		}
	}

	draft := EinspruchDraft(n, cmp, map[uuid.UUID]string{spouseID: "Oleg"})
	for _, want := range []string{"An das Finanzamt Musterstadt", "Steuernummer: 13/456/78901",
		"Einspruch gegen den Bescheid für 2025 über Einkommensteuer, Solidaritätszuschlag und Kirchensteuer vom 02.11.2026",
		"§ 347 Abs. 1, § 355 Abs. 1 AO",
		"Werbungskosten (Einkünfte aus nichtselbständiger Arbeit) (Oleg): erklärt 2.140,00 €, im Bescheid angesetzt 1.230,00 €."} {
		if !strings.Contains(draft, want) {
			t.Errorf("draft lacks %q:\n%s", want, draft)
		}
	}
	if strings.Contains(draft, "§ 361") {
		t.Error("no Aussetzung der Vollziehung without a back-payment")
	}
}

func TestR095MatchesAndProvisional(t *testing.T) {
	s := bescheidSnapshot()
	rc := NewRuleContext(s)
	v := rc.Result.Chosen("")
	n := assessmentNotice(map[string][]decimal.Decimal{
		FigBrutto:      {d("62000"), d("41500")},
		FigFestgesetzt: {v.ESt.Round(0), v.Soli.Round(0), v.KiSt.Round(0)},
	})
	n.Provisional, n.Provisions, n.ReviewReserve = true, "der Verfassungsmäßigkeit des Solidaritätszuschlags.", true
	n.AppealUntil = ptr(day(2026, 10, 1)) // over
	s.Notices = []TaxNotice{n}
	rc = NewRuleContext(s)
	ds := ruleBescheidCompare(rc)
	if len(ds) != 1 || ds[0].Variant != "matches" || ds[0].Effect != nil {
		t.Fatalf("%+v", ds)
	}
	proc := ruleBescheidProcedure(rc)
	got := map[string]bool{}
	for _, d := range proc {
		got[d.Variant] = true
	}
	if !got["provisional"] || !got["review_reserve"] || got["appeal_running"] || got["appeal_action"] {
		t.Errorf("procedure %v", got)
	}
}

func booking(amount string, on time.Time, name, purpose string, shared bool) finport.Booking {
	return finport.Booking{ID: uuid.New(), OwnerID: ownerID, BookingDate: on, Amount: d(amount), Currency: "EUR",
		Name: name, Purpose: purpose, Shared: shared}
}

func TestMatchPayments(t *testing.T) {
	refund := d("1260")
	n := assessmentNotice(nil)
	n.Refund = &refund
	n.Prepayments = []Prepayment{{Due: day(2026, 3, 10), Amount: d("250")}, {Due: day(2026, 6, 10), Amount: d("250")},
		{Due: day(2026, 9, 10), Amount: d("250")}, {Due: day(2026, 12, 10), Amount: d("250")}}
	n.IssuedOn = ptr(day(2026, 2, 20))
	n.Bekanntgabe = ptr(day(2026, 2, 24))
	exp := ExpectedPayments(n, nil)
	if len(exp) != 5 || !exp[0].Expected.Equal(refund) || !exp[1].Expected.Equal(d("-250")) {
		t.Fatalf("expected %+v", exp)
	}
	bs := []finport.Booking{
		booking("1260.00", day(2026, 3, 2), "FINANZAMT MUSTERSTADT", "EST 2025 ERSTATTUNG", true),
		booking("-250.00", day(2026, 3, 10), "Finanzamt Musterstadt", "13/456/78901 ESt VZ I/2026", false),
		booking("-200.00", day(2026, 6, 10), "Finanzamt Musterstadt", "13/456/78901 ESt VZ II/2026", false),
		booking("-250.00", day(2026, 6, 10), "REWE", "Einkauf", false), // not the Finanzamt
		booking("-50.00", day(2026, 11, 19), "Bäcker", "", false),      // the bank data reaches today
	}
	got := MatchPayments(n, exp, bs, day(2026, 11, 20), map[uuid.UUID]bool{})
	want := []PaymentStatus{PayMatched, PayMatched, PayDiffers, PayMissing, PayPending}
	for i, w := range want {
		if got[i].Status != w {
			t.Errorf("payment %d (%s %s): %s want %s", i, got[i].Kind, date(got[i].Due), got[i].Status, w)
		}
	}
	if got[0].TransactionID == nil || *got[0].TransactionID != bs[0].ID || !got[2].Paid.Equal(d("-200")) {
		t.Errorf("links %+v %+v", got[0], got[2])
	}
	// Bank data that stops before the window: pending, never missing.
	got = MatchPayments(n, exp[3:4], bs[:2], day(2026, 11, 20), map[uuid.UUID]bool{})
	if got[0].Status != PayPending {
		t.Errorf("no bank data: %s", got[0].Status)
	}
}

func TestSaeumniszuschlag(t *testing.T) {
	_, bp := simParams(t, 2026)
	// 1,049 € → 1,000 € (rounded down to 50 €); due 10.03.2026, today 20.11.2026: 9 started months.
	if got := Saeumniszuschlag(bp, d("-1049"), day(2026, 3, 10), day(2026, 11, 20)); !got.Equal(d("90")) {
		t.Errorf("got %s", got)
	}
	// Within the three-day Schonfrist: nothing.
	if got := Saeumniszuschlag(bp, d("1000"), day(2026, 3, 10), day(2026, 3, 13)); !got.IsZero() {
		t.Errorf("Schonfrist: %s", got)
	}
}

func TestR097R098Payments(t *testing.T) {
	s := bescheidSnapshot()
	refund := d("1260")
	n := assessmentNotice(nil)
	n.Refund = &refund
	n.Payments = []NoticePayment{{Kind: PaySettlement, Due: day(2026, 11, 2), Expected: refund, Status: PayMissing,
		Visibility: scope.Private}}
	pre := NoticeFromParsed(uuid.New(), "VZ", scope.Household, ParsedNotice{Kind: NoticePrepayment, IssuedOn: ptr(day(2025, 2, 1)),
		Prepayments: []Prepayment{{Due: day(2025, 3, 10), Amount: d("1000")}, {Due: day(2025, 6, 10), Amount: d("1000")},
			{Due: day(2025, 9, 10), Amount: d("1000")}, {Due: day(2025, 12, 10), Amount: d("1000")}}}, nil)
	pre.ID, pre.OwnerID = uuid.New(), ownerID
	pre.Payments = []NoticePayment{{Kind: PayPrepayment, Due: day(2025, 3, 10), Expected: d("-1000"), Status: PayMissing, Visibility: scope.Private}}
	s.Notices = []TaxNotice{n, pre}
	rc := NewRuleContext(s)
	ds := ruleBescheidSettlement(rc)
	if len(ds) != 1 || ds[0].Variant != "refund_missing" || ds[0].Effect != nil || !ds[0].Private {
		t.Fatalf("settlement %+v", ds)
	}
	ps := ruleBescheidPrepayments(rc)
	got := map[string]Draft{}
	for _, d := range ps {
		got[d.Variant] = d
	}
	miss, ok := got["prepay_missing"]
	// 1,000 € overdue since 10.03.2025, today 20.11.2026: 21 started months × 1 % × 1,000 €.
	if !ok || !miss.Effect.Equal(d("210")) || !miss.Private {
		t.Errorf("missing %+v", miss)
	}
	// 2025 is assessed (the notice above): adjusting its prepayments changes nothing.
	if _, ok := got["reduce"]; ok {
		t.Errorf("reduce after the assessment: %+v", got["reduce"])
	}
}

// R098's Herabsetzung hint: only for a finished, not yet assessed year within §37 Abs. 3 Satz 3.
func TestR098HintTiming(t *testing.T) {
	pre := func(year int) TaxNotice {
		var pps []Prepayment
		for _, m := range []time.Month{3, 6, 9, 12} {
			pps = append(pps, Prepayment{Due: day(year, m, 10), Amount: d("1000")})
		}
		n := NoticeFromParsed(uuid.New(), "VZ", scope.Household, ParsedNotice{Kind: NoticePrepayment,
			IssuedOn: ptr(day(year, 2, 1)), Prepayments: pps}, nil)
		n.ID, n.OwnerID = uuid.New(), ownerID
		return n
	}
	variants := func(s Snapshot) map[string]Draft {
		out := map[string]Draft{}
		for _, x := range ruleBescheidPrepayments(NewRuleContext(s)) {
			out[x.Variant] = x
		}
		return out
	}
	// 2025 over, not assessed, 01.05.2026: the 15 % withheld covers the year; 4,000 € too much.
	s := bescheidSnapshot()
	s.Today = day(2026, 5, 1)
	s.Notices = []TaxNotice{pre(2025)}
	red, ok := variants(s)["reduce"]
	if !ok || red.Severity != SevHint || red.Params["over_eur"] != "4000.00" || red.Effect != nil {
		t.Errorf("reduce %v %+v", ok, red)
	}
	// After 31.03. of the year after next: too late.
	s.Today = day(2027, 4, 1)
	if _, ok := variants(s)["reduce"]; ok {
		t.Error("reduce after the 15 months")
	}
	// The year in progress: the wages to date are part of a year; no hint.
	s26 := withWages(snapshot(2026), employee(ownerID, "12500", scope.Household), employee(spouseID, "10000", scope.Household))
	s26.Today = day(2026, 4, 5)
	s26.Notices = []TaxNotice{pre(2026)}
	v := variants(s26)
	if _, ok := v["reduce"]; ok {
		t.Errorf("reduce during the year: %+v", v["reduce"])
	}
	if _, ok := v["increase"]; ok {
		t.Errorf("increase during the year: %+v", v["increase"])
	}
}

// §37 Abs. 4 EStG: an ESt-Bescheid 2025 of 01.10.2026 raises the 2026 prepayments from 1,000 to
// 1,500 € a quarter. The quarters already due stay due at 1,000 € on their days; the 3 × 500 € are
// one Erhöhungsbetrag due a month after the Bekanntgabe (05.10.2026 → 05.11.2026).
func TestPrepaymentPlanIncrease(t *testing.T) {
	quarters := func(amount string) []Prepayment {
		var out []Prepayment
		for _, m := range []time.Month{3, 6, 9, 12} {
			out = append(out, Prepayment{Due: day(2026, m, 10), Amount: d(amount)})
		}
		return out
	}
	vz := NoticeFromParsed(uuid.New(), "VZ", scope.Household, ParsedNotice{Kind: NoticePrepayment,
		IssuedOn: ptr(day(2026, 2, 2)), Prepayments: quarters("1000")}, nil)
	vz.ID, vz.OwnerID = uuid.New(), ownerID
	est := assessmentNotice(nil)
	est.IssuedOn = ptr(day(2026, 10, 1))
	appeal, _ := rulesOr(nil).Appeal(appealEinspruch, *est.IssuedOn, region.ChannelPost)
	b := appeal.Served
	est.Bekanntgabe, est.Prepayments = &b, quarters("1500")
	if !b.Equal(day(2026, 10, 5)) {
		t.Fatalf("Bekanntgabe %s", b)
	}
	plan := PrepaymentPlan([]TaxNotice{est, vz}, nil)
	if got := plan[vz.DocumentID]; len(got) != 3 || !got[2].Due.Equal(day(2026, 9, 10)) || !got[2].Expected.Equal(d("-1000")) {
		t.Fatalf("old notice %+v", got)
	}
	got := plan[est.DocumentID]
	if len(got) != 2 || !got[0].Due.Equal(day(2026, 11, 5)) || !got[0].Expected.Equal(d("-1500")) ||
		!got[1].Due.Equal(day(2026, 12, 10)) || !got[1].Expected.Equal(d("-1500")) {
		t.Fatalf("new notice %+v", got)
	}
	if y := prepaymentYear(est, got[0]); y != 2026 {
		t.Errorf("Erhöhungsbetrag year %d", y)
	}
	bs := []finport.Booking{
		booking("-1000.00", day(2026, 3, 10), "Finanzamt Musterstadt", "ESt VZ I/2026", false),
		booking("-1000.00", day(2026, 6, 10), "Finanzamt Musterstadt", "ESt VZ II/2026", false),
		booking("-1000.00", day(2026, 9, 10), "Finanzamt Musterstadt", "ESt VZ III/2026", false),
		booking("-1500.00", day(2026, 11, 4), "Finanzamt Musterstadt", "ESt 2026 Erhöhung", false),
		booking("-50.00", day(2026, 11, 19), "Bäcker", "", false),
	}
	used := map[uuid.UUID]bool{}
	today := day(2026, 11, 20)
	vz.Payments = MatchPayments(vz, plan[vz.DocumentID], bs, today, used)
	est.Payments = MatchPayments(est, plan[est.DocumentID], bs, today, used)
	for _, p := range append(slices.Clone(vz.Payments), est.Payments...) {
		if p.Due.Before(day(2026, 12, 1)) && p.Status != PayMatched {
			t.Errorf("%s %s: %s", date(p.Due), p.Expected, p.Status)
		}
	}
	s := withWages(snapshot(2026), employee(ownerID, "62000", scope.Household), employee(spouseID, "41500", scope.Household))
	s.Today, s.Notices = today, []TaxNotice{vz, est}
	for _, x := range ruleBescheidPrepayments(NewRuleContext(s)) {
		if x.Variant == "prepay_differs" || x.Variant == "prepay_missing" {
			t.Errorf("false %s %+v", x.Variant, x.Params)
		}
	}
	// Set for the first time after three quarters: the 4,500 € are due on 05.11.2026, no
	// Säumniszuschlag from 10.03.
	alone := PrepaymentPlan([]TaxNotice{est}, nil)[est.DocumentID]
	if len(alone) != 2 || !alone[0].Expected.Equal(d("-4500")) || !alone[0].Due.Equal(day(2026, 11, 5)) {
		t.Errorf("first setting %+v", alone)
	}
	// A decrease of quarters already due expects no payment.
	low := est
	low.Prepayments = quarters("500")
	if got := PrepaymentPlan([]TaxNotice{vz, low}, nil)[low.DocumentID]; len(got) != 1 || !got[0].Due.Equal(day(2026, 12, 10)) {
		t.Errorf("decrease %+v", got)
	}
}

// An Änderungsbescheid replaces the notice it changes; two copies of one notice count once.
func TestAssessmentsSupersede(t *testing.T) {
	s := bescheidSnapshot()
	rc := NewRuleContext(s)
	v := rc.Result.Chosen("")
	ours := v.ESt.Add(v.Soli).Add(v.KiSt)
	orig := assessmentNotice(map[string][]decimal.Decimal{
		FigBrutto: {d("62000"), d("41500")}, FigWerbungskosten: {d("1230"), d("1230")},
		FigFestgesetzt: {ours.Add(d("300")), d("0"), d("0")}})
	refund := d("1000")
	orig.Refund = &refund
	orig.Payments = []NoticePayment{{Kind: PaySettlement, Due: *orig.IssuedOn, Expected: refund, Status: PayMatched,
		Visibility: scope.Household, TransactionID: ptr(uuid.New()), Paid: &refund, PaidOn: ptr(day(2026, 11, 9))}}
	// A paper scan of the same notice: same case, same date.
	scan := orig
	scan.ID, scan.DocumentID, scan.Payments = uuid.New(), uuid.New(), []NoticePayment{{Kind: PaySettlement,
		Due: *orig.IssuedOn, Expected: refund, Status: PayMissing, Visibility: scope.Private}}
	s.Notices = []TaxNotice{orig, scan}
	rc = NewRuleContext(s)
	count := map[string]int{}
	for _, x := range append(ruleBescheidCompare(rc), ruleBescheidSettlement(rc)...) {
		count[x.Variant]++
	}
	if count["row_worse"] != 1 || count["tax_higher"] != 1 || count["refund_missing"]+count["refund_received"] != 1 {
		t.Errorf("copies counted twice: %v", count)
	}
	// The Änderungsbescheid after the Einspruch takes the Werbungskosten as declared.
	amend := assessmentNotice(map[string][]decimal.Decimal{
		FigBrutto: {d("62000"), d("41500")}, FigWerbungskosten: {d("1230"), d("2140")},
		FigFestgesetzt: {ours, d("0"), d("0")}})
	amend.Amended, amend.IssuedOn = true, ptr(day(2026, 11, 16))
	s.Notices = []TaxNotice{orig, amend}
	rc = NewRuleContext(s)
	for _, x := range append(ruleBescheidCompare(rc), ruleBescheidProcedure(rc)...) {
		if strings.Contains(x.Key, orig.ID.String()) || x.Variant == "row_worse" || x.Variant == "tax_higher" {
			t.Errorf("the replaced notice still counts: %s %s", x.Key, x.Variant)
		}
	}
	if got := currentAssessments(s.Notices, 2025, ownerID); len(got) != 1 || got[0].ID != amend.ID {
		t.Errorf("current %+v", got)
	}
}

func TestR099Classes(t *testing.T) {
	s := withWages(snapshot(2026), employee(ownerID, "80000", scope.Household), employee(spouseID, "30000", scope.Household))
	s.Persons[0].TaxClass, s.Persons[1].TaxClass = "IV", "IV"
	ds := ruleSteuerklassenSim(NewRuleContext(s))
	if len(ds) != 1 || ds[0].Variant != "refund_large" || ds[0].Params["current"] != "IV/IV" {
		t.Fatalf("%+v", ds)
	}
	// III/V with very uneven wages (90,000 / 40,000) withholds too little: a back-payment; the Faktor is closest.
	// The classes from the payroll (R071 reads only the stored ones).
	wa, wb := employee(ownerID, "90000", scope.Household), employee(spouseID, "40000", scope.Household)
	wa.TaxClass, wb.TaxClass = "III", "V"
	s = withWages(snapshot(2026), wa, wb)
	ds = ruleSteuerklassenSim(NewRuleContext(s))
	if len(ds) != 1 || ds[0].Variant != "backpay" || ds[0].Params["current"] != "III/V" || ds[0].Params["alt"] != "IV/IV mit Faktor" {
		t.Fatalf("%+v", ds)
	}
	// Stored III/V: R071 iii_v_backpay already raises the back-payment from the actual
	// withholding; R099 does not repeat it.
	s.Persons[0].TaxClass, s.Persons[1].TaxClass = "III", "V"
	rc := NewRuleContext(s)
	if !rc.r071Backpay() {
		t.Fatal("R071 should raise iii_v_backpay")
	}
	if ds := ruleSteuerklassenSim(rc); len(ds) != 0 {
		t.Errorf("R099 repeats R071: %+v", ds)
	}
	s = withWages(snapshot(2026), employee(ownerID, "90000", scope.Household), employee(spouseID, "40000", scope.Household))
	if ds := ruleSteuerklassenSim(NewRuleContext(s)); len(ds) != 0 {
		t.Errorf("unknown classes: %+v", ds)
	}
}
