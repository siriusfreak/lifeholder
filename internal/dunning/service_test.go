package dunning

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

type recordingInserter struct {
	mu   sync.Mutex
	args []river.JobArgs
}

func (r *recordingInserter) InsertTx(_ context.Context, _ pgx.Tx, args river.JobArgs, _ *river.InsertOpts) (*rivertype.JobInsertResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.args = append(r.args, args)
	return &rivertype.JobInsertResult{Job: &rivertype.JobRow{}}, nil
}

func (r *recordingInserter) InsertManyTx(_ context.Context, _ pgx.Tx, params []river.InsertManyParams) ([]*rivertype.JobInsertResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*rivertype.JobInsertResult, len(params))
	for i, p := range params {
		r.args = append(r.args, p.Args)
		out[i] = &rivertype.JobInsertResult{Job: &rivertype.JobRow{}}
	}
	return out, nil
}

func (r *recordingInserter) checks() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, a := range r.args {
		if _, ok := a.(CheckArgs); ok {
			n++
		}
	}
	return n
}

// taskFor finds a letter's to-do among the open ones (its key carries a sequence number).
func taskFor(open map[string]tasksport.NewTask, id uuid.UUID) (tasksport.NewTask, bool) {
	for k, t := range open {
		if strings.HasPrefix(k, "dunning.letter:"+id.String()+":") {
			return t, true
		}
	}
	return tasksport.NewTask{}, false
}

// fakeTasks dedupes by key per owner like the tasks module (a closed key is never reopened).
type fakeTasks struct {
	mu     sync.Mutex
	tasks  map[string]tasksport.NewTask
	closed map[string]bool
}

func (f *fakeTasks) CreateTask(_ context.Context, s scope.Scope, t tasksport.NewTask) (uuid.UUID, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := s.UserID.String() + "|" + t.DedupeKey
	if _, ok := f.tasks[k]; ok {
		return uuid.New(), false, nil
	}
	f.tasks[k] = t
	return uuid.New(), true, nil
}

func (f *fakeTasks) CloseTask(_ context.Context, s scope.Scope, key string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := s.UserID.String() + "|" + key
	if _, ok := f.tasks[k]; ok && !f.closed[k] {
		f.closed[k] = true
		return true, nil
	}
	return false, nil
}

func (f *fakeTasks) open(s scope.Scope) map[string]tasksport.NewTask {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]tasksport.NewTask{}
	for k, t := range f.tasks {
		if strings.HasPrefix(k, s.UserID.String()+"|") && !f.closed[k] {
			out[t.DedupeKey] = t
		}
	}
	return out
}

// fakeSources serves each member's own documents, mails, invoices and bookings.
type fakeSources struct {
	mu        sync.Mutex
	docs      map[uuid.UUID][]SourceText
	mails     map[uuid.UUID][]SourceText
	invoices  map[uuid.UUID][]Invoice
	bookings  map[uuid.UUID][]finport.Booking
	contracts []Contract
	docsErr   error
}

func newSources() *fakeSources {
	return &fakeSources{docs: map[uuid.UUID][]SourceText{}, mails: map[uuid.UUID][]SourceText{},
		invoices: map[uuid.UUID][]Invoice{}, bookings: map[uuid.UUID][]finport.Booking{}}
}

func (f *fakeSources) DunningDocuments(_ context.Context, s scope.Scope) ([]SourceText, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.docs[s.UserID]), f.docsErr
}

func (f *fakeSources) DunningMails(_ context.Context, s scope.Scope, _ time.Time) ([]SourceText, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.mails[s.UserID]), nil
}

func (f *fakeSources) Invoices(_ context.Context, s scope.Scope) ([]Invoice, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.invoices[s.UserID]), nil
}

func (f *fakeSources) Contracts(context.Context, scope.Scope) ([]Contract, error) {
	return f.contracts, nil
}

func (f *fakeSources) Bookings(_ context.Context, s scope.Scope, fl finport.BookingFilter) ([]finport.Booking, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []finport.Booking
	for _, b := range f.bookings[s.UserID] {
		if !b.BookingDate.Before(fl.Since) {
			out = append(out, b)
		}
	}
	return out, nil
}

func (f *fakeSources) BookingAccounts(context.Context, scope.Scope) ([]finport.AccountRef, error) {
	return nil, nil
}

type fixture struct {
	db    *dbtest.DB
	hh    dbtest.Household
	jobs  *recordingInserter
	tasks *fakeTasks
	src   *fakeSources
	clock *clock.Fake
	svc   *Service
}

