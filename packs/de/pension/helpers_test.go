package pension

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/shopspring/decimal"

	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	payde "github.com/siriusfreak/lifeholder/internal/payroll/port/de"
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

func (f *fakeTasks) get(s scope.Scope, key string) (tasksport.NewTask, bool, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := s.UserID.String() + "|" + key
	t, ok := f.tasks[k]
	return t, ok, f.closed[k]
}

func (f *fakeTasks) count(s scope.Scope) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for k := range f.tasks {
		if len(k) > 36 && k[:36] == s.UserID.String() {
			n++
		}
	}
	return n
}

type fakeDocs struct {
	mu sync.Mutex
	by map[uuid.UUID][]Document
}

func (f *fakeDocs) PensionDocuments(_ context.Context, s scope.Scope) ([]Document, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Document(nil), f.by[s.UserID]...), nil
}

type fakeRegister struct {
	by map[uuid.UUID][]RegisterProduct
}

func (f *fakeRegister) PensionPolicies(_ context.Context, s scope.Scope) ([]RegisterProduct, error) {
	return f.by[s.UserID], nil
}

// figs are German figures as payroll fills them (key, amount, key, amount, ...): the module reads
// them through payroll/port/de, never the German fields.
func figs(kv ...string) map[string]decimal.Decimal {
	out := map[string]decimal.Decimal{}
	for i := 0; i+1 < len(kv); i += 2 {
		out[kv[i]] = dec(kv[i+1])
	}
	return out
}

// Keys of the German figures the tests set.
const (
	keyRV  = payde.KeyRV
	keyBAV = payde.KeyBAV
)

// fakePayroll serves KV contributions, wage summaries and salary matches per person.
type fakePayroll struct {
	kv     map[uuid.UUID][]payport.KVContribution
	wages  map[uuid.UUID][]payport.WageSummary
	salary map[uuid.UUID][]payport.SalaryMatch
}

func (f *fakePayroll) KVContributions(_ context.Context, s scope.Scope, year int) ([]payport.KVContribution, error) {
	var out []payport.KVContribution
	for _, c := range f.kv[s.UserID] {
		if c.Period.Year() == year {
			out = append(out, c)
		}
	}
	return out, nil
}

func (f *fakePayroll) AnnualWageSummary(_ context.Context, s scope.Scope, year int) ([]payport.WageSummary, error) {
	var out []payport.WageSummary
	for _, w := range f.wages[s.UserID] {
		if w.Year == year {
			out = append(out, w)
		}
	}
	return out, nil
}

func (f *fakePayroll) SalaryMatches(_ context.Context, s scope.Scope, year int) ([]payport.SalaryMatch, error) {
	var out []payport.SalaryMatch
	for _, m := range f.salary[s.UserID] {
		if m.Period.Year() == year {
			out = append(out, m)
		}
	}
	return out, nil
}

func (f *fakePayroll) SalaryForTransactions(context.Context, scope.Scope, []uuid.UUID) ([]payport.SalaryMatch, error) {
	return nil, errors.New("not used")
}

type fixture struct {
	db    *dbtest.DB
	hh    dbtest.Household
	jobs  *recordingInserter
	tasks *fakeTasks
	docs  *fakeDocs
	reg   *fakeRegister
	pay   *fakePayroll
	clock *clock.Fake
	svc   *Service
}

func newFixture(t *testing.T, now time.Time) *fixture {
	t.Helper()
	d := dbtest.New(t)
	f := &fixture{db: d, hh: d.SeedHousehold(t), jobs: &recordingInserter{}, tasks: newFakeTasks(),
		docs: &fakeDocs{by: map[uuid.UUID][]Document{}}, reg: &fakeRegister{by: map[uuid.UUID][]RegisterProduct{}},
		pay: &fakePayroll{kv: map[uuid.UUID][]payport.KVContribution{}, wages: map[uuid.UUID][]payport.WageSummary{},
			salary: map[uuid.UUID][]payport.SalaryMatch{}}, clock: clock.NewFake(now)}
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	m, err := New(Deps{DB: d, Publisher: events.NewOutbox(catalog, f.jobs, f.clock), Jobs: f.jobs, Documents: f.docs,
		Register: f.reg, KV: f.pay, Wages: f.pay, Salary: f.pay, Tasks: f.tasks, Clock: f.clock, Location: time.UTC,
		Logger: discard})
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
		rows, err := tx.Query(context.Background(), `SELECT kind FROM events WHERE kind LIKE 'pension.%' ORDER BY created_at, id`)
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
