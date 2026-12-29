package receivables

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
	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/rentlaw"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	derent "github.com/siriusfreak/lifeholder/packs/de/regimes/rent"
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
	if _, ok := f.tasks[k]; ok && !f.closed[k] {
		f.closed[k] = true
		return true, nil
	}
	return false, nil
}

// open lists the owner's open to-dos by key.
func (f *fakeTasks) open(s scope.Scope) map[string]tasksport.NewTask {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]tasksport.NewTask{}
	for k, t := range f.tasks {
		if f.owner[k] == s.UserID && !f.closed[k] {
			out[t.DedupeKey] = t
		}
	}
	return out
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

// fakeBookings serves what each member sees (a shared booking is added for both).
type fakeBookings struct {
	mu sync.Mutex
	by map[uuid.UUID][]finport.Booking
}

func (f *fakeBookings) add(owner scope.Scope, b finport.Booking, alsoFor ...scope.Scope) finport.Booking {
	f.mu.Lock()
	defer f.mu.Unlock()
	if b.ID == uuid.Nil {
		b.ID = uuid.New()
	}
	b.OwnerID = owner.UserID
	if b.Currency == "" {
		b.Currency = "EUR"
	}
	f.by[owner.UserID] = append(f.by[owner.UserID], b)
	for _, s := range alsoFor {
		f.by[s.UserID] = append(f.by[s.UserID], b)
	}
	return b
}

func (f *fakeBookings) Bookings(_ context.Context, s scope.Scope, fl finport.BookingFilter) ([]finport.Booking, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []finport.Booking
	for _, b := range f.by[s.UserID] {
		if !b.BookingDate.Before(fl.Since) && (!fl.OwnOnly || b.OwnerID == s.UserID) {
			out = append(out, b)
		}
	}
	return out, nil
}

func (f *fakeBookings) BookingAccounts(context.Context, scope.Scope) ([]finport.AccountRef, error) {
	return nil, nil
}

type fakeContracts struct{ list []RentContract }

func (f *fakeContracts) RentContracts(context.Context, scope.Scope) ([]RentContract, error) {
	return f.list, nil
}

// fakeStories records attachments; credits lists the story credits per outgoing booking.
type fakeStories struct {
	mu       sync.Mutex
	credits  map[uuid.UUID][]uuid.UUID
	members  map[uuid.UUID]bool // bookings in some story
	attached []string
}

func (f *fakeStories) StoryMembers(context.Context, scope.Scope, time.Time) (map[uuid.UUID]bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[uuid.UUID]bool{}
	for id := range f.members {
		out[id] = true
	}
	for _, cs := range f.credits {
		for _, id := range cs {
			out[id] = true
		}
	}
	return out, nil
}

func (f *fakeStories) StoryCredits(_ context.Context, _ scope.Scope, id uuid.UUID) ([]uuid.UUID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.credits[id], nil
}

func (f *fakeStories) Attach(_ context.Context, _ scope.Scope, origin, credit uuid.UUID, role string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.attached = append(f.attached, origin.String()+">"+credit.String()+":"+role)
	return nil
}

type fixture struct {
	db        *dbtest.DB
	hh        dbtest.Household
	jobs      *recordingInserter
	tasks     *fakeTasks
	cal       *fakeCalendar
	bookings  *fakeBookings
	contracts *fakeContracts
	stories   *fakeStories
	clock     *clock.Fake
	svc       *Service
}

func at(d string) time.Time { return day(d).Add(9 * time.Hour) }

func newFixture(t *testing.T, now time.Time) *fixture {
	t.Helper()
	d := dbtest.New(t)
	f := &fixture{db: d, hh: d.SeedHousehold(t), jobs: &recordingInserter{}, tasks: newFakeTasks(),
		cal: &fakeCalendar{by: map[uuid.UUID][]CalendarEvent{}}, bookings: &fakeBookings{by: map[uuid.UUID][]finport.Booking{}},
		contracts: &fakeContracts{}, stories: &fakeStories{credits: map[uuid.UUID][]uuid.UUID{}}, clock: clock.NewFake(now)}
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	m, err := New(Deps{RentLaw: regimes.Fixed[rentlaw.Law](derent.Law{}), DB: d, Publisher: events.NewOutbox(catalog, f.jobs, f.clock), Jobs: f.jobs, Bookings: f.bookings,
		Calendar: f.cal, Contracts: f.contracts, Stories: f.stories, Tasks: f.tasks, Clock: f.clock, Location: time.UTC,
		Logger: discard})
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

func (f *fixture) events(t *testing.T, s scope.Scope) []string {
	t.Helper()
	var out []string
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		rows, err := tx.Query(context.Background(), `SELECT kind FROM events WHERE kind LIKE 'receivable.%' ORDER BY created_at, id`)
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
