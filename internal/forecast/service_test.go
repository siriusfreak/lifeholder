package forecast

import (
	"context"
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
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	subport "github.com/siriusfreak/lifeholder/internal/subscriptions/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

// fakeFinance answers what the caller may see: accounts by owner and visibility.
type fakeFinance struct {
	mu       sync.Mutex
	accounts []finport.AccountBalance
}

func (f *fakeFinance) visible(s scope.Scope) []finport.AccountBalance {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []finport.AccountBalance
	for _, a := range f.accounts {
		if a.Shared || a.OwnerID == s.UserID {
			out = append(out, a)
		}
	}
	return out
}

func (f *fakeFinance) AccountBalances(_ context.Context, s scope.Scope) ([]finport.AccountBalance, error) {
	return f.visible(s), nil
}

func (f *fakeFinance) OpenInvoices(context.Context, scope.Scope) ([]finport.OpenInvoice, error) {
	return nil, nil
}

func (f *fakeFinance) Bookings(context.Context, scope.Scope, finport.BookingFilter) ([]finport.Booking, error) {
	return nil, nil
}

func (f *fakeFinance) BookingAccounts(context.Context, scope.Scope) ([]finport.AccountRef, error) {
	return nil, nil
}

// fakeHealth is finport.FeedHealth: the statuses by account.
type fakeHealth struct{ status map[uuid.UUID]string }

func (f *fakeHealth) AccountHealth(context.Context, scope.Scope) ([]finport.AccountHealth, error) {
	var out []finport.AccountHealth
	for id, st := range f.status {
		out = append(out, finport.AccountHealth{AccountID: id, Status: st,
			Reliable: st != finport.HealthStale && st != finport.HealthDrift})
	}
	return out, nil
}

type fakeSubs struct{ subs []subport.PlannedSubscription }

func (f *fakeSubs) PlannedSubscriptions(_ context.Context, s scope.Scope) ([]subport.PlannedSubscription, error) {
	var out []subport.PlannedSubscription
	for _, x := range f.subs {
		if x.Visibility == scope.Household || x.OwnerID == s.UserID {
			out = append(out, x)
		}
	}
	return out, nil
}

type fakeTasks struct {
	mu      sync.Mutex
	created []tasksport.NewTask
	closed  []string
}

func (f *fakeTasks) CreateTask(_ context.Context, _ scope.Scope, t tasksport.NewTask) (uuid.UUID, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.created = append(f.created, t)
	return uuid.New(), true, nil
}

func (f *fakeTasks) CloseTask(_ context.Context, _ scope.Scope, key string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = append(f.closed, key)
	return true, nil
}

type fixture struct {
	db     *dbtest.DB
	hh     dbtest.Household
	fin    *fakeFinance
	subs   *fakeSubs
	health *fakeHealth
	tasks  *fakeTasks
	svc    *Service
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	d := dbtest.New(t)
	f := &fixture{db: d, hh: d.SeedHousehold(t), fin: &fakeFinance{}, subs: &fakeSubs{}, tasks: &fakeTasks{},
		health: &fakeHealth{}}
	f.svc = NewService(d, Sources{Finance: f.fin, Bookings: f.fin, Subscriptions: f.subs, Health: f.health}, f.tasks,
		clock.NewFake(time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)), time.UTC, discard)
	return f
}

func TestForecastAccountsIsolation(t *testing.T) {
	d := dbtest.New(t)
	dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
		var id uuid.UUID
		err := tx.QueryRow(ctx, `INSERT INTO forecast_accounts (owner_id, household_id, visibility, account_id, low_balance)
			VALUES ($1, $2, $3, $4, 100) RETURNING id`, s.UserID, s.HouseholdID, v, uuid.New()).Scan(&id)
		return id, err
	}, func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
		var n int
		err := tx.QueryRow(ctx, `SELECT count(*) FROM forecast_accounts WHERE id = $1`, id).Scan(&n)
		return n == 1, err
	}, dbtest.PrivateOnly())
}

