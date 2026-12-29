package fees

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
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
	invport "github.com/siriusfreak/lifeholder/internal/invest/port"
	subport "github.com/siriusfreak/lifeholder/internal/subscriptions/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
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

// fakeSources plays finance, invest, subscriptions, dunning and the ECB. Bookings, broker fees and
// subscriptions are what RLS would show: the owner's own plus the household's shared ones.
type fakeSources struct {
	mu       sync.Mutex
	bookings []finport.FeeBooking
	brokers  []invport.BrokerFee
	reviews  []subport.ReviewSubscription
	planned  []subport.PlannedSubscription
	letters  map[uuid.UUID][]DunningFee
	rates    map[string]map[string]decimal.Decimal
	ratesErr error
}

func visible(owner uuid.UUID, shared bool, s scope.Scope) bool { return shared || owner == s.UserID }

func (f *fakeSources) FeeBookings(_ context.Context, s scope.Scope, fl finport.FeeBookingFilter) ([]finport.FeeBooking, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []finport.FeeBooking
	for _, b := range f.bookings {
		if visible(b.OwnerID, b.Shared, s) && !b.BookingDate.Before(fl.From) && !b.BookingDate.After(fl.To) &&
			(!fl.OwnOnly || b.OwnerID == s.UserID) {
			out = append(out, b)
		}
	}
	return out, nil
}

func (f *fakeSources) BrokerFees(_ context.Context, s scope.Scope, from, to time.Time) ([]invport.BrokerFee, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []invport.BrokerFee
	for _, x := range f.brokers {
		if visible(x.OwnerID, x.Shared, s) && !x.Date.Before(from) && !x.Date.After(to) {
			out = append(out, x)
		}
	}
	return out, nil
}

func (f *fakeSources) ReviewSubscriptions(_ context.Context, s scope.Scope, _, _ time.Time) ([]subport.ReviewSubscription, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []subport.ReviewSubscription
	for _, x := range f.reviews {
		if visible(x.OwnerID, x.Visibility == scope.Household, s) {
			out = append(out, x)
		}
	}
	return out, nil
}

func (f *fakeSources) PlannedSubscriptions(_ context.Context, s scope.Scope) ([]subport.PlannedSubscription, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []subport.PlannedSubscription
	for _, x := range f.planned {
		if visible(x.OwnerID, x.Visibility == scope.Household, s) {
			out = append(out, x)
		}
	}
	return out, nil
}

func (f *fakeSources) DunningFees(_ context.Context, s scope.Scope) ([]DunningFee, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.letters[s.UserID]), nil
}

func (f *fakeSources) Rates(_ context.Context, _ scope.Scope, ccy string, _, _ time.Time) (map[string]decimal.Decimal, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ratesErr != nil {
		return nil, f.ratesErr
	}
	return f.rates[ccy], nil
}

type fixture struct {
	db    *dbtest.DB
	hh    dbtest.Household
	jobs  *recordingInserter
	tasks *fakeTasks
	src   *fakeSources
	svc   *Service
}

