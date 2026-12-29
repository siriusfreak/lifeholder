package utilities

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Invented suppliers and numbers only (§9.71 tests).

// docText stores a document row with a fixture letter's text plus suffix (a second letter of the same kind, or the
// same document read again with a changed text): the fake LLM answers it with the fixture's .json.
func (f *storyFixture) docText(t *testing.T, s scope.Scope, vis scope.Visibility, name, suffix string) uuid.UUID {
	t.Helper()
	id := f.doc(t, s, vis, name)
	f.letters.mu.Lock()
	d := f.letters.docs[id]
	d.Text += suffix
	f.letters.docs[id] = d
	f.letters.mu.Unlock()
	return id
}

// letterRow is the caller's letter of the document (any status).
func (f *storyFixture) letterRow(t *testing.T, s scope.Scope, doc uuid.UUID) Letter {
	t.Helper()
	var ls []Letter
	if err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		var err error
		ls, err = listLetters(context.Background(), tx, `document_id = $1`, doc)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(ls) != 1 {
		t.Fatalf("letters of %s: %d", doc, len(ls))
	}
	return ls[0]
}

// claimed is what the tasks adapter reads: does a letter of the document claim it (ClaimedLetterSQL)?
func (f *storyFixture) claimed(t *testing.T, s scope.Scope, doc uuid.UUID) bool {
	t.Helper()
	var ok bool
	if err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT EXISTS (SELECT 1 FROM utility_letters WHERE document_id = $1 AND `+
			ClaimedLetterSQL+`)`, doc).Scan(&ok)
	}); err != nil {
		t.Fatal(err)
	}
	return ok
}

func (f *storyFixture) count(t *testing.T, s scope.Scope, q string, args ...any) int {
	t.Helper()
	var n int
	if err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), q, args...).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

// The fresh install (no utility_* rows yet): every letter the backfill reads is unmatched and claims nothing;
// applying them in story order on an empty account builds old → basic → new, the letters already in the inbox find
// the meter the first apply made, and only the applied letters whose to-dos utilities owns claim their documents.
func TestLetterChainFreshInstall(t *testing.T) {
	f := newStoryFixture(t, "2027-05-02")
	ctx := context.Background()
	a := f.hh.A
	bill := f.doc(t, a, scope.Household, "final_bill_refund")
	welcome := f.doc(t, a, scope.Household, "basic_welcome")
	conf := f.doc(t, a, scope.Household, "portal_confirmation")
	for _, d := range []uuid.UUID{bill, welcome, conf} {
		f.read(t, a, d)
		if l := f.letterRow(t, a, d); l.Status != LetterUnmatched || l.MeterID != nil {
			t.Fatalf("letter before any meter %+v", l)
		}
		if f.claimed(t, a, d) {
			t.Errorf("an unmatched letter claims its document (its doc.deadline to-do would go)")
		}
	}
	// The old supplier's final bill: its contract and meter.
	lv := f.letterOf(t, a, bill)
	ob, err := f.svc.ApplyLetter(ctx, a, lv.ID, fieldsOf(lv.Diffs), TargetNew)
	if err != nil {
		t.Fatal(err)
	}
	old := *ob.ContractID
	for _, d := range []uuid.UUID{welcome, conf} {
		if l := f.letterRow(t, a, d); l.Status != LetterNew || l.MeterID == nil {
			t.Fatalf("the inbox letter did not find the new meter %+v", l)
		}
	}
	// The Grundversorgung letter: old → basic, though no switch existed.
	lv = f.letterOf(t, a, welcome)
	bl, err := f.svc.ApplyLetter(ctx, a, lv.ID, fieldsOf(lv.Diffs), TargetNew)
	if err != nil {
		t.Fatal(err)
	}
	basic := *bl.ContractID
	if !f.claimed(t, a, welcome) {
		t.Error("the applied Grundversorgung letter does not claim its document")
	}
	// The portal confirmation: → new.
	lv = f.letterOf(t, a, conf)
	cl, err := f.svc.ApplyLetter(ctx, a, lv.ID, fieldsOf(lv.Diffs), TargetNew)
	if err != nil {
		t.Fatal(err)
	}
	o := f.overview(t, a)
	if len(o.Switches) != 1 {
		t.Fatalf("switches %+v", o.Switches)
	}
	sw := o.Switches[0]
	if sw.FromID == nil || *sw.FromID != old || sw.ViaID == nil || *sw.ViaID != basic || sw.ToID == nil || *sw.ToID != *cl.ContractID {
		t.Fatalf("chain %+v (old %s basic %s new %s)", sw.Switch, old, basic, *cl.ContractID)
	}
	// The confirmation claims its document only once the switch is the person's (its steps are to-dos then).
	if f.claimed(t, a, conf) {
		t.Error("a confirmation of a suggested switch claims its document")
	}
	if _, err := f.svc.ConfirmSwitch(ctx, a, sw.ID); err != nil {
		t.Fatal(err)
	}
	if !f.claimed(t, a, conf) {
		t.Error("the confirmation of a confirmed switch does not claim its document")
	}
	if !f.claimed(t, a, bill) {
		t.Error("the applied final bill with a refund does not claim its document")
	}
}

// A rejected suggestion does not come back: not from the basic supplier's second letter, not from the same document
// read again with a new text. A letter of an earlier episode (older than six months) suggests nothing.
func TestSuggestionTombstoneAndOldLetters(t *testing.T) {
	f := newStoryFixture(t, "2027-04-12")
	ctx := context.Background()
	a := f.hh.A
	if _, err := f.svc.Create(ctx, a, Input{Kind: KindElectricity, Provider: "Stromdiscount Beispiel GmbH", CustomerNumber: "4000001",
		MeterNumber: "ZN-0000123456", SupplyFrom: ptr(day("2026-01-01")), Abschlag: dec("90"), Reminders: true}); err != nil {
		t.Fatal(err)
	}
	welcome := f.doc(t, a, scope.Household, "basic_welcome")
	f.read(t, a, welcome)
	o := f.overview(t, a)
	if len(o.Switches) != 1 || !o.Switches[0].Suggested {
		t.Fatalf("suggestion %+v", o.Switches)
	}
	if err := f.svc.DeleteSwitch(ctx, a, o.Switches[0].ID); err != nil {
		t.Fatal(err)
	}
	if o := f.overview(t, a); len(o.Switches) != 0 {
		t.Fatalf("the rejected suggestion is still listed %+v", o.Switches)
	}
	second := f.docText(t, a, scope.Household, "basic_welcome", "\nIhr Abschlag ab Mai.")
	f.read(t, a, second)
	f.letters.mu.Lock()
	d := f.letters.docs[welcome]
	d.Text += "\nSeite 2"
	f.letters.docs[welcome] = d
	f.letters.mu.Unlock()
	if out := f.read(t, a, welcome); out != ReadStored {
		t.Fatalf("re-read %s", out)
	}
	if o := f.overview(t, a); len(o.Switches) != 0 {
		t.Errorf("a rejected suggestion came back %+v", o.Switches)
	}

	g := newStoryFixture(t, "2027-12-01")
	if _, err := g.svc.Create(ctx, g.hh.A, Input{Kind: KindElectricity, Provider: "Neustrom AG", MeterNumber: "ZN-0000123456",
		SupplyFrom: ptr(day("2026-01-01")), Reminders: true}); err != nil {
		t.Fatal(err)
	}
	g.read(t, g.hh.A, g.doc(t, g.hh.A, scope.Household, "basic_welcome"))
	if o := g.overview(t, g.hh.A); len(o.Switches) != 0 {
		t.Errorf("an old letter suggested a switch %+v", o.Switches)
	}
}

// A late debit the bank gave back (Rücklastschrift) is neither an alert nor paid; the spouse who paid it from their
// own account gets the to-do, and their run closes it once the debit is given back.
func TestReversedLateDebitAndPayer(t *testing.T) {
	f := newStoryFixture(t, "2027-04-25")
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	old, err := f.svc.Create(ctx, a, Input{Kind: KindElectricity, Provider: "Stromdiscount Beispiel GmbH", MeterNumber: "ZN-0000123456",
		SupplyFrom: ptr(day("2026-01-01")), SupplyTo: ptr(day("2027-03-31")), Abschlag: dec("90"), UnitPriceCt: dec("25"),
		Reminders: true})
	if err != nil {
		t.Fatal(err)
	}
	name := "Stromdiscount Beispiel GmbH"
	late := uuid.New()
	f.bk.bs = []finport.Booking{
		{ID: uuid.New(), OwnerID: a.UserID, BookingDate: day("2027-03-15"), Amount: decimal.NewFromInt(-90), Currency: "EUR", Name: name},
		{ID: uuid.New(), OwnerID: a.UserID, BookingDate: day("2027-04-10"), Amount: decimal.NewFromInt(-90), Currency: "EUR", Name: name},
		{ID: uuid.New(), OwnerID: a.UserID, BookingDate: day("2027-04-20"), Amount: decimal.NewFromInt(90), Currency: "EUR", Name: name},
		{ID: late, OwnerID: b.UserID, BookingDate: day("2027-04-12"), Amount: decimal.NewFromInt(-90), Currency: "EUR", Name: name},
	}
	f.run(t, a)
	if k := keysOf(f.tasks.open(a)); strings.Contains(strings.Join(k, " "), "debit_after_end") {
		t.Errorf("a reversed debit alerted: %v", k)
	}
	if n := f.count(t, a, `SELECT count(*) FROM utility_payments WHERE contract_id = $1 AND payer_id = $2 AND month = '2027-04-01'`,
		old.ID, a.UserID); n != 0 {
		t.Errorf("the reversed debit counts as paid (%d rows)", n)
	}
	f.run(t, b)
	key := "utilities.debit_after_end:" + old.ID.String() + ":" + late.String()
	if _, ok := f.tasks.open(b)[key]; !ok {
		t.Fatalf("the payer has no debit-after-end to-do: %v", keysOf(f.tasks.open(b)))
	}
	f.bk.mu.Lock()
	f.bk.bs = append(f.bk.bs, finport.Booking{ID: uuid.New(), OwnerID: b.UserID, BookingDate: day("2027-04-22"),
		Amount: decimal.NewFromInt(90), Currency: "EUR", Name: name})
	f.bk.mu.Unlock()
	f.run(t, b)
	if _, ok := f.tasks.open(b)[key]; ok {
		t.Error("the payer's to-do stays open after the debit was given back")
	}
}

// Readings and price steps from a private document stay private to its owner, also on the spouse's household meter
// and contract; a switch a private letter suggested stays private when a letter links household contracts.
func TestPrivateLetterRows(t *testing.T) {
	f := newStoryFixture(t, "2027-05-02")
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	theirs, err := f.svc.Create(ctx, b, Input{Kind: KindElectricity, Provider: "Stromdiscount Beispiel GmbH", CustomerNumber: "4000001",
		MeterNumber: "ZN-0000123456", SupplyFrom: ptr(day("2026-01-01")), Reminders: true})
	if err != nil {
		t.Fatal(err)
	}
	bill := f.doc(t, a, scope.Private, "final_bill_refund")
	f.read(t, a, bill)
	lv := f.letterOf(t, a, bill)
	if lv.MeterID == nil || *lv.MeterID != theirs.MeterID {
		t.Fatalf("the private bill did not match the spouse's meter %+v", lv.Letter)
	}
	q := `SELECT count(*) FROM utility_readings WHERE document_id = $1`
	if n := f.count(t, a, q, bill); n != 0 {
		t.Errorf("a private bill's reading went onto the spouse's meter on its own (%d)", n)
	}
	if _, err := f.svc.ApplyLetter(ctx, a, lv.ID, []string{FieldReadings}, theirs.ID.String()); err != nil {
		t.Fatal(err)
	}
	if n := f.count(t, a, q, bill); n != 1 {
		t.Errorf("the applied reading: %d rows for its owner", n)
	}
	if n := f.count(t, b, q, bill); n != 0 {
		t.Errorf("the spouse sees %d readings of a private document", n)
	}
	welcome := f.doc(t, a, scope.Private, "basic_welcome")
	f.read(t, a, welcome)
	lv = f.letterOf(t, a, welcome)
	if _, err := f.svc.ApplyLetter(ctx, a, lv.ID, []string{FieldPrices}, theirs.ID.String()); err != nil {
		t.Fatal(err)
	}
	pq := `SELECT count(*) FROM utility_prices WHERE document_id = $1`
	if n := f.count(t, a, pq, welcome); n != 1 {
		t.Errorf("the applied price step: %d rows for its owner", n)
	}
	if n := f.count(t, b, pq, welcome); n != 0 {
		t.Errorf("the spouse sees %d price steps of a private document", n)
	}

	// A's own household contracts: the old one still open, the basic one after it; the private welcome letter
	// suggests old → basic (private), and applying it to the household basic contract keeps the switch private.
	g := newStoryFixture(t, "2027-04-12")
	a, b = g.hh.A, g.hh.B
	if _, err := g.svc.Create(ctx, a, Input{Kind: KindElectricity, Provider: "Stromdiscount Beispiel GmbH", MeterNumber: "ZN-0000123456",
		SupplyFrom: ptr(day("2026-01-01")), Reminders: true}); err != nil {
		t.Fatal(err)
	}
	gb, err := g.svc.Create(ctx, a, Input{Kind: KindElectricity, Provider: "Stadtwerke Musterstadt", CustomerNumber: "7000001",
		MeterNumber: "ZN-0000123456", SupplyType: SupplyBasic, SupplyFrom: ptr(day("2027-04-01")), Reminders: true})
	if err != nil {
		t.Fatal(err)
	}
	pw := g.doc(t, a, scope.Private, "basic_welcome")
	g.read(t, a, pw)
	if o := g.overview(t, a); len(o.Switches) != 1 || o.Switches[0].Visibility != scope.Private {
		t.Fatalf("suggestion from a private letter %+v", o.Switches)
	}
	lv = g.letterOf(t, a, pw)
	if _, err := g.svc.ApplyLetter(ctx, a, lv.ID, []string{FieldAbschlag}, gb.ID.String()); err != nil {
		t.Fatal(err)
	}
	if o := g.overview(t, a); len(o.Switches) != 1 || o.Switches[0].Visibility != scope.Private {
		t.Errorf("the private letter's switch went household %+v", o.Switches)
	}
	if o := g.overview(t, b); len(o.Switches) != 0 {
		t.Errorf("the spouse sees the private letter's switch %+v", o.Switches)
	}
}

// A bill's reading that does not fit the meter (a copied thousands separator) is not added on its own: the letter
// is flagged for the explicit apply instead.
func TestImplausibleLetterReading(t *testing.T) {
	f := newStoryFixture(t, "2027-05-02")
	ctx := context.Background()
	a := f.hh.A
	c, err := f.svc.Create(ctx, a, Input{Kind: KindElectricity, Provider: "Stromdiscount Beispiel GmbH", CustomerNumber: "4000001",
		MeterNumber: "ZN-0000123456", SupplyFrom: ptr(day("2026-01-01")), Reminders: true})
	if err != nil {
		t.Fatal(err)
	}
	// Readings above the bill's 10 900 kWh: the bill's value reads as a drop.
	for _, r := range []struct{ on, v string }{{"2026-06-01", "11000"}, {"2026-12-01", "12000"}} {
		if _, err := f.svc.AddReading(ctx, a, c.ID, ReadingInput{ReadOn: day(r.on), Value: decimal.RequireFromString(r.v)}); err != nil {
			t.Fatal(err)
		}
	}
	bill := f.doc(t, a, scope.Household, "final_bill_refund")
	f.read(t, a, bill)
	if n := f.count(t, a, `SELECT count(*) FROM utility_readings WHERE document_id = $1`, bill); n != 0 {
		t.Errorf("an implausible reading went in (%d)", n)
	}
	if l := f.letterRow(t, a, bill); !l.Conflict {
		t.Error("the letter is not flagged")
	}
}
