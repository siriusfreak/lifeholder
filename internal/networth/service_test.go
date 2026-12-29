package networth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	investport "github.com/siriusfreak/lifeholder/internal/invest/port"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var today = d("2026-11-21").Add(10 * time.Hour)

func balAt(s string) *time.Time { return dp(s) }

// household seeds a joint account of A (1000), A's private account (500) and B's private (700).
func household(f *fixture) (joint, privA, privB finport.AccountBalance) {
	a, b := f.hh.A.UserID, f.hh.B.UserID
	joint = f.fin.add(finport.AccountBalance{OwnerID: a, Name: "Joint", Shared: true, Currency: "EUR", Balance: mp("1000.00"),
		BalanceAt: balAt("2026-11-20")})
	privA = f.fin.add(finport.AccountBalance{OwnerID: a, Name: "A Giro", Currency: "EUR", Balance: mp("500.00"), BalanceAt: balAt("2026-11-20")})
	privB = f.fin.add(finport.AccountBalance{OwnerID: b, Name: "B Giro", Currency: "EUR", Balance: mp("700.00"), BalanceAt: balAt("2026-11-20")})
	f.fin.bookings = append(f.fin.bookings, finport.Booking{ID: uuid.New(), AccountID: joint.ID, Shared: true, BookingDate: d("2026-10-15"),
		Amount: m("200.00")})
	return joint, privA, privB
}

