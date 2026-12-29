package settle

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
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
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/crypto"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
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

// fakeTasks dedupes by key per owner like the tasks module (a closed key is never reopened).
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

// fakeFinance plays finance under RLS: a member sees their own accounts and bookings and the
// household's shared ones, never the other member's private ones.
type fakeFinance struct {
	mu       sync.Mutex
	accounts []Account
	bookings []finport.Outflow
	incomes  map[uuid.UUID]decimal.Decimal
}

func (f *fakeFinance) SettleAccounts(_ context.Context, s scope.Scope) ([]Account, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Account
	for _, a := range f.accounts {
		if a.Shared || a.OwnerID == s.UserID {
			out = append(out, a)
		}
	}
	return out, nil
}

func (f *fakeFinance) Outflows(_ context.Context, s scope.Scope, fl finport.OutflowFilter) ([]finport.Outflow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []finport.Outflow
	for _, b := range f.bookings {
		if !b.Shared && b.OwnerID != s.UserID {
			continue
		}
		if len(fl.IDs) > 0 && fl.From.IsZero() && fl.To.IsZero() {
			for _, id := range fl.IDs {
				if id == b.ID {
					out = append(out, b)
				}
			}
			continue
		}
		if fl.OwnOnly && b.OwnerID != s.UserID || b.BookingDate.Before(fl.From) || b.BookingDate.After(fl.To) {
			continue
		}
		if !fl.WithInflows && b.Amount.Sign() > 0 {
			continue
		}
		out = append(out, b)
	}
	return out, nil
}

func (f *fakeFinance) NetIncome(_ context.Context, s scope.Scope) (decimal.Decimal, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.incomes[s.UserID]
	if !ok {
		return decimal.Zero, 0, nil
	}
	return v, 3, nil
}

func (f *fakeFinance) add(b finport.Outflow) uuid.UUID {
	f.mu.Lock()
	defer f.mu.Unlock()
	if b.ID == uuid.Nil {
		b.ID = uuid.New()
	}
	if b.Currency == "" {
		b.Currency = "EUR"
	}
	f.bookings = append(f.bookings, b)
	return b.ID
}

type fixture struct {
	db    *dbtest.DB
	hh    dbtest.Household
	jobs  *recordingInserter
	tasks *fakeTasks
	fin   *fakeFinance
	mod   *Module
	svc   *Service
	clock *clock.Fake
}

const (
	ibanA     = "DE02120300000000202051"
	ibanB     = "DE75512108001245126199"
	ibanJoint = "DE12500105170648489890"
)

