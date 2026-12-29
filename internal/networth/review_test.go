package networth

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	investport "github.com/siriusfreak/lifeholder/internal/invest/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func historyNets(o Overview) []string {
	out := make([]string, 0, len(o.History))
	for _, h := range o.History {
		out = append(out, h.Net.StringFixed(2))
	}
	return out
}

func itemByID(o Overview, id uuid.UUID) *ItemView {
	for i := range o.Items {
		if o.Items[i].Key.ID == id {
			return &o.Items[i]
		}
	}
	return nil
}

// A joint loan paid from one member's private account: both members see the same household totals
// and chart (the private payments shape neither), whoever ran last.
func TestJointLoanPaidFromPrivateAccount(t *testing.T) {
	f := newFixture(t, today)
	ctx := context.Background()
	_, privA, _ := household(f)
	a, b := f.hh.A, f.hh.B
	loan, err := f.svc.CreateLiability(ctx, a, Liability{Kind: LiabilityLoan, Name: "Auto", MatchText: "autobank", Principal: m("1200"),
		AnnualRate: mp("0"), Installments: 12, FirstDue: d("2026-09-01"), Shared: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, on := range []string{"2026-09-01", "2026-10-01", "2026-11-02"} {
		f.fin.bookings = append(f.fin.bookings, finport.Booking{ID: uuid.New(), AccountID: privA.ID, BookingDate: d(on),
			Amount: m("-100.00"), Name: "Autobank"})
	}
	oa, ob := f.overview(t, a, ViewHousehold), f.overview(t, b, ViewHousehold)
	eq(t, "A household", oa.Totals.Net(), "100")
	eq(t, "B household", ob.Totals.Net(), "100")
	for _, o := range []Overview{oa, ob} {
		if it := itemByID(o, loan.ID); it == nil || it.Paid != 3 || it.Behind != 0 {
			t.Errorf("loan %+v", it)
		}
	}
	want := []string{"-300.00", "0.00", "100.00"}
	check := func(order string) {
		t.Helper()
		for _, s := range []scope.Scope{a, b} {
			if got := historyNets(f.overview(t, s, ViewHousehold)); len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
				t.Errorf("%s: household history of %s = %v, want %v", order, s.UserID, got, want)
			}
		}
	}
	f.snapshot(t, a)
	f.snapshot(t, b)
	check("A then B")
	f.clock.Advance(time.Minute)
	f.snapshot(t, a)
	check("B then A")
}

// A household debt must be carried by a household account to count as covered; otherwise it would
// be counted nowhere in the household view.
func TestCoveringAccountVisibility(t *testing.T) {
	f := newFixture(t, today)
	ctx := context.Background()
	joint, _, privB := household(f)
	a, b := f.hh.A, f.hh.B
	klarna := f.fin.add(finport.AccountBalance{OwnerID: a.UserID, Name: "Klarna", Kind: "bnpl", Currency: "EUR", Balance: mp("-900.00"),
		BalanceAt: balAt("2026-11-20")})
	sofa := Liability{Kind: LiabilityInstallment, Name: "Sofa", Creditor: "Klarna", Principal: m("900"), AnnualRate: mp("0"),
		Installments: 3, FirstDue: d("2026-12-01"), Shared: true, AccountID: &klarna.ID}
	if _, err := f.svc.CreateLiability(ctx, a, sofa); !errors.Is(err, ErrInvalid) {
		t.Fatalf("household debt on a private account: %v", err)
	}
	sofa.AccountID = nil
	created, err := f.svc.CreateLiability(ctx, a, sofa)
	if err != nil {
		t.Fatal(err)
	}
	created.AccountID = &privB.ID
	if _, err := f.svc.UpdateLiability(ctx, b, created.ID, created); !errors.Is(err, ErrInvalid) {
		t.Errorf("spouse links the joint debt to a private account: %v", err)
	}
	created.AccountID = &joint.ID
	if _, err := f.svc.UpdateLiability(ctx, b, created.ID, created); err != nil {
		t.Errorf("joint debt on the joint account: %v", err)
	}
	if _, err := f.svc.CreateLiability(ctx, a, Liability{Kind: LiabilityInstallment, Name: "TV", Principal: m("300"), AnnualRate: mp("0"),
		Installments: 3, FirstDue: d("2026-12-01"), AccountID: &klarna.ID}); err != nil {
		t.Errorf("private debt on the own Klarna account: %v", err)
	}
	if _, err := f.svc.CreateLiability(ctx, b, Liability{Kind: LiabilityInstallment, Name: "X", Principal: m("300"), AnnualRate: mp("0"),
		Installments: 3, FirstDue: d("2026-12-01"), AccountID: &klarna.ID}); !errors.Is(err, ErrInvalid) {
		t.Errorf("debt on the spouse's account: %v", err)
	}
	if err := f.svc.DeleteLiability(ctx, a, created.ID); err != nil {
		t.Fatal(err)
	}

	// A row saved before the check (or a joint account made private later) is counted, not covered.
	err = f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		sofa.AccountID = &klarna.ID
		_, err := insertLiability(ctx, tx, a, sofa)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	// TV is covered by A's Klarna (private, not opted in): not in the household view either way.
	eq(t, "A household", f.overview(t, a, ViewHousehold).Totals.Net(), "100")
	eq(t, "B household", f.overview(t, b, ViewHousehold).Totals.Net(), "100")
}

// A private debt counted in the household view stays counted there while its covering private
// account is not opted in.
func TestCoveredOptInDebt(t *testing.T) {
	f := newFixture(t, today)
	ctx := context.Background()
	household(f)
	a := f.hh.A
	klarna := f.fin.add(finport.AccountBalance{OwnerID: a.UserID, Name: "Klarna", Kind: "bnpl", Currency: "EUR", Balance: mp("-300.00"),
		BalanceAt: balAt("2026-11-20")})
	if _, err := f.svc.CreateLiability(ctx, a, Liability{Kind: LiabilityInstallment, Name: "TV", Principal: m("300"), AnnualRate: mp("0"),
		Installments: 3, FirstDue: d("2026-12-01"), AccountID: &klarna.ID, IncludeHousehold: true}); err != nil {
		t.Fatal(err)
	}
	eq(t, "household, account not opted in", f.overview(t, a, ViewHousehold).Totals.Net(), "700")
	if err := f.svc.SetOptIn(ctx, a, ItemKey{ItemBank, klarna.ID}, true); err != nil {
		t.Fatal(err)
	}
	eq(t, "household, account opted in", f.overview(t, a, ViewHousehold).Totals.Net(), "700")
	// The own view counts the account, never both.
	eq(t, "A mine", f.overview(t, a, ViewMine).Totals.Net(), "700")
}

// A savings term follows its account: a joint account made private takes its term and to-do out
// of the spouse's sight, and the daily run does not bring the household to-do back.
func TestTermFollowsAccountVisibility(t *testing.T) {
	f := newFixture(t, today)
	ctx := context.Background()
	household(f)
	a, b := f.hh.A, f.hh.B
	fg := f.fin.add(finport.AccountBalance{OwnerID: a.UserID, Name: "Festgeld", Kind: "savings", Shared: true, Currency: "EUR",
		Balance: mp("10000"), BalanceAt: balAt("2026-11-20")})
	if _, err := f.svc.SaveTerm(ctx, a, SavingsTerm{AccountID: fg.ID, Rate: m("3.10"), MaturesOn: dp("2027-06-30")}); err != nil {
		t.Fatal(err)
	}
	hhKey := "networth.matures:" + fg.ID.String() + ":2027-06-30:household"
	privKey := "networth.matures:" + fg.ID.String() + ":2027-06-30"
	if task, ok, _ := f.tasks.get(a, hhKey); !ok || task.Visibility != scope.Household {
		t.Fatalf("household to-do %+v", task)
	}
	if len(f.overview(t, b, ViewHousehold).Terms) != 1 {
		t.Fatal("B does not see the joint term")
	}
	f.fin.mu.Lock()
	for i := range f.fin.accounts {
		if f.fin.accounts[i].ID == fg.ID {
			f.fin.accounts[i].Shared = false
		}
	}
	f.fin.mu.Unlock()
	// At once, before any run: the spouse no longer sees the term.
	if n := len(f.overview(t, b, ViewHousehold).Terms) + len(f.overview(t, b, ViewMine).Terms); n != 0 {
		t.Errorf("B sees %d terms of a private account", n)
	}
	if ts := f.overview(t, a, ViewHousehold).Terms; len(ts) != 0 {
		t.Errorf("A's household view lists a private term: %+v", ts)
	}
	if ts := f.overview(t, a, ViewMine).Terms; len(ts) != 1 || ts[0].Shared {
		t.Errorf("A's own terms %+v", ts)
	}
	f.jobs.reset()
	if _, err := f.svc.Snapshot(ctx, a, false); err != nil {
		t.Fatal(err)
	}
	if _, _, closed := f.tasks.get(a, hhKey); !closed {
		t.Error("the household to-do stays open")
	}
	if task, ok, closed := f.tasks.get(a, privKey); !ok || closed || task.Visibility != scope.Private {
		t.Errorf("private to-do %+v ok=%v closed=%v", task, ok, closed)
	}
	// The stored row is private now: B's scope no longer reads it.
	err := f.db.InScope(ctx, b, func(tx pgx.Tx) error {
		ts, err := listTerms(ctx, tx)
		if len(ts) != 0 {
			t.Errorf("B reads %d terms", len(ts))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if run, err := f.svc.Snapshot(ctx, a, false); err != nil || run.Tasks != 0 {
		t.Errorf("second run %+v %v", run, err)
	}
	if _, _, closed := f.tasks.get(a, hhKey); !closed {
		t.Error("the daily run reopened the household to-do")
	}
	if ds, err := f.svc.SavingsDates(ctx, b, d("2027-01-01"), d("2027-12-31")); err != nil || len(ds) != 0 {
		t.Errorf("port dates for B %+v %v", ds, err)
	}
}

// A private, not opted-in item with an estimated value never marks the household chart.
func TestHouseholdEstimatedIgnoresPrivate(t *testing.T) {
	f := newFixture(t, today)
	household(f)
	a, b := f.hh.A, f.hh.B
	f.vals.accounts = []investport.Valuation{{AccountID: uuid.New(), OwnerID: a.UserID, Visibility: scope.Private, Broker: "TR",
		Securities: m("100"), PriceMissing: true}}
	f.snapshot(t, a)
	f.snapshot(t, b)
	for _, s := range []scope.Scope{a, b} {
		o := f.overview(t, s, ViewHousehold)
		if o.Estimated {
			t.Errorf("household view of %s estimated", s.UserID)
		}
		for _, h := range o.History {
			if h.Estimated {
				t.Errorf("household month %s estimated for %s", h.Month.Format(time.DateOnly), s.UserID)
			}
		}
	}
	if o := f.overview(t, a, ViewMine); !o.Estimated || !o.History[0].Estimated {
		t.Errorf("A's own view not estimated: %+v", o.History)
	}
}

// A loan older than the booking history: the instalments due before it count as paid, so neither
// the balance nor the overdue count is inflated.
func TestLoanOlderThanHistory(t *testing.T) {
	f := newFixture(t, today)
	ctx := context.Background()
	_, privA, _ := household(f)
	a := f.hh.A
	loan, err := f.svc.CreateLiability(ctx, a, Liability{Kind: LiabilityLoan, Name: "Ratenkredit", MatchText: "ratenkredit",
		Principal: m("6000"), AnnualRate: mp("0"), Installments: 60, FirstDue: d("2024-12-01")})
	if err != nil {
		t.Fatal(err)
	}
	for _, on := range []string{"2026-08-01", "2026-09-01", "2026-10-01", "2026-11-02"} {
		f.fin.bookings = append(f.fin.bookings, finport.Booking{ID: uuid.New(), AccountID: privA.ID, BookingDate: d(on),
			Amount: m("-100.00"), Name: "Bank", Purpose: "Ratenkredit"})
	}
	o := f.overview(t, a, ViewMine)
	it := itemByID(o, loan.ID)
	// 21 instalments due Dec 2024 – Aug 2026 before the history (1 Sep 2026), 3 matched since.
	if it == nil || it.Paid != 24 || it.Behind != 0 || !it.Value.Equal(m("-3600")) {
		t.Fatalf("loan %+v", it)
	}
	det, err := f.svc.Schedule(ctx, a, loan.ID)
	if err != nil {
		t.Fatal(err)
	}
	if det.Payments.Before != 21 || det.Plan.Rows[20].PaidOn != nil || det.Plan.Rows[21].PaidOn == nil ||
		!det.Plan.Rows[21].PaidOn.Equal(d("2026-09-01")) || det.Plan.Rows[24].PaidOn != nil {
		t.Errorf("schedule payments %+v", det.Payments)
	}
	f.snapshot(t, a)
	// September's end: 22 paid (21 before + 1 matched).
	if h := f.overview(t, a, ViewMine).History; len(h) != 3 || !h[0].Liabilities.Equal(m("3800")) {
		t.Errorf("history %+v", h)
	}
}

// A bank sync does not rebuild the history, and a run that changes nothing leaves the household
// rows (their timestamps included) alone.
func TestSyncDoesNotTouchHouseholdRows(t *testing.T) {
	f := newFixture(t, today)
	ctx := context.Background()
	household(f)
	a, b := f.hh.A, f.hh.B
	h := f.mod.EventHandler().(*EventHandler)
	ev := eventOf("finance.account_updated", b, scope.Private)
	ev.Origin = "ingest"
	if err := h.HandleEvent(ctx, ev); err != nil || len(f.jobs.snapshots()) != 0 {
		t.Fatalf("a sync queued %+v %v", f.jobs.snapshots(), err)
	}
	f.snapshot(t, b)
	before := householdRows(t, f, a)
	f.clock.Advance(time.Minute)
	f.fin.add(finport.AccountBalance{OwnerID: b.UserID, Name: "B Neu", Currency: "EUR", Balance: mp("50.00"), BalanceAt: balAt("2026-11-20")})
	f.snapshot(t, b)
	after := householdRows(t, f, a)
	if len(after) != len(before) {
		t.Fatalf("rows %d → %d", len(before), len(after))
	}
	for i := range after {
		if !after[i].ComputedAt.Equal(before[i].ComputedAt) {
			t.Errorf("B's private account rewrote household row %s", after[i].Month.Format(time.DateOnly))
		}
	}
}
