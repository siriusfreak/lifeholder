package comments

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

	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/refs"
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

func jobsOf[T river.JobArgs](r *recordingInserter) []T {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []T
	for _, a := range r.args {
		if x, ok := a.(T); ok {
			out = append(out, x)
		}
	}
	return out
}

// fakeTasks dedupes by key per owner like the tasks module.
type fakeTasks struct {
	mu     sync.Mutex
	tasks  map[string]tasksport.NewTask
	closed map[string]bool
	// beforeCreate runs once before the next to-do is made (a race in between).
	beforeCreate func()
}

func (f *fakeTasks) CreateTask(_ context.Context, s scope.Scope, t tasksport.NewTask) (uuid.UUID, bool, error) {
	if hook := f.beforeCreate; hook != nil {
		f.beforeCreate = nil
		hook()
	}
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

func (f *fakeTasks) open(s scope.Scope) []tasksport.NewTask {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []tasksport.NewTask
	for k, t := range f.tasks {
		if strings.HasPrefix(k, s.UserID.String()+"|") && !f.closed[k] {
			out = append(out, t)
		}
	}
	return out
}

// tableRefs resolves records like their modules' resolvers do: from their tables, under RLS.
type tableRefs struct{}

func (tableRefs) Resolve(ctx context.Context, tx pgx.Tx, keys []refs.Key) ([]refs.Ref, error) {
	var out []refs.Ref
	for _, k := range keys {
		var title, vis string
		var q string
		switch k.Kind {
		case KindTransaction:
			q = `SELECT COALESCE(counterparty, ''), visibility FROM transactions WHERE id = $1`
		case KindDocument:
			q = `SELECT title, visibility FROM documents WHERE id = $1`
		case KindSubscription:
			q = `SELECT name, visibility FROM subscriptions WHERE id = $1`
		default:
			return nil, refs.ErrUnknownKind
		}
		err := tx.QueryRow(ctx, q, k.ID).Scan(&title, &vis)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, refs.Ref{Kind: k.Kind, ID: k.ID, Title: title, URL: subjectURL(k.Kind, k.ID), Visibility: scope.Visibility(vis)})
	}
	return out, nil
}