// Thresholds are each member's own; the low-balance to-do opens once per shortfall, privately for
// whoever's view shows it, and closes when the shortfall is gone.
func TestThresholdsAndAlerts(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	joint, own := uuid.New(), uuid.New()
	bal := decimal.RequireFromString("500")
	f.fin.accounts = []finport.AccountBalance{
		{ID: joint, OwnerID: A.UserID, Name: "Gemeinschaftskonto", IBANTail: "2051", Kind: kindChecking, Currency: "EUR",
			Shared: true, Balance: &bal},
		{ID: own, OwnerID: A.UserID, Name: "Privat", Kind: kindChecking, Currency: "EUR", Balance: &bal},
	}
	next := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	// A's private subscription paid from the joint account: only A's view falls short.
	f.subs.subs = []subport.PlannedSubscription{{ID: uuid.New(), OwnerID: A.UserID, Name: "Kredit", Cadence: "monthly",
		Amount: decimal.RequireFromString("800"), Currency: "EUR", AccountID: &joint, NextCharge: &next,
		Visibility: scope.Private}}

	if err := f.svc.SetThreshold(ctx, B, own, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("B set a threshold on A's private account: %v", err)
	}
	low := decimal.RequireFromString("1000")
	if err := f.svc.SetThreshold(ctx, B, joint, &low); err != nil {
		t.Fatal(err)
	}
	fa, err := f.svc.Forecast(ctx, A, ListAll, 30)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range fa.Accounts {
		if a.ThresholdSet {
			t.Fatalf("B's threshold shows in A's view: %+v", a)
		}
	}
	fb, err := f.svc.Forecast(ctx, B, ListAll, 30)
	if err != nil || len(fb.Accounts) != 1 || !fb.Accounts[0].ThresholdSet || len(fb.Items) != 0 {
		t.Fatalf("B's forecast %+v %v", fb, err)
	}

	run, err := f.svc.CheckAlerts(ctx, A)
	if err != nil || run.Opened != 1 || len(f.tasks.created) != 1 {
		t.Fatalf("A's check %+v %v %+v", run, err, f.tasks.created)
	}
	task := f.tasks.created[0]
	if task.Visibility != scope.Private || !strings.Contains(task.Title, "Gemeinschaftskonto ·2051") ||
		task.Due == nil || !task.Due.Equal(next) || task.DedupeKey != alertKey(joint, 1) {
		t.Fatalf("A's to-do %+v", task)
	}
	// B's view has no private credit line but B's own threshold of 1000 is above 500.
	if run, err := f.svc.CheckAlerts(ctx, B); err != nil || run.Opened != 1 {
		t.Fatalf("B's check %+v %v", run, err)
	}
	// Again: nothing new.
	if run, err := f.svc.CheckAlerts(ctx, A); err != nil || run.Opened != 0 {
		t.Fatalf("A's second check %+v %v", run, err)
	}
	// The payment goes away: A's to-do closes; a new shortfall later is a new episode.
	f.subs.subs = nil
	if run, err := f.svc.CheckAlerts(ctx, A); err != nil || run.Closed != 1 || f.tasks.closed[0] != alertKey(joint, 1) {
		t.Fatalf("A's closing check %+v %v %v", run, err, f.tasks.closed)
	}
	f.subs.subs = []subport.PlannedSubscription{{ID: uuid.New(), OwnerID: A.UserID, Name: "Kredit", Cadence: "monthly",
		Amount: decimal.RequireFromString("800"), Currency: "EUR", AccountID: &joint, NextCharge: &next,
		Visibility: scope.Private}}
	if _, err := f.svc.CheckAlerts(ctx, A); err != nil || f.tasks.created[len(f.tasks.created)-1].DedupeKey != alertKey(joint, 2) {
		t.Fatalf("new episode %v %+v", err, f.tasks.created)
	}
	// The account leaves A's view (deleted): its open to-do closes rather than staying forever.
	f.fin.accounts = f.fin.accounts[1:]
	closed := len(f.tasks.closed)
	if run, err := f.svc.CheckAlerts(ctx, A); err != nil || run.Closed != 1 || f.tasks.closed[closed] != alertKey(joint, 2) {
		t.Fatalf("vanished account %+v %v %v", run, err, f.tasks.closed)
	}
	if run, err := f.svc.CheckAlerts(ctx, A); err != nil || run.Closed != 0 {
		t.Fatalf("closed twice %+v %v", run, err)
	}
}

// The default threshold warns the account's owner only: the spouse's view lacks the owner's private
// income on the shared account and would see a shortfall that is not there.
func TestSpouseNotAlertedByDefault(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	joint := uuid.New()
	bal := decimal.RequireFromString("100")
	f.fin.accounts = []finport.AccountBalance{{ID: joint, OwnerID: A.UserID, Name: "Gemeinschaftskonto", Kind: kindChecking,
		Currency: "EUR", Shared: true, Balance: &bal}}
	next := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	f.subs.subs = []subport.PlannedSubscription{{ID: uuid.New(), OwnerID: A.UserID, Name: "Miete", Cadence: "monthly",
		Amount: decimal.RequireFromString("1200"), Currency: "EUR", AccountID: &joint, NextCharge: &next,
		Visibility: scope.Household}}
	if run, err := f.svc.CheckAlerts(ctx, B); err != nil || run.Opened != 0 {
		t.Fatalf("spouse alerted by default %+v %v", run, err)
	}
	if run, err := f.svc.CheckAlerts(ctx, A); err != nil || run.Opened != 1 {
		t.Fatalf("owner not alerted %+v %v", run, err)
	}
}