func newFixture(t *testing.T, now time.Time) *fixture {
	t.Helper()
	d := dbtest.New(t)
	f := &fixture{db: d, hh: d.SeedHousehold(t), jobs: &recordingInserter{},
		tasks: &fakeTasks{tasks: map[string]tasksport.NewTask{}, closed: map[string]bool{}},
		src:   &fakeSources{letters: map[uuid.UUID][]DunningFee{}, rates: map[string]map[string]decimal.Decimal{}}}
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	c := clock.NewFake(now)
	m, err := New(Deps{DB: d, Publisher: events.NewOutbox(catalog, f.jobs, c), Jobs: f.jobs, Bookings: f.src, Brokers: f.src,
		Subscriptions: f.src, Dunning: f.src, Rates: f.src, Tasks: f.tasks, Clock: c, Location: time.UTC, Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	f.svc = m.Service()
	return f
}

func (f *fixture) audit(t *testing.T, s scope.Scope) RunResult {
	t.Helper()
	res, err := f.svc.Audit(context.Background(), s)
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

func kindTotal(o Overview, kind string) Total {
	for _, c := range o.Categories {
		if c.Kind == kind {
			return c.Total
		}
	}
	return Total{}
}

func hintOf(o Overview, code string) (Hint, bool) {
	for _, h := range o.Hints {
		if h.Code == code {
			return h, true
		}
	}
	return Hint{}, false
}

type seeded struct {
	giro, joint, wallet uuid.UUID
	fxPurchase          uuid.UUID
	subRise, subIns     uuid.UUID
	letter              uuid.UUID
}

// seed: A's private Giro pays Kontoführung monthly; A's joint card (shared) converted two USD
// payments with a markup and an Auslandseinsatzentgelt; A's private wallet converted at the ECB
// rate; A's broker charged commissions; a Mahnung asks for fees; A's streaming subscription got
// dearer; A's car insurance is paid monthly.
func (f *fixture) seed(a scope.Scope) seeded {
	s := seeded{giro: uuid.New(), joint: uuid.New(), wallet: uuid.New(), fxPurchase: uuid.New(), subRise: uuid.New(),
		subIns: uuid.New(), letter: uuid.New()}
	bk := func(acct uuid.UUID, name, kind string, shared bool, d, amount, purpose string) finport.FeeBooking {
		return finport.FeeBooking{ID: uuid.New(), OwnerID: a.UserID, AccountID: acct, AccountName: name, AccountKind: kind,
			Shared: shared, BookingDate: day(d), Amount: dec(amount), Currency: "EUR", Name: "Bank", Purpose: purpose}
	}
	for _, m := range []string{"2026-01-30", "2026-04-30", "2026-07-30", "2026-10-30"} {
		f.src.bookings = append(f.src.bookings, bk(s.giro, "Sparkasse Giro", "checking", false, m, "-15.00", "Entgelt Kontoführung"))
	}
	f.src.bookings = append(f.src.bookings, bk(s.giro, "Sparkasse Giro", "checking", false, "2025-10-30", "-15.00",
		"Entgelt Kontoführung")) // before the window
	p := bk(s.joint, "Joint Visa", "card", true, "2026-06-03", "-94.00", "SHOP NYC")
	p.ID = s.fxPurchase
	p.ValueDate = dp("2026-06-02")
	p.Foreign = &finport.ForeignAmount{Amount: dec("100"), Currency: "USD"}
	f.src.bookings = append(f.src.bookings, p)
	p2 := bk(s.joint, "Joint Visa", "card", true, "2026-06-05", "-46.40", "DINER NYC Auslandseinsatzentgelt 0,90")
	p2.Foreign = &finport.ForeignAmount{Amount: dec("50"), Currency: "USD", Fee: dec("0.90")}
	f.src.bookings = append(f.src.bookings, p2)
	for i, d := range []string{"2026-06-02", "2026-06-04"} {
		v := bk(s.wallet, "Beispiel Wallet", "card", false, d, "-45.45", "SHOP")
		v.Foreign = &finport.ForeignAmount{Amount: dec([]string{"50", "50"}[i]), Currency: "USD"}
		f.src.bookings = append(f.src.bookings, v)
	}
	f.src.bookings = append(f.src.bookings, bk(s.giro, "Sparkasse Giro", "checking", false, "2026-05-01", "-25.00", "REWE"))
	f.src.rates["USD"] = map[string]decimal.Decimal{"2026-06-02": dec("1.1000"), "2026-06-04": dec("1.1000"), "2026-06-05": dec("1.1000")}

	broker := uuid.New()
	f.src.brokers = []invport.BrokerFee{
		{ID: uuid.New(), AccountID: broker, OwnerID: a.UserID, Broker: "trade_republic", AccountLabel: "Trade Republic",
			Date: day("2026-03-01"), Kind: "buy", Amount: dec("1.00")},
		{ID: uuid.New(), AccountID: broker, OwnerID: a.UserID, Broker: "trade_republic", AccountLabel: "Trade Republic",
			Date: day("2026-04-01"), Kind: "buy", Amount: dec("1.00")},
	}
	f.src.letters[a.UserID] = []DunningFee{{LetterID: s.letter, Creditor: "Stadtwerke", Day: day("2026-09-10"), Fees: dec("7.50")}}
	f.src.reviews = []subport.ReviewSubscription{{ID: s.subRise, OwnerID: a.UserID, Name: "StreamFlix", Cadence: "monthly",
		Status: "active", Amount: dec("17.99"), Currency: "EUR", Visibility: scope.Private,
		PriceChanges: []subport.PriceChange{{On: day("2026-07-15"), Old: dec("13.99"), New: dec("17.99")}}}}
	f.src.planned = []subport.PlannedSubscription{
		{ID: s.subIns, OwnerID: a.UserID, Name: "Kfz HUK", Category: "insurance.car", Cadence: "monthly", Amount: dec("42"),
			Currency: "EUR", LastCharge: dp("2026-11-01"), Visibility: scope.Household},
		{ID: uuid.New(), OwnerID: a.UserID, Name: "BARMER", Category: "insurance", Cadence: "monthly", Amount: dec("120"),
			Currency: "EUR", LastCharge: dp("2026-11-01"), Visibility: scope.Private},
	}
	return s
}

// TestAuditAcceptance: the run finds every kind of fee, totals per kind and account, derives the
// hints (the FX hint names the card that converts at the ECB rate) and opens to-dos for the biggest;
// the spouse sees only the shared account's fees and hints.
func TestAuditAcceptance(t *testing.T) {
	f := newFixture(t, day("2026-11-21").Add(9*time.Hour))
	a, b := f.hh.A, f.hh.B
	s := f.seed(a)
	res := f.audit(t, a)
	if res.FXChecked != 4 || res.FXNoRate != 0 {
		t.Fatalf("run %+v", res)
	}
	o := f.overview(t, a)
	if !o.From.Equal(day("2025-11-22")) || !o.To.Equal(day("2026-11-21")) {
		t.Fatalf("window %s–%s", o.From, o.To)
	}
	// Kontoführung 4 × 15 (the one before the window is out).
	if k := kindTotal(o, KindAccount); !k.Paid.Equal(dec("60")) || k.Count != 4 || !o.AccountFees {
		t.Fatalf("account %+v", k)
	}
	// 94.00 − 100/1.1 = 3.09; 46.40 − 0.90 − 50/1.1 = 0.05.
	if k := kindTotal(o, KindFXMarkup); !k.Paid.Equal(dec("3.14")) || k.Count != 2 {
		t.Fatalf("markup %+v", k)
	}
	if k := kindTotal(o, KindFX); !k.Paid.Equal(dec("0.90")) {
		t.Fatalf("fx %+v", k)
	}
	if k := kindTotal(o, KindBroker); !k.Paid.Equal(dec("2")) {
		t.Fatalf("broker %+v", k)
	}
	if k := kindTotal(o, KindDunning); !k.Claimed.Equal(dec("7.50")) || k.Paid.Sign() != 0 {
		t.Fatalf("dunning %+v", k)
	}
	// 4 € more from 15 July: 5 charges to 21 November (estimate).
	if k := kindTotal(o, KindPriceRise); !k.Estimated.Equal(dec("20")) {
		t.Fatalf("price rise %+v", k)
	}
	// 12 × 42 = 504 a year, 5 % inside: 24.00; the Krankenkasse has none.
	if k := kindTotal(o, KindInstalment); !k.Estimated.Equal(dec("24")) || k.Count != 1 {
		t.Fatalf("instalment %+v", k)
	}
	if !o.Total.Paid.Equal(dec("66.04")) || !o.Total.Estimated.Equal(dec("44")) || !o.Total.Claimed.Equal(dec("7.50")) {
		t.Fatalf("total %+v", o.Total)
	}
	var fxItem Item
	for _, it := range o.Items {
		if it.SourceID == s.fxPurchase && it.Kind == KindFXMarkup {
			fxItem = it
		}
	}
	if fxItem.FX == nil || !fxItem.FX.ECBRate.Equal(dec("1.1")) || !fxItem.FX.ECBDay.Equal(day("2026-06-02")) ||
		fxItem.Visibility != scope.Household {
		t.Fatalf("fx item %+v", fxItem)
	}
	// Hints: the FX hint is household (the joint card); the wallet converts at the ECB rate but is
	// private, so the shared hint names no alternative.
	fx, ok := hintOf(o, HintFXCard)
	if !ok || fx.Visibility != scope.Household || fx.AltKey != "" || !fx.Paid.Equal(dec("4.04")) {
		t.Fatalf("fx hint %+v", fx)
	}
	acc, ok := hintOf(o, HintFreeAccount)
	if !ok || !acc.Saving.Equal(dec("60")) || acc.Visibility != scope.Private {
		t.Fatalf("account hint %+v", acc)
	}
	if h, ok := hintOf(o, HintPriceRise); !ok || !h.Saving.Equal(dec("48")) {
		t.Fatalf("price hint %+v", h)
	}
	if h, ok := hintOf(o, HintPayYearly); !ok || h.Visibility != scope.Household {
		t.Fatalf("pay yearly %+v", h)
	}
	if h, ok := hintOf(o, HintDunning); !ok || h.Visibility != scope.Private {
		t.Fatalf("dunning %+v", h)
	}
	// To-dos: the three biggest of at least 20 € (Kontoführung 60, price rise 48, pay yearly 24).
	open := f.tasks.open(a)
	if len(open) != 3 {
		t.Fatalf("tasks %v", open)
	}
	tk, ok := open["fees.hint:free_account:account:"+s.giro.String()]
	if !ok || tk.Visibility != scope.Private || !strings.Contains(tk.Title, "60,00") || tk.SourceKind != SubjectHint {
		t.Fatalf("account task %+v", tk)
	}
	if tk := open["fees.hint:pay_yearly:subscription:"+s.subIns.String()]; tk.Visibility != scope.Household {
		t.Fatalf("pay yearly task %+v", tk)
	}

	// The spouse sees the shared card's fees and the shared insurance, nothing private.
	ob := f.overview(t, b)
	for _, it := range ob.Items {
		if it.Visibility != scope.Household {
			t.Fatalf("spouse sees %+v", it)
		}
		if it.Kind == KindDunning || it.Kind == KindAccount || it.Kind == KindBroker {
			t.Fatalf("spouse sees %s", it.Kind)
		}
	}
	if !ob.Total.Paid.Equal(dec("4.04")) || !ob.Total.Estimated.Equal(dec("24")) || ob.AccountFees {
		t.Fatalf("spouse total %+v", ob.Total)
	}
	for _, h := range ob.Hints {
		if h.Visibility != scope.Household || h.Mine(b.UserID) {
			t.Fatalf("spouse hint %+v", h)
		}
	}

	// A second run with nothing new changes nothing.
	if res := f.audit(t, a); res.Changed != 0 || res.Removed != 0 || res.Tasks != 0 {
		t.Fatalf("rerun %+v", res)
	}
}

// Mine reports whether the hint belongs to user (test helper).
func (h Hint) Mine(user uuid.UUID) bool { return h.OwnerID == user }

// TestDismissAndPrune: the spouse marks a shared fee «not a fee» (co-owned), cannot touch a
// private one; the mark survives runs; a fee whose booking is gone leaves and its hint's to-do
// closes; when the ECB is unreachable the stored markups stay.
func TestDismissAndPrune(t *testing.T) {
	f := newFixture(t, day("2026-11-21").Add(9*time.Hour))
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	s := f.seed(a)
	f.audit(t, a)
	o := f.overview(t, a)
	var shared, private Item
	for _, it := range o.Items {
		if it.SourceID == s.fxPurchase && it.Kind == KindFXMarkup {
			shared = it
		}
		if it.Kind == KindAccount {
			private = it
		}
	}
	if err := f.svc.SetItemDismissed(ctx, b, private.ID, true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("spouse dismissed a private fee: %v", err)
	}
	if err := f.svc.SetItemDismissed(ctx, b, shared.ID, true); err != nil {
		t.Fatal(err)
	}
	if f.jobs.runsFor(a.UserID) == 0 {
		t.Fatal("the owner's run was not queued")
	}
	f.audit(t, a)
	o = f.overview(t, a)
	if k := kindTotal(o, KindFXMarkup); !k.Paid.Equal(dec("0.05")) {
		t.Fatalf("dismissed counted: %+v", k)
	}

	// The ECB is down: the remaining markup stays.
	f.src.ratesErr = errors.New("down")
	if res := f.audit(t, a); res.FXNoRate != 4 {
		t.Fatalf("no-rate run %+v", res)
	}
	if k := kindTotal(f.overview(t, a), KindFXMarkup); !k.Paid.Equal(dec("0.05")) || k.Count != 1 {
		t.Fatalf("markups lost: %+v", k)
	}
	f.src.ratesErr = nil

	// The Kontoführung bookings go (re-imported elsewhere): the items leave, the to-do closes.
	f.src.bookings = slices.DeleteFunc(f.src.bookings, func(b finport.FeeBooking) bool { return b.AccountID == s.giro })
	res := f.audit(t, a)
	if res.Removed != 4 {
		t.Fatalf("prune %+v", res)
	}
	o = f.overview(t, a)
	if _, ok := hintOf(o, HintFreeAccount); ok || o.AccountFees {
		t.Fatal("account hint stayed")
	}
	if _, ok := f.tasks.open(a)["fees.hint:free_account:account:"+s.giro.String()]; ok {
		t.Fatal("to-do stayed open")
	}
	// The dismissed shared markup stays dismissed after runs.
	for _, it := range f.overview(t, b).Items {
		if it.ID == shared.ID && !it.Dismissed {
			t.Fatal("dismissal lost")
		}
	}

	// Hiding a hint closes its to-do on the owner's run.
	o = f.overview(t, a)
	py, ok := hintOf(o, HintPayYearly)
	if !ok || py.TaskKey == "" {
		t.Fatalf("pay yearly %+v", py)
	}
	if err := f.svc.SetHintDismissed(ctx, b, py.ID, true); err != nil { // shared: the spouse may hide it
		t.Fatal(err)
	}
	f.audit(t, a)
	if _, ok := f.tasks.open(a)[py.TaskKey]; ok {
		t.Fatal("hidden hint's to-do open")
	}
}

func TestIsolation(t *testing.T) {
	d := dbtest.New(t)
	dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
		var id uuid.UUID
		err := tx.QueryRow(ctx, `INSERT INTO fee_items (owner_id, household_id, visibility, kind, source_kind, source_id,
			account_key, booked_on, amount) VALUES ($1, $2, $3, 'account', 'transaction', $4, $5, '2026-01-01', 1)
			RETURNING id`, s.UserID, s.HouseholdID, string(v), uuid.New(), "account:"+uuid.New().String()).Scan(&id)
		return id, err
	}, func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
		var n int
		err := tx.QueryRow(ctx, `SELECT count(*) FROM fee_items WHERE id = $1`, id).Scan(&n)
		return n > 0, err
	})
	dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
		var id uuid.UUID
		err := tx.QueryRow(ctx, `INSERT INTO fee_hints (owner_id, household_id, visibility, code, account_key)
			VALUES ($1, $2, $3, 'free_account', $4) RETURNING id`, s.UserID, s.HouseholdID, string(v),
			"account:"+uuid.New().String()).Scan(&id)
		return id, err
	}, func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
		var n int
		err := tx.QueryRow(ctx, `SELECT count(*) FROM fee_hints WHERE id = $1`, id).Scan(&n)
		return n > 0, err
	})
	// A dunning letter's fees are private by constraint (§9.42).
	h := d.SeedHousehold(t)
	err := d.InScope(context.Background(), h.A, func(tx pgx.Tx) error {
		_, err := tx.Exec(context.Background(), `INSERT INTO fee_items (owner_id, household_id, visibility, kind, source_kind,
			source_id, account_key, booked_on, amount) VALUES ($1, $2, 'household', 'dunning', 'dunning_letter', $3, 'dunning',
			'2026-01-01', 1)`, h.A.UserID, h.A.HouseholdID, uuid.New())
		return err
	})
	if err == nil {
		t.Fatal("a household dunning fee was stored")
	}
}

