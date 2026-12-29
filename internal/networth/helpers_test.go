package networth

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
	identityport "github.com/siriusfreak/lifeholder/internal/identity/port"
	investport "github.com/siriusfreak/lifeholder/internal/invest/port"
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

func (r *recordingInserter) snapshots() []SnapshotArgs {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []SnapshotArgs
	for _, a := range r.args {
		if c, ok := a.(SnapshotArgs); ok {
			out = append(out, c)
		}
	}
	return out
}

func (r *recordingInserter) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.args = nil
}

// fakeTasks dedupes by key per owner like the tasks module.
type fakeTasks struct {
	mu     sync.Mutex
	tasks  map[string]tasksport.NewTask
	closed map[string]bool
}

func newFakeTasks() *fakeTasks {
	return &fakeTasks{tasks: map[string]tasksport.NewTask{}, closed: map[string]bool{}}
}

func (f *fakeTasks) CreateTask(_ context.Context, s scope.Scope, t tasksport.NewTask) (uuid.UUID, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := s.UserID.String() + "|" + t.DedupeKey
	_, existed := f.tasks[k]
	if !existed {
		f.tasks[k] = t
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

func (f *fakeTasks) get(s scope.Scope, key string) (tasksport.NewTask, bool, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := s.UserID.String() + "|" + key
	t, ok := f.tasks[k]
	return t, ok, f.closed[k]
}

// fakeFinance answers like finance under RLS: the caller's own accounts and every shared one.
type fakeFinance struct {
	mu       sync.Mutex
	accounts []finport.AccountBalance
	bookings []finport.Booking
}

func (f *fakeFinance) visible(s scope.Scope) map[uuid.UUID]finport.AccountBalance {
	out := map[uuid.UUID]finport.AccountBalance{}
	for _, a := range f.accounts {
		if a.Shared || a.OwnerID == s.UserID {
			out[a.ID] = a
		}
	}
	return out
}

func (f *fakeFinance) AccountBalances(_ context.Context, s scope.Scope) ([]finport.AccountBalance, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	vis := f.visible(s)
	var out []finport.AccountBalance
	for _, a := range f.accounts {
		if _, ok := vis[a.ID]; ok {
			out = append(out, a)
		}
	}
	return out, nil
}

func (*fakeFinance) OpenInvoices(context.Context, scope.Scope) ([]finport.OpenInvoice, error) {
	return nil, nil
}

func (f *fakeFinance) Bookings(_ context.Context, s scope.Scope, filter finport.BookingFilter) ([]finport.Booking, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	vis := f.visible(s)
	var out []finport.Booking
	for _, b := range f.bookings {
		if !filter.Since.IsZero() && b.BookingDate.Before(filter.Since) {
			continue
		}
		if _, ok := vis[b.AccountID]; ok {
			out = append(out, b)
		}
	}
	return out, nil
}

func (*fakeFinance) BookingAccounts(context.Context, scope.Scope) ([]finport.AccountRef, error) {
	return nil, nil
}

func (f *fakeFinance) add(a finport.AccountBalance) finport.AccountBalance {
	f.mu.Lock()
	defer f.mu.Unlock()
	if a.ID == uuid.Nil {
		a.ID = uuid.New()
	}
	if a.Kind == "" {
		a.Kind = "checking"
	}
	f.accounts = append(f.accounts, a)
	return a
}

// fakeValuations values broker accounts constantly, under the same visibility rule.
type fakeValuations struct {
	accounts []investport.Valuation
}

func (f *fakeValuations) Valuations(_ context.Context, s scope.Scope, days []time.Time) ([]investport.Valuation, error) {
	var out []investport.Valuation
	for _, a := range f.accounts {
		if a.Visibility != scope.Household && a.OwnerID != s.UserID {
			continue
		}
		for _, d := range days {
			v := a
			v.Day = d
			out = append(out, v)
		}
	}
	return out, nil
}

// fakeClaims is the receivables port until that module lands.
type fakeClaims struct{ claims []Claim }

func (f *fakeClaims) Claims(_ context.Context, s scope.Scope) ([]Claim, error) {
	var out []Claim
	for _, c := range f.claims {
		if c.Shared || c.OwnerID == s.UserID {
			out = append(out, c)
		}
	}
	return out, nil
}

type fixture struct {
	db     *dbtest.DB
	hh     dbtest.Household
	jobs   *recordingInserter
	tasks  *fakeTasks
	fin    *fakeFinance
	vals   *fakeValuations
	claims *fakeClaims
	clock  *clock.Fake
	svc    *Service
	mod    *Module
}

func newFixture(t *testing.T, now time.Time) *fixture {
	t.Helper()
	d := dbtest.New(t)
	f := &fixture{db: d, hh: d.SeedHousehold(t), jobs: &recordingInserter{}, tasks: newFakeTasks(), fin: &fakeFinance{},
		vals: &fakeValuations{}, claims: &fakeClaims{}, clock: clock.NewFake(now)}
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	f.mod, err = New(Deps{DB: d, Publisher: events.NewOutbox(catalog, f.jobs, f.clock), Jobs: f.jobs, Tasks: f.tasks,
		Clock: f.clock, Location: time.UTC, Logger: discard,
		Sources: Sources{Finance: f.fin, Bookings: f.fin, Valuations: f.vals, Receivables: f.claims,
			HistoryStart: identityport.Fixed(d2("2026-09-01"))}})
	if err != nil {
		t.Fatal(err)
	}
	f.svc = f.mod.Service()
	return f
}

func d2(s string) time.Time { return d(s) }

func (f *fixture) snapshot(t *testing.T, s scope.Scope) {
	t.Helper()
	if _, err := f.svc.Snapshot(context.Background(), s, true); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) overview(t *testing.T, s scope.Scope, v View) Overview {
	t.Helper()
	o, err := f.svc.Overview(context.Background(), s, v)
	if err != nil {
		t.Fatal(err)
	}
	return o
}
