package utilities

import (
	"context"
	"encoding/json"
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
	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/utilitylaw"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	deutilities "github.com/siriusfreak/lifeholder/packs/de/regimes/utilities"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/llm"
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

func (r *recordingInserter) runsFor(id uuid.UUID) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, a := range r.args {
		if x, ok := a.(RunArgs); ok && x.UserID == id {
			n++
		}
	}
	return n
}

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

// fakeBookings returns the member's own bookings (what OwnOnly asks for).
type fakeBookings struct {
	mu sync.Mutex
	bs []finport.Booking
}

func (f *fakeBookings) Bookings(_ context.Context, s scope.Scope, fl finport.BookingFilter) ([]finport.Booking, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []finport.Booking
	for _, b := range f.bs {
		if b.OwnerID == s.UserID || (!fl.OwnOnly && b.Shared) {
			out = append(out, b)
		}
	}
	return out, nil
}

func (f *fakeBookings) BookingAccounts(context.Context, scope.Scope) ([]finport.AccountRef, error) {
	return nil, nil
}

type fakeExtractor struct {
	answer string
	calls  int
	// letters answers the energy-letter pass by the letter's text (the fixture's .json).
	letters     map[string]string
	letterCalls int
	letterTexts []string
}

func (f *fakeExtractor) Extract(_ context.Context, req llm.ExtractRequest) (*llm.Extraction, error) {
	if req.Task == LetterTask {
		f.letterCalls++
		f.letterTexts = append(f.letterTexts, req.Text)
		if len(req.Attachments) != 0 {
			return nil, errors.New("a letter is sent as text only")
		}
		for text, answer := range f.letters {
			if strings.Contains(req.Text, text) {
				return &llm.Extraction{JSON: json.RawMessage(answer), Provider: "fake", Model: "fake"}, nil
			}
		}
		return nil, errors.New("no fake answer")
	}
	f.calls++
	if len(req.Attachments) != 1 || req.Task != ScanTask {
		return nil, errors.New("unexpected request")
	}
	return &llm.Extraction{JSON: json.RawMessage(f.answer)}, nil
}

type fixture struct {
	db    *dbtest.DB
	hh    dbtest.Household
	jobs  *recordingInserter
	tasks *fakeTasks
	bk    *fakeBookings
	ex    *fakeExtractor
	clk   *clock.Fake
	svc   *Service
}