type fixture struct {
	db    *dbtest.DB
	hh    dbtest.Household
	jobs  *recordingInserter
	tasks *fakeTasks
	svc   *Service
	clock *clock.Fake
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	d := dbtest.New(t)
	f := &fixture{db: d, hh: d.SeedHousehold(t), jobs: &recordingInserter{},
		tasks: &fakeTasks{tasks: map[string]tasksport.NewTask{}, closed: map[string]bool{}},
		clock: clock.NewFake(time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC))}
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	m, err := New(Deps{DB: d, Publisher: events.NewOutbox(catalog, f.jobs, f.clock), Jobs: f.jobs, Refs: tableRefs{},
		Tasks: f.tasks, Clock: f.clock, Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	f.svc = m.Service()
	ctx := context.Background()
	if err := d.AsSystem(ctx, "test names", func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE users SET display_name = CASE WHEN id = $1 THEN 'Anna Muster' ELSE 'Boris' END,
			locale = CASE WHEN id = $1 THEN 'ru' ELSE 'en' END WHERE household_id = $2`, f.hh.A.UserID, f.hh.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) tick() { f.clock.Advance(time.Minute) }

// booking inserts an account and a booking of s with visibility v.
func (f *fixture) booking(t *testing.T, s scope.Scope, v scope.Visibility, who string) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	var id uuid.UUID
	err := f.db.InScope(ctx, s, func(tx pgx.Tx) error {
		var acc uuid.UUID
		if err := tx.QueryRow(ctx, `INSERT INTO accounts (owner_id, household_id, visibility, source, name)
			VALUES ($1, $2, $3, 'file', 'Konto') RETURNING id`, s.UserID, s.HouseholdID, string(v)).Scan(&acc); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `INSERT INTO transactions (owner_id, household_id, visibility, account_id, booking_date, amount, currency,
			source, dedupe_hash, counterparty) VALUES ($1, $2, $3, $4, '2026-11-20', -45.90, 'EUR', 'csv', encode(sha256(gen_random_uuid()::text::bytea), 'hex'), $5)
			RETURNING id`, s.UserID, s.HouseholdID, string(v), acc, who).Scan(&id)
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (f *fixture) setBookingVisibility(t *testing.T, s scope.Scope, id uuid.UUID, v scope.Visibility) {
	t.Helper()
	f.db.MustExec(t, s, `UPDATE transactions SET visibility = $2 WHERE id = $1`, id, string(v))
}

func insertDocument(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility, title string) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO documents (owner_id, household_id, visibility, blob_key, sha256, mime_type, size_bytes, title, source)
		VALUES ($1, $2, $3, gen_random_uuid(), sha256(gen_random_uuid()::text::bytea), 'application/pdf', 1, $4, 'upload') RETURNING id`,
		s.UserID, s.HouseholdID, string(v), title).Scan(&id)
	return id, err
}

func (f *fixture) count(t *testing.T, s scope.Scope, q string, args ...any) int {
	t.Helper()
	ctx := context.Background()
	var n int
	if err := f.db.InScope(ctx, s, func(tx pgx.Tx) error { return tx.QueryRow(ctx, q, args...).Scan(&n) }); err != nil {
		t.Fatal(err)
	}
	return n
}

// A's private booking: only A comments, privately; B sees neither the booking's thread nor that it
// exists — through the service and through SQL.
func TestPrivateRecordStaysPrivate(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	tx := f.booking(t, a, scope.Private, "Apotheke Geheim")

	c, err := f.svc.Post(ctx, a, KindTransaction, tx, PostInput{Body: "Подарок для @Boris, не говорить"})
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Mentions) != 0 {
		t.Errorf("a private note mentions %v", c.Mentions)
	}
	v, err := f.svc.View(ctx, a, KindTransaction, tx)
	if err != nil || v.Audience != scope.Private || len(v.Threads) != 1 || v.Threads[0].Visibility != scope.Private {
		t.Fatalf("A's view %+v %v", v, err)
	}
	if _, err := f.svc.View(ctx, b, KindTransaction, tx); !errors.Is(err, ErrNotFound) {
		t.Errorf("B views A's private booking: %v", err)
	}
	if _, err := f.svc.Post(ctx, b, KindTransaction, tx, PostInput{Body: "?"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("B comments on A's private booking: %v", err)
	}
	if _, err := f.svc.Request(ctx, a, KindTransaction, tx, RequestInput{Kind: RequestQuestion, AssigneeID: b.UserID, Body: "?"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("a question on a private booking: %v", err)
	}
	for _, table := range []string{"comment_threads", "comments", "comment_requests"} {
		if n := f.count(t, b, `SELECT count(*) FROM `+table); n != 0 {
			t.Errorf("B reads %d rows of %s", n, table)
		}
	}
	if s, _ := f.svc.Summary(ctx, b); s.Threads != 0 {
		t.Errorf("B's badge %+v", s)
	}
	if in, _ := f.svc.Inbox(ctx, b); len(in.Items) != 0 {
		t.Errorf("B's inbox %+v", in.Items)
	}
	// B cannot plant a household thread on A's private booking by SQL either.
	err = f.db.InScope(ctx, b, func(tx2 pgx.Tx) error {
		_, err := tx2.Exec(ctx, `INSERT INTO comment_threads (owner_id, household_id, visibility, subject_kind, subject_id)
			VALUES ($1, $2, 'household', 'transaction', $3)`, b.UserID, b.HouseholdID, tx)
		return err
	})
	if err == nil {
		t.Error("B created a household thread on A's private booking")
	}
}

// «Что это за списание?» on a shared booking: A asks B, B gets a to-do (no merchant in it), the
// badge counts, B's answer closes the request and the to-do.
func TestAskSpouseFlow(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	tx := f.booking(t, a, scope.Household, "AMZN Mktp DE")

	q, err := f.svc.Request(ctx, a, KindTransaction, tx, RequestInput{Kind: RequestQuestion, AssigneeID: b.UserID, Body: "Что это за списание?"})
	if err != nil {
		t.Fatal(err)
	}
	if q.Status != StatusOpen || q.CommentID == uuid.Nil {
		t.Fatalf("request %+v", q)
	}
	again, err := f.svc.Request(ctx, a, KindTransaction, tx, RequestInput{Kind: RequestQuestion, AssigneeID: b.UserID, Body: "Ну?"})
	if err != nil || again.ID != q.ID {
		t.Fatalf("a second equal question opened another request: %+v %v", again, err)
	}
	jobs := jobsOf[RequestTaskArgs](f.jobs)
	if len(jobs) != 1 || jobs[0].UserID != b.UserID || jobs[0].RequestID != q.ID {
		t.Fatalf("request jobs %+v", jobs)
	}
	if created, err := f.svc.CreateRequestTask(ctx, jobs[0].Scope(), q.ID); err != nil || !created {
		t.Fatalf("task %v %v", created, err)
	}
	open := f.tasks.open(b)
	if len(open) != 1 {
		t.Fatalf("B's to-dos %+v", open)
	}
	task := open[0]
	if task.Title != "Anna Muster asks about a payment" || task.Visibility != scope.Private || task.SourceKind != SubjectThread {
		t.Errorf("task %+v", task)
	}
	for _, leak := range []string{"AMZN", "45.90", "45,90", "списание"} {
		if strings.Contains(task.Title+task.Notes, leak) {
			t.Errorf("the to-do carries %q: %+v", leak, task)
		}
	}
	if !strings.Contains(task.Notes, "/money?tx="+tx.String()) {
		t.Errorf("notes lack the link: %q", task.Notes)
	}
	// A's own view: no unread (A wrote), B: two unread comments and one request for B.
	s, err := f.svc.Summary(ctx, b)
	if err != nil || s.Threads != 1 || s.Unread != 2 || s.ForMe != 1 || s.Mentioned != 1 {
		t.Fatalf("B's badge %+v %v", s, err)
	}
	if s, _ := f.svc.Summary(ctx, a); s.Threads != 0 {
		t.Errorf("A's badge %+v", s)
	}
	in, err := f.svc.Inbox(ctx, b)
	if err != nil || len(in.Items) != 1 || len(in.Items[0].ForMe) != 1 || in.Items[0].Subject.Title != "AMZN Mktp DE" || !in.Items[0].Mentioned {
		t.Fatalf("B's inbox %+v %v", in, err)
	}
	if err := f.svc.MarkRead(ctx, b, KindTransaction, tx); err != nil {
		t.Fatal(err)
	}
	if s, _ := f.svc.Summary(ctx, b); s.Unread != 0 || s.Threads != 1 {
		t.Errorf("after reading, B's badge %+v (the open request still counts)", s)
	}
	f.tick()
	if _, err := f.svc.Post(ctx, b, KindTransaction, tx, PostInput{Body: "Это мои наушники"}); err != nil {
		t.Fatal(err)
	}
	if len(f.tasks.open(b)) != 0 {
		t.Error("B's answer left the to-do open")
	}
	v, err := f.svc.View(ctx, a, KindTransaction, tx)
	if err != nil || len(v.Threads) != 1 || len(v.Threads[0].Comments) != 3 || v.Threads[0].Unread != 1 ||
		v.Threads[0].Requests[0].Status != StatusDone {
		t.Fatalf("A's view %+v %v", v, err)
	}
	if s, _ := f.svc.Summary(ctx, b); s.Threads != 0 {
		t.Errorf("B's badge after answering %+v", s)
	}
}

// The owner makes the booking private again: the spouse's thread, own comment and request vanish
// for the spouse at once; the owner still reads them, a new comment goes private, and the sweep
// withdraws the open request and asks the spouse's job to close their to-do.
func TestUnsharingHidesThread(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	tx := f.booking(t, a, scope.Household, "Juwelier")
	if _, err := f.svc.Post(ctx, b, KindTransaction, tx, PostInput{Body: "Что это?"}); err != nil {
		t.Fatal(err)
	}
	q, err := f.svc.Request(ctx, a, KindTransaction, tx, RequestInput{Kind: RequestReview, AssigneeID: b.UserID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CreateRequestTask(ctx, b, q.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.tasks.open(b); len(got) != 1 || got[0].Title != "Review a payment (asked by Anna Muster)" {
		t.Fatalf("B's review to-do %+v", got)
	}
	f.setBookingVisibility(t, a, tx, scope.Private)

	if _, err := f.svc.View(ctx, b, KindTransaction, tx); !errors.Is(err, ErrNotFound) {
		t.Errorf("B still views the booking: %v", err)
	}
	for _, table := range []string{"comment_threads", "comments", "comment_requests"} {
		if n := f.count(t, b, `SELECT count(*) FROM `+table); n != 0 {
			t.Errorf("B reads %d rows of %s after unsharing (own rows included)", n, table)
		}
	}
	if s, _ := f.svc.Summary(ctx, b); s.Threads != 0 || s.ForMe != 0 {
		t.Errorf("B's badge after unsharing %+v", s)
	}
	f.tick()
	c, err := f.svc.Post(ctx, a, KindTransaction, tx, PostInput{Body: "Сюрприз, @Boris не видит"})
	if err != nil {
		t.Fatal(err)
	}
	v, err := f.svc.View(ctx, a, KindTransaction, tx)
	if err != nil || v.Audience != scope.Private || len(v.Threads) != 2 || v.Threads[0].Visibility != scope.Private ||
		v.Threads[0].Comments[0].ID != c.ID || len(v.Threads[1].Comments) != 1 {
		t.Fatalf("A's view after unsharing %+v %v", v, err)
	}
	// The household thread is read-only now: no comment slips into it by SQL.
	err = f.db.InScope(ctx, a, func(t2 pgx.Tx) error {
		_, err := t2.Exec(ctx, `INSERT INTO comments (owner_id, household_id, visibility, thread_id, subject_kind, subject_id, body)
			VALUES ($1, $2, 'household', $3, '', gen_random_uuid(), 'x')`, a.UserID, a.HouseholdID, v.Threads[1].ID)
		return err
	})
	if err == nil {
		t.Error("a comment went into the household thread of a private booking")
	}
	res, err := f.svc.Sweep(ctx, a)
	if err != nil || res.Withdrawn != 1 {
		t.Fatalf("sweep %+v %v", res, err)
	}
	closes := jobsOf[CloseTaskArgs](f.jobs)
	if len(closes) != 1 || closes[0].UserID != b.UserID || closes[0].RequestID != q.ID {
		t.Fatalf("close jobs %+v", closes)
	}
	if _, err := f.svc.CloseRequestTask(ctx, closes[0].Scope(), q.ID); err != nil || len(f.tasks.open(b)) != 0 {
		t.Errorf("B's to-do stays open: %v", err)
	}
	// A request closed by now makes no to-do (a late job).
	if created, err := f.svc.CreateRequestTask(ctx, b, q.ID); err != nil || created {
		t.Errorf("a late job made a to-do: %v %v", created, err)
	}
	// Sharing again brings the old thread back for B, and new comments go there.
	f.setBookingVisibility(t, a, tx, scope.Household)
	v, err = f.svc.View(ctx, b, KindTransaction, tx)
	if err != nil || len(v.Threads) != 1 || v.Threads[0].Visibility != scope.Household {
		t.Fatalf("B's view after sharing again %+v %v", v, err)
	}
}

// The owner deletes a commented record (here the account with its bookings): its threads go with
// it — every comment, request and read mark, also the spouse's — through the foreign key, and the
// spouse's own sweep closes the to-do of the vanished request. Threads of records that still exist
// stay.
func TestDeletedRecordTakesItsThreads(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	gone := f.booking(t, a, scope.Household, "AMZN Mktp DE")
	note := f.booking(t, a, scope.Private, "Juwelier")
	kept := f.booking(t, a, scope.Household, "REWE")
	if _, err := f.svc.Post(ctx, b, KindTransaction, gone, PostInput{Body: "Это не я"}); err != nil {
		t.Fatal(err)
	}
	f.tick()
	q, err := f.svc.Request(ctx, a, KindTransaction, gone, RequestInput{Kind: RequestQuestion, AssigneeID: b.UserID, Body: "Что это?"})
	if err != nil {
		t.Fatal(err)
	}
	q2, err := f.svc.Request(ctx, a, KindTransaction, gone, RequestInput{Kind: RequestReview, AssigneeID: b.UserID})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []uuid.UUID{q.ID, q2.ID} {
		if created, err := f.svc.CreateRequestTask(ctx, b, id); err != nil || !created {
			t.Fatalf("to-do %v %v", created, err)
		}
	}
	if _, err := f.svc.Request(ctx, a, KindTransaction, gone, RequestInput{Kind: RequestReview, AssigneeID: a.UserID}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Post(ctx, a, KindTransaction, note, PostInput{Body: "Сюрприз"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Post(ctx, b, KindTransaction, kept, PostInput{Body: "Еда"}); err != nil {
		t.Fatal(err)
	}
	q3, err := f.svc.Request(ctx, b, KindTransaction, kept, RequestInput{Kind: RequestQuestion, AssigneeID: a.UserID, Body: "Твоё?"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CreateRequestTask(ctx, a, q3.ID); err != nil {
		t.Fatal(err)
	}
	if n := len(f.tasks.open(b)); n != 2 {
		t.Fatalf("B's to-dos before deleting: %d", n)
	}
	f.db.MustExec(t, a, `DELETE FROM accounts WHERE id IN (SELECT account_id FROM transactions WHERE id = ANY($1))`, []uuid.UUID{gone, note})

	// Nothing of the deleted bookings' threads is left, not even for the system role.
	if err := f.db.AsSystem(ctx, "test counts", func(tx pgx.Tx) error {
		for table, want := range map[string]int{"comment_threads": 1, "comments": 2, "comment_requests": 1, "comment_reads": 1} {
			var got int
			if err := tx.QueryRow(ctx, `SELECT count(id) FROM `+table).Scan(&got); err != nil {
				return err
			}
			if got != want {
				t.Errorf("%s keeps %d rows, want %d (the kept booking's)", table, got, want)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// A's sweep has nothing to withdraw; B's closes both of B's to-dos, A's to-do on the kept booking stays.
	if res, err := f.svc.Sweep(ctx, a); err != nil || res != (SweepResult{}) {
		t.Fatalf("A's sweep %+v %v", res, err)
	}
	if res, err := f.svc.Sweep(ctx, b); err != nil || res.TodosClosed != 2 || res.Withdrawn != 0 {
		t.Fatalf("B's sweep %+v %v", res, err)
	}
	if open := f.tasks.open(b); len(open) != 0 {
		t.Errorf("B's to-dos stay open: %+v", open)
	}
	if open := f.tasks.open(a); len(open) != 1 {
		t.Errorf("A's to-do on the kept booking: %+v", open)
	}
	if n := f.count(t, b, `SELECT count(*) FROM comment_todos`); n != 0 {
		t.Errorf("B keeps %d to-do notes", n)
	}
	if res, err := f.svc.Sweep(ctx, b); err != nil || res != (SweepResult{}) {
		t.Errorf("a second sweep %+v %v", res, err)
	}
	if v, err := f.svc.View(ctx, a, KindTransaction, kept); err != nil || len(v.Threads) != 1 || len(v.Threads[0].Requests) != 1 {
		t.Errorf("the thread of the kept booking %+v %v", v, err)
	}
}

// A request closed while its to-do was being made: the late to-do closes at once.
func TestLateTodoOfClosedRequestCloses(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	tx := f.booking(t, a, scope.Household, "REWE")
	q, err := f.svc.Request(ctx, a, KindTransaction, tx, RequestInput{Kind: RequestQuestion, AssigneeID: b.UserID, Body: "?"})
	if err != nil {
		t.Fatal(err)
	}
	f.tasks.beforeCreate = func() {
		if _, err := f.svc.CloseRequest(ctx, a, q.ID, StatusWithdrawn); err != nil {
			t.Fatal(err)
		}
		// Its close job runs before the to-do exists.
		if _, err := f.svc.CloseRequestTask(ctx, b, q.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.svc.CreateRequestTask(ctx, b, q.ID); err != nil {
		t.Fatal(err)
	}
	if open := f.tasks.open(b); len(open) != 0 {
		t.Errorf("the late to-do stays open: %+v", open)
	}
}

// Delete events give every member a sweep; a sharing change only the owner with open requests.
func TestDeleteEventsQueueSweeps(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	h := &EventHandler{db: f.db, ins: f.jobs, now: f.clock.Now}
	for _, c := range []struct {
		kind, payload string
		sweeps        int
	}{
		{"finance.account_deleted", ``, 2},
		{"finance.cash_updated", `{}`, 2},
		{"document.deleted", ``, 2},
		{"subscription.updated", `{"change":"deleted"}`, 2},
		{"subscription.updated", `{"change":"shared"}`, 0}, // no open requests
		{"finance.account_updated", ``, 0},
		{"finance.transaction_imported", ``, 0},
	} {
		before := len(jobsOf[SweepArgs](f.jobs))
		e := events.Event{Kind: c.kind, OwnerID: f.hh.A.UserID, HouseholdID: f.hh.ID}
		if c.payload != "" {
			e.Payload = []byte(c.payload)
		}
		if err := h.HandleEvent(ctx, e); err != nil {
			t.Fatal(err)
		}
		got := jobsOf[SweepArgs](f.jobs)[before:]
		if len(got) != c.sweeps {
			t.Errorf("%s %s queued %d sweeps, want %d", c.kind, c.payload, len(got), c.sweeps)
		}
		if c.sweeps == 2 && (got[0].UserID == got[1].UserID || got[0].HouseholdID != f.hh.ID) {
			t.Errorf("%s sweeps %+v", c.kind, got)
		}
	}
}

// Review assignment, resolving, and the authors' rights on comments.
func TestReviewResolveAndAuthorship(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	var doc uuid.UUID
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		var err error
		doc, err = insertDocument(ctx, tx, a, scope.Household, "Nebenkostenabrechnung 2025")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	self, err := f.svc.Request(ctx, a, KindDocument, doc, RequestInput{Kind: RequestReview, AssigneeID: a.UserID})
	if err != nil {
		t.Fatal(err)
	}
	if n := len(jobsOf[RequestTaskArgs](f.jobs)); n != 0 {
		t.Errorf("a self-assigned review queued %d to-do jobs", n)
	}
	if _, err := f.svc.Request(ctx, a, KindDocument, doc, RequestInput{Kind: RequestQuestion, AssigneeID: a.UserID, Body: "?"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("a question to oneself: %v", err)
	}
	if _, err := f.svc.Request(ctx, a, KindDocument, doc, RequestInput{Kind: RequestQuestion, AssigneeID: b.UserID}); !errors.Is(err, ErrInvalid) {
		t.Errorf("a question without text: %v", err)
	}
	if _, err := f.svc.Request(ctx, a, KindDocument, doc, RequestInput{Kind: RequestReview, AssigneeID: uuid.New()}); !errors.Is(err, ErrInvalid) {
		t.Errorf("a stranger as assignee: %v", err)
	}
	ask, err := f.svc.Request(ctx, a, KindDocument, doc, RequestInput{Kind: RequestQuestion, AssigneeID: b.UserID, Body: "Платим?"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CloseRequest(ctx, b, ask.ID, StatusWithdrawn); !errors.Is(err, ErrForbidden) {
		t.Errorf("B withdrew A's question: %v", err)
	}
	v, _ := f.svc.View(ctx, b, KindDocument, doc)
	cid := v.Threads[0].Comments[0].ID
	if _, err := f.svc.EditComment(ctx, b, cid, PostInput{Body: "чужое"}); !errors.Is(err, ErrForbidden) {
		t.Errorf("B edited A's comment: %v", err)
	}
	if err := f.svc.DeleteComment(ctx, b, cid); !errors.Is(err, ErrForbidden) {
		t.Errorf("B deleted A's comment: %v", err)
	}
	if c, err := f.svc.EditComment(ctx, a, cid, PostInput{Body: "Платим до 15.12.?"}); err != nil || c.EditedAt == nil {
		t.Errorf("A's edit %+v %v", c, err)
	}
	th, err := f.svc.Resolve(ctx, b, v.Threads[0].ID, true)
	if err != nil || th.ResolvedAt == nil || th.ResolvedBy != b.UserID {
		t.Fatalf("resolve %+v %v", th, err)
	}
	v, _ = f.svc.View(ctx, a, KindDocument, doc)
	for _, q := range v.Threads[0].Requests {
		if q.Status != StatusDone {
			t.Errorf("request %s stays %s after resolving", q.ID, q.Status)
		}
	}
	_ = self
	// Resolving closed B's question; B's to-do closes directly (B resolved), nothing queued for A's.
	if n := len(jobsOf[CloseTaskArgs](f.jobs)); n != 0 {
		t.Errorf("close jobs queued: %d", n)
	}
	// A comment reopens the thread.
	f.tick()
	if _, err := f.svc.Post(ctx, a, KindDocument, doc, PostInput{Body: "Ещё вопрос"}); err != nil {
		t.Fatal(err)
	}
	v, _ = f.svc.View(ctx, a, KindDocument, doc)
	if v.Threads[0].ResolvedAt != nil {
		t.Error("a new comment left the thread resolved")
	}
	if err := f.svc.DeleteComment(ctx, a, cid); err != nil {
		t.Errorf("A deletes own comment: %v", err)
	}
	if _, err := f.svc.Post(ctx, a, "email", doc, PostInput{Body: "x"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("a comment on an email: %v", err)
	}
	if _, err := f.svc.Post(ctx, a, KindDocument, doc, PostInput{Body: "   "}); !errors.Is(err, ErrInvalid) {
		t.Errorf("an empty comment: %v", err)
	}
	if _, err := f.svc.Post(ctx, a, KindDocument, doc, PostInput{Body: strings.Repeat("ж", MaxBody+1)}); !errors.Is(err, ErrInvalid) {
		t.Errorf("a long comment: %v", err)
	}
}

// Contracts (subscriptions) are a record kind too; the spouse's own private contract stays out of reach.
func TestSubscriptionThreads(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	var shared, private uuid.UUID
	if err := f.db.InScope(ctx, b, func(tx pgx.Tx) error {
		for _, x := range []struct {
			v  scope.Visibility
			id *uuid.UUID
		}{{scope.Household, &shared}, {scope.Private, &private}} {
			if err := tx.QueryRow(ctx, `INSERT INTO subscriptions (owner_id, household_id, visibility, origin, name, amount, cadence)
				VALUES ($1, $2, $3, 'manual', 'Netflix', 13.99, 'monthly') RETURNING id`, b.UserID, b.HouseholdID, string(x.v)).Scan(x.id); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Post(ctx, a, KindSubscription, shared, PostInput{Body: "Кündigen?"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Post(ctx, a, KindSubscription, private, PostInput{Body: "?"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("A comments on B's private contract: %v", err)
	}
	in, err := f.svc.Inbox(ctx, b)
	if err != nil || len(in.Items) != 1 || in.Items[0].Subject.URL != "/subscriptions?sub="+shared.String() {
		t.Fatalf("B's inbox %+v %v", in, err)
	}
	// The thread resolver links to the record and hides threads of records out of sight; the
	// title is in the reader's locale (A stores ru, B en).
	for _, rd := range []struct {
		sc    scope.Scope
		title string
	}{{a, "Обсуждение договора"}, {b, "Discussion of a contract"}} {
		err = f.db.InScope(ctx, rd.sc, func(tx pgx.Tx) error {
			rs, err := Resolver{}.Resolve(ctx, tx, []uuid.UUID{in.Items[0].Thread.ID})
			if err != nil {
				return err
			}
			if len(rs) != 1 || rs[0].URL != "/subscriptions?sub="+shared.String() || rs[0].Title != rd.title {
				t.Errorf("resolved %+v", rs)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// §9.1 for the module's tables: reads are private-only; threads and comments follow their record.
func TestCommentsIsolation(t *testing.T) {
	d := dbtest.New(t)
	t.Run("comment_reads", func(t *testing.T) {
		dbtest.AssertIsolation(t, d,
			func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
				doc, err := insertDocument(ctx, tx, s, scope.Private, "x")
				if err != nil {
					return uuid.Nil, err
				}
				var th, id uuid.UUID
				if err := tx.QueryRow(ctx, `INSERT INTO comment_threads (owner_id, household_id, visibility, subject_kind, subject_id)
					VALUES ($1, $2, 'private', 'document', $3) RETURNING id`, s.UserID, s.HouseholdID, doc).Scan(&th); err != nil {
					return uuid.Nil, err
				}
				err = tx.QueryRow(ctx, `INSERT INTO comment_reads (owner_id, household_id, visibility, thread_id, read_at)
					VALUES ($1, $2, $3, $4, now()) RETURNING id`, s.UserID, s.HouseholdID, string(v), th).Scan(&id)
				return id, err
			},
			func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
				var n int
				err := tx.QueryRow(ctx, `SELECT count(*) FROM comment_reads WHERE id = $1`, id).Scan(&n)
				return n == 1, err
			}, dbtest.PrivateOnly())
	})
	t.Run("comment_todos", func(t *testing.T) {
		dbtest.AssertIsolation(t, d,
			func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
				var id uuid.UUID
				err := tx.QueryRow(ctx, `INSERT INTO comment_todos (owner_id, household_id, visibility, request_id)
					VALUES ($1, $2, $3, gen_random_uuid()) RETURNING id`, s.UserID, s.HouseholdID, string(v)).Scan(&id)
				return id, err
			},
			func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
				var n int
				err := tx.QueryRow(ctx, `SELECT count(*) FROM comment_todos WHERE id = $1`, id).Scan(&n)
				return n == 1, err
			}, dbtest.PrivateOnly())
	})
	for _, table := range []string{"comment_threads", "comments"} {
		t.Run(table, func(t *testing.T) {
			dbtest.AssertIsolation(t, d,
				func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
					doc, err := insertDocument(ctx, tx, s, v, "x")
					if err != nil {
						return uuid.Nil, err
					}
					var th uuid.UUID
					if err := tx.QueryRow(ctx, `INSERT INTO comment_threads (owner_id, household_id, visibility, subject_kind, subject_id)
						VALUES ($1, $2, $3, 'document', $4) RETURNING id`, s.UserID, s.HouseholdID, string(v), doc).Scan(&th); err != nil {
						return uuid.Nil, err
					}
					if table == "comment_threads" {
						return th, nil
					}
					var id uuid.UUID
					err = tx.QueryRow(ctx, `INSERT INTO comments (owner_id, household_id, visibility, thread_id, subject_kind, subject_id, body)
						VALUES ($1, $2, 'private', $3, '', gen_random_uuid(), 'hello') RETURNING id`, s.UserID, s.HouseholdID, th).Scan(&id)
					return id, err
				},
				func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
					var n int
					err := tx.QueryRow(ctx, `SELECT count(*) FROM `+table+` WHERE id = $1`, id).Scan(&n)
					return n == 1, err
				})
		})
	}
}