// A stale or drifting feed neither opens nor closes the low-balance to-do: the projection from that
// balance is refused, so the check has nothing to say until the feed is healthy again.
func TestUnreliableFeedLeavesAlertsAlone(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	own := uuid.New()
	bal := decimal.RequireFromString("100")
	f.fin.accounts = []finport.AccountBalance{{ID: own, OwnerID: A.UserID, Name: "Privat", Kind: kindChecking,
		Currency: "EUR", Balance: &bal}}
	next := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	f.subs.subs = []subport.PlannedSubscription{{ID: uuid.New(), OwnerID: A.UserID, Name: "Miete", Cadence: "monthly",
		Amount: decimal.RequireFromString("1200"), Currency: "EUR", AccountID: &own, NextCharge: &next,
		Visibility: scope.Private}}
	f.health.status = map[uuid.UUID]string{own: finport.HealthStale}
	if run, err := f.svc.CheckAlerts(ctx, A); err != nil || run.Opened != 0 {
		t.Fatalf("alerted from a stale balance %+v %v", run, err)
	}
	fc, err := f.svc.Forecast(ctx, A, ListAll, 30)
	if err != nil || len(fc.Accounts) != 1 || fc.Accounts[0].FeedHealth != finport.HealthStale || len(fc.Warnings) != 0 {
		t.Fatalf("stale forecast %+v %v", fc, err)
	}
	f.health.status = map[uuid.UUID]string{own: finport.HealthGap}
	if run, err := f.svc.CheckAlerts(ctx, A); err != nil || run.Opened != 1 {
		t.Fatalf("a gap is no reason to stay silent %+v %v", run, err)
	}
	// Drifting while the to-do is open: it stays open (no close), and nothing new opens.
	f.health.status = map[uuid.UUID]string{own: finport.HealthDrift}
	f.subs.subs = nil
	if run, err := f.svc.CheckAlerts(ctx, A); err != nil || run.Opened != 0 || run.Closed != 0 {
		t.Fatalf("drift touched the to-do %+v %v", run, err)
	}
	f.health.status = nil
	if run, err := f.svc.CheckAlerts(ctx, A); err != nil || run.Closed != 1 {
		t.Fatalf("healthy again: the to-do closes %+v %v", run, err)
	}
}

func TestHTTP(t *testing.T) {
	f := newFixture(t)
	A := f.hh.A
	bal := decimal.RequireFromString("42.5")
	acc := uuid.New()
	f.fin.accounts = []finport.AccountBalance{{ID: acc, OwnerID: A.UserID, Name: "Konto", Kind: kindChecking, Currency: "EUR",
		Shared: true, Balance: &bal}}
	mux := http.NewServeMux()
	Mount(mux, httpx.Chain{}, NewServer(f.svc), discard)
	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(scope.With(req.Context(), A))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	rec := do("GET", "/api/forecast?days=30&scope=household", "")
	if rec.Code != 200 {
		t.Fatalf("GET /forecast %d %s", rec.Code, rec.Body)
	}
	var out struct {
		Accounts []struct {
			Balance string `json:"balance"`
			IsMine  bool   `json:"is_mine"`
			Points  []any  `json:"points"`
		} `json:"accounts"`
		Total []any `json:"total"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || len(out.Accounts) != 1 || out.Accounts[0].Balance != "42.50" ||
		!out.Accounts[0].IsMine || len(out.Accounts[0].Points) != 31 || len(out.Total) != 31 {
		t.Fatalf("forecast %s %v", rec.Body, err)
	}
	if rec := do("GET", "/api/forecast/networth", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"bank":"42.50"`) {
		t.Fatalf("GET /forecast/networth %d %s", rec.Code, rec.Body)
	}
	if rec := do("PUT", "/api/forecast/accounts/"+acc.String()+"/threshold", `{"low_balance":"100"}`); rec.Code != 204 {
		t.Fatalf("PUT threshold %d %s", rec.Code, rec.Body)
	}
	if rec := do("PUT", "/api/forecast/accounts/"+uuid.NewString()+"/threshold", `{"low_balance":null}`); rec.Code != 404 {
		t.Fatalf("PUT threshold of an unknown account %d %s", rec.Code, rec.Body)
	}
	if rec := do("PUT", "/api/forecast/accounts/"+acc.String()+"/threshold", `{"low_balance":"abc"}`); rec.Code != 400 {
		t.Fatalf("PUT a bad threshold %d %s", rec.Code, rec.Body)
	}
	if rec := do("GET", "/api/forecast?scope=everyone", ""); rec.Code != 400 {
		t.Fatalf("bad scope %d", rec.Code)
	}
}
