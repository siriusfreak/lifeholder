package health

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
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

func (r *recordingInserter) checks() []CheckArgs {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []CheckArgs
	for _, a := range r.args {
		if c, ok := a.(CheckArgs); ok {
			out = append(out, c)
		}
	}
	return out
}

// fakeTasks dedupes by key per owner like the tasks module.
type fakeTasks struct {
	mu     sync.Mutex
	tasks  map[string]tasksport.NewTask
	owner  map[string]uuid.UUID
	closed map[string]bool
}

func newFakeTasks() *fakeTasks {
	return &fakeTasks{tasks: map[string]tasksport.NewTask{}, owner: map[string]uuid.UUID{}, closed: map[string]bool{}}
}

func (f *fakeTasks) CreateTask(_ context.Context, s scope.Scope, t tasksport.NewTask) (uuid.UUID, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := s.UserID.String() + "|" + t.DedupeKey
	_, existed := f.tasks[k]
	if !existed {
		f.tasks[k] = t
		f.owner[k] = s.UserID
	}
	return uuid.New(), !existed, nil
}

func (f *fakeTasks) CloseTask(_ context.Context, s scope.Scope, key string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := s.UserID.String() + "|" + key
	_, ok := f.tasks[k]
	if ok && !f.closed[k] {
		f.closed[k] = true
		return true, nil
	}
	return false, nil
}

func (f *fakeTasks) of(s scope.Scope) map[string]tasksport.NewTask {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]tasksport.NewTask{}
	for k, t := range f.tasks {
		if f.owner[k] == s.UserID {
			out[t.DedupeKey] = t
		}
	}
	return out
}

func (f *fakeTasks) isClosed(s scope.Scope, key string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closed[s.UserID.String()+"|"+key]
}

// fakeKV serves payslip KV contributions per person.
type fakeKV struct {
	mu sync.Mutex
	by map[uuid.UUID][]payport.KVContribution
}

func (f *fakeKV) KVContributions(_ context.Context, s scope.Scope, year int) ([]payport.KVContribution, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []payport.KVContribution
	for _, c := range f.by[s.UserID] {
		if c.Period.Year() == year {
			out = append(out, c)
		}
	}
	return out, nil
}

type fakeCalendar struct {
	mu sync.Mutex
	by map[uuid.UUID][]CalendarEvent
}

func (f *fakeCalendar) CalendarEvents(_ context.Context, s scope.Scope, from, to time.Time) ([]CalendarEvent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []CalendarEvent
	for _, e := range f.by[s.UserID] {
		if !e.Day.Before(from) && e.Day.Before(to) {
			out = append(out, e)
		}
	}
	return out, nil
}

type fakeBookings struct {
	mu sync.Mutex
	by map[uuid.UUID][]finport.Booking
}

func (f *fakeBookings) Bookings(_ context.Context, s scope.Scope, fl finport.BookingFilter) ([]finport.Booking, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []finport.Booking
	for _, b := range f.by[s.UserID] {
		if !b.BookingDate.Before(fl.Since) {
			out = append(out, b)
		}
	}
	return out, nil
}

func (f *fakeBookings) BookingAccounts(context.Context, scope.Scope) ([]finport.AccountRef, error) {
	return nil, nil
}

type fixture struct {
	db       *dbtest.DB
	hh       dbtest.Household
	jobs     *recordingInserter
	tasks    *fakeTasks
	kv       *fakeKV
	cal      *fakeCalendar
	bookings *fakeBookings
	clock    *clock.Fake
	svc      *Service
}

func newFixture(t *testing.T, now time.Time) *fixture {
	t.Helper()
	d := dbtest.New(t)
	f := &fixture{db: d, hh: d.SeedHousehold(t), jobs: &recordingInserter{}, tasks: newFakeTasks(),
		kv: &fakeKV{by: map[uuid.UUID][]payport.KVContribution{}}, cal: &fakeCalendar{by: map[uuid.UUID][]CalendarEvent{}},
		bookings: &fakeBookings{by: map[uuid.UUID][]finport.Booking{}}, clock: clock.NewFake(now)}
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	m, err := New(Deps{DB: d, Publisher: events.NewOutbox(catalog, f.jobs, f.clock), Jobs: f.jobs, KV: f.kv,
		Calendar: f.cal, Bookings: f.bookings, Tasks: f.tasks, Clock: f.clock, Location: time.UTC, Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	f.svc = m.Service()
	return f
}

func (f *fixture) events(t *testing.T, s scope.Scope) []string {
	t.Helper()
	var out []string
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		rows, err := tx.Query(context.Background(), `SELECT kind FROM events WHERE kind LIKE 'health.%' ORDER BY created_at, id`)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}