func householdRows(t *testing.T, f *fixture, s scope.Scope) []Snapshot {
	t.Helper()
	var rows []Snapshot
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		var err error
		rows, err = listSnapshots(context.Background(), tx, viewHousehold)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

// TestHouseholdIgnoresSpousePrivate is the acceptance RLS test: the household snapshot does not
// change when the spouse adds a private account, and the spouse's private balances never reach the
// other member — not as items, not as a total.
func TestHouseholdIgnoresSpousePrivate(t *testing.T) {
	f := newFixture(t, today)
	ctx := context.Background()
	household(f)
	a, b := f.hh.A, f.hh.B
	f.snapshot(t, a)
	f.snapshot(t, b)

	o := f.overview(t, a, ViewHousehold)
	eq(t, "household net", o.Totals.Net(), "1000")
	if len(o.Items) != 1 || o.Items[0].Name != "Joint" {
		t.Fatalf("household items %+v", o.Items)
	}
	if len(o.Members) != 2 || !o.Members[0].Net.Add(o.Members[1].Net).Equal(m("1000")) {
		t.Fatalf("members %+v", o.Members)
	}
	// Three months since 1 September; October's end was 800 (the October credit walked back).
	if len(o.History) != 3 || !o.History[0].Net.Equal(m("800")) || !o.History[2].Net.Equal(m("1000")) {
		t.Fatalf("history %+v", o.History)
	}
	before := householdRows(t, f, a)

	f.fin.add(finport.AccountBalance{OwnerID: b.UserID, Name: "B Tagesgeld", Kind: "savings", Currency: "EUR", Balance: mp("25000.00"),
		BalanceAt: balAt("2026-11-20")})
	f.snapshot(t, b)
	after := householdRows(t, f, a)
	if len(after) != len(before) {
		t.Fatalf("rows %d → %d", len(before), len(after))
	}
	for i := range after {
		if !after[i].Totals.Net().Equal(before[i].Totals.Net()) || !after[i].OptIn.Net().Equal(before[i].OptIn.Net()) {
			t.Errorf("household row changed: %+v → %+v", before[i], after[i])
		}
	}
	if o2 := f.overview(t, a, ViewHousehold); !o2.Totals.Net().Equal(o.Totals.Net()) {
		t.Errorf("household net %s → %s", o.Totals.Net(), o2.Totals.Net())
	}
	// B's own view has it; A's never does.
	eq(t, "B mine", f.overview(t, b, ViewMine).Totals.Net(), "26200")
	mineA := f.overview(t, a, ViewMine)
	eq(t, "A mine", mineA.Totals.Net(), "1000")
	for _, it := range mineA.Items {
		if strings.HasPrefix(it.Name, "B ") {
			t.Errorf("A sees %s", it.Name)
		}
	}
	// RLS: A reads B's household rows, never B's personal ones.
	err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM networth_snapshots WHERE owner_id = $1 AND view = 'personal'`, b.UserID).Scan(&n); err != nil {
			return err
		}
		if n != 0 {
			t.Errorf("A sees %d personal rows of B", n)
		}
		return tx.QueryRow(ctx, `SELECT count(*) FROM networth_snapshots WHERE owner_id = $1 AND view = 'household'`, b.UserID).Scan(&n)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// An opted-in private account counts in the household view as its owner's total only.
func TestOptIn(t *testing.T) {
	f := newFixture(t, today)
	ctx := context.Background()
	_, privA, privB := household(f)
	a, b := f.hh.A, f.hh.B
	if err := f.svc.SetOptIn(ctx, a, ItemKey{ItemBank, privB.ID}, true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("opt-in of the spouse's account: %v", err)
	}
	if err := f.svc.SetOptIn(ctx, b, ItemKey{ItemBank, privB.ID}, true); err != nil {
		t.Fatal(err)
	}
	if got := f.jobs.snapshots(); len(got) != 1 || got[0].UserID != b.UserID || !got[0].Full {
		t.Fatalf("queued %+v", got)
	}
	f.snapshot(t, a)
	f.snapshot(t, b)
	o := f.overview(t, a, ViewHousehold)
	eq(t, "household net", o.Totals.Net(), "1700")
	eq(t, "partner opt-in", o.PartnerOptIn, "700")
	for _, it := range o.Items {
		if it.Key.ID == privB.ID || it.Key.ID == privA.ID {
			t.Errorf("item %s in A's household view", it.Name)
		}
	}
	// B's household view names B's own opted-in account.
	ob := f.overview(t, b, ViewHousehold)
	eq(t, "household net (B)", ob.Totals.Net(), "1700")
	found := false
	for _, it := range ob.Items {
		found = found || it.Key.ID == privB.ID
	}
	if !found {
		t.Error("B's opted-in account is not listed for B")
	}
	// The chart adds B's opt-in to every month.
	if h := o.History; len(h) != 3 || !h[0].Net.Equal(m("1500")) {
		t.Errorf("history %+v", h)
	}
	if err := f.svc.SetOptIn(ctx, a, ItemKey{ItemBank, uuid.New()}, true); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown account: %v", err)
	}
}

func TestShares(t *testing.T) {
	f := newFixture(t, today)
	ctx := context.Background()
	joint, privA, _ := household(f)
	a, b := f.hh.A, f.hh.B
	key := ItemKey{ItemBank, joint.ID}
	if err := f.svc.SetShares(ctx, a, key, []Share{{a.UserID, m("70")}, {b.UserID, m("30")}}); err != nil {
		t.Fatal(err)
	}
	if got := f.jobs.snapshots(); len(got) != 2 {
		t.Errorf("a household change rebuilds both members: %+v", got)
	}
	eq(t, "A mine", f.overview(t, a, ViewMine).Totals.Net(), "1200")
	eq(t, "B mine", f.overview(t, b, ViewMine).Totals.Net(), "1000")
	if err := f.svc.SetShares(ctx, a, key, []Share{{a.UserID, m("70")}, {b.UserID, m("20")}}); !errors.Is(err, ErrInvalid) {
		t.Errorf("90 %%: %v", err)
	}
	if err := f.svc.SetShares(ctx, a, ItemKey{ItemBank, privA.ID}, []Share{{a.UserID, m("50")}, {b.UserID, m("50")}}); !errors.Is(err, ErrInvalid) {
		t.Errorf("private item: %v", err)
	}
	if err := f.svc.SetShares(ctx, b, ItemKey{ItemBank, privA.ID}, nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse's private item: %v", err)
	}
	// Either member edits a household item's shares (co-owned row).
	if err := f.svc.SetShares(ctx, b, key, []Share{{a.UserID, m("40")}, {b.UserID, m("60")}}); err != nil {
		t.Fatal(err)
	}
	eq(t, "B mine 60 %", f.overview(t, b, ViewMine).Totals.Net(), "1300")
	if err := f.svc.SetShares(ctx, b, key, nil); err != nil {
		t.Fatal(err)
	}
	eq(t, "A mine equal", f.overview(t, a, ViewMine).Totals.Net(), "1000")
}

// TestSavingsTermTask: the teaser-rate to-do fires 21 days before the promo ends; moving the date
// closes the old to-do.
func TestSavingsTermTask(t *testing.T) {
	f := newFixture(t, today)
	ctx := context.Background()
	joint, _, privB := household(f)
	a, b := f.hh.A, f.hh.B
	tg := f.fin.add(finport.AccountBalance{OwnerID: a.UserID, Name: "Tagesgeld", Kind: "savings", Currency: "EUR", Balance: mp("20000"),
		BalanceAt: balAt("2026-11-20")})
	term, err := f.svc.SaveTerm(ctx, a, SavingsTerm{AccountID: tg.ID, Rate: m("3.50"), PromoUntil: dp("2027-01-31"), FollowRate: mp("1.50")})
	if err != nil {
		t.Fatal(err)
	}
	key := "networth.promo:" + tg.ID.String() + ":2027-01-31"
	task, ok, closed := f.tasks.get(a, key)
	if !ok || closed || !task.Due.Equal(d("2027-01-10")) || task.Visibility != scope.Private || !strings.Contains(task.Title, "Tagesgeld") {
		t.Fatalf("task %+v ok=%v", task, ok)
	}
	o := f.overview(t, a, ViewMine)
	if len(o.Terms) != 1 || !o.Terms[0].YearlyInterest.Equal(m("700")) || o.Terms[0].PromoDrop == nil ||
		!o.Terms[0].PromoDrop.Equal(m("400")) || o.Terms[0].PromoTaskDue == nil {
		t.Fatalf("terms %+v", o.Terms)
	}
	term.PromoUntil = dp("2027-03-31")
	if _, err := f.svc.SaveTerm(ctx, a, term); err != nil {
		t.Fatal(err)
	}
	if _, _, closed := f.tasks.get(a, key); !closed {
		t.Error("the old to-do stays open")
	}
	if _, ok, _ := f.tasks.get(a, "networth.promo:"+tg.ID.String()+":2027-03-31"); !ok {
		t.Error("no to-do for the new date")
	}
	// Only the account's owner sets terms; a joint account's term is household and so is its to-do.
	if _, err := f.svc.SaveTerm(ctx, b, SavingsTerm{AccountID: tg.ID, Rate: m("1")}); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse on a private account: %v", err)
	}
	if _, err := f.svc.SaveTerm(ctx, b, SavingsTerm{AccountID: joint.ID, Rate: m("1")}); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse on A's joint account: %v", err)
	}
	if _, err := f.svc.SaveTerm(ctx, a, SavingsTerm{AccountID: joint.ID, Rate: m("2"), MaturesOn: dp("2027-06-30")}); err != nil {
		t.Fatal(err)
	}
	if task, ok, _ := f.tasks.get(a, "networth.matures:"+joint.ID.String()+":2027-06-30:household"); !ok || task.Visibility != scope.Household {
		t.Errorf("joint maturity task %+v", task)
	}
	if len(f.overview(t, b, ViewHousehold).Terms) != 1 {
		t.Error("B does not see the joint account's term")
	}
	if len(f.overview(t, b, ViewMine).Terms) != 1 {
		t.Error("B sees A's private term")
	}
	if _, err := f.svc.SaveTerm(ctx, b, SavingsTerm{AccountID: privB.ID, Rate: m("1"), FollowRate: mp("1")}); !errors.Is(err, ErrInvalid) {
		t.Errorf("a follow rate without the promo end: %v", err)
	}
	if err := f.svc.DeleteTerm(ctx, a, tg.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, closed := f.tasks.get(a, "networth.promo:"+tg.ID.String()+":2027-03-31"); !closed {
		t.Error("deleting the term leaves its to-do open")
	}
	// The daily run makes sure the to-dos exist (idempotent).
	run, err := f.svc.Snapshot(ctx, a, false)
	if err != nil || run.Tasks != 0 || run.Months != 3 {
		t.Errorf("run %+v %v", run, err)
	}
}

func TestAssetsLiabilitiesAndClaims(t *testing.T) {
	f := newFixture(t, today)
	ctx := context.Background()
	joint, _, _ := household(f)
	a, b := f.hh.A, f.hh.B
	car, err := f.svc.CreateAsset(ctx, a, Asset{Kind: AssetCar, Name: "Golf", Value: m("0"), Shared: true, Linear: true,
		PurchasePrice: mp("24000"), AcquiredOn: dp("2024-11-21"), DepreciationYrs: 8, ResidualValue: m("4000")})
	if err != nil {
		t.Fatal(err)
	}
	watch, err := f.svc.CreateAsset(ctx, a, Asset{Kind: AssetValuables, Name: "Watch", Value: m("3000")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CreateAsset(ctx, a, Asset{Kind: "boat", Name: "x", Value: m("1")}); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad kind: %v", err)
	}
	// The spouse edits the household car (co-owned), not the private watch; only the owner deletes.
	car.Name = "VW Golf"
	if _, err := f.svc.UpdateAsset(ctx, b, car.ID, car); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.UpdateAsset(ctx, b, watch.ID, watch); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse edits a private asset: %v", err)
	}
	if err := f.svc.DeleteAsset(ctx, b, car.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse deletes: %v", err)
	}
	// Klarna 0 %: three instalments, two paid from the joint account.
	sofa, err := f.svc.CreateLiability(ctx, a, Liability{Kind: LiabilityInstallment, Name: "Sofa", Creditor: "Klarna", MatchText: "Klarna",
		Principal: m("900"), AnnualRate: mp("0"), Installments: 3, FirstDue: d("2026-10-01"), Shared: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, on := range []string{"2026-10-01", "2026-11-02"} {
		f.fin.bookings = append(f.fin.bookings, finport.Booking{ID: uuid.New(), AccountID: joint.ID, Shared: true, BookingDate: d(on),
			Amount: m("-300.00"), Name: "Klarna", Purpose: "Ratenkauf"})
	}
	f.claims.claims = []Claim{{ID: uuid.New(), OwnerID: a.UserID, Shared: true, Kind: "deposit", Name: "Kaution", Amount: m("2400")}}
	f.vals.accounts = []investport.Valuation{{AccountID: uuid.New(), OwnerID: b.UserID, Visibility: scope.Private, Broker: "TR",
		Securities: m("9999")}}

	o := f.overview(t, a, ViewHousehold)
	// Joint 1000 + car 19000 (two years of 8) + Kaution 2400 − Sofa 300.
	eq(t, "household", o.Totals.Net(), "22100")
	var sofaItem *ItemView
	for i := range o.Items {
		if o.Items[i].Key.ID == sofa.ID {
			sofaItem = &o.Items[i]
		}
	}
	if sofaItem == nil || sofaItem.Paid != 2 || sofaItem.Behind != 0 || !sofaItem.Value.Equal(m("-300")) {
		t.Fatalf("sofa %+v", sofaItem)
	}
	det, err := f.svc.Schedule(ctx, b, sofa.ID)
	if err != nil || len(det.Plan.Rows) != 3 || det.Plan.Rows[1].PaidOn == nil || det.Plan.Rows[2].PaidOn != nil ||
		!det.Plan.DebtFreeOn.Equal(d("2026-12-01")) {
		t.Fatalf("schedule %+v %v", det, err)
	}
	// B's private depot is B's alone.
	// Half of 22100 each; A adds the private Giro 500 and the watch 3000, B the Giro 700 and the depot.
	eq(t, "A mine", f.overview(t, a, ViewMine).Totals.Net(), "14550")
	eq(t, "B mine", f.overview(t, b, ViewMine).Totals.Net(), "21749")
	// The suggestion is gone once the liability names the plan.
	if s := f.overview(t, a, ViewMine).Suggestions; len(s) != 0 {
		t.Errorf("suggestions %+v", s)
	}
	pl, err := f.svc.Instalments(ctx, a, d("2026-11-01"), d("2026-12-31"))
	if err != nil || len(pl) != 2 || !pl[0].Paid || pl[1].Paid {
		t.Errorf("port instalments %+v %v", pl, err)
	}
	if err := f.svc.DeleteLiability(ctx, a, sofa.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Schedule(ctx, a, sofa.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("deleted: %v", err)
	}
}

func TestIsolation(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	dbtest.AssertIsolation(t, d,
		func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			return insertAsset(ctx, tx, s, Asset{Kind: AssetCar, Name: "Car", Value: m("1"), Shared: v == scope.Household})
		},
		func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
			_, err := getAsset(ctx, tx, id)
			if errors.Is(err, ErrNotFound) {
				return false, nil
			}
			return err == nil, err
		})
	dbtest.AssertIsolation(t, d,
		func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			return insertLiability(ctx, tx, s, Liability{Kind: LiabilityLoan, Name: "Loan", Principal: m("1"), AnnualRate: mp("1"),
				Installments: 1, FirstDue: d2("2026-01-01"), Shared: v == scope.Household})
		},
		func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
			_, err := getLiability(ctx, tx, id)
			if errors.Is(err, ErrNotFound) {
				return false, nil
			}
			return err == nil, err
		})
	dbtest.AssertIsolation(t, d,
		func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			view := viewPersonal
			if v == scope.Household {
				view = viewHousehold
			}
			if _, err := upsertSnapshot(ctx, tx, s, Snapshot{View: view, Month: d2("2026-01-31"), AsOf: d2("2026-01-31")}, time.Now()); err != nil {
				return uuid.Nil, err
			}
			var id uuid.UUID
			err := tx.QueryRow(ctx, `SELECT id FROM networth_snapshots WHERE owner_id = $1 AND view = $2`, s.UserID, view).Scan(&id)
			return id, err
		},
		func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
			var n int
			err := tx.QueryRow(ctx, `SELECT count(*) FROM networth_snapshots WHERE id = $1`, id).Scan(&n)
			return n == 1, err
		})
	// Prefs are always private.
	h := d.SeedHousehold(t)
	err := d.InScope(ctx, h.A, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO networth_prefs (owner_id, household_id, visibility, item_kind, item_id)
			VALUES ($1, $2, 'household', 'bank', gen_random_uuid())`, h.A.UserID, h.A.HouseholdID)
		return err
	})
	if err == nil {
		t.Error("a household pref was accepted")
	}
}

