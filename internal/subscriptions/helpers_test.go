package subscriptions

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/contractlaw"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	decontracts "github.com/siriusfreak/lifeholder/packs/de/regimes/contracts"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

// t0 is "today" of the DB tests (Berlin noon).
var t0 = time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

type recordingInserter struct {
	mu   sync.Mutex
	args []river.JobArgs
}

// de is the German consumer-contract law the register runs with in a German household.
var de = decontracts.Law{}

func (r *recordingInserter) InsertTx(_ context.Context, _ pgx.Tx, args river.JobArgs, _ *river.InsertOpts) (*rivertype.JobInsertResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.args = append(r.args, args)
	return &rivertype.JobInsertResult{Job: &rivertype.JobRow{}}, nil
}

func (r *recordingInserter) InsertManyTx(_ context.Context, _ pgx.Tx, ps []river.InsertManyParams) ([]*rivertype.JobInsertResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*rivertype.JobInsertResult, len(ps))
	for i, p := range ps {
		r.args = append(r.args, p.Args)
		out[i] = &rivertype.JobInsertResult{Job: &rivertype.JobRow{}}
	}
	return out, nil
}

func (r *recordingInserter) detectJobs() []DetectArgs {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []DetectArgs
	for _, a := range r.args {
		if d, ok := a.(DetectArgs); ok {
			out = append(out, d)
		}
	}
	return out
}

// fakeBookings answers like finance under RLS: the caller's bookings and shared ones; linked
// receipts the caller's own links and shared ones.
type fakeBookings struct {
	mu   sync.Mutex
	all  []finport.Booking
	accs []finport.AccountRef
}

func (f *fakeBookings) Bookings(_ context.Context, s scope.Scope, fl finport.BookingFilter) ([]finport.Booking, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []finport.Booking
	for _, b := range f.all {
		if b.OwnerID != s.UserID && (!b.Shared || fl.OwnOnly) {
			continue
		}
		c := b
		c.Payables = nil
		for _, l := range b.Payables {
			if l.OwnerID == s.UserID || l.Shared {
				c.Payables = append(c.Payables, l)
			}
		}
		out = append(out, c)
	}
	return out, nil
}

func (f *fakeBookings) BookingAccounts(_ context.Context, s scope.Scope) ([]finport.AccountRef, error) {
	var out []finport.AccountRef
	for _, a := range f.accs {
		if a.OwnerID == s.UserID || a.Shared {
			out = append(out, a)
		}
	}
	return out, nil
}

func (f *fakeBookings) add(b ...finport.Booking) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.all = append(f.all, b...)
}

// monthlyBookings makes n monthly payments of amount from start.
func monthlyBookings(owner, account uuid.UUID, shared bool, start string, n int, amount string, b finport.Booking) []finport.Booking {
	s := d(start)
	out := make([]finport.Booking, n)
	for i := range n {
		x := b
		x.ID, x.OwnerID, x.AccountID, x.Shared = uuid.New(), owner, account, shared
		x.BookingDate, x.Amount, x.Currency = addMonths(s, i), amt(amount).Neg(), "EUR"
		out[i] = x
	}
	return out
}

type fakePayables struct{ items []mailport.Payable }

func (f *fakePayables) Payables(_ context.Context, s scope.Scope, fl mailport.PayableFilter) ([]mailport.Payable, error) {
	var out []mailport.Payable
	for _, p := range f.items {
		if p.OwnerID == s.UserID || (!fl.OwnOnly && p.Visibility == scope.Household) {
			out = append(out, p)
		}
	}
	return out, nil
}

type fakeMail struct {
	sigs map[uuid.UUID][]mailport.SubscriptionSignal // by mailbox owner
	text map[uuid.UUID]mailport.EmailText
}

func (f *fakeMail) SubscriptionSignals(_ context.Context, s scope.Scope, _ mailport.SignalFilter) ([]mailport.SubscriptionSignal, error) {
	return f.sigs[s.UserID], nil
}

func (f *fakeMail) EmailText(_ context.Context, _ scope.Scope, id uuid.UUID) (mailport.EmailText, error) {
	t, ok := f.text[id]
	if !ok {
		return mailport.EmailText{}, mailport.ErrEmailNotFound
	}
	return t, nil
}

// fakeTasks models the tasks module's dedupe: a key keeps its task once created, open or closed, and
// creating it again returns that task (not created) without reopening it.
type fakeTasks struct {
	mu     sync.Mutex
	tasks  map[string]tasksport.NewTask
	done   map[string]bool
	closed []string
	// failCreate / failClose make the next that many calls fail.
	failCreate, failClose int
}

func (f *fakeTasks) CreateTask(_ context.Context, _ scope.Scope, t tasksport.NewTask) (uuid.UUID, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failCreate > 0 {
		f.failCreate--
		return uuid.Nil, false, errors.New("tasks down")
	}
	if _, existed := f.tasks[t.DedupeKey]; existed {
		return uuid.New(), false, nil
	}
	f.tasks[t.DedupeKey] = t
	return uuid.New(), true, nil
}

// CloseTask closes the open task of key, like the tasks module (an unknown or closed one: false).
func (f *fakeTasks) CloseTask(_ context.Context, _ scope.Scope, key string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failClose > 0 {
		f.failClose--
		return false, errors.New("tasks down")
	}
	f.closed = append(f.closed, key)
	if _, ok := f.tasks[key]; !ok || f.done[key] {
		return false, nil
	}
	if f.done == nil {
		f.done = map[string]bool{}
	}
	f.done[key] = true
	return true, nil
}

