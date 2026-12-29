package inventory

import (
	"context"
	"crypto/rand"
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

	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/contents"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	deinventory "github.com/siriusfreak/lifeholder/packs/de/regimes/inventory"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

func dec(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func decp(s string) *decimal.Decimal {
	d := dec(s)
	return &d
}

func day(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return t
}

func dayp(s string) *time.Time {
	t := day(s)
	return &t
}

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
		if strings.HasPrefix(k, s.UserID.String()+"|") && !f.closed[k] {
			out[t.DedupeKey] = t
		}
	}
	return out
}

// fakeSources serves fixed source records per user.
type fakeSources struct {
	purchases map[uuid.UUID][]SourcePurchase
	orders    map[uuid.UUID][]SourceOrder
	receipts  map[uuid.UUID][]SourceReceipt
	policies  map[uuid.UUID][]Policy
	rents     map[uuid.UUID][]RentContract
	texts     map[uuid.UUID]string
	files     map[uuid.UUID]string // document id → content
}

func newFakeSources() *fakeSources {
	return &fakeSources{purchases: map[uuid.UUID][]SourcePurchase{}, orders: map[uuid.UUID][]SourceOrder{},
		receipts: map[uuid.UUID][]SourceReceipt{}, policies: map[uuid.UUID][]Policy{}, rents: map[uuid.UUID][]RentContract{},
		texts: map[uuid.UUID]string{}, files: map[uuid.UUID]string{}}
}

func (f *fakeSources) InventoryPurchases(_ context.Context, s scope.Scope, _ int) ([]SourcePurchase, error) {
	return f.purchases[s.UserID], nil
}

func (f *fakeSources) InventoryOrders(_ context.Context, s scope.Scope) ([]SourceOrder, error) {
	return f.orders[s.UserID], nil
}

func (f *fakeSources) InventoryReceipts(_ context.Context, s scope.Scope, _ time.Time) ([]SourceReceipt, error) {
	return f.receipts[s.UserID], nil
}

func (f *fakeSources) HausratPolicies(_ context.Context, s scope.Scope) ([]Policy, error) {
	return f.policies[s.UserID], nil
}

func (f *fakeSources) RentContracts(_ context.Context, s scope.Scope) ([]RentContract, error) {
	return f.rents[s.UserID], nil
}

func (f *fakeSources) DocumentText(_ context.Context, _ scope.Scope, id uuid.UUID) (string, error) {
	t, ok := f.texts[id]
	if !ok {
		return "", errors.New("not found")
	}
	return t, nil
}

func (f *fakeSources) OpenDocument(_ context.Context, _ scope.Scope, id uuid.UUID) (File, error) {
	c, ok := f.files[id]
	if !ok {
		return File{}, errors.New("not found")
	}
	return File{Body: io.NopCloser(strings.NewReader(c)), MIMEType: "application/pdf", Filename: "Rechnung " + id.String()[:4] + ".pdf",
		Size: int64(len(c))}, nil
}

func (f *fakeSources) all() Sources {
	return Sources{Purchases: f, Orders: f, Receipts: f, Policies: f, Texts: f, Files: f}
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

// newFixture builds the module with the German contents check (the household of a German
// installation); opts change its deps.
func newFixture(t *testing.T, opts ...func(*Deps)) *fixture {
	t.Helper()
	d := dbtest.New(t)
	f := &fixture{db: d, hh: d.SeedHousehold(t), jobs: &recordingInserter{}, tasks: newFakeTasks(), src: newFakeSources(),
		clock: clock.NewFake(time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC))}
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	deps := Deps{DB: d, Publisher: events.NewOutbox(catalog, f.jobs, f.clock), Jobs: f.jobs, Sources: f.src.all(),
		Tasks: f.tasks, Contents: regimes.Fixed[contents.Check](deinventory.Check{}), Clock: f.clock, Location: time.UTC,
		Logger: discard}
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

// document inserts a document row owned by s.
func (f *fixture) document(t *testing.T, s scope.Scope, v scope.Visibility, title string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	sum := make([]byte, 32)
	_, _ = rand.Read(sum)
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `INSERT INTO documents (owner_id, household_id, visibility, blob_key, sha256,
				mime_type, size_bytes, filename, title, source)
			VALUES ($1, $2, $3, gen_random_uuid(), $4, 'application/pdf', 10, 'r.pdf', $5, 'upload') RETURNING id`,
			s.UserID, s.HouseholdID, string(v), sum, title).Scan(&id)
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func (f *fixture) count(t *testing.T, s scope.Scope, q string, args ...any) int {
	t.Helper()
	var n int
	if err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), q, args...).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}
