package budget

import (
	"context"
	"io"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/shopspring/decimal"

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

// open lists the owner's open tasks by key.
func (f *fakeTasks) open(s scope.Scope) map[string]tasksport.NewTask {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]tasksport.NewTask{}
	for k, t := range f.tasks {
		if k[:36] == s.UserID.String() && !f.closed[k] {
			out[t.DedupeKey] = t
		}
	}
	return out
}

// fakeFinance serves bookings and accounts the way RLS would: a member sees their own rows and
// the household's shared ones.
type fakeFinance struct {
	mu       sync.Mutex
	hh       dbtest.Household
	outflows []finport.Outflow
	accounts []finport.AccountBalance
}

func (f *fakeFinance) sees(s scope.Scope, owner uuid.UUID, shared bool) bool {
	return owner == s.UserID || (shared && (s.UserID == f.hh.A.UserID || s.UserID == f.hh.B.UserID))
}

func (f *fakeFinance) Outflows(_ context.Context, s scope.Scope, fl finport.OutflowFilter) ([]finport.Outflow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	scan := fl.IDs == nil || !fl.From.IsZero() || !fl.To.IsZero()
	var out []finport.Outflow
	for _, o := range f.outflows {
		if !f.sees(s, o.OwnerID, o.Shared) {
			continue
		}
		in := slices.Contains(fl.IDs, o.ID)
		if scan && (fl.From.IsZero() || !o.BookingDate.Before(fl.From)) && (fl.To.IsZero() || !o.BookingDate.After(fl.To)) &&
			(fl.WithInflows || o.Amount.IsNegative()) {
			in = true
		}
		if in {
			out = append(out, o)
		}
	}
	return out, nil
}

func (f *fakeFinance) AccountBalances(_ context.Context, s scope.Scope) ([]finport.AccountBalance, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []finport.AccountBalance
	for _, a := range f.accounts {
		if f.sees(s, a.OwnerID, a.Shared) {
			out = append(out, a)
		}
	}
	return out, nil
}

func (f *fakeFinance) account(owner uuid.UUID, shared bool, kind, balance string) uuid.UUID {
	f.mu.Lock()
	defer f.mu.Unlock()
	a := finport.AccountBalance{ID: uuid.New(), OwnerID: owner, Name: kind + " account", Kind: kind, Currency: "EUR", Shared: shared}
	if balance != "" {
		b := decimal.RequireFromString(balance)
		a.Balance = &b
	}
	f.accounts = append(f.accounts, a)
	return a.ID
}

func (f *fakeFinance) setBalance(id uuid.UUID, balance string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.accounts {
		if f.accounts[i].ID == id {
			b := decimal.RequireFromString(balance)
			f.accounts[i].Balance = &b
		}
	}
}

func (f *fakeFinance) book(owner, account uuid.UUID, shared bool, day, amount, cat string) uuid.UUID {
	f.mu.Lock()
	defer f.mu.Unlock()
	o := out(owner, account, shared, day, amount, cat)
	f.outflows = append(f.outflows, o)
	return o.ID
}

type fakeSalary struct {
	mu sync.Mutex
	by map[uuid.UUID][]payport.SalaryMatch
}

func (f *fakeSalary) SalaryMatches(_ context.Context, s scope.Scope, year int) ([]payport.SalaryMatch, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []payport.SalaryMatch
	for _, m := range f.by[s.UserID] {
		if m.BookingDate != nil && m.BookingDate.Year() == year {
			out = append(out, m)
		}
	}
	return out, nil
}

func (f *fakeSalary) SalaryForTransactions(context.Context, scope.Scope, []uuid.UUID) ([]payport.SalaryMatch, error) {
	return nil, nil
}

type fixture struct {
	db     *dbtest.DB
	hh     dbtest.Household
	jobs   *recordingInserter
	tasks  *fakeTasks
	fin    *fakeFinance
	salary *fakeSalary
	clock  *clock.Fake
	svc    *Service
	mod    *Module
}

func newFixture(t *testing.T, now time.Time) *fixture {
	t.Helper()
	d := dbtest.New(t)
	hh := d.SeedHousehold(t)
	f := &fixture{db: d, hh: hh, jobs: &recordingInserter{}, tasks: newFakeTasks(), fin: &fakeFinance{hh: hh},
		salary: &fakeSalary{by: map[uuid.UUID][]payport.SalaryMatch{}}, clock: clock.NewFake(now)}
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	m, err := New(Deps{DB: d, Publisher: events.NewOutbox(catalog, f.jobs, f.clock), Jobs: f.jobs, Spending: f.fin,
		Accounts: f.fin, Salary: f.salary, Tasks: f.tasks,
		CategoryName: func(key, locale string) string { return locale + ":" + key }, Clock: f.clock, Location: time.UTC, Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	f.svc, f.mod = m.Service(), m
	return f
}

func (f *fixture) overview(t *testing.T, s scope.Scope) Overview {
	t.Helper()
	o, err := f.svc.Overview(context.Background(), s, nil)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func (f *fixture) check(t *testing.T, s scope.Scope) CheckResult {
	t.Helper()
	r, err := f.svc.Check(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	return r
}