// newFixture builds the module with the German energy-supply law; opts change its deps.
func newFixture(t *testing.T, now string, opts ...func(*Deps)) *fixture {
	t.Helper()
	d := dbtest.New(t)
	f := &fixture{db: d, hh: d.SeedHousehold(t), jobs: &recordingInserter{},
		tasks: &fakeTasks{tasks: map[string]tasksport.NewTask{}, closed: map[string]bool{}}, bk: &fakeBookings{},
		ex: &fakeExtractor{}, clk: clock.NewFake(day(now).Add(9 * time.Hour))}
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	deps := Deps{Law: regimes.Fixed[utilitylaw.Law](deutilities.Law{}), DB: d, Publisher: events.NewOutbox(catalog, f.jobs, f.clk),
		Jobs: f.jobs, Bookings: f.bk, Tasks: f.tasks, Extractor: f.ex, Clock: f.clk, Logger: discard}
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

func (f *fixture) overview(t *testing.T, s scope.Scope) Overview {
	t.Helper()
	o, err := f.svc.Overview(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func (f *fixture) run(t *testing.T, s scope.Scope) RunResult {
	t.Helper()
	r, err := f.svc.Run(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func strom() Input {
	return Input{Kind: KindElectricity, Provider: "Neustrom AG", Payee: "Neustrom", MeterNumber: "1ESY 0012 3456",
		UnitPriceCt: dec("32"), BasePriceYear: dec("120"), Abschlag: dec("90"), PeriodStart: ptr(day("2026-01-01")),
		GuaranteeUntil: ptr(day("2026-12-31")), Reminders: true}
}

func TestContractReadingsPaymentsAndTasks(t *testing.T) {
	f := newFixture(t, "2026-03-20")
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	c, err := f.svc.Create(ctx, a, strom())
	if err != nil {
		t.Fatal(err)
	}
	if c.Visibility != scope.Household || f.jobs.runsFor(a.UserID) == 0 {
		t.Fatalf("created %+v", c)
	}
	// Either member adds readings to the shared contract.
	for i, r := range []struct {
		who scope.Scope
		day string
		v   string
	}{{a, "2026-01-01", "10000"}, {b, "2026-02-01", "10248"}, {a, "2026-03-15", "10584"}} {
		if _, err := f.svc.AddReading(ctx, r.who, c.ID, ReadingInput{ReadOn: day(r.day), Value: decimal.RequireFromString(r.v)}); err != nil {
			t.Fatalf("reading %d: %v", i, err)
		}
	}
	// A's Abschläge from a private account, B's one-off from theirs; an unrelated debit and a Nachzahlung are ignored.
	acc := uuid.New()
	f.bk.bs = []finport.Booking{
		{ID: uuid.New(), OwnerID: a.UserID, AccountID: acc, AccountName: "A Giro privat", BookingDate: day("2026-01-15"), Amount: decimal.NewFromInt(-90), Currency: "EUR", Name: "Neustrom AG"},
		{ID: uuid.New(), OwnerID: a.UserID, AccountID: acc, AccountName: "A Giro privat", BookingDate: day("2026-02-15"), Amount: decimal.NewFromInt(-90), Currency: "EUR", Name: "NEUSTROM"},
		{ID: uuid.New(), OwnerID: a.UserID, AccountID: acc, BookingDate: day("2026-02-20"), Amount: decimal.NewFromInt(-400), Currency: "EUR", Name: "Neustrom Nachzahlung"},
		{ID: uuid.New(), OwnerID: a.UserID, AccountID: acc, BookingDate: day("2026-02-21"), Amount: decimal.NewFromInt(-12), Currency: "EUR", Name: "REWE"},
		{ID: uuid.New(), OwnerID: b.UserID, AccountID: uuid.New(), AccountName: "B privat", BookingDate: day("2026-03-15"), Amount: decimal.NewFromInt(-90), Currency: "EUR", Name: "Neustrom"},
	}
	if r := f.run(t, a); r.Payments != 2 {
		t.Errorf("A's run %+v", r)
	}
	if r := f.run(t, b); r.Payments != 1 {
		t.Errorf("B's run %+v", r)
	}
	// B sees the contract, every reading and the monthly sums, never A's account.
	ob := f.overview(t, b)
	if len(ob.Contracts) != 1 {
		t.Fatalf("spouse sees %d contracts", len(ob.Contracts))
	}
	v := ob.Contracts[0]
	if len(v.Readings) != 3 || len(v.Payments) != 3 || v.Payments[0].Mine || !v.Payments[2].Mine {
		t.Errorf("spouse view readings %d payments %+v", len(v.Readings), v.Payments)
	}
	raw, _ := json.Marshal(v)
	if strings.Contains(string(raw), "Giro") || strings.Contains(string(raw), acc.String()) {
		t.Error("the spouse's view names A's account")
	}
	p := v.Projection
	if p == nil || p.PaidMonths != 3 || !p.PaidSoFar.Equal(decimal.NewFromInt(270)) {
		t.Fatalf("projection %+v (%s)", p, v.NoProj)
	}
	// Tasks: A's Preisgarantie deadline six weeks before the end, the monthly reminder; nothing for B.
	open := f.tasks.open(a)
	g, ok := open["utilities.guarantee:"+c.ID.String()+":2026-12-31"]
	if !ok || g.Due == nil || !g.Due.Equal(day("2026-11-19")) || g.Visibility != scope.Household {
		t.Errorf("guarantee to-do %+v (open %v)", g, open)
	}
	// No reading reminder in the second half of March (a stale one); the April one comes on the 1st.
	if _, ok := open[readingsMonthKey(day("2026-03-01"))]; ok {
		t.Error("reading reminder made on the 20th")
	}
	if len(f.tasks.open(b)) != 0 {
		t.Errorf("B got to-dos %v", f.tasks.open(b))
	}
	// A new guarantee date replaces the to-do.
	in := strom()
	in.GuaranteeUntil = ptr(day("2027-03-31"))
	if _, err := f.svc.Update(ctx, b, c.ID, in); err != nil {
		t.Fatalf("spouse edits the shared contract: %v", err)
	}
	f.run(t, a)
	open = f.tasks.open(a)
	if _, ok := open["utilities.guarantee:"+c.ID.String()+":2026-12-31"]; ok {
		t.Error("old guarantee to-do still open")
	}
	if _, ok := open["utilities.guarantee:"+c.ID.String()+":2027-03-31"]; !ok {
		t.Error("new guarantee to-do missing")
	}
	// Only the owner unshares; then B's payment sums go and B sees nothing.
	priv := false
	in.Shared = &priv
	if _, err := f.svc.Update(ctx, b, c.ID, in); !errors.Is(err, ErrForbidden) {
		t.Errorf("spouse unshares: %v", err)
	}
	if err := f.svc.Delete(ctx, b, c.ID); !errors.Is(err, ErrForbidden) {
		t.Errorf("spouse deletes: %v", err)
	}
	if _, err := f.svc.Update(ctx, a, c.ID, in); err != nil {
		t.Fatal(err)
	}
	if o := f.overview(t, b); len(o.Contracts) != 0 {
		t.Error("spouse still sees the private contract")
	}
	oa := f.overview(t, a)
	if len(oa.Contracts[0].Payments) != 2 || len(oa.Contracts[0].Readings) != 3 {
		t.Errorf("after unsharing: payments %d readings %d", len(oa.Contracts[0].Payments), len(oa.Contracts[0].Readings))
	}
	if err := f.svc.Delete(ctx, a, c.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.tasks.open(a)["utilities.guarantee:"+c.ID.String()+":2027-03-31"]; ok {
		t.Error("deleting the contract left its to-do open")
	}
}

// A projected Nachzahlung over 15 % opens a to-do; a corrected Abschlag closes it.
func TestGapTask(t *testing.T) {
	f := newFixture(t, "2026-03-20")
	ctx := context.Background()
	a := f.hh.A
	in := strom()
	in.Abschlag = dec("50")
	in.GuaranteeUntil = nil
	c, err := f.svc.Create(ctx, a, in)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range [][2]string{{"2026-01-01", "10000"}, {"2026-02-01", "10248"}, {"2026-03-15", "10584"}} {
		if _, err := f.svc.AddReading(ctx, a, c.ID, ReadingInput{ReadOn: day(r[0]), Value: decimal.RequireFromString(r[1])}); err != nil {
			t.Fatal(err)
		}
	}
	f.run(t, a)
	var key string
	for k, x := range f.tasks.open(a) {
		if strings.HasPrefix(k, "utilities.gap:") {
			key = k
			if !strings.HasSuffix(k, ":nachzahlung") || !strings.Contains(x.Title, "Nachzahlung") {
				t.Errorf("gap to-do %s %q", k, x.Title)
			}
		}
	}
	if key == "" {
		t.Fatalf("no gap to-do: %v", f.tasks.open(a))
	}
	in.Abschlag = dec("90")
	if _, err := f.svc.Update(ctx, a, c.ID, in); err != nil {
		t.Fatal(err)
	}
	f.run(t, a)
	if _, ok := f.tasks.open(a)[key]; ok {
		t.Error("gap to-do still open after the Abschlag was raised")
	}
}

// Acceptance: a photo of the meter becomes a confirmed reading.
func TestScanToReading(t *testing.T) {
	f := newFixture(t, "2026-03-20")
	ctx := context.Background()
	a := f.hh.A
	c, err := f.svc.Create(ctx, a, strom())
	if err != nil {
		t.Fatal(err)
	}
	f.ex.answer = `{"readable": true, "value": "12345.6", "meter_number": "1ESY00123456", "unit": "kWh"}`
	jpeg := append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, make([]byte, 64)...)
	res, err := f.svc.Scan(ctx, a, "image/jpeg", jpeg)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Readable || res.Value == nil || res.Value.String() != "12345.6" || res.ContractID == nil || *res.ContractID != c.ID ||
		res.Unit != UnitKWh {
		t.Fatalf("scan %+v", res)
	}
	// The person confirms it.
	r, err := f.svc.AddReading(ctx, a, *res.ContractID, ReadingInput{ReadOn: day("2026-03-20"), Value: *res.Value, Source: SourcePhoto})
	if err != nil {
		t.Fatal(err)
	}
	o := f.overview(t, a)
	if len(o.Contracts[0].Readings) != 1 || o.Contracts[0].Readings[0].ID != r.ID || o.Contracts[0].Readings[0].Source != SourcePhoto {
		t.Errorf("readings %+v", o.Contracts[0].Readings)
	}
	// An unreadable photo proposes nothing; a non-image is refused before the model.
	f.ex.answer = `{"readable": false, "value": null, "meter_number": null, "unit": null}`
	if res, err := f.svc.Scan(ctx, a, "image/jpeg", jpeg); err != nil || res.Readable || res.Value != nil {
		t.Errorf("unreadable %+v %v", res, err)
	}
	calls := f.ex.calls
	if _, err := f.svc.Scan(ctx, a, "application/pdf", jpeg); !errors.Is(err, ErrInvalid) || f.ex.calls != calls {
		t.Errorf("pdf: %v", err)
	}
	// The per-day cap.
	for i := 0; i < scansPerDay; i++ {
		_, _ = f.svc.Scan(ctx, f.hh.B, "image/jpeg", jpeg)
	}
	if _, err := f.svc.Scan(ctx, f.hh.B, "image/jpeg", jpeg); !errors.Is(err, ErrLimit) {
		t.Errorf("over the cap: %v", err)
	}
}

// A private contract stays the owner's: the spouse cannot read it, add readings or payments to it.
func TestPrivateContract(t *testing.T) {
	f := newFixture(t, "2026-03-20")
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	in := strom()
	no := false
	in.Shared = &no
	c, err := f.svc.Create(ctx, a, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AddReading(ctx, b, c.ID, ReadingInput{ReadOn: day("2026-03-01"), Value: decimal.NewFromInt(1)}); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse reading on a private contract: %v", err)
	}
	f.bk.bs = []finport.Booking{{ID: uuid.New(), OwnerID: b.UserID, BookingDate: day("2026-03-01"), Amount: decimal.NewFromInt(-90),
		Currency: "EUR", Name: "Neustrom"}}
	if r := f.run(t, b); r.Contracts != 0 || r.Payments != 0 {
		t.Errorf("spouse run %+v", r)
	}
	err = f.db.InScope(ctx, b, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO utility_readings (owner_id, household_id, visibility, meter_id, contract_id, entered_by, read_on, value, source)
			VALUES ($1, $2, 'household', $3, $4, $5, '2026-03-02', 1, 'manual')`, a.UserID, f.hh.ID, c.MeterID, c.ID, b.UserID)
		return err
	})
	if err == nil {
		t.Error("spouse inserted a reading into a private contract")
	}
}

func TestIsolation(t *testing.T) {
	d := dbtest.New(t)
	meter := func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
		var id uuid.UUID
		err := tx.QueryRow(ctx, `INSERT INTO utility_meters (owner_id, household_id, visibility, kind)
			VALUES ($1, $2, $3, 'electricity') RETURNING id`, s.UserID, s.HouseholdID, string(v)).Scan(&id)
		return id, err
	}
	contract := func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
		m, err := meter(ctx, tx, s, v)
		if err != nil {
			return m, err
		}
		var id uuid.UUID
		err = tx.QueryRow(ctx, `INSERT INTO utility_contracts (owner_id, household_id, visibility, kind, provider, meter_id)
			VALUES ($1, $2, $3, 'electricity', 'x', $4) RETURNING id`, s.UserID, s.HouseholdID, string(v), m).Scan(&id)
		return id, err
	}
	read := func(table string) dbtest.ReadFunc {
		return func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
			var n int
			err := tx.QueryRow(ctx, `SELECT count(*) FROM `+table+` WHERE id = $1`, id).Scan(&n)
			return n > 0, err
		}
	}
	dbtest.AssertIsolation(t, d, contract, read("utility_contracts"))
	dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
		c, err := contract(ctx, tx, s, v)
		if err != nil {
			return c, err
		}
		var id uuid.UUID
		err = tx.QueryRow(ctx, `INSERT INTO utility_readings (owner_id, household_id, visibility, meter_id, contract_id, entered_by, read_on, value, source)
			SELECT $1, $2, $3, meter_id, id, $1, '2026-01-01', 1, 'manual' FROM utility_contracts WHERE id = $4 RETURNING id`,
			s.UserID, s.HouseholdID, string(v), c).Scan(&id)
		return id, err
	}, read("utility_readings"))
	dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
		c, err := contract(ctx, tx, s, v)
		if err != nil {
			return c, err
		}
		var id uuid.UUID
		err = tx.QueryRow(ctx, `INSERT INTO utility_payments (owner_id, household_id, visibility, contract_id, payer_id, month, amount, count)
			VALUES ($1, $2, $3, $4, $1, '2026-01-01', 90, 1) RETURNING id`, s.UserID, s.HouseholdID, string(v), c).Scan(&id)
		return id, err
	}, read("utility_payments"))
}

// Regression: the reading reminder is one to-do per month; switching reminders off or deleting the last
// own contract that wanted it closes the open one and makes no more, and a dismissed month stays closed.
func TestReadingReminderStops(t *testing.T) {
	f := newFixture(t, "2026-04-01")
	ctx := context.Background()
	a := f.hh.A
	c, err := f.svc.Create(ctx, a, strom())
	if err != nil {
		t.Fatal(err)
	}
	f.run(t, a)
	apr := readingsMonthKey(day("2026-04-01"))
	if r, ok := f.tasks.open(a)[apr]; !ok || r.Recurrence != "" || !r.Due.Equal(day("2026-04-01")) || r.Visibility != scope.Household {
		t.Fatalf("April reminder %+v (open %v)", r, f.tasks.open(a))
	}
	// May: the next one opens and April's closes.
	f.clk.Set(day("2026-05-02").Add(9 * time.Hour))
	f.run(t, a)
	open := f.tasks.open(a)
	may := readingsMonthKey(day("2026-05-01"))
	if _, ok := open[may]; !ok {
		t.Fatal("May reminder missing")
	}
	if _, ok := open[apr]; ok {
		t.Error("April reminder still open")
	}
	// Reminders off: the open one closes and June brings none.
	in := strom()
	in.Reminders = false
	if _, err := f.svc.Update(ctx, a, c.ID, in); err != nil {
		t.Fatal(err)
	}
	f.run(t, a)
	if _, ok := f.tasks.open(a)[may]; ok {
		t.Error("May reminder open with reminders off")
	}
	f.clk.Set(day("2026-06-01").Add(9 * time.Hour))
	f.run(t, a)
	if _, ok := f.tasks.open(a)[readingsMonthKey(day("2026-06-01"))]; ok {
		t.Error("June reminder with reminders off")
	}
	// Back on, then the contract deleted: the reminder goes with it.
	in.Reminders = true
	if _, err := f.svc.Update(ctx, a, c.ID, in); err != nil {
		t.Fatal(err)
	}
	f.run(t, a)
	jun := readingsMonthKey(day("2026-06-01"))
	if _, ok := f.tasks.open(a)[jun]; !ok {
		t.Fatal("June reminder missing after switching back on")
	}
	if err := f.svc.Delete(ctx, a, c.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.tasks.open(a)[jun]; ok {
		t.Error("deleting the last contract left the reading reminder open")
	}
}