func newFixture(t *testing.T, now time.Time) *fixture {
	t.Helper()
	d := dbtest.New(t)
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	sealer, err := crypto.NewSealer(map[string][]byte{"k1": key}, "k1")
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{db: d, hh: d.SeedHousehold(t), jobs: &recordingInserter{},
		tasks: &fakeTasks{tasks: map[string]tasksport.NewTask{}, closed: map[string]bool{}},
		fin:   &fakeFinance{incomes: map[uuid.UUID]decimal.Decimal{}}}
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	f.clock = clock.NewFake(now)
	m, err := New(Deps{DB: d, Publisher: events.NewOutbox(catalog, f.jobs, f.clock), Jobs: f.jobs, Accounts: f.fin,
		Bookings: f.fin, Income: f.fin, Sealer: sealer, Tasks: f.tasks, Clock: f.clock, Location: time.UTC, Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	f.mod, f.svc = m, m.Service()
	return f
}

func (f *fixture) run(t *testing.T, s scope.Scope) RunResult {
	t.Helper()
	res, err := f.svc.Run(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func (f *fixture) overview(t *testing.T, s scope.Scope) Overview {
	t.Helper()
	ov, err := f.svc.Overview(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	return ov
}

// serve calls the HTTP surface as s and returns status and body.
func (f *fixture) serve(t *testing.T, s scope.Scope, method, path, body string) (int, string) {
	t.Helper()
	mux := http.NewServeMux()
	Mount(mux, httpx.Chain{}, NewServer(f.svc), discard)
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequestWithContext(scope.With(context.Background(), s), method, path, rd)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

// household: A's private account (Giro A), B's private account (Giro B) and A's joint account.
func (f *fixture) household() (privA, privB, joint uuid.UUID) {
	privA, privB, joint = uuid.New(), uuid.New(), uuid.New()
	f.fin.accounts = []Account{
		{ID: privA, OwnerID: f.hh.A.UserID, Name: "Giro Anna privat", IBAN: ibanA},
		{ID: privB, OwnerID: f.hh.B.UserID, Name: "Giro B", IBAN: ibanB},
		{ID: joint, OwnerID: f.hh.A.UserID, Name: "Gemeinsames Konto", IBAN: ibanJoint, Shared: true},
	}
	return privA, privB, joint
}

func (f *fixture) setFixed(t *testing.T, s scope.Scope, who uuid.UUID, pct string) {
	t.Helper()
	p := d(pct)
	if _, err := f.svc.UpdateSettings(context.Background(), s, SettingsInput{Mode: ModeFixed, FixedUserID: &who,
		FixedPct: &p}); err != nil {
		t.Fatal(err)
	}
}

// The acceptance: 60/40 split, 1,000 € of household costs paid by A → «B owes A 400 €»; B's
// transfer to A's IBAN brings it back to 0, even when A's run records the incoming side too.
func TestSettleAcceptance(t *testing.T) {
	now := time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)
	f := newFixture(t, now)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	privA, privB, _ := f.household()
	f.setFixed(t, b, a.UserID, "60") // either member sets the split
	f.fin.add(finport.Outflow{OwnerID: a.UserID, AccountID: privA, BookingDate: day(2026, 11, 3), Amount: d("-650"),
		Name: "REWE Markt Musterstadt", MerchantName: "REWE", CategoryKey: "groceries.supermarket"})
	f.fin.add(finport.Outflow{OwnerID: a.UserID, AccountID: privA, BookingDate: day(2026, 11, 10), Amount: d("-350"),
		Name: "IKEA Tempelhof", CategoryKey: "shopping.home"})
	f.fin.add(finport.Outflow{OwnerID: a.UserID, AccountID: privA, BookingDate: day(2026, 11, 11), Amount: d("-99"),
		Name: "Kino International", CategoryKey: "leisure.culture"})
	f.run(t, b) // B's run first: A's IBAN hashes are not known yet, nothing to recognise
	f.run(t, a)
	if f.jobs.runsFor(b.UserID) == 0 {
		t.Fatal("A's changed rows did not queue B's run")
	}
	f.run(t, b)

	for _, s := range []scope.Scope{a, b} {
		ov := f.overview(t, s)
		if ov.Balance.DebtorID != b.UserID || ov.Balance.CreditorID != a.UserID || !ov.Balance.Amount.Equal(d("400")) {
			t.Fatalf("balance seen by %v: %+v", s.UserID, ov.Balance)
		}
		if ov.Proposal == nil || !ov.Proposal.Amount.Equal(d("400")) || ov.ShareReason != ReasonFixed {
			t.Fatalf("proposal %+v %s", ov.Proposal, ov.ShareReason)
		}
		if len(ov.Months) != 1 || len(ov.Months[0].Categories) != 2 {
			t.Fatalf("months %+v", ov.Months)
		}
	}
	if open := f.tasks.open(b); len(open) != 1 || !strings.Contains(open[0].Title, "400") {
		t.Fatalf("B's to-do: %+v", open)
	}
	if open := f.tasks.open(a); len(open) != 0 {
		t.Fatalf("A (the creditor) got a to-do: %+v", open)
	}

	// B transfers 400 € to A; both runs see their side.
	f.fin.add(finport.Outflow{OwnerID: b.UserID, AccountID: privB, BookingDate: day(2026, 11, 20), Amount: d("-400"),
		Name: "Anna", CounterpartyIBAN: ibanA, CategoryKey: "transfers.other"})
	f.fin.add(finport.Outflow{OwnerID: a.UserID, AccountID: privA, BookingDate: day(2026, 11, 21), Amount: d("400"),
		Name: "B", CounterpartyIBAN: ibanB, CategoryKey: "income.other"})
	f.run(t, b)
	f.run(t, a)
	ov := f.overview(t, a)
	if !ov.Balance.Settled() || ov.Proposal != nil {
		t.Fatalf("after the transfer: %+v %+v", ov.Balance, ov.Proposal)
	}
	counted := 0
	for _, e := range ov.Entries {
		if e.Counted {
			counted++
		}
	}
	if len(ov.Entries) != 2 || counted != 1 {
		t.Fatalf("entries %+v", ov.Entries)
	}
	if open := f.tasks.open(b); len(open) != 0 {
		t.Fatalf("B's to-do stays open: %+v", open)
	}

	// A manual adjustment in A's favour, then B removes A's entry: forbidden.
	e, err := f.svc.AddEntry(ctx, a, EntryInput{Kind: EntryAdjustment, PayerID: a.UserID, PayeeID: b.UserID,
		Amount: d("25"), Day: day(2026, 11, 21), Note: "Geschenk für Oma"})
	if err != nil {
		t.Fatal(err)
	}
	if got := f.overview(t, b).Balance; got.DebtorID != b.UserID || !got.Amount.Equal(d("25")) {
		t.Fatalf("after the adjustment: %+v", got)
	}
	if err := f.svc.DeleteEntry(ctx, b, e.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("B deletes A's entry: %v", err)
	}
	if err := f.svc.DeleteEntry(ctx, a, e.ID); err != nil {
		t.Fatal(err)
	}
	// A says the incoming transfer was no settlement (A's record is the one hidden as B's duplicate):
	// A's record is voided for good and B's record of the same transfer stops counting with it.
	for _, e := range f.overview(t, a).Entries {
		if e.OwnerID == a.UserID && e.Source == SourceBank {
			if err := f.svc.DeleteEntry(ctx, a, e.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, s := range []scope.Scope{a, b, a} {
		f.run(t, s)
		ov := f.overview(t, s)
		voided := 0
		for _, e := range ov.Entries {
			if e.Counted {
				t.Fatalf("a voided transfer still counts: %+v", e)
			}
			if e.Voided {
				voided++
			}
		}
		if voided != 2 {
			t.Fatalf("voided entries %+v", ov.Entries)
		}
		if ov.Balance.DebtorID != b.UserID || !ov.Balance.Amount.Equal(d("400")) {
			t.Fatalf("B's record of the voided transfer still settles the balance: %+v", ov.Balance)
		}
	}

	// Validation.
	for name, in := range map[string]EntryInput{
		"same member": {Kind: EntryTransfer, PayerID: a.UserID, PayeeID: a.UserID, Amount: d("1"), Day: now},
		"stranger":    {Kind: EntryTransfer, PayerID: a.UserID, PayeeID: uuid.New(), Amount: d("1"), Day: now},
		"zero":        {Kind: EntryTransfer, PayerID: a.UserID, PayeeID: b.UserID, Amount: d("0"), Day: now},
		"future":      {Kind: EntryTransfer, PayerID: a.UserID, PayeeID: b.UserID, Amount: d("1"), Day: now.AddDate(0, 0, 9)},
		"bad kind":    {Kind: "gift", PayerID: a.UserID, PayeeID: b.UserID, Amount: d("1"), Day: now},
	} {
		if _, err := f.svc.AddEntry(ctx, a, in); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The other member never reads the owner's private bookings through settle: neither the overview
// (category totals only) nor the bookings list, and no override on them.
func TestSettlePrivacy(t *testing.T) {
	now := time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)
	f := newFixture(t, now)
	a, b := f.hh.A, f.hh.B
	privA, _, joint := f.household()
	secret := f.fin.add(finport.Outflow{OwnerID: a.UserID, AccountID: privA, BookingDate: day(2026, 11, 3), Amount: d("-123.45"),
		Name: "Apotheke Geheim", MerchantName: "Geheimladen", Purpose: "Rezept 4711", CategoryKey: "groceries"})
	f.fin.add(finport.Outflow{OwnerID: a.UserID, AccountID: joint, Shared: true, BookingDate: day(2026, 11, 4),
		Amount: d("-50"), Name: "Stadtwerke", CategoryKey: "housing.utilities"})
	f.run(t, a)
	f.run(t, b)

	code, body := f.serve(t, b, http.MethodGet, "/api/settle", "")
	if code != http.StatusOK {
		t.Fatalf("GET %d %s", code, body)
	}
	for _, leak := range []string{"Apotheke", "Geheim", "4711", secret.String(), privA.String(), "Giro Anna", ibanA, "DE02"} {
		if strings.Contains(body, leak) {
			t.Errorf("B's overview leaks %q", leak)
		}
	}
	if !strings.Contains(body, `"category_key":"groceries"`) || !strings.Contains(body, `"amount":"123.45"`) {
		t.Errorf("B does not see A's counted category total: %s", body)
	}
	// The joint account is shared, so its name may show; its own bookings count for nobody.
	if !strings.Contains(body, "Gemeinsames Konto") || strings.Contains(body, "housing.utilities") {
		t.Errorf("joint account: %s", body)
	}
	code, body = f.serve(t, b, http.MethodGet, "/api/settle/bookings?month=2026-11-01", "")
	if code != http.StatusOK || body != `{"items":[]}`+"\n" {
		t.Fatalf("B's bookings list: %d %s", code, body)
	}
	code, body = f.serve(t, a, http.MethodGet, "/api/settle/bookings?month=2026-11-01", "")
	if code != http.StatusOK || !strings.Contains(body, "Apotheke Geheim") || !strings.Contains(body, `"role":"joint"`) {
		t.Fatalf("A's own bookings list: %d %s", code, body)
	}
	if code, _ := f.serve(t, b, http.MethodPut, "/api/settle/bookings/"+secret.String()+"/override", `{"mode":"exclude"}`); code != http.StatusNotFound {
		t.Fatalf("B overrides A's booking: %d", code)
	}
	if code, _ := f.serve(t, a, http.MethodPut, "/api/settle/bookings/"+secret.String()+"/override", `{"mode":"exclude"}`); code != http.StatusNoContent {
		t.Fatalf("A overrides own booking: %d", code)
	}
	// B cannot mark A's shared account «paid by me», nor B's view of it change A's decision.
	if code, _ := f.serve(t, b, http.MethodPut, "/api/settle/accounts/"+joint.String(), `{"mode":"payer"}`); code != http.StatusForbidden {
		t.Fatalf("B sets A's account mode: %d", code)
	}
	if code, _ := f.serve(t, b, http.MethodPut, "/api/settle/accounts/"+privA.String(), `{"mode":"payer"}`); code != http.StatusNotFound {
		t.Fatalf("B sets A's private account mode: %d", code)
	}
	if code, _ := f.serve(t, a, http.MethodPut, "/api/settle/accounts/"+joint.String(), `{"mode":"payer"}`); code != http.StatusNoContent {
		t.Fatalf("A sets own account mode: %d", code)
	}
	f.run(t, a)
	ov := f.overview(t, b)
	if len(ov.Months) != 1 || !ov.Months[0].Total.Equal(d("50")) {
		t.Fatalf("after exclude + payer: %+v", ov.Months)
	}

	// Under RLS the overrides stay A's; the stored rows carry no booking text at all.
	ctx := context.Background()
	var n int
	if err := f.db.InScope(ctx, b, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM settle_overrides`).Scan(&n)
	}); err != nil || n != 0 {
		t.Fatalf("B reads A's overrides: %d %v", n, err)
	}
}

// The spouse never decides which of the owner's private bookings are shared: a category counts only
// when both chose it, and a start month counts only from the month each member agreed to.
func TestSettleSpouseCannotWidenWhatIsShared(t *testing.T) {
	now := time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)
	f := newFixture(t, now)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	privA, _, _ := f.household()
	f.fin.add(finport.Outflow{OwnerID: a.UserID, AccountID: privA, BookingDate: day(2026, 11, 3), Amount: d("-180"),
		Name: "Praxis", CategoryKey: "health.therapy"})
	f.fin.add(finport.Outflow{OwnerID: a.UserID, AccountID: privA, BookingDate: day(2025, 3, 3), Amount: d("-70"),
		Name: "REWE 2025", CategoryKey: "groceries"})
	f.fin.add(finport.Outflow{OwnerID: a.UserID, AccountID: privA, BookingDate: day(2026, 11, 4), Amount: d("-60"),
		Name: "REWE", CategoryKey: "groceries"})

	// B (the spouse) asks for health and five years back.
	start := day(2022, 1, 1)
	st, err := f.svc.UpdateSettings(ctx, b, SettingsInput{Mode: ModeEqual, Categories: []string{"groceries", "health"},
		StartMonth: &start})
	if err != nil {
		t.Fatal(err)
	}
	if !st.EffectiveStart.Equal(day(2026, 11, 1)) || strings.Join(st.CountedCategories, ",") != "groceries" {
		t.Fatalf("B's change widened what counts: %+v", st)
	}
	f.run(t, a)
	f.run(t, b)
	ov := f.overview(t, b)
	if len(ov.Months) != 1 || len(ov.Months[0].Categories) != 1 || ov.Months[0].Categories[0].Category != "groceries" ||
		!ov.Months[0].Total.Equal(d("60")) {
		t.Fatalf("B sees more of A's bookings than A agreed to: %+v", ov.Months)
	}
	if !f.overview(t, a).Settings.EffectiveStart.Equal(day(2026, 11, 1)) || !ov.Settings.StartMonth.Equal(day(2022, 1, 1)) {
		t.Fatalf("start %+v", ov.Settings)
	}
	code, body := f.serve(t, b, http.MethodGet, "/api/settle", "")
	if code != http.StatusOK || !strings.Contains(body, `"counted_categories":["groceries"]`) {
		t.Fatalf("overview %d %s", code, body)
	}
	if strings.Contains(body, `"category_key":"health`) || strings.Contains(body, `"180`) {
		t.Fatalf("A's therapy leaks to B: %s", body)
	}

	// A agrees: A's own choice and start make them count.
	if _, err := f.svc.UpdateSettings(ctx, a, SettingsInput{Mode: ModeEqual, Categories: []string{"groceries", "health.therapy"},
		StartMonth: &start}); err != nil {
		t.Fatal(err)
	}
	f.run(t, a)
	ov = f.overview(t, b)
	if strings.Join(ov.Settings.CountedCategories, ",") != "groceries,health.therapy" || !ov.Settings.EffectiveStart.Equal(day(2022, 1, 1)) {
		t.Fatalf("after A agreed: %+v", ov.Settings)
	}
	if len(ov.Months) != 2 || !ov.Months[0].Total.Equal(d("240")) || !ov.Months[1].Total.Equal(d("70")) {
		t.Fatalf("months after A agreed: %+v", ov.Months)
	}
	// B saving again without a start keeps what B agreed to; A's choice stays A's.
	if _, err := f.svc.UpdateSettings(ctx, b, SettingsInput{Mode: ModeEqual, Categories: []string{"groceries"}}); err != nil {
		t.Fatal(err)
	}
	if got := f.overview(t, a).Settings; strings.Join(got.Categories, ",") != "groceries,health.therapy" ||
		strings.Join(got.CountedCategories, ",") != "groceries" || !got.EffectiveStart.Equal(day(2022, 1, 1)) {
		t.Fatalf("A's own choice changed by B: %+v", got)
	}
}

// Split by net pay: the page gets percentages, never the income figures.
func TestSettleIncomeSplit(t *testing.T) {
	now := time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)
	f := newFixture(t, now)
	a, b := f.hh.A, f.hh.B
	f.household()
	f.fin.incomes[a.UserID] = d("3123.45")
	f.fin.incomes[b.UserID] = d("2087.10")
	if _, err := f.svc.UpdateSettings(context.Background(), a, SettingsInput{Mode: ModeIncome}); err != nil {
		t.Fatal(err)
	}
	if ov := f.overview(t, a); ov.ShareReason != ReasonIncomeMissing {
		t.Fatalf("before the runs: %s", ov.ShareReason)
	}
	f.run(t, a)
	f.run(t, b)
	code, body := f.serve(t, b, http.MethodGet, "/api/settle", "")
	if code != http.StatusOK {
		t.Fatal(code)
	}
	var ov struct {
		ShareReason string `json:"share_reason"`
		Members     []struct {
			ID          uuid.UUID `json:"id"`
			SharePct    string    `json:"share_pct"`
			IncomeKnown bool      `json:"income_known"`
		} `json:"members"`
	}
	if err := json.Unmarshal([]byte(body), &ov); err != nil {
		t.Fatal(err)
	}
	if ov.ShareReason != ReasonIncome || len(ov.Members) != 2 {
		t.Fatalf("%s", body)
	}
	for _, m := range ov.Members {
		want := map[uuid.UUID]string{a.UserID: "60.00", b.UserID: "40.00"}[m.ID]
		if m.SharePct != want || !m.IncomeKnown {
			t.Errorf("member %+v, want %s", m, want)
		}
	}
	for _, leak := range []string{"3123", "2087", "5210"} {
		if strings.Contains(body, leak) {
			t.Errorf("income leaks: %q in %s", leak, body)
		}
	}
	// The sealed value is bound to its member's row: copied to B's row it does not open.
	ctx := context.Background()
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		var sealed string
		if err := tx.QueryRow(ctx, `SELECT income_sealed FROM settle_members WHERE owner_id = $1`, a.UserID).Scan(&sealed); err != nil {
			return err
		}
		if strings.Contains(sealed, "3123") {
			t.Error("income stored in the clear")
		}
		if _, err := f.svc.sealer.Open(sealed, incomeAD(b.UserID)); err == nil {
			t.Error("A's sealed income opens as B's")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Leaving the split by income drops the sealed figures on the next runs.
	if _, err := f.svc.UpdateSettings(ctx, b, SettingsInput{Mode: ModeEqual}); err != nil {
		t.Fatal(err)
	}
	f.run(t, a)
	var left int
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM settle_members WHERE owner_id = $1 AND income_sealed IS NOT NULL`,
			a.UserID).Scan(&left)
	}); err != nil || left != 0 {
		t.Fatalf("sealed income kept: %d %v", left, err)
	}
}

func TestSettleSettings(t *testing.T) {
	f := newFixture(t, time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC))
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	ov := f.overview(t, a)
	if ov.Settings.Mode != ModeEqual || !ov.Settings.StartMonth.Equal(day(2026, 11, 1)) || len(ov.Settings.Categories) != len(DefaultCategories) {
		t.Fatalf("defaults %+v", ov.Settings)
	}
	start := day(2026, 6, 15)
	th := d("50")
	st, err := f.svc.UpdateSettings(ctx, b, SettingsInput{Mode: ModeFixed, Categories: []string{"housing", "groceries", "housing"},
		StartMonth: &start, Threshold: &th})
	if err != nil {
		t.Fatal(err)
	}
	if st.FixedUserID != b.UserID || !st.StartMonth.Equal(day(2026, 6, 1)) || len(st.Categories) != 2 || !st.Threshold.Equal(th) {
		t.Fatalf("saved %+v", st)
	}
	if f.jobs.runsFor(a.UserID) == 0 || f.jobs.runsFor(b.UserID) == 0 {
		t.Fatal("a settings change queues both members' runs")
	}
	bad := []SettingsInput{{Mode: "half"}, {Mode: ModeEqual, Categories: []string{"Housing!"}}}
	future := day(2027, 1, 1)
	old := day(2019, 1, 1)
	stranger := uuid.New()
	over := d("101")
	bad = append(bad, SettingsInput{Mode: ModeEqual, StartMonth: &future}, SettingsInput{Mode: ModeEqual, StartMonth: &old},
		SettingsInput{Mode: ModeFixed, FixedUserID: &stranger}, SettingsInput{Mode: ModeFixed, FixedPct: &over})
	for i, in := range bad {
		if _, err := f.svc.UpdateSettings(ctx, a, in); !errors.Is(err, ErrInvalid) {
			t.Errorf("bad input %d accepted: %v", i, err)
		}
	}
	if code, body := f.serve(t, a, http.MethodPut, "/api/settle/settings", `{"mode":"fixed","fixed_pct":"x"}`); code != http.StatusBadRequest {
		t.Fatalf("bad pct over HTTP: %d %s", code, body)
	}
}

// §9.1: private settle rows stay with their owner; household rows are seen by both.
func TestSettleIsolation(t *testing.T) {
	d := dbtest.New(t)
	for table, ins := range map[string]string{
		"settle_overrides":      `INSERT INTO settle_overrides (owner_id, household_id, visibility, tx_id, include) VALUES ($1, $2, $3, gen_random_uuid(), true) RETURNING id`,
		"http_idempotency_keys": `INSERT INTO http_idempotency_keys (owner_id, household_id, visibility, key, fingerprint) VALUES ($1, $2, $3, 'key-' || substr(md5(random()::text), 1, 12), 'POST /api/documents') RETURNING id`,
	} {
		t.Run(table, func(t *testing.T) {
			dbtest.AssertIsolation(t, d,
				func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
					var id uuid.UUID
					err := tx.QueryRow(ctx, ins, s.UserID, s.HouseholdID, string(v)).Scan(&id)
					return id, err
				},
				func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
					var n int
					err := tx.QueryRow(ctx, `SELECT count(*) FROM `+table+` WHERE id = $1`, id).Scan(&n)
					return n == 1, err
				}, dbtest.PrivateOnly())
		})
	}
	// Household rows: B reads A's contributions but cannot change or delete them.
	ctx := context.Background()
	h := d.SeedHousehold(t)
	var id uuid.UUID
	if err := d.InScope(ctx, h.A, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `INSERT INTO settle_contributions (owner_id, household_id, month, kind, category_key, amount, count)
			VALUES ($1, $2, '2026-11-01', 'cost', 'groceries', 100, 1) RETURNING id`, h.A.UserID, h.A.HouseholdID).Scan(&id)
	}); err != nil {
		t.Fatal(err)
	}
	if err := d.InScope(ctx, h.B, func(tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM settle_contributions WHERE id = $1`, id).Scan(&n); err != nil || n != 1 {
			t.Errorf("B does not see A's contribution: %d %v", n, err)
		}
		for _, q := range []string{`UPDATE settle_contributions SET amount = 1 WHERE id = $1`, `DELETE FROM settle_contributions WHERE id = $1`} {
			tag, err := tx.Exec(ctx, q, id)
			if err == nil && tag.RowsAffected() != 0 {
				t.Errorf("%s: B changed A's row", q)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// The event handler queues the event owner's run, debounced, only for followed kinds.
func TestSettleEventHandler(t *testing.T) {
	f := newFixture(t, time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC))
	h := &EventHandler{db: f.db, ins: f.jobs, now: f.clock.Now}
	ctx := context.Background()
	a := f.hh.A
	if err := h.HandleEvent(ctx, events.Event{Kind: "finance.transaction_imported", OwnerID: a.UserID, HouseholdID: a.HouseholdID}); err != nil {
		t.Fatal(err)
	}
	if err := h.HandleEvent(ctx, events.Event{Kind: "documents.created", OwnerID: f.hh.B.UserID, HouseholdID: a.HouseholdID}); err != nil {
		t.Fatal(err)
	}
	if f.jobs.runsFor(a.UserID) != 1 || f.jobs.runsFor(f.hh.B.UserID) != 0 {
		t.Fatal("event handler")
	}
}

// A deploy creates the default split; until a member saves it, the run computes the balance but
// opens no to-do.
func TestSettleNoTaskUntilConfigured(t *testing.T) {
	f := newFixture(t, time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC))
	a, b := f.hh.A, f.hh.B
	privA, _, _ := f.household()
	f.fin.add(finport.Outflow{OwnerID: a.UserID, AccountID: privA, BookingDate: day(2026, 11, 3), Amount: d("-300"),
		CategoryKey: "groceries"})
	f.run(t, a)
	f.run(t, b)
	ov := f.overview(t, b)
	if ov.Settings.Configured || ov.Balance.DebtorID != b.UserID || !ov.Balance.Amount.Equal(d("150")) {
		t.Fatalf("default split: %+v %+v", ov.Settings, ov.Balance)
	}
	if open := f.tasks.open(b); len(open) != 0 {
		t.Fatalf("to-do before anyone chose the split: %+v", open)
	}
	if _, err := f.svc.UpdateSettings(context.Background(), a, SettingsInput{Mode: ModeEqual}); err != nil {
		t.Fatal(err)
	}
	f.run(t, b)
	if open := f.tasks.open(b); len(open) != 1 {
		t.Fatalf("to-do after saving: %+v", open)
	}
}

// A member who owns no account (only the partner's joint account is visible) must still run: the
// empty IBAN list used to reach Postgres as NULL and broke the NOT NULL iban_hashes column.
func TestSettleMemberWithoutOwnAccount(t *testing.T) {
	f := newFixture(t, time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC))
	a, b := f.hh.A, f.hh.B
	joint := uuid.New()
	f.fin.accounts = []Account{{ID: joint, OwnerID: a.UserID, Name: "Gemeinsames Konto", IBAN: ibanJoint, Shared: true}}
	f.run(t, b)
	f.run(t, b)
	f.run(t, a)
}
