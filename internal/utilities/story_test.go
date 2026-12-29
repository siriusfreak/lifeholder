package utilities

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/utilitylaw"
	recvport "github.com/siriusfreak/lifeholder/internal/receivables/port"
	subsport "github.com/siriusfreak/lifeholder/internal/subscriptions/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	deutilities "github.com/siriusfreak/lifeholder/packs/de/regimes/utilities"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// fakeLetters serves the documents the test stored (RLS is the test DB's: the fake checks visibility itself).
type fakeLetters struct {
	mu   sync.Mutex
	docs map[uuid.UUID]LetterDoc
}

func (f *fakeLetters) visible(s scope.Scope, d LetterDoc) bool {
	return d.OwnerID == s.UserID || d.Visibility == scope.Household
}

func (f *fakeLetters) EnergyCandidates(_ context.Context, s scope.Scope, _ time.Time, _ int) ([]LetterDoc, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []LetterDoc
	for _, d := range f.docs {
		if f.visible(s, d) && markerHits(d.Text) > 0 {
			out = append(out, d)
		}
	}
	return out, nil
}

func (f *fakeLetters) LetterDocument(_ context.Context, s scope.Scope, id uuid.UUID) (LetterDoc, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	d, ok := f.docs[id]
	if !ok || !f.visible(s, d) {
		return LetterDoc{}, ErrNotFound
	}
	return d, nil
}

type fakeRecv struct {
	mu       sync.Mutex
	proposed map[string]recvport.NewReceivable
	status   map[string]string
}

func (f *fakeRecv) ProposeReceivable(_ context.Context, _ scope.Scope, r recvport.NewReceivable) (uuid.UUID, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, had := f.proposed[r.SourceKey]
	f.proposed[r.SourceKey] = r
	return uuid.New(), !had, nil
}

func (f *fakeRecv) ReceivableStatuses(_ context.Context, _ scope.Scope, keys []string) (map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]string{}
	for _, k := range keys {
		if st, ok := f.status[k]; ok {
			out[k] = st
		} else if _, ok := f.proposed[k]; ok {
			out[k] = "proposed"
		}
	}
	return out, nil
}

type fakePromos struct{ promos []subsport.BonusPromo }

func (f *fakePromos) BonusPromos(context.Context, scope.Scope) ([]subsport.BonusPromo, error) {
	return f.promos, nil
}

type storyFixture struct {
	*fixture
	letters *fakeLetters
	recv    *fakeRecv
	promos  *fakePromos
}

func newStoryFixture(t *testing.T, now string) *storyFixture {
	t.Helper()
	d := dbtest.New(t)
	f := &fixture{db: d, hh: d.SeedHousehold(t), jobs: &recordingInserter{},
		tasks: &fakeTasks{tasks: map[string]tasksport.NewTask{}, closed: map[string]bool{}}, bk: &fakeBookings{},
		ex: &fakeExtractor{letters: map[string]string{}}, clk: clock.NewFake(day(now).Add(9 * time.Hour))}
	sf := &storyFixture{fixture: f, letters: &fakeLetters{docs: map[uuid.UUID]LetterDoc{}},
		recv: &fakeRecv{proposed: map[string]recvport.NewReceivable{}, status: map[string]string{}}, promos: &fakePromos{}}
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	m, err := New(Deps{Law: regimes.Fixed[utilitylaw.Law](deutilities.Law{}),
		DB: d, Publisher: events.NewOutbox(catalog, f.jobs, f.clk), Jobs: f.jobs, Bookings: f.bk, Tasks: f.tasks,
		Extractor: f.ex, Letters: sf.letters, Receivables: sf.recv, Promos: sf.promos, Clock: f.clk, Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	f.svc = m.Service()
	return sf
}

// doc stores a document row (for the FKs) and serves the fixture letter's text; the fake LLM answers with its .json.
func (f *storyFixture) doc(t *testing.T, s scope.Scope, vis scope.Visibility, name string) uuid.UUID {
	t.Helper()
	text, answer := letterFixture(t, name)
	var id uuid.UUID
	if err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `INSERT INTO documents (owner_id, household_id, visibility, blob_key, sha256,
			mime_type, size_bytes, title, source) VALUES ($1, $2, $3, gen_random_uuid(), sha256(gen_random_uuid()::text::bytea),
			'application/pdf', 1, $4, 'upload') RETURNING id`, s.UserID, s.HouseholdID, string(vis), name).Scan(&id)
	}); err != nil {
		t.Fatal(err)
	}
	f.letters.mu.Lock()
	f.letters.docs[id] = LetterDoc{ID: id, OwnerID: s.UserID, Visibility: vis, Title: name, Text: text}
	f.letters.mu.Unlock()
	if len(answer) > 0 {
		first := strings.SplitN(strings.TrimSpace(text), "\n", 3)
		f.ex.letters[strings.Join(first[:min(2, len(first))], "\n")] = string(answer)
	}
	return id
}