func newFixture(t *testing.T, now time.Time) *fixture {
	t.Helper()
	d := dbtest.New(t)
	f := &fixture{db: d, hh: d.SeedHousehold(t), jobs: &recordingInserter{},
		tasks: &fakeTasks{tasks: map[string]tasksport.NewTask{}, closed: map[string]bool{}}, src: newSources(),
		clock: clock.NewFake(now)}
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	m, err := New(Deps{DB: d, Publisher: events.NewOutbox(catalog, f.jobs, f.clock), Jobs: f.jobs, Documents: f.src,
		Mail: f.src, Invoices: f.src, Contracts: f.src, Bookings: f.src, Tasks: f.tasks, Clock: f.clock, Location: time.UTC,
		Logger: discard, Law: regimes.Fixed(deLaw)})
	if err != nil {
		t.Fatal(err)
	}
	f.svc = m.Service()
	return f
}

func (f *fixture) check(t *testing.T, s scope.Scope) CheckResult {
	t.Helper()
	res, err := f.svc.Check(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func (f *fixture) list(t *testing.T, s scope.Scope, group string) List {
	t.Helper()
	l, err := f.svc.List(context.Background(), s, group)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func at(d string) time.Time { return day(d).Add(9 * time.Hour) }

// TestInkassoAlreadyPaid is the acceptance case: an Inkasso letter scanned into the owner's
// documents is found, linked to the original invoice and the payment the receipt matching made for
// it, flagged «paid already» with the payment shown; the owner gets one private to-do, the reply
// «bereits bezahlt» names the payment, and the spouse sees nothing of it.
func TestInkassoAlreadyPaid(t *testing.T) {
	f := newFixture(t, at("2026-11-21"))
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	docID := uuid.New()
	f.src.docs[a.UserID] = []SourceText{{ID: docID, Subject: "Zahlungsaufforderung", Text: inkassoText, Issuer: "Musterinkasso GmbH",
		Received: dp("2026-11-05")}}
	invID := uuid.New()
	f.src.invoices[a.UserID] = []Invoice{{Kind: InvoiceDocument, ID: invID, Title: "Rechnung März", Issuer: "Fernsprech Nordwest GmbH",
		Date: dp("2023-03-15"), Total: dec("89.90"), Refs: []string{"4711-2023-99"}}}
	paid := finport.Booking{ID: uuid.New(), OwnerID: a.UserID, BookingDate: day("2023-03-28"), Amount: dec("-89.90"),
		Name: "FERNSPRECH NORDWEST", AccountName: "Girokonto", Currency: "EUR"}
	f.src.bookings[a.UserID] = []finport.Booking{paid}
	// The receipt matching linked the invoice document to the booking.
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO evidence_links (owner_id, household_id, visibility, from_kind, from_id, to_kind, to_id, role)
			VALUES ($1, $2, 'private', 'document', $3, 'transaction', $4, 'payment')`, a.UserID, a.HouseholdID, invID, paid.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	res := f.check(t, a)
	if res.Found != 1 {
		t.Fatalf("run %+v", res)
	}
	l := f.list(t, a, GroupActive)
	if len(l.Items) != 1 || l.Summary.Open != 1 || l.Summary.PaidBefore != 1 {
		t.Fatalf("list %+v", l.Summary)
	}
	v := l.Items[0]
	if v.Stage != StageInkasso || v.Source != SourceDocument || *v.SourceID != docID || v.Creditor != "Fernsprech Nordwest GmbH" ||
		v.Status != StatusOpen || v.Payment == nil || v.Payment.TxID != paid.ID || v.Payment.Account != "Girokonto" ||
		v.invoice() == nil || v.invoice().ID != invID {
		t.Fatalf("letter %+v", v)
	}
	if !slices.Contains(codes(v.Eval), FPaidBefore) || v.Eval.Replies[0] != ReplyPaid {
		t.Errorf("findings %v %v", codes(v.Eval), v.Eval.Replies)
	}
	open := f.tasks.open(a)
	task, ok := taskFor(open, v.ID)
	if len(open) != 1 || !ok || task.Visibility != scope.Private || task.Due == nil || date(*task.Due) != "2026-11-17" ||
		!strings.Contains(task.Title, "Inkasso") || !strings.Contains(task.Notes, "bereits bezahlt") {
		t.Errorf("tasks %+v", open)
	}
	r, err := f.svc.Reply(ctx, a, v.ID, ReplyInput{Kind: ReplyPaid, SenderName: "Max"})
	if err != nil || !strings.Contains(r.Body, "28.03.2023") || r.Recipient != "Musterinkasso GmbH" {
		t.Errorf("reply %+v %v", r, err)
	}
	// Idempotent.
	if res := f.check(t, a); res.Found != 0 || res.Updated != 0 || res.Linked != 0 {
		t.Errorf("rerun %+v", res)
	}
	// The spouse sees no letter, no link, no event.
	if l := f.list(t, b, GroupAll); len(l.Items) != 0 || l.Summary.Open != 0 {
		t.Errorf("spouse sees %+v", l)
	}
	if _, err := f.svc.Get(ctx, b, v.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse get %v", err)
	}
	if _, err := f.svc.SetStatus(ctx, b, v.ID, ActionResolve, nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse status %v", err)
	}
	var links, evs int
	if err := f.db.InScope(ctx, b, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM evidence_links WHERE from_kind = 'dunning_letter'`).Scan(&links); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT count(*) FROM events WHERE kind LIKE 'dunning.%'`).Scan(&evs)
	}); err != nil {
		t.Fatal(err)
	}
	if links != 0 || evs != 0 {
		t.Errorf("spouse sees %d links, %d events", links, evs)
	}

	// The owner disputes: the to-do closes, the letter leaves the active list.
	if _, err := f.svc.SetStatus(ctx, a, v.ID, ActionDispute, nil); err != nil {
		t.Fatal(err)
	}
	if len(f.tasks.open(a)) != 0 || len(f.list(t, a, GroupActive).Items) != 0 || len(f.list(t, a, GroupClosed).Items) != 1 {
		t.Errorf("after dispute %v", f.tasks.open(a))
	}
}

// TestMailCaseAndPayment: a mail Mahnung and a later Inkasso mail about the same invoice form one
// case (only the newest carries the to-do); a payment after the letter marks it paid by itself; a
// mail whose PDF attachment was read as a document is not read twice; a dismissed letter is never
// read again; a letter whose email is gone leaves.
func TestMailCaseAndPayment(t *testing.T) {
	f := newFixture(t, at("2026-10-20"))
	ctx := context.Background()
	a := f.hh.A
	m1 := SourceText{ID: uuid.New(), Subject: "1. Mahnung Rechnung RE-2026-0042", Issuer: "Shop Beispiel",
		Text: "Rechnungsdatum: 01.09.2026\nOffener Betrag: 49,99 EUR\nMahngebühr: 2,50 EUR", Received: dp("2026-10-15")}
	f.src.mails[a.UserID] = []SourceText{m1}
	f.check(t, a)
	l := f.list(t, a, GroupActive)
	if len(l.Items) != 1 || l.Items[0].Source != SourceMail || !slices.Contains(codes(l.Items[0].Eval), FDunningFeeFirst) {
		t.Fatalf("first %+v", l.Items)
	}
	first := l.Items[0]
	if _, ok := taskFor(f.tasks.open(a), first.ID); !ok {
		t.Fatal("no to-do for the first letter")
	}

	f.clock.Set(at("2026-11-10"))
	m2 := SourceText{ID: uuid.New(), Subject: "Inkasso: Rechnung RE-2026-0042", Issuer: "Musterinkasso GmbH",
		Text: "Im Auftrag von Shop Beispiel\nHauptforderung 49,99 €\nInkassokosten 60,00 €\nGesamtforderung 109,99 €", Received: dp("2026-11-08")}
	attached := SourceText{ID: uuid.New(), Subject: "Ihre Mahnung als PDF", Issuer: "Shop Beispiel", Text: "2. Mahnung\nOffener Betrag 49,99 EUR",
		Received: dp("2026-11-08"), DocumentIDs: []uuid.UUID{uuid.New()}}
	f.src.docs[a.UserID] = []SourceText{{ID: attached.DocumentIDs[0], Subject: "2. Mahnung", Text: "2. Mahnung\nRechnung RE-2026-0042\nOffener Betrag 49,99 EUR",
		Issuer: "Shop Beispiel", Received: dp("2026-11-08")}}
	f.src.mails[a.UserID] = []SourceText{m1, m2, attached}
	f.check(t, a)
	l = f.list(t, a, GroupAll)
	if len(l.Items) != 3 {
		t.Fatalf("three letters expected, got %d", len(l.Items))
	}
	var ink View
	for _, v := range l.Items {
		if v.Source == SourceMail && v.SourceID != nil && *v.SourceID == attached.ID {
			t.Error("the mail of a PDF read as a document was read as well")
		}
		if v.Stage == StageInkasso {
			ink = v
		}
	}
	if ink.CaseID != first.ID || ink.CaseSize != 3 || !ink.Latest || !slices.Contains(codes(ink.Eval), FCollectionOverMax) {
		t.Errorf("inkasso %+v %v", ink.CaseID, codes(ink.Eval))
	}
	open := f.tasks.open(a)
	if _, ok := taskFor(open, ink.ID); !ok || len(open) != 1 {
		t.Errorf("to-dos %v", open)
	}
	if l.Summary.Open != 1 || !l.Summary.OpenTotal.Equal(dec("109.99")) {
		t.Errorf("summary %+v", l.Summary)
	}

	// The owner pays the Inkasso after the letter: paid by itself, the to-do closes.
	f.src.bookings[a.UserID] = []finport.Booking{{ID: uuid.New(), OwnerID: a.UserID, BookingDate: day("2026-11-12"),
		Amount: dec("-109.99"), Name: "Musterinkasso GmbH", Currency: "EUR"}}
	f.clock.Set(at("2026-11-13"))
	res := f.check(t, a)
	got, _ := f.svc.Get(ctx, a, ink.ID)
	// The whole case is paid: the Inkasso letter and the two Mahnungen before it.
	if res.Paid != 3 || got.Status != StatusPaid || !got.StatusAuto || got.StatusOn == nil || date(*got.StatusOn) != "2026-11-12" {
		t.Errorf("paid %+v %+v", res, got.Letter)
	}
	if _, ok := taskFor(f.tasks.open(a), ink.ID); ok {
		t.Error("to-do still open after the payment")
	}
	// The booking vanishes (a reversed import): the run's own «paid» is undone.
	f.src.bookings[a.UserID] = nil
	f.check(t, a)
	if got, _ := f.svc.Get(ctx, a, ink.ID); got.Status != StatusOpen || got.Payment != nil {
		t.Errorf("reopened %+v", got.Letter)
	}

	// Dismiss the attachment's letter: a tombstone, never read again.
	var docLetter View
	for _, v := range f.list(t, a, GroupAll).Items {
		if v.Source == SourceDocument {
			docLetter = v
		}
	}
	if err := f.svc.Delete(ctx, a, docLetter.ID); err != nil {
		t.Fatal(err)
	}
	f.check(t, a)
	if got, _ := f.svc.Get(ctx, a, docLetter.ID); got.Status != StatusDismissed {
		t.Errorf("tombstone %+v", got.Letter)
	}
	// The first mail is deleted from the mailbox (or the account disconnected): its letter goes.
	f.src.mails[a.UserID] = []SourceText{m2, attached}
	if res := f.check(t, a); res.Removed != 1 {
		t.Errorf("removed %+v", res)
	}
	if _, err := f.svc.Get(ctx, a, first.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("first still there: %v", err)
	}
	// A failing documents source never removes the document letters.
	f.src.docsErr = errors.New("down")
	if res := f.check(t, a); res.Removed != 0 {
		t.Errorf("removed on a failing source %+v", res)
	}
}

// TestManualAndCourt: a Mahnbescheid typed by hand gets the Widerspruch to-do due two weeks after
// service; corrections stick (facts_manual); the owner picks the payment; reopen and dismiss.
func TestManualAndCourt(t *testing.T) {
	f := newFixture(t, at("2026-11-21"))
	ctx := context.Background()
	a := f.hh.A
	in := Input{Stage: StageCourtOrder, Creditor: "Shop Beispiel", Collector: "Amtsgericht Hagen", Reference: "26-1234567-0-1",
		LetterDate: dp("2026-11-18"), ReceivedOn: dp("2026-11-20"), ClaimDate: dp("2022-06-01"), Principal: decp("300"),
		Total: decp("380.50")}
	v, err := f.svc.Create(ctx, a, in)
	if err != nil {
		t.Fatal(err)
	}
	if v.Source != SourceManual || !v.FactsManual || v.Eval.DeadlineKind != "widerspruch" || date(*v.Eval.Deadline) != "2026-12-04" ||
		!slices.Contains(codes(v.Eval), FTimeBarred) || f.jobs.checks() == 0 {
		t.Fatalf("created %+v %v", v.Letter, codes(v.Eval))
	}
	f.check(t, a)
	task, ok := taskFor(f.tasks.open(a), v.ID)
	if !ok || !strings.Contains(task.Title, "Widerspruch до 04.12.2026") || date(*task.Due) != "2026-12-04" {
		t.Errorf("task %+v", task)
	}
	r, err := f.svc.Reply(ctx, a, v.ID, ReplyInput{Kind: ReplyTimeBarred})
	if err != nil || !strings.Contains(r.Subject, "Widerspruch gegen den Mahnbescheid") || !strings.Contains(r.Body, "31.12.2025") {
		t.Errorf("reply %+v %v", r, err)
	}
	if _, err := f.svc.Create(ctx, a, Input{Stage: "court"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad stage %v", err)
	}
	if _, err := f.svc.Create(ctx, a, Input{Stage: StageMahnung, IBAN: "nope"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad iban %v", err)
	}

	// The owner picks the payment from the candidates.
	pay := finport.Booking{ID: uuid.New(), OwnerID: a.UserID, BookingDate: day("2022-06-20"), Amount: dec("-300"), Name: "Shop Beispiel",
		Currency: "EUR"}
	f.src.bookings[a.UserID] = []finport.Booking{pay, {ID: uuid.New(), BookingDate: day("2022-06-20"), Amount: dec("12"), Name: "Gutschrift"}}
	cands, err := f.svc.PaymentCandidates(ctx, a, v.ID)
	if err != nil || len(cands) != 1 || cands[0].ID != pay.ID {
		t.Fatalf("candidates %+v %v", cands, err)
	}
	got, err := f.svc.SetPayment(ctx, a, v.ID, &pay.ID)
	if err != nil || got.Payment == nil || got.Payment.TxID != pay.ID || !slices.Contains(codes(got.Eval), FPaidBefore) {
		t.Fatalf("set payment %+v %v", got.Payment, err)
	}
	f.check(t, a)
	if got, _ := f.svc.Get(ctx, a, v.ID); got.Payment == nil || got.Payment.TxID != pay.ID {
		t.Error("the run dropped the manual payment")
	}
	if got, _ := f.svc.SetPayment(ctx, a, v.ID, nil); got.Payment != nil {
		t.Error("payment not cleared")
	}
	bad := uuid.New()
	if _, err := f.svc.SetPayment(ctx, a, v.ID, &bad); !errors.Is(err, ErrInvalid) {
		t.Errorf("unknown booking %v", err)
	}

	// Resolve, reopen (a new to-do), delete the manual row.
	if got, err := f.svc.SetStatus(ctx, a, v.ID, ActionResolve, dp("2026-11-22")); err != nil || got.Status != StatusResolved ||
		date(*got.StatusOn) != "2026-11-22" {
		t.Errorf("resolve %+v %v", got.Letter, err)
	}
	if got, _ := f.svc.SetStatus(ctx, a, v.ID, ActionReopen, nil); got.Status != StatusOpen || got.StatusOn != nil {
		t.Errorf("reopen %+v", got.Letter)
	}
	if _, err := f.svc.SetStatus(ctx, a, v.ID, "send", nil); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad action %v", err)
	}
	if err := f.svc.Delete(ctx, a, v.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Get(ctx, a, v.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("deleted %v", err)
	}
}

// TestFactsManualSurviveRun: a corrected letter read from a document keeps the owner's figures.
func TestFactsManualSurviveRun(t *testing.T) {
	f := newFixture(t, at("2026-11-21"))
	ctx := context.Background()
	a := f.hh.A
	f.src.docs[a.UserID] = []SourceText{{ID: uuid.New(), Subject: "Mahnung", Text: "Mahnung\nRechnungsbetrag 10,00 €", Issuer: "Laden"}}
	f.check(t, a)
	v := f.list(t, a, GroupActive).Items[0]
	in := Input{Stage: StageMahnung, Level: 2, Creditor: "Laden GmbH", Principal: decp("100"), DunningFees: decp("1.5")}
	if _, err := f.svc.Update(ctx, a, v.ID, in); err != nil {
		t.Fatal(err)
	}
	f.check(t, a)
	got, _ := f.svc.Get(ctx, a, v.ID)
	if !got.FactsManual || got.Level != 2 || got.Creditor != "Laden GmbH" || !got.Principal.Equal(dec("100")) {
		t.Errorf("manual facts lost %+v", got.Letter)
	}
}

func TestIsolation(t *testing.T) {
	d := dbtest.New(t)
	dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
		var id uuid.UUID
		err := tx.QueryRow(ctx, `INSERT INTO dunning_letters (owner_id, household_id, visibility, source, stage)
			VALUES ($1, $2, $3, 'manual', 'mahnung') RETURNING id`, s.UserID, s.HouseholdID, string(v)).Scan(&id)
		return id, err
	}, func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
		var n int
		err := tx.QueryRow(ctx, `SELECT count(*) FROM dunning_letters WHERE id = $1`, id).Scan(&n)
		return n > 0, err
	}, dbtest.PrivateOnly())
}

func TestHTTP(t *testing.T) {
	f := newFixture(t, at("2026-11-21"))
	mux := http.NewServeMux()
	Mount(mux, httpx.Chain{}, NewServer(f.svc), discard)
	do := func(s scope.Scope, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(scope.With(req.Context(), s))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	a, b := f.hh.A, f.hh.B
	rec := do(a, http.MethodPost, "/api/dunning", `{"stage":"inkasso","collector":"Musterinkasso GmbH","letter_date":"2026-11-03",
		"principal":"40.00","collection_fees":"70.00","dunning_fees":"5.00"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create %d %s", rec.Code, rec.Body)
	}
	var created struct {
		ID       string `json:"id"`
		Findings []struct {
			Code    string `json:"code"`
			Sources []struct {
				URL string `json:"url"`
			} `json:"sources"`
		} `json:"findings"`
		Fees *struct {
			MaxGross string `json:"max_gross"`
		} `json:"fees"`
		Replies []string `json:"replies"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	var cs []string
	for _, x := range created.Findings {
		cs = append(cs, x.Code)
		if len(x.Sources) == 0 || !strings.HasPrefix(x.Sources[0].URL, "https://") {
			t.Errorf("finding %s without a source", x.Code)
		}
	}
	if !slices.Contains(cs, FCollectionOverMax) || created.Fees == nil || created.Fees.MaxGross == "" || created.Replies[0] != ReplyFees {
		t.Errorf("created %s", rec.Body)
	}
	if rec := do(a, http.MethodGet, "/api/dunning?status=all", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), created.ID) {
		t.Errorf("list %d %s", rec.Code, rec.Body)
	}
	if rec := do(b, http.MethodGet, "/api/dunning/"+created.ID, ""); rec.Code != http.StatusNotFound {
		t.Errorf("spouse get %d", rec.Code)
	}
	rec = do(a, http.MethodPost, "/api/dunning/"+created.ID+"/reply", `{"kind":"fees","sender_name":"Max"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "13e") {
		t.Errorf("reply %d %s", rec.Code, rec.Body)
	}
	if rec := do(a, http.MethodPost, "/api/dunning/"+created.ID+"/reply", `{"kind":"email"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("bad reply kind %d", rec.Code)
	}
	if rec := do(a, http.MethodPost, "/api/dunning/"+created.ID+"/status", `{"action":"paid","on":"2026-11-20"}`); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), `"status":"paid"`) {
		t.Errorf("status %d %s", rec.Code, rec.Body)
	}
	if rec := do(a, http.MethodGet, "/api/dunning/"+created.ID+"/payment-candidates", ""); rec.Code != http.StatusOK {
		t.Errorf("candidates %d %s", rec.Code, rec.Body)
	}
	if rec := do(a, http.MethodPost, "/api/dunning/check", ""); rec.Code != http.StatusAccepted {
		t.Errorf("check %d", rec.Code)
	}
	if rec := do(a, http.MethodDelete, "/api/dunning/"+created.ID, ""); rec.Code != http.StatusNoContent {
		t.Errorf("delete %d", rec.Code)
	}
}

type nopPublisher struct{}

func (nopPublisher) Publish(context.Context, pgx.Tx, events.Event) error { return nil }

type nopDB struct{ calls int }

func (d *nopDB) InScope(_ context.Context, _ scope.Scope, fn func(pgx.Tx) error) error {
	d.calls++
	return fn(nil)
}

func (*nopDB) AsSystem(context.Context, string, func(pgx.Tx) error) error { return errors.New("no db") }

func TestModuleWiring(t *testing.T) {
	if _, err := New(Deps{}); err == nil {
		t.Fatal("missing deps accepted")
	}
	m, err := New(Deps{DB: &nopDB{}, Publisher: nopPublisher{}, Jobs: &recordingInserter{}, Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	set, err := module.NewSet(m)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := set.EventCatalog(); err != nil {
		t.Fatal(err)
	}
	if err := set.RegisterJobs(jobs.NewCollector()); err != nil {
		t.Fatal(err)
	}
	db := &nopDB{}
	ins := &recordingInserter{}
	h := &EventHandler{db: db, ins: ins, now: time.Now}
	owner := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	for _, kind := range []string{"document.extracted", "mail.email_classified", "finance.transaction_imported", "calendar.synced"} {
		if err := h.HandleEvent(context.Background(), events.Event{Kind: kind, OwnerID: owner.UserID, HouseholdID: owner.HouseholdID}); err != nil {
			t.Fatal(err)
		}
	}
	if ins.checks() != 3 || db.calls != 3 || h.Name() != "dunning" {
		t.Errorf("queued %d runs in %d scopes", ins.checks(), db.calls)
	}
}

func inputOf(l Letter) Input {
	return Input{Stage: l.Stage, Level: l.Level, Title: l.Title, Creditor: l.Creditor, Collector: l.Collector,
		Reference: l.Reference, InvoiceRefs: l.InvoiceRefs, CustomerRefs: l.CustomerRefs, IBAN: l.IBAN, LetterDate: l.LetterDate,
		ReceivedOn: l.ReceivedOn, ClaimDate: l.ClaimDate, DueDate: l.DueDate, PayBy: l.PayBy, Principal: l.Principal,
		Interest: l.Interest, InterestRate: l.InterestRate, DunningFees: l.DunningFees, CollectionFees: l.CollectionFees,
		OtherFees: l.OtherFees, Total: l.Total, FlatFee40: l.FlatFee40, PublicLaw: l.PublicLaw, Note: l.Note}
}

// TestCourtDeadlineAfterEdit: correcting a scanned Vollstreckungsbescheid's creditor keeps the
// Einspruch deadline on the order's date (the form sends the scan's filing day back unchanged); a
// service day the owner types moves it, and the to-do follows the deadline. Reopening a handled
// letter gives it a to-do again.
func TestCourtDeadlineAfterEdit(t *testing.T) {
	f := newFixture(t, at("2026-11-21"))
	ctx := context.Background()
	a := f.hh.A
	f.src.docs[a.UserID] = []SourceText{{ID: uuid.New(), Subject: "Vollstreckungsbescheid", Issuer: "Amtsgericht Hagen",
		Text: "Amtsgericht Hagen - Zentrales Mahngericht\nVollstreckungsbescheid\nAntragsgegner: Max Muster\n" +
			"Antragsteller: Shop Beispiel GmbH\nHauptforderung 300,00 €",
		Date: dp("2026-11-02"), Received: dp("2026-11-16")}}
	f.check(t, a)
	items := f.list(t, a, GroupActive).Items
	if len(items) != 1 || items[0].Stage != StageEnforcementOrder || date(*items[0].Eval.Deadline) != "2026-11-16" {
		t.Fatalf("read %+v", items)
	}
	v := items[0]
	in := inputOf(v.Letter)
	in.Creditor = "Shop Beispiel GmbH"
	got, err := f.svc.Update(ctx, a, v.ID, in)
	if err != nil || got.ReceivedManual || date(*got.Eval.Deadline) != "2026-11-16" {
		t.Fatalf("after an edit %v %+v", err, got.Eval.Deadline)
	}
	f.check(t, a)
	task, ok := taskFor(f.tasks.open(a), v.ID)
	if !ok || date(*task.Due) != "2026-11-16" {
		t.Fatalf("task %+v", task)
	}
	in.ReceivedOn = dp("2026-11-05") // the date on the yellow envelope
	if got, _ = f.svc.Update(ctx, a, v.ID, in); !got.ReceivedManual || date(*got.Eval.Deadline) != "2026-11-19" {
		t.Fatalf("service day typed %+v", got.Eval.Deadline)
	}
	f.check(t, a)
	open := f.tasks.open(a)
	if task, ok := taskFor(open, v.ID); !ok || date(*task.Due) != "2026-11-19" || len(open) != 1 {
		t.Errorf("the to-do did not follow the deadline %v", open)
	}
	if _, err := f.svc.SetStatus(ctx, a, v.ID, ActionDispute, nil); err != nil {
		t.Fatal(err)
	}
	if len(f.tasks.open(a)) != 0 {
		t.Errorf("open after dispute %v", f.tasks.open(a))
	}
	if _, err := f.svc.SetStatus(ctx, a, v.ID, ActionReopen, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := taskFor(f.tasks.open(a), v.ID); !ok {
		t.Error("no to-do after reopening")
	}
}

// TestNextBillNotPayment: next month's bill of the same amount to the creditor is shown as a
// possible payment but never closes the Mahnung by itself.
func TestNextBillNotPayment(t *testing.T) {
	f := newFixture(t, at("2026-04-10"))
	a := f.hh.A
	f.src.docs[a.UserID] = []SourceText{{ID: uuid.New(), Subject: "1. Mahnung", Issuer: "Vodafone GmbH",
		Text: "1. Mahnung\nRechnung vom 01.02.2026\nOffener Betrag 39,99 €", Date: dp("2026-03-15")}}
	f.src.bookings[a.UserID] = []finport.Booking{{ID: uuid.New(), OwnerID: a.UserID, BookingDate: day("2026-04-01"),
		Amount: dec("-39.99"), Name: "Vodafone GmbH", Currency: "EUR"}}
	f.check(t, a)
	items := f.list(t, a, GroupAll).Items
	if len(items) != 1 || items[0].Status != StatusOpen || items[0].StatusAuto {
		t.Fatalf("auto-paid by a same-amount bill %+v", items)
	}
	if _, ok := taskFor(f.tasks.open(a), items[0].ID); !ok {
		t.Error("to-do closed")
	}
}

// The first run reads three years of mail: a letter whose deadline passed long ago opens no to-do (no
// wave of overdue pushes on deploy) and is archived when quiet for a year; a recent one gets one.
func TestBackfillOpensNoStaleTodos(t *testing.T) {
	f := newFixture(t, at("2026-11-20"))
	a := f.hh.A
	old := SourceText{ID: uuid.New(), Subject: "1. Mahnung Rechnung RE-2024-0007", Issuer: "Altshop GmbH",
		Text: "Rechnungsdatum: 01.02.2024\nOffener Betrag: 19,99 EUR", Received: dp("2024-03-01")}
	fresh := SourceText{ID: uuid.New(), Subject: "1. Mahnung Rechnung RE-2026-0099", Issuer: "Neushop GmbH",
		Text: "Rechnungsdatum: 01.10.2026\nOffener Betrag: 29,99 EUR", Received: dp("2026-11-15")}
	f.src.mails[a.UserID] = []SourceText{old, fresh}
	f.check(t, a)
	// The 2024 letter nobody followed up is archived (12 months quiet); the recent one is open.
	l := f.list(t, a, GroupActive)
	st := f.list(t, a, GroupStale)
	if len(l.Items) != 1 || len(st.Items) != 1 || st.Items[0].StaleReason != StaleQuiet || l.Summary.Stale != 1 {
		t.Fatalf("open %d, stale %d", len(l.Items), len(st.Items))
	}
	for _, v := range append(l.Items, st.Items...) {
		_, has := taskFor(f.tasks.open(a), v.ID)
		if v.Creditor == "Altshop GmbH" && has {
			t.Error("a to-do for a letter whose deadline passed in 2024")
		}
		if v.Creditor == "Neushop GmbH" && !has {
			t.Error("no to-do for the recent letter")
		}
	}
}

// TestStaleAndReminderDebit (database): a streaming service's amountless payment reminder is paid
// by the debit that follows it; a Mahnung nobody wrote about again for a year is archived (its
// to-do closes, it leaves the active list for «stale»); the owner reopens it (kept open by later
// runs), archives it by hand, and the HTTP list serves the stale group with the reason, the
// payment's basis and the case timeline; the spouse sees none of it.
func TestStaleAndReminderDebit(t *testing.T) {
	f := newFixture(t, at("2026-08-20"))
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	reminder := SourceText{ID: uuid.New(), Subject: "Payment reminder for your invoice sd-7654321", Issuer: "donotreply@streamingdienst.de",
		Text: "Zahlungserinnerung\nRechnung SD-7654321", Received: dp("2026-07-13")}
	old := SourceText{ID: uuid.New(), Subject: "1. Mahnung Rechnung RE-2025-0101", Issuer: "Altversand GmbH",
		Text: "Rechnungsdatum: 01.06.2025\nOffener Betrag: 24,90 EUR", Received: dp("2025-07-01")}
	f.src.mails[a.UserID] = []SourceText{reminder, old}
	f.src.bookings[a.UserID] = []finport.Booking{{ID: uuid.New(), OwnerID: a.UserID, BookingDate: day("2026-07-14"),
		Amount: dec("-7.14"), Name: "PAYPAL *STREAMINGDIENST GMBH", Currency: "EUR"}}
	res := f.check(t, a)
	if res.Paid != 1 || res.Stale != 1 {
		t.Fatalf("run %+v", res)
	}
	all := f.list(t, a, GroupAll)
	var host, quiet View
	for _, v := range all.Items {
		switch v.Creditor {
		case "Altversand GmbH":
			quiet = v
		default:
			host = v
		}
	}
	if host.Status != StatusPaid || !host.StatusAuto || host.Payment == nil || host.Payment.Basis != BasisReminderDebit {
		t.Errorf("reminder %+v %+v", host.Letter, host.Payment)
	}
	if quiet.Status != StatusStale || quiet.StaleReason != StaleQuiet || !quiet.StatusAuto {
		t.Errorf("quiet %+v", quiet.Letter)
	}
	if l := f.list(t, a, GroupActive); len(l.Items) != 0 || l.Summary.Stale != 1 || l.Summary.Open != 0 {
		t.Errorf("active %+v", l.Summary)
	}
	if l := f.list(t, a, GroupClosed); len(l.Items) != 1 {
		t.Errorf("closed holds the paid reminder only: %d", len(l.Items))
	}
	if len(f.tasks.open(a)) != 0 {
		t.Errorf("to-dos %v", f.tasks.open(a))
	}

	// The owner reopens the archived letter: a to-do, and the run leaves it open.
	v, err := f.svc.SetStatus(ctx, a, quiet.ID, ActionReopen, nil)
	if err != nil || v.Status != StatusOpen || !v.KeepOpen {
		t.Fatalf("reopen %+v %v", v.Letter, err)
	}
	f.check(t, a)
	if got, _ := f.svc.Get(ctx, a, quiet.ID); got.Status != StatusOpen {
		t.Errorf("run archived a reopened letter: %s", got.Status)
	}
	// … and archives it by hand.
	if v, err := f.svc.SetStatus(ctx, a, quiet.ID, ActionArchive, nil); err != nil || v.Status != StatusStale ||
		v.StaleReason != StaleManual || v.StatusAuto || v.KeepOpen {
		t.Fatalf("archive %+v %v", v.Letter, err)
	}
	f.check(t, a)
	if got, _ := f.svc.Get(ctx, a, quiet.ID); got.Status != StatusStale || got.StaleReason != StaleManual {
		t.Errorf("manual archive undone: %s/%s", got.Status, got.StaleReason)
	}

	// The debit is reversed: the reminder opens again by itself.
	f.src.bookings[a.UserID] = nil
	if res := f.check(t, a); res.Opened != 1 {
		t.Errorf("reopen run %+v", res)
	}
	if got, _ := f.svc.Get(ctx, a, host.ID); got.Status != StatusOpen || got.Payment != nil {
		t.Errorf("reminder after reversal %+v", got.Letter)
	}

	mux := http.NewServeMux()
	Mount(mux, httpx.Chain{}, NewServer(f.svc), discard)
	get := func(s scope.Scope, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil).WithContext(scope.With(context.Background(), s))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	rec := get(a, "/api/dunning?status=stale")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"stale_reason":"manual"`) ||
		!strings.Contains(rec.Body.String(), `"case_steps":[{`) || !strings.Contains(rec.Body.String(), `"stale":1`) {
		t.Errorf("stale list %d %s", rec.Code, rec.Body)
	}
	if rec := get(b, "/api/dunning?status=stale"); !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Errorf("spouse stale list %s", rec.Body)
	}
}