// openWithPrefix lists the open tasks whose key starts with p.
func (f *fakeTasks) openWithPrefix(p string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for k := range f.tasks {
		if strings.HasPrefix(k, p) && !f.done[k] {
			out = append(out, k)
		}
	}
	return out
}

func (f *fakeTasks) withPrefix(p string) []tasksport.NewTask {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []tasksport.NewTask
	for k, t := range f.tasks {
		if len(k) >= len(p) && k[:len(p)] == p {
			out = append(out, t)
		}
	}
	return out
}

type fakeCalendar struct {
	mu        sync.Mutex
	events    []CalendarEvent
	ids       []uuid.UUID
	withdrawn []uuid.UUID
}

func (f *fakeCalendar) ProposeCalendarEvent(_ context.Context, _ scope.Scope, e CalendarEvent) (uuid.UUID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, e)
	id := uuid.New()
	f.ids = append(f.ids, id)
	return id, nil
}

func (f *fakeCalendar) WithdrawCalendarEvent(_ context.Context, _ scope.Scope, id uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.withdrawn = append(f.withdrawn, id)
	return nil
}

type fakeExtractor struct {
	json string
	req  llm.ExtractRequest
}

func (f *fakeExtractor) Extract(_ context.Context, req llm.ExtractRequest) (*llm.Extraction, error) {
	f.req = req
	return &llm.Extraction{JSON: []byte(f.json), Provider: "anthropic", Model: "claude-test"}, nil
}

type fakeDocs struct{ db *dbtest.DB }

func (f fakeDocs) Document(ctx context.Context, s scope.Scope, id uuid.UUID) (SourceDocument, error) {
	var doc SourceDocument
	err := f.db.InScope(ctx, s, func(tx pgx.Tx) error {
		var vis string
		err := tx.QueryRow(ctx, `SELECT id, owner_id, visibility, title, COALESCE(extracted->>'full_text', '') FROM documents
			WHERE id = $1`, id).Scan(&doc.ID, &doc.OwnerID, &vis, &doc.Title, &doc.Text)
		doc.Visibility = scope.Visibility(vis)
		if err == pgx.ErrNoRows {
			return ErrDocumentNotFound
		}
		return err
	})
	return doc, err
}

func addDocument(t *testing.T, db *dbtest.DB, s scope.Scope, v scope.Visibility, text string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	err := db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `INSERT INTO documents (owner_id, household_id, visibility, blob_key, sha256,
				mime_type, size_bytes, title, source, status, extracted)
			VALUES ($1, $2, $3, gen_random_uuid(), sha256(gen_random_uuid()::text::bytea), 'application/pdf', 1, 'Vertrag',
				'upload', 'extracted', jsonb_build_object('full_text', $4::text)) RETURNING id`,
			s.UserID, s.HouseholdID, string(v), text).Scan(&id)
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

type fixture struct {
	db    *dbtest.DB
	hh    dbtest.Household
	jobs  *recordingInserter
	bk    *fakeBookings
	pay   *fakePayables
	mail  *fakeMail
	tasks *fakeTasks
	cal   *fakeCalendar
	ex    *fakeExtractor
	clock *clock.Fake
	svc   *Service
}

// newFixture builds the module with the German consumer-contract law; opts change its deps.
func newFixture(t *testing.T, opts ...func(*Deps)) *fixture {
	t.Helper()
	db := dbtest.New(t)
	f := &fixture{db: db, hh: db.SeedHousehold(t), jobs: &recordingInserter{}, bk: &fakeBookings{}, pay: &fakePayables{},
		mail:  &fakeMail{sigs: map[uuid.UUID][]mailport.SubscriptionSignal{}, text: map[uuid.UUID]mailport.EmailText{}},
		tasks: &fakeTasks{tasks: map[string]tasksport.NewTask{}}, cal: &fakeCalendar{}, ex: &fakeExtractor{}, clock: clock.NewFake(t0)}
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	deps := Deps{Law: regimes.Fixed[contractlaw.Law](de), DB: db, Publisher: events.NewOutbox(catalog, f.jobs, f.clock), Jobs: f.jobs,
		Bookings: f.bk, Payables: f.pay, Mail: f.mail, Documents: fakeDocs{db}, Extractor: f.ex, Tasks: f.tasks, Calendar: f.cal,
		Clock: f.clock, Location: time.UTC, Logger: discard}
	for _, o := range opts {
		o(&deps)
	}
	m, err := New(deps)
	if err != nil {
		t.Fatal(err)
	}
	f.svc = m.Service()
	return f
}

func (f *fixture) refresh(t *testing.T, s scope.Scope) RefreshResult {
	t.Helper()
	res, err := f.svc.Refresh(context.Background(), s)
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	return res
}

func (f *fixture) list(t *testing.T, s scope.Scope) map[string]Subscription {
	t.Helper()
	subs, err := f.svc.List(context.Background(), s, ListFilter{})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]Subscription{}
	for _, x := range subs {
		out[x.Name] = x
	}
	return out
}

func (f *fixture) eventKinds(t *testing.T, s scope.Scope) map[string]int {
	t.Helper()
	out := map[string]int{}
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		rows, err := tx.Query(context.Background(), `SELECT kind FROM events`)
		if err != nil {
			return err
		}
		kinds, err := pgx.CollectRows(rows, pgx.RowTo[string])
		for _, k := range kinds {
			out[k]++
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func dec(s string) decimal.Decimal { return decimal.RequireFromString(s) }