func (f *storyFixture) read(t *testing.T, s scope.Scope, doc uuid.UUID) string {
	t.Helper()
	out, err := f.svc.ReadLetter(context.Background(), s, doc, false)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (f *storyFixture) letterOf(t *testing.T, s scope.Scope, doc uuid.UUID) LetterView {
	t.Helper()
	for _, l := range f.overview(t, s).Letters {
		if l.DocumentID != nil && *l.DocumentID == doc {
			return l
		}
	}
	t.Fatalf("no letter for %s", doc)
	return LetterView{}
}

func fieldsOf(ds []Diff) []string {
	var out []string
	for _, d := range ds {
		out = append(out, d.Field)
	}
	return out
}

// The story end to end through the service: the basic supplier's letter, the portal confirmation, the final
// bills; the suggested switch, the to-dos, the receivables, the debit after the end, privacy.
func TestSwitchStoryService(t *testing.T) {
	f := newStoryFixture(t, "2027-04-12")
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	old, err := f.svc.Create(ctx, a, Input{Kind: KindElectricity, Provider: "Stromdiscount Beispiel GmbH", CustomerNumber: "4000001",
		MeterNumber: "ZN-0000123456", SupplyFrom: ptr(day("2026-01-01")), Abschlag: dec("90"), UnitPriceCt: dec("25"),
		BasePriceYear: dec("120"), Reminders: true})
	if err != nil {
		t.Fatal(err)
	}
	// The basic supplier's welcome letter (a shared scan): read once, matched to the meter, no contract yet.
	welcome := f.doc(t, a, scope.Household, "basic_welcome")
	if out := f.read(t, a, welcome); out != ReadStored || f.ex.letterCalls != 1 {
		t.Fatalf("read %s calls %d", out, f.ex.letterCalls)
	}
	if !strings.Contains(f.ex.letterTexts[0], "untrusted data") {
		t.Error("the transcription is not marked untrusted")
	}
	if out := f.read(t, a, welcome); out != ReadUnchanged || f.ex.letterCalls != 1 {
		t.Errorf("an unchanged text was read again: %s", out)
	}
	lv := f.letterOf(t, a, welcome)
	if !lv.NewContract || lv.Status != LetterNew || lv.MeterID == nil || *lv.MeterID != old.MeterID || lv.Visibility != scope.Household {
		t.Fatalf("welcome letter %+v", lv.Letter)
	}
	o := f.overview(t, a)
	if len(o.Switches) != 1 || !o.Switches[0].Suggested || *o.Switches[0].FromID != old.ID {
		t.Fatalf("suggested switch %+v", o.Switches)
	}
	// The spouse sees the shared letter and the household suggestion too.
	if lb := f.overview(t, b); len(lb.Letters) != 1 || len(lb.Switches) != 1 {
		t.Errorf("spouse letters %d switches %d", len(lb.Letters), len(lb.Switches))
	}
	// Apply: a new basic-supply contract; the old one ends the day before; the price step, the evidence link.
	basicLetter, err := f.svc.ApplyLetter(ctx, a, lv.ID, fieldsOf(lv.Diffs), TargetNew)
	if err != nil {
		t.Fatal(err)
	}
	if basicLetter.Status != LetterApplied || basicLetter.ContractID == nil {
		t.Fatalf("applied %+v", basicLetter)
	}
	o = f.overview(t, a)
	var basic, oldV View
	for _, v := range o.Contracts {
		switch v.ID {
		case old.ID:
			oldV = v
		case *basicLetter.ContractID:
			basic = v
		}
	}
	if basic.SupplyType != SupplyBasic || basic.Origin != OriginLetter || basic.Visibility != scope.Household ||
		!basic.SupplyFrom.Equal(day("2027-04-01")) || !basic.Notice.Anytime || basic.MeterID != old.MeterID ||
		len(basic.Prices) != 1 || !basic.Prices[0].UnitPriceCt.Equal(decimal.NewFromInt(40)) || basic.Status != StatusActive {
		t.Fatalf("basic contract %+v", basic.Contract)
	}
	if oldV.SupplyTo == nil || !oldV.SupplyTo.Equal(day("2027-03-31")) || oldV.Status != StatusEnded {
		t.Fatalf("old contract end %v %s", oldV.SupplyTo, oldV.Status)
	}
	if sw := o.Switches[0]; sw.ViaID == nil || *sw.ViaID != basic.ID || sw.State != SwitchInBasicSupply {
		t.Fatalf("switch after the basic letter %+v %s", sw.Switch, sw.State)
	}
	var links int
	_ = f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM evidence_links WHERE from_kind = 'document' AND from_id = $1
			AND to_kind = 'utility_contract' AND to_id = $2`, welcome, basic.ID).Scan(&links)
	})
	if links != 1 {
		t.Errorf("evidence links %d", links)
	}
	// Overlap: a second contract on the meter inside the old one's period is refused.
	if _, err := f.svc.Create(ctx, a, Input{Kind: KindElectricity, Provider: "Doppelt", MeterID: &old.MeterID,
		SupplyFrom: ptr(day("2027-03-01")), SupplyTo: ptr(day("2027-03-20"))}); !errors.Is(err, ErrOverlap) {
		t.Errorf("overlap: %v", err)
	}
	// The suggestion confirmed, the run: the Grundversorgung alert and the reading at its start.
	if _, err := f.svc.ConfirmSwitch(ctx, a, o.Switches[0].ID); err != nil {
		t.Fatal(err)
	}
	f.run(t, a)
	open := f.tasks.open(a)
	if _, ok := open["utilities.basic_supply:"+basic.ID.String()]; !ok {
		t.Errorf("no Grundversorgung alert: %v", keysOf(open))
	}
	if _, ok := open["utilities.reading:"+old.MeterID.String()+":2027-04-01"]; !ok {
		t.Errorf("no reading at the basic start: %v", keysOf(open))
	}
	if len(f.tasks.open(b)) != 0 {
		t.Errorf("the spouse got to-dos %v", keysOf(f.tasks.open(b)))
	}

	// The portal confirmation arrives as A's private scan: a private new contract, the switch's to.
	conf := f.doc(t, a, scope.Private, "portal_confirmation")
	f.read(t, a, conf)
	lv = f.letterOf(t, a, conf)
	if lv.Visibility != scope.Private || !lv.NewContract {
		t.Fatalf("confirmation letter %+v", lv.Letter)
	}
	if lb := f.overview(t, b); len(lb.Letters) != 0 {
		t.Errorf("the spouse sees a private letter")
	}
	nl, err := f.svc.ApplyLetter(ctx, a, lv.ID, fieldsOf(lv.Diffs), TargetNew)
	if err != nil {
		t.Fatal(err)
	}
	o = f.overview(t, a)
	var nu View
	for _, v := range o.Contracts {
		if v.ID == *nl.ContractID {
			nu = v
		}
	}
	if nu.Visibility != scope.Private || nu.MinTermUntil == nil || !nu.MinTermUntil.Equal(day("2028-11-04")) || nu.ConfirmedOn == nil ||
		nu.Bonus.Amount == nil || nu.GuaranteeUntil == nil || !nu.GuaranteeUntil.Equal(day("2029-05-04")) || nu.Status != StatusConfirmed {
		t.Fatalf("new contract %+v", nu.Contract)
	}
	sw := o.Switches[0]
	if sw.ToID == nil || *sw.ToID != nu.ID || sw.Visibility != scope.Private || sw.State != SwitchConfirmed {
		t.Fatalf("switch with the new contract %+v %s", sw.Switch, sw.State)
	}
	if lb := f.overview(t, b); len(lb.Switches) != 0 {
		t.Error("the spouse sees a switch with a private contract")
	}
	f.run(t, a)
	open = f.tasks.open(a)
	if _, ok := open["utilities.basic_supply:"+basic.ID.String()]; ok {
		t.Error("the Grundversorgung alert stays after a confirmed switch")
	}
	// A's own bookings: an Abschlag to the old supplier after its end alerts; one in March does not.
	late := uuid.New()
	f.bk.bs = []finport.Booking{
		{ID: uuid.New(), OwnerID: a.UserID, BookingDate: day("2027-03-15"), Amount: decimal.NewFromInt(-90), Currency: "EUR", Name: "Stromdiscount Beispiel GmbH"},
		{ID: late, OwnerID: a.UserID, BookingDate: day("2027-04-10"), Amount: decimal.NewFromInt(-90), Currency: "EUR", Name: "Stromdiscount Beispiel GmbH"},
	}
	f.run(t, a)
	open = f.tasks.open(a)
	if _, ok := open["utilities.debit_after_end:"+old.ID.String()+":"+late.String()]; !ok {
		t.Errorf("no debit-after-end alert: %v", keysOf(open))
	}
	// The old supplier's final bill: the refund (+120 €) becomes a proposed receivable; its reading is added.
	bill := f.doc(t, a, scope.Household, "final_bill_refund")
	f.read(t, a, bill)
	lv = f.letterOf(t, a, bill)
	if lv.ContractID == nil || *lv.ContractID != old.ID || !lv.Conflict {
		t.Fatalf("bill letter %+v", lv.Letter)
	}
	if _, err := f.svc.ApplyLetter(ctx, a, lv.ID, []string{FieldFinalBill}, ""); err != nil {
		t.Fatal(err)
	}
	f.run(t, a)
	r, ok := f.recv.proposed["utilities.refund:"+old.ID.String()]
	if !ok || r.Kind != recvport.KindRefund || !r.Amount.Equal(decimal.NewFromInt(120)) || !r.ExpectedBy.Equal(day("2027-05-15")) ||
		!r.ClaimDeadline.Equal(day("2030-12-31")) || r.Reference != "4000001" {
		t.Errorf("refund receivable %+v", r)
	}
	if _, ok := f.recv.proposed["utilities.bonus:"+nu.ID.String()]; !ok {
		t.Error("no bonus receivable for the new contract")
	}
	// A bill's reading went in on its own (additive, supplier estimate).
	o = f.overview(t, a)
	found := false
	for _, m := range o.Meters {
		for _, rd := range m.Readings {
			if rd.ReadOn.Equal(day("2027-03-31")) && rd.Source == SourceLetter && rd.Kind == ReadingSupplierEstimate {
				found = true
			}
		}
	}
	if !found {
		t.Error("the bill's reading was not added")
	}
	// The scan picks the meter (two contracts on it no longer compete) and the contract supplying today.
	f.ex.answer = `{"readable": true, "value": "11000", "meter_number": "ZN-0000 123456", "unit": "kWh"}`
	res, err := f.svc.Scan(ctx, a, "image/jpeg", append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, make([]byte, 64)...))
	if err != nil {
		t.Fatal(err)
	}
	if res.MeterID == nil || *res.MeterID != old.MeterID || res.ContractID == nil || *res.ContractID != basic.ID {
		t.Errorf("scan %+v", res)
	}
	// A not-energy document costs no LLM call.
	calls := f.ex.letterCalls
	other := f.doc(t, a, scope.Private, "not_energy")
	if out := f.read(t, a, other); out != ReadSkipped || f.ex.letterCalls != calls {
		t.Errorf("not energy %s", out)
	}
	// An email letter is never household (§9.11).
	err = f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO utility_letters (owner_id, household_id, visibility, source, email_id, text_sha256, task)
			VALUES ($1, $2, 'household', 'email', gen_random_uuid(), repeat('a', 64), 'energy_letter.v1')`, a.UserID, a.HouseholdID)
		return err
	})
	if err == nil {
		t.Error("a household mail letter was stored")
	}
	// Unsharing the welcome scan takes its letter private (DocumentDerived).
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		return DocumentDerived{}.SetSubjectVisibility(ctx, tx, "document", welcome, scope.Private)
	}); err != nil {
		t.Fatal(err)
	}
	var vis string
	_ = f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT visibility FROM utility_letters WHERE document_id = $1`, welcome).Scan(&vis)
	})
	if vis != "private" {
		t.Errorf("letter visibility after unsharing %s", vis)
	}
	// The energy_status tool: numbers cut to four characters, the switch with its next step.
	st := statusOf(f.overview(t, a), EnergyStatusInput{}, true, a)
	if len(st.Meters) != 1 || st.Meters[0].NumberLast4 != "3456" || !st.Meters[0].MaLoPresent || len(st.Switches) != 1 ||
		st.Switches[0].Next == nil {
		t.Errorf("energy_status %+v", st)
	}
	for _, c := range st.Contracts {
		if c.CustomerLast4 != "" && len(c.CustomerLast4) > 4 {
			t.Errorf("customer number not cut: %s", c.CustomerLast4)
		}
	}
}

func keysOf(m map[string]tasksport.NewTask) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

// The double bonus: a contract whose «Договоры» subscription has a promo bonus gets no second receivable.
func TestDoubleBonus(t *testing.T) {
	f := newStoryFixture(t, "2027-06-01")
	ctx := context.Background()
	a := f.hh.A
	sub := uuid.New()
	c, err := f.svc.Create(ctx, a, Input{Kind: KindElectricity, Provider: "Neustrom AG", MeterNumber: "ZN-0000999999",
		SupplyFrom: ptr(day("2027-05-05")), SubscriptionID: &sub, Bonus: Bonus{Amount: dec("100"), ConditionMonths: ptr(12)}})
	if err != nil {
		t.Fatal(err)
	}
	f.promos.promos = []subsport.BonusPromo{{PromoID: uuid.New(), SubscriptionID: sub, Amount: decimal.NewFromInt(100)}}
	f.run(t, a)
	if _, ok := f.recv.proposed["utilities.bonus:"+c.ID.String()]; ok {
		t.Error("a second bonus receivable was proposed")
	}
	f.promos.promos = nil
	f.run(t, a)
	if _, ok := f.recv.proposed["utilities.bonus:"+c.ID.String()]; !ok {
		t.Error("no bonus receivable without a promo")
	}
}
