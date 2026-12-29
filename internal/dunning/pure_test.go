package dunning

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/dunninglaw"
	dedunning "github.com/siriusfreak/lifeholder/packs/de/regimes/dunning"
)

// deLaw is the German dunning law the register's tests run with (packs/de/regimes/dunning, where the
// tests of the reading, the checks and the replies themselves moved in K9b).
var deLaw dunninglaw.Law = dedunning.Law{}

func day(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return t
}

func dp(s string) *time.Time {
	t := day(s)
	return &t
}

func dec(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func decp(s string) *decimal.Decimal {
	d := dec(s)
	return &d
}

// inkassoText is an Inkasso letter as a scan's transcription reads (names are made up).
const inkassoText = `Musterinkasso GmbH · Postfach 1234 · 20095 Hamburg
Hamburg, den 03.11.2026
Unser Aktenzeichen: IK-2026-778812
Zahlungsaufforderung
Sehr geehrter Herr Beispiel,
unsere Mandantin, die Fernsprech Nordwest GmbH, hat uns mit dem Einzug ihrer Forderung beauftragt.
Forderungsgrund: Rechnung Nr. 4711-2023-99 vom 15.03.2023, Mobilfunkvertrag
Kundennummer: 553311229
Hauptforderung 89,90 €
Mahngebühren 5,00 €
Zinsen 5,12 % seit 15.04.2023 12,34 €
Inkassokosten (Geschäftsgebühr 1,3) 76,05 €
Auslagenpauschale 15,21 €
Gesamtforderung 198,50 €
Bitte überweisen Sie den Gesamtbetrag bis zum 17.11.2026 auf das Konto IBAN DE89 3704 0044 0532 0130 00.
Aufsichtsbehörde: Amtsgericht Hamburg`

func codes(ev Evaluation) []string {
	var out []string
	for _, f := range ev.Findings {
		out = append(out, f.Code)
	}
	return out
}

func TestEvaluate(t *testing.T) {
	today := day("2026-11-21")
	f := deLaw.Parse(ReadInput{Text: inkassoText, Issuer: "Musterinkasso GmbH"})
	l := Letter{ID: uuid.New(), Status: StatusOpen}
	applyFacts(&l, parsed{key: "document:x", src: SourceDocument, facts: f, text: SourceText{ID: uuid.New()}})
	ev := Evaluate(CheckInput{Law: deLaw, Letter: l, Today: today})
	got := codes(ev)
	for _, want := range []string{FTimeBarredSoon, FCollectionHigh, FCollectionSimple, FUnknownClaim} {
		if !slices.Contains(got, want) {
			t.Errorf("missing %s in %v", want, got)
		}
	}
	for _, not := range []string{FTimeBarred, FInterestHigh, FDunningFeeHigh, FRDGMissing, FCollectionOverMax} {
		if slices.Contains(got, not) {
			t.Errorf("unexpected %s in %v", not, got)
		}
	}
	if ev.Deadline == nil || date(*ev.Deadline) != "2026-11-17" || ev.DeadlineKind != "pay_by" || ev.Fees == nil {
		t.Errorf("deadline %v %s", ev.Deadline, ev.DeadlineKind)
	}
	if ev.Replies[0] != ReplyFees {
		t.Errorf("replies %v", ev.Replies)
	}

	// Paid before the letter: the payment crossed it.
	p := &Payment{TxID: uuid.New(), Date: day("2023-04-02"), Amount: dec("89.90"), Name: "Fernsprech Nordwest"}
	ev = Evaluate(CheckInput{Law: deLaw, Letter: l, Payment: p, Today: today})
	if !slices.Contains(codes(ev), FPaidBefore) || slices.Contains(codes(ev), FUnknownClaim) || ev.Replies[0] != ReplyPaid {
		t.Errorf("paid %v %v", codes(ev), ev.Replies)
	}

	// The same letter once paid: the findings stay as a record, none of them asks to act.
	paid := l
	paid.Status = StatusPaid
	ev = Evaluate(CheckInput{Law: deLaw, Letter: paid, Payment: p, Today: today})
	if !slices.Contains(codes(ev), FPaidBefore) {
		t.Errorf("paid letter lost its findings: %v", codes(ev))
	}
	for _, f := range ev.Findings {
		if f.Severity != SevInfo {
			t.Errorf("settled letter: %s is %s, want info", f.Code, f.Severity)
		}
	}
	// A disputed letter is not settled: its alerts stay.
	disputed := l
	disputed.Status = StatusDisputed
	ev = Evaluate(CheckInput{Law: deLaw, Letter: disputed, Payment: p, Today: today})
	if !slices.ContainsFunc(ev.Findings, func(f Finding) bool { return f.Severity == SevCritical }) {
		t.Errorf("disputed letter lost its alerts: %+v", ev.Findings)
	}

	// Time-barred: a claim of 2022 asked for in 2026.
	old := l
	old.ClaimDate, old.LetterDate = dp("2022-05-10"), dp("2026-02-01")
	ev = Evaluate(CheckInput{Law: deLaw, Letter: old, Today: today})
	if !slices.Contains(codes(ev), FTimeBarred) || ev.LimitationEnd == nil || date(*ev.LimitationEnd) != "2025-12-31" ||
		ev.Replies[0] != ReplyTimeBarred {
		t.Errorf("time-barred %v %v", codes(ev), ev.LimitationEnd)
	}

	// Fees over the maximum, a fee on the first reminder, 40 € flat, interest above the legal rate.
	shop := Letter{ID: uuid.New(), Stage: StageMahnung, Level: 1, Creditor: "Shop", LetterDate: dp("2026-11-01"),
		Principal: decp("50"), DunningFees: decp("5"), FlatFee40: true, InterestRate: decp("9.5"), Status: StatusOpen}
	ev = Evaluate(CheckInput{Law: deLaw, Letter: shop, Today: today})
	for _, want := range []string{FDunningFeeFirst, FFlatFee40, FInterestHigh, FClaimDateUnknown} {
		if !slices.Contains(codes(ev), want) {
			t.Errorf("shop: missing %s in %v", want, codes(ev))
		}
	}
	// A second Mahnung of 5 € is more than the costs of a letter.
	second := shop
	second.Level, second.FlatFee40, second.InterestRate = 2, false, nil
	ev = Evaluate(CheckInput{Law: deLaw, Letter: second, Earlier: []Letter{shop}, Today: today})
	if !slices.Contains(codes(ev), FDunningFeeHigh) || slices.Contains(codes(ev), FDunningFeeFirst) {
		t.Errorf("second %v", codes(ev))
	}
	ink := Letter{ID: uuid.New(), Stage: StageInkasso, Collector: "X Inkasso", LetterDate: dp("2026-11-01"), Principal: decp("40"),
		CollectionFees: decp("70"), Status: StatusOpen}
	ev = Evaluate(CheckInput{Law: deLaw, Letter: ink, Today: today})
	for _, want := range []string{FCollectionOverMax, FRDGMissing, FNoDefaultShown} {
		if !slices.Contains(codes(ev), want) {
			t.Errorf("ink: missing %s in %v", want, codes(ev))
		}
	}
	// A lawyer after an Inkasso: § 13f RDG.
	law := ink
	law.Stage = StageLawyer
	ev = Evaluate(CheckInput{Law: deLaw, Letter: law, Earlier: []Letter{ink}, Today: today})
	if !slices.Contains(codes(ev), FDoubleCosts) {
		t.Errorf("lawyer %v", codes(ev))
	}

	// A Mahnbescheid: Widerspruch within two weeks of service, even when time-barred.
	mb := Letter{ID: uuid.New(), Stage: StageCourtOrder, LetterDate: dp("2026-11-04"), ReceivedOn: dp("2026-11-06"),
		ClaimDate: dp("2021-01-10"), Principal: decp("300"), Status: StatusOpen}
	// Read from a scan, the filing day is no service day: the order's own date counts (earlier, safe).
	if ev := Evaluate(CheckInput{Law: deLaw, Letter: mb, Today: today}); date(*ev.Deadline) != "2026-11-18" {
		t.Errorf("court from a scan %v", ev.Deadline)
	}
	// Correcting other facts (FactsManual) does not make the filing day a service day.
	mb.FactsManual = true
	if ev := Evaluate(CheckInput{Law: deLaw, Letter: mb, Today: today}); date(*ev.Deadline) != "2026-11-18" {
		t.Errorf("court after an edit %v", ev.Deadline)
	}
	mb.ReceivedManual = true // the owner typed the date on the envelope
	ev = Evaluate(CheckInput{Law: deLaw, Letter: mb, Today: today})
	if ev.DeadlineKind != "widerspruch" || date(*ev.Deadline) != "2026-11-20" || !slices.Contains(codes(ev), FCourtDeadline) ||
		!slices.Contains(codes(ev), FTimeBarred) {
		t.Errorf("court %v %v %s", codes(ev), ev.Deadline, ev.DeadlineKind)
	}
	// A public creditor: no BGB/RVG checks.
	pub := shop
	pub.PublicLaw = true
	ev = Evaluate(CheckInput{Law: deLaw, Letter: pub, Today: today})
	if got := codes(ev); !slices.Contains(got, FPublicLaw) || slices.Contains(got, FDunningFeeFirst) ||
		slices.Contains(got, FClaimDateUnknown) || slices.Contains(got, FUnknownClaim) {
		t.Errorf("public %v", got)
	}
}

func TestMatching(t *testing.T) {
	l := Letter{ID: uuid.New(), Stage: StageInkasso, Creditor: "Fernsprech Nordwest GmbH", Collector: "Musterinkasso GmbH",
		InvoiceRefs: []string{"4711-2023-99"}, CustomerRefs: []string{"553311229"}, LetterDate: dp("2026-11-03"),
		ClaimDate: dp("2023-03-15"), Principal: decp("89.90"), Total: decp("198.50")}
	invs := []Invoice{
		{Kind: InvoiceDocument, ID: uuid.New(), Issuer: "Fernsprech Nordwest GmbH", Date: dp("2023-03-15"), Total: dec("89.90"),
			Refs: []string{"4711-2023-99"}},
		{Kind: InvoiceMail, ID: uuid.New(), Issuer: "Fernsprech Nordwest GmbH", Date: dp("2023-02-15"), Total: dec("39.90"),
			Refs: []string{"4711-2023-55"}},
	}
	inv := matchInvoice(l, invs)
	if inv == nil || inv.ID != invs[0].ID {
		t.Fatalf("invoice %+v", inv)
	}
	// Without the number: name and amount, unless two invoices tie.
	l2 := l
	l2.InvoiceRefs = nil
	if inv := matchInvoice(l2, invs); inv == nil || inv.ID != invs[0].ID {
		t.Errorf("by name %+v", inv)
	}
	twin := invs[0]
	twin.ID, twin.Refs = uuid.New(), nil
	if inv := matchInvoice(l2, append(invs, twin)); inv != nil {
		t.Errorf("tie %+v", inv)
	}
	// An invoice after the letter never counts.
	late := invs[0]
	late.Date = dp("2026-11-10")
	if inv := matchInvoice(l, []Invoice{late}); inv != nil {
		t.Errorf("late %+v", inv)
	}

	cs := []Contract{{ID: uuid.New(), Name: "Mobilfunk", Merchant: "Fernsprech Nordwest", CustomerNumber: "553311229"},
		{ID: uuid.New(), Name: "Strom", Merchant: "Energie Süd"}}
	if c := matchContract(l, cs, ""); c == nil || c.ID != cs[0].ID {
		t.Errorf("contract %+v", c)
	}
	if c := matchContract(Letter{Creditor: "Unbekannt GmbH"}, cs, ""); c != nil {
		t.Errorf("no contract %+v", c)
	}

	// Payments: the receipt matching's link wins; else a reference; else the name with the amount.
	linked := finport.Booking{ID: uuid.New(), BookingDate: day("2023-03-20"), Amount: dec("-89.90"), Name: "Lastschrift"}
	byRef := finport.Booking{ID: uuid.New(), BookingDate: day("2023-03-28"), Amount: dec("-89.90"), Name: "FNW",
		Purpose: "RG 4711-2023-99"}
	byName := finport.Booking{ID: uuid.New(), BookingDate: day("2023-04-01"), Amount: dec("-89.90"), Name: "Fernsprech Nordwest GmbH"}
	other := finport.Booking{ID: uuid.New(), BookingDate: day("2023-04-01"), Amount: dec("-89.90"), Name: "Bäcker"}
	transfer := finport.Booking{ID: uuid.New(), BookingDate: day("2023-04-01"), Amount: dec("-89.90"), Name: "Fernsprech Nordwest",
		IsTransfer: true}
	today := day("2026-11-21")
	cands := paymentCandidates(l, inv, []finport.Booking{other, byName, byRef, linked, transfer}, map[uuid.UUID]bool{linked.ID: true}, today)
	if p := pickPayment(cands); p == nil || p.TxID != linked.ID || p.Score != 5 {
		t.Errorf("linked %+v", cands)
	}
	cands = paymentCandidates(l, inv, []finport.Booking{other, byName, byRef, transfer}, nil, today)
	if p := pickPayment(cands); p == nil || p.TxID != byRef.ID || !paidBefore(l, *p) {
		t.Errorf("by ref %+v", cands)
	}
	cands = paymentCandidates(l, inv, []finport.Booking{other, byName}, nil, today)
	if p := pickPayment(cands); p == nil || p.TxID != byName.ID {
		t.Errorf("by name %+v", cands)
	}
	// Two by name a month apart tie: nothing (the owner picks). The same payment twice within a week
	// (a duplicate, a retried debit) is one: the earliest.
	byName2 := byName
	byName2.ID, byName2.BookingDate = uuid.New(), day("2023-05-02")
	if p := pickPayment(paymentCandidates(l, inv, []finport.Booking{byName, byName2}, nil, today)); p != nil {
		t.Errorf("tie %+v", p)
	}
	byName2.BookingDate = day("2023-04-01")
	if p := pickPayment(paymentCandidates(l, inv, []finport.Booking{byName2, byName}, nil, today)); p == nil ||
		p.Basis != BasisName {
		t.Errorf("duplicate %+v", p)
	}
	// Paying the letter's total to the collector after the letter.
	after := finport.Booking{ID: uuid.New(), BookingDate: day("2026-11-10"), Amount: dec("-198.50"), Name: "Musterinkasso GmbH",
		Purpose: "IK-2026-778812"}
	l.Reference = "IK-2026-778812"
	if p := pickPayment(paymentCandidates(l, inv, []finport.Booking{after}, nil, today)); p == nil || paidBefore(l, *p) {
		t.Errorf("after %+v", p)
	}
}

func TestCases(t *testing.T) {
	now := time.Now()
	a := Letter{ID: uuid.New(), Stage: StageMahnung, Creditor: "Shop Beispiel", InvoiceRefs: []string{"RE-1001"},
		LetterDate: dp("2026-08-01"), Principal: decp("49.99"), CreatedAt: now}
	b := Letter{ID: uuid.New(), Stage: StageMahnung, Level: 2, Creditor: "Shop Beispiel", LetterDate: dp("2026-09-01"),
		Principal: decp("49.99"), CreatedAt: now}
	c := Letter{ID: uuid.New(), Stage: StageInkasso, Collector: "Musterinkasso", Creditor: "Shop Beispiel GmbH",
		InvoiceRefs: []string{"RE-1001"}, LetterDate: dp("2026-10-01"), Principal: decp("49.99"), CreatedAt: now}
	x := Letter{ID: uuid.New(), Stage: StageMahnung, Creditor: "Anderer Laden", LetterDate: dp("2026-10-05"),
		Principal: decp("49.99"), CreatedAt: now}
	got := cases([]Letter{c, x, b, a})
	if got[a.ID] != a.ID || got[b.ID] != a.ID || got[c.ID] != a.ID || got[x.ID] != x.ID {
		t.Errorf("cases %v", got)
	}
	vs := views(deLaw, deBE.Rules, []Letter{c, x, b, a}, day("2026-11-21"))
	for _, v := range vs {
		if v.ID == c.ID && (!v.Latest || v.CaseSize != 3) || v.ID == a.ID && v.Latest {
			t.Errorf("view %s latest=%t size=%d", v.Title, v.Latest, v.CaseSize)
		}
	}
}

func TestTaskText(t *testing.T) {
	l := Letter{Stage: StageCourtOrder, Collector: "Musterinkasso GmbH", Creditor: "Shop", LetterDate: dp("2026-11-04")}
	ev := Evaluate(CheckInput{Law: deLaw, Letter: l, Today: day("2026-11-21")})
	title, notes := taskText(l, ev, "ru")
	if !strings.Contains(title, "Mahnbescheid") || !strings.Contains(title, "Widerspruch до 18.11.2026") ||
		!strings.Contains(notes, "ничего не отправляет") {
		t.Errorf("ru %q %q", title, notes)
	}
	title, _ = taskText(Letter{Stage: StageMahnung, Creditor: "Shop", LetterDate: dp("2026-11-04")}, Evaluation{}, "en")
	if title != "Mahnung from Shop: check and answer by " {
		t.Errorf("en %q", title)
	}
}

// TestPaymentBeforeClaim: a booking before the claim arose never paid it (last year's premium).
func TestPaymentBeforeClaim(t *testing.T) {
	l := Letter{ID: uuid.New(), Stage: StageMahnung, Creditor: "HUK-COBURG", LetterDate: dp("2026-03-15"),
		ClaimDate: dp("2026-01-15"), Principal: decp("300"), Status: StatusOpen}
	bs := []finport.Booking{{ID: uuid.New(), BookingDate: day("2025-03-01"), Amount: dec("-300"), Name: "HUK-COBURG",
		Currency: "EUR"}}
	if cs := paymentCandidates(l, nil, bs, nil, day("2026-11-21")); len(cs) != 0 {
		t.Errorf("last year's premium %+v", cs)
	}
	// Without a claim day, a match by name and amount alone looks back half a year only.
	l.ClaimDate = nil
	if cs := paymentCandidates(l, nil, bs, nil, day("2026-11-21")); len(cs) != 0 {
		t.Errorf("name-only, a year back %+v", cs)
	}
	bs[0].Purpose = "Beitrag " + "VS-12345678"
	l.CustomerRefs = []string{"VS-12345678"}
	if cs := paymentCandidates(l, nil, bs, nil, day("2026-11-21")); len(cs) != 1 || cs[0].Score != 3 {
		t.Errorf("by reference %+v", cs)
	}
}