func TestEventHandler(t *testing.T) {
	f := newFixture(t, today)
	h := f.mod.EventHandler().(*EventHandler)
	ctx := context.Background()
	a := f.hh.A
	if err := h.HandleEvent(ctx, eventOf("document.created", a, scope.Household)); err != nil || len(f.jobs.snapshots()) != 0 {
		t.Fatalf("unrelated event queued: %v", err)
	}
	if err := h.HandleEvent(ctx, eventOf("finance.account_created", a, scope.Private)); err != nil {
		t.Fatal(err)
	}
	if got := f.jobs.snapshots(); len(got) != 1 || got[0].UserID != a.UserID || !got[0].Full {
		t.Fatalf("private event: %+v", got)
	}
	f.jobs.reset()
	if err := h.HandleEvent(ctx, eventOf("finance.account_updated", a, scope.Household)); err != nil {
		t.Fatal(err)
	}
	if got := f.jobs.snapshots(); len(got) != 2 {
		t.Fatalf("household event: %+v", got)
	}
	// A broker account's history changed (an import, a sync, a transfer linked or inferred): past
	// months are valued anew.
	for _, kind := range []string{"invest.events_imported", "invest.transfer_updated", "invest.account_updated"} {
		f.jobs.reset()
		if err := h.HandleEvent(ctx, eventOf(kind, a, scope.Private)); err != nil {
			t.Fatal(err)
		}
		if got := f.jobs.snapshots(); len(got) != 1 || got[0].UserID != a.UserID || !got[0].Full {
			t.Fatalf("%s: %+v", kind, got)
		}
	}
	f.jobs.reset()
	if err := h.HandleEvent(ctx, eventOf("invest.position_changed", a, scope.Private)); err != nil || len(f.jobs.snapshots()) != 0 {
		t.Fatalf("position change queued a rebuild: %v", err)
	}
}

