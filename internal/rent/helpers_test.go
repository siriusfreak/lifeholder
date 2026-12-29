package rent

import (
	"context"
	"crypto/sha256"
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
	_ "github.com/siriusfreak/lifeholder/internal/platform/region/de"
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
	if !existed || f.closed[k] {
		f.tasks[k], f.owner[k] = t, s.UserID
		delete(f.closed, k)
		return uuid.New(), true, nil
	}
	return uuid.New(), false, nil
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

// fakeBookings serves what each member sees (a shared booking is added for both).
type fakeBookings struct {
	mu sync.Mutex
	by map[uuid.UUID][]finport.Booking
}

func (f *fakeBookings) add(owner scope.Scope, b finport.Booking, alsoFor ...scope.Scope) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b.OwnerID = owner.UserID
	f.by[owner.UserID] = append(f.by[owner.UserID], b)
	for _, s := range alsoFor {
		f.by[s.UserID] = append(f.by[s.UserID], b)
	}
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

type fakeContracts struct{ by map[uuid.UUID][]RentContract }

func (f *fakeContracts) RentContracts(_ context.Context, s scope.Scope) ([]RentContract, error) {
	return f.by[s.UserID], nil
}

type fakeStatements struct {
	by map[uuid.UUID][]SourceStatement
}

func (f *fakeStatements) OwnStatements(_ context.Context, s scope.Scope) ([]SourceStatement, error) {
	return f.by[s.UserID], nil
}

type fixture struct {
	db         *dbtest.DB
	hh         dbtest.Household
	jobs       *recordingInserter
	tasks      *fakeTasks
	bookings   *fakeBookings
	contracts  *fakeContracts
	statements *fakeStatements
	clock      *clock.Fake
	svc        *Service
}

// newFixture builds the module with the German rent law; region/de makes region.Default() DE-BE,
// so the household is in Berlin (Deps.Regions stays nil). opts change its deps.
func newFixture(t *testing.T, now time.Time, opts ...func(*Deps)) *fixture {
	t.Helper()
	d := dbtest.New(t)
	f := &fixture{db: d, hh: d.SeedHousehold(t), jobs: &recordingInserter{}, tasks: newFakeTasks(),
		bookings: &fakeBookings{by: map[uuid.UUID][]finport.Booking{}}, contracts: &fakeContracts{by: map[uuid.UUID][]RentContract{}},
		statements: &fakeStatements{by: map[uuid.UUID][]SourceStatement{}}, clock: clock.NewFake(now)}
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	deps := Deps{DB: d, Publisher: events.NewOutbox(catalog, f.jobs, f.clock), Jobs: f.jobs, Bookings: f.bookings,
		Contracts: f.contracts, Statements: f.statements, Tasks: f.tasks, Law: regimes.Fixed[rentlaw.Law](derent.Law{}),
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

func (f *fixture) check(t *testing.T, s scope.Scope) CheckResult {
	t.Helper()
	res, err := f.svc.Check(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func (f *fixture) overview(t *testing.T, s scope.Scope) Overview {
	t.Helper()
	o, err := f.svc.Overview(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func (f *fixture) document(t *testing.T, s scope.Scope, v scope.Visibility) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		var err error
		id, err = insertDocument(context.Background(), tx, s, v)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func insertDocument(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
	sum := sha256.Sum256([]byte(uuid.NewString()))
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO documents (owner_id, household_id, visibility, blob_key, sha256, mime_type,
		size_bytes, title, source) VALUES ($1, $2, $3, gen_random_uuid(), $4, 'application/pdf', 1, 'Betriebskostenabrechnung', 'upload')
		RETURNING id`, s.UserID, s.HouseholdID, string(v), sum[:]).Scan(&id)
	return id, err
}

func at(d string) time.Time { return day(d).Add(9 * time.Hour) }

func boolp(b bool) *bool { return &b }