func TestHTTP(t *testing.T) {
	f := newFixture(t, day("2026-11-21").Add(9*time.Hour))
	a, b := f.hh.A, f.hh.B
	f.seed(a)
	f.audit(t, a)
	mux := http.NewServeMux()
	Mount(mux, httpx.Chain{}, NewServer(f.svc), discard)
	do := func(s scope.Scope, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(scope.With(req.Context(), s))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	rec := do(a, http.MethodGet, "/api/fees", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("get %d %s", rec.Code, rec.Body)
	}
	var o struct {
		Total struct {
			Paid string `json:"paid"`
		} `json:"total"`
		Items []struct {
			ID     string `json:"id"`
			Kind   string `json:"kind"`
			Mine   bool   `json:"mine"`
			Shared bool   `json:"shared"`
			FX     *struct {
				EcbRate string `json:"ecb_rate"`
			} `json:"fx"`
		} `json:"items"`
		Hints []struct {
			Code    string `json:"code"`
			HasTask bool   `json:"has_task"`
		} `json:"hints"`
		AccountFees bool `json:"account_fees"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &o); err != nil {
		t.Fatal(err)
	}
	if o.Total.Paid != "66.04" || !o.AccountFees || len(o.Hints) == 0 {
		t.Fatalf("overview %s", rec.Body)
	}
	var private string
	for _, it := range o.Items {
		if it.Kind == KindFXMarkup && it.FX == nil {
			t.Fatal("markup without its check")
		}
		if !it.Shared {
			private = it.ID
		}
	}
	if rec := do(b, http.MethodPut, "/api/fees/items/"+private+"/dismissed", `{"dismissed":true}`); rec.Code != http.StatusNotFound {
		t.Fatalf("spouse dismiss %d", rec.Code)
	}
	if rec := do(a, http.MethodPut, "/api/fees/items/"+private+"/dismissed", `{"dismissed":true}`); rec.Code != http.StatusNoContent {
		t.Fatalf("dismiss %d %s", rec.Code, rec.Body)
	}
	if rec := do(a, http.MethodPost, "/api/fees/check", ""); rec.Code != http.StatusAccepted {
		t.Fatalf("check %d", rec.Code)
	}
	if rec := do(a, http.MethodPut, "/api/fees/hints/"+uuid.NewString()+"/dismissed", `{"dismissed":true}`); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown hint %d", rec.Code)
	}
}

// TestEventHandler queues the owner's run on followed events only.
func TestEventHandler(t *testing.T) {
	d := dbtest.New(t)
	hh := d.SeedHousehold(t)
	ins := &recordingInserter{}
	h := &EventHandler{db: d, ins: ins, now: time.Now}
	for _, k := range []string{"finance.transaction_imported", "fees.updated", "document.extracted"} {
		if err := h.HandleEvent(context.Background(), events.Event{Kind: k, OwnerID: hh.A.UserID, HouseholdID: hh.ID}); err != nil {
			t.Fatal(err)
		}
	}
	if n := ins.runsFor(hh.A.UserID); n != 1 {
		t.Fatalf("runs %d", n)
	}
}

// TestFXAlternative: «use card X abroad» names the member's own card that converted at the ECB rate.
func TestFXAlternative(t *testing.T) {
	f := newFixture(t, day("2026-11-21").Add(9*time.Hour))
	a := f.hh.A
	giro, wallet := uuid.New(), uuid.New()
	pay := func(acct uuid.UUID, name, amount, usd string) {
		f.src.bookings = append(f.src.bookings, finport.FeeBooking{ID: uuid.New(), OwnerID: a.UserID, AccountID: acct,
			AccountName: name, AccountKind: "checking", BookingDate: day("2026-08-03"), Amount: dec(amount), Currency: "EUR",
			Name: "SHOP", Foreign: &finport.ForeignAmount{Amount: dec(usd), Currency: "USD"}})
	}
	pay(giro, "Sparkasse Giro", "-94.00", "100")
	pay(wallet, "Beispiel Wallet", "-45.45", "50")
	pay(wallet, "Beispiel Wallet", "-90.91", "100")
	f.src.rates["USD"] = map[string]decimal.Decimal{"2026-08-03": dec("1.1")}
	f.audit(t, a)
	h, ok := hintOf(f.overview(t, a), HintFXCard)
	if !ok || h.AltLabel != "Beispiel Wallet" || h.AltKey != "account:"+wallet.String() || h.AccountKey != "account:"+giro.String() {
		t.Fatalf("fx hint %+v", h)
	}
	title, _ := taskText(h, "en")
	if !strings.Contains(title, "pay abroad with Beispiel Wallet") {
		t.Fatalf("title %q", title)
	}
}

// TestDunningLetters (regression): a disputed or resolved letter's fees are not owed; the booking
// that paid a letter counts neither its Mahngebühren nor its Rücklastschrift costs again.
func TestDunningLetters(t *testing.T) {
	f := newFixture(t, day("2026-11-21").Add(9*time.Hour))
	a := f.hh.A
	acct := uuid.New()
	pay := finport.FeeBooking{ID: uuid.New(), OwnerID: a.UserID, AccountID: acct, AccountName: "Giro", AccountKind: "checking",
		BookingDate: day("2026-09-20"), Amount: dec("-188.00"), Currency: "EUR", Name: "Inkasso GmbH",
		Purpose: "Az 42 inkl. Rücklastschriftkosten 3,00 Mahngebühren 5,00"}
	f.src.bookings = []finport.FeeBooking{pay}
	paid, disputed, resolved := uuid.New(), uuid.New(), uuid.New()
	f.src.letters[a.UserID] = []DunningFee{
		{LetterID: paid, Creditor: "Vodafone", Day: day("2026-09-10"), Fees: dec("8.00"), Paid: true, PaymentTxID: &pay.ID},
		{LetterID: disputed, Creditor: "Stadtwerke", Day: day("2026-08-10"), Fees: dec("60.00"), Contested: true},
		{LetterID: resolved, Creditor: "Telekom", Day: day("2026-07-10"), Fees: dec("12.00"), Contested: true},
	}
	f.audit(t, a)
	o := f.overview(t, a)
	if got := kindTotal(o, KindReturnDebit); got.Paid.Sign() != 0 || got.Claimed.Sign() != 0 {
		t.Fatalf("Rücklastschrift of the letter's payment counted again: %+v", got)
	}
	if got := kindTotal(o, KindDunning); !got.Paid.Equal(dec("8")) || got.Claimed.Sign() != 0 {
		t.Fatalf("dunning %+v", got)
	}
}