func eventOf(kind string, s scope.Scope, v scope.Visibility) events.Event {
	return events.Event{Kind: kind, OwnerID: s.UserID, HouseholdID: s.HouseholdID, Visibility: v}
}

func TestHTTP(t *testing.T) {
	f := newFixture(t, today)
	joint, _, _ := household(f)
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
	a, b := f.hh.A, f.hh.B
	rec := do(a, "POST", "/api/networth/assets", `{"kind":"deposit","name":"Kaution","value":"2400.00","shared":true}`)
	if rec.Code != 201 {
		t.Fatalf("asset %d %s", rec.Code, rec.Body)
	}
	rec = do(a, "POST", "/api/networth/liabilities", `{"kind":"installment","name":"TV","creditor":"Klarna","match_text":"klarna",
		"principal":"600","installment_amount":"100","installments":6,"first_due":"2026-12-01","shared":false}`)
	if rec.Code != 201 {
		t.Fatalf("liability %d %s", rec.Code, rec.Body)
	}
	rec = do(a, "PUT", "/api/networth/shares/bank/"+joint.ID.String(),
		`{"shares":[{"user_id":"`+a.UserID.String()+`","pct":"25"},{"user_id":"`+b.UserID.String()+`","pct":"75"}]}`)
	if rec.Code != 204 {
		t.Fatalf("shares %d %s", rec.Code, rec.Body)
	}
	rec = do(a, "GET", "/api/networth?view=mine", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"net":"1350.00"`) || !strings.Contains(rec.Body.String(), `"name":"TV"`) {
		t.Fatalf("mine %d %s", rec.Code, rec.Body)
	}
	rec = do(b, "GET", "/api/networth?view=household", "")
	if rec.Code != 200 || strings.Contains(rec.Body.String(), `"TV"`) || strings.Contains(rec.Body.String(), "A Giro") ||
		!strings.Contains(rec.Body.String(), `"net":"3400.00"`) {
		t.Fatalf("household %d %s", rec.Code, rec.Body)
	}
	if rec := do(a, "GET", "/api/networth?view=all", ""); rec.Code != 400 {
		t.Errorf("bad view %d", rec.Code)
	}
	if rec := do(a, "PUT", "/api/networth/savings-terms/"+uuid.NewString(), `{"rate":"2.5"}`); rec.Code != 404 {
		t.Errorf("term of an unknown account %d", rec.Code)
	}
	if rec := do(a, "POST", "/api/networth/rebuild", ""); rec.Code != 202 {
		t.Errorf("rebuild %d", rec.Code)
	}
	if rec := do(a, "DELETE", "/api/networth/liabilities/"+uuid.NewString(), ""); rec.Code != 404 {
		t.Errorf("delete unknown %d", rec.Code)
	}
}
