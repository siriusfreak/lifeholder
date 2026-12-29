package tasks

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	fport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// newClockFixture is newFixture with a clock the test moves.
func newClockFixture(t *testing.T, now time.Time) (*fixture, *clock.Fake) {
	t.Helper()
	d := dbtest.New(t)
	cat, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	c := clock.NewFake(now)
	return &fixture{db: d, hh: d.SeedHousehold(t), svc: NewService(d, events.NewOutbox(cat, &nopInserter{}, c), c, discard)}, c
}

// seriesTasks lists every task of t's series visible to s, by due day.
func seriesTasks(t *testing.T, f *fixture, s scope.Scope, series uuid.UUID) []Task {
	t.Helper()
	var out []Task
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		rows, err := tx.Query(context.Background(), `SELECT `+taskColumns+` FROM tasks WHERE series_id = $1 ORDER BY due_on, created_at`, series)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Task, error) { return scanTask(r) })
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func openOf(ts []Task) []Task {
	var out []Task
	for _, t := range ts {
		if t.Status == StatusOpen {
			out = append(out, t)
		}
	}
	return out
}

func ptr[T any](v T) *T { return &v }

func TestIntervalCanonical(t *testing.T) {
	for _, tc := range []struct {
		n    int
		u    Unit
		want Recurrence
	}{{1, UnitMonth, RecurMonthly}, {3, UnitMonth, RecurQuarterly}, {12, UnitMonth, RecurYearly}, {1, UnitYear, RecurYearly},
		{2, UnitWeek, RecurCustom}, {10, UnitDay, RecurCustom}, {2, UnitYear, RecurCustom}} {
		r, every, unit, err := Interval(tc.n, tc.u)
		if err != nil || r != tc.want || (r == RecurCustom) != (every == tc.n && unit == tc.u) {
			t.Errorf("Interval(%d, %s) = %s %d %s %v", tc.n, tc.u, r, every, unit, err)
		}
	}
	for _, bad := range []struct {
		n int
		u Unit
	}{{0, UnitDay}, {1000, UnitDay}, {1, "fortnight"}} {
		if _, _, _, err := Interval(bad.n, bad.u); !errors.Is(err, ErrInvalid) {
			t.Errorf("Interval(%d, %s): %v", bad.n, bad.u, err)
		}
	}
	if err := (Patch{RecurUnit: ptr(UnitDay)}).validate(); !errors.Is(err, ErrInvalid) {
		t.Errorf("unit without every: %v", err)
	}
	if err := (Patch{Recurrence: ptr(RecurCustom)}).validate(); !errors.Is(err, ErrInvalid) {
		t.Errorf("custom without interval: %v", err)
	}
	if err := (Patch{Skip: true, Status: ptr(StatusDone)}).validate(); !errors.Is(err, ErrInvalid) {
		t.Errorf("skip with status: %v", err)
	}
	// §188 BGB: every month from the 31st keeps the month's last day and comes back to the 31st.
	jan31 := *day("2027-01-31")
	if got := addPeriods(defaultLaw.rules, jan31, 1, 1, UnitMonth); got.Format(time.DateOnly) != "2027-02-28" {
		t.Errorf("31 Jan + 1 month = %s", got)
	}
	if got := addPeriods(defaultLaw.rules, jan31, 2, 1, UnitMonth); got.Format(time.DateOnly) != "2027-03-31" {
		t.Errorf("31 Jan + 2 months = %s", got)
	}
	if got := addPeriods(defaultLaw.rules, *day("2028-02-29"), 1, 1, UnitYear); got.Format(time.DateOnly) != "2029-02-28" {
		t.Errorf("29 Feb + 1 year = %s", got)
	}
}

// TestMonthlyMakesExactlyOneNext: completing a monthly task creates exactly one next occurrence,
// also after done → reopen → done.
func TestMonthlyMakesExactlyOneNext(t *testing.T) {
	f, _ := newClockFixture(t, t0)
	ctx := context.Background()
	a := f.hh.A
	first, _, err := f.svc.Create(ctx, a, NewTask{Title: "Miete prüfen", Due: day("2026-11-30"), Origin: OriginUser,
		RecurEvery: 1, RecurUnit: UnitMonth})
	if err != nil || first.Recurrence != RecurMonthly || first.RecurEvery != 0 {
		t.Fatalf("create: %+v %v", first, err)
	}
	for _, st := range []Status{StatusDone, StatusOpen, StatusDone} {
		if _, err := f.svc.Update(ctx, a, first.ID, Patch{Status: ptr(st)}); err != nil {
			t.Fatal(err)
		}
	}
	all := seriesTasks(t, f, a, first.ID)
	open := openOf(all)
	if len(all) != 2 || len(open) != 1 || open[0].Due.Format(time.DateOnly) != "2026-12-30" {
		t.Fatalf("series = %+v", all)
	}
	if all[0].CompletedBy != a.UserID {
		t.Errorf("completed_by = %s", all[0].CompletedBy)
	}
}

func TestEveryNDaysAndWeeksFromDue(t *testing.T) {
	f, _ := newClockFixture(t, t0)
	ctx := context.Background()
	a := f.hh.A
	ten, _, err := f.svc.Create(ctx, a, NewTask{Title: "Pflanzen düngen", Due: day("2026-11-20"), Origin: OriginUser,
		RecurEvery: 10, RecurUnit: UnitDay})
	if err != nil || ten.Recurrence != RecurCustom || ten.RecurEvery != 10 || ten.RecurUnit != UnitDay || ten.RecurFrom != FromDue {
		t.Fatalf("create: %+v %v", ten, err)
	}
	if _, err := f.svc.Update(ctx, a, ten.ID, Patch{Status: ptr(StatusDone)}); err != nil {
		t.Fatal(err)
	}
	open := openOf(seriesTasks(t, f, a, ten.ID))
	if len(open) != 1 || open[0].Due.Format(time.DateOnly) != "2026-11-30" || open[0].RecurEvery != 10 || open[0].RecurUnit != UnitDay {
		t.Fatalf("next = %+v", open)
	}
	// Switching an existing task to every 2 weeks (patch) counts from its anchor.
	got, err := f.svc.Update(ctx, a, open[0].ID, Patch{RecurEvery: ptr(2), RecurUnit: ptr(UnitWeek)})
	if err != nil || got.Recurrence != RecurCustom || got.RecurEvery != 2 || got.RecurUnit != UnitWeek {
		t.Fatalf("patch: %+v %v", got, err)
	}
	if _, err := f.svc.Update(ctx, a, got.ID, Patch{Status: ptr(StatusDone)}); err != nil {
		t.Fatal(err)
	}
	open = openOf(seriesTasks(t, f, a, ten.ID))
	if len(open) != 1 || open[0].Due.Format(time.DateOnly) != "2026-12-04" {
		t.Fatalf("2 weeks from the anchor 20 Nov after 30 Nov = %+v", open)
	}
	// Back to a preset clears the interval.
	got, err = f.svc.Update(ctx, a, open[0].ID, Patch{Recurrence: ptr(RecurQuarterly)})
	if err != nil || got.Recurrence != RecurQuarterly || got.RecurEvery != 0 || got.RecurUnit != "" {
		t.Fatalf("preset: %+v %v", got, err)
	}
	// And off.
	got, err = f.svc.Update(ctx, a, got.ID, Patch{Recurrence: ptr(RecurNone)})
	if err != nil || got.Recurrence != RecurNone || got.SeriesID != uuid.Nil {
		t.Fatalf("off: %+v %v", got, err)
	}
}

func TestFromCompletion(t *testing.T) {
	f, c := newClockFixture(t, t0) // 2026-11-20
	ctx := context.Background()
	a := f.hh.A
	desc, _, err := f.svc.Create(ctx, a, NewTask{Title: "Entkalken", Due: day("2026-11-01"), Origin: OriginUser,
		Visibility: scope.Household, RecurEvery: 2, RecurUnit: UnitWeek, RecurFrom: FromCompletion})
	if err != nil || desc.RecurFrom != FromCompletion {
		t.Fatalf("create: %+v %v", desc, err)
	}
	if _, err := f.svc.Update(ctx, f.hh.B, desc.ID, Patch{Status: ptr(StatusDone)}); err != nil {
		t.Fatal(err)
	}
	// Reopened and done again two days later: still one next occurrence.
	c.Advance(48 * time.Hour)
	if _, err := f.svc.Update(ctx, a, desc.ID, Patch{Status: ptr(StatusOpen)}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Update(ctx, a, desc.ID, Patch{Status: ptr(StatusDone)}); err != nil {
		t.Fatal(err)
	}
	all := seriesTasks(t, f, a, desc.ID)
	open := openOf(all)
	if len(open) != 1 || open[0].Due.Format(time.DateOnly) != "2026-12-04" || open[0].RecurFrom != FromCompletion {
		t.Fatalf("two weeks after it was done (20 Nov) = %+v", all)
	}
	// B finished it first: «who did what» still says A (the latest completion).
	if all[0].CompletedBy != a.UserID {
		t.Errorf("completed_by = %s", all[0].CompletedBy)
	}
}

// TestRotationSwapSkip: an alternating chore goes to the other member each time; a swap hands one
// occurrence over and the rotation goes on from whoever has it; a skip keeps the turn.
func TestRotationSwapSkip(t *testing.T) {
	f, _ := newClockFixture(t, t0)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	chore, _, err := f.svc.Create(ctx, a, NewTask{Title: "Bad putzen", Due: day("2026-11-21"), Origin: OriginUser,
		Visibility: scope.Household, RecurEvery: 1, RecurUnit: UnitWeek, Assign: AssignMe, Rotation: RotationRoundRobin})
	if err != nil || chore.AssigneeID != a.UserID || chore.Rotation != RotationRoundRobin {
		t.Fatalf("create: %+v %v", chore, err)
	}
	next := func(want uuid.UUID, due string) Task {
		t.Helper()
		open := openOf(seriesTasks(t, f, a, chore.ID))
		if len(open) != 1 {
			t.Fatalf("open = %+v", open)
		}
		if open[0].AssigneeID != want || open[0].Due.Format(time.DateOnly) != due || open[0].Rotation != RotationRoundRobin {
			t.Fatalf("next = %s %s, want %s %s", open[0].AssigneeID, open[0].Due.Format(time.DateOnly), want, due)
		}
		return open[0]
	}
	// A does it → B's turn.
	if _, err := f.svc.Update(ctx, a, chore.ID, Patch{Status: ptr(StatusDone)}); err != nil {
		t.Fatal(err)
	}
	n2 := next(b.UserID, "2026-11-28")
	// B swaps it to A; A does it → B's turn again (A owes nothing).
	if got, err := f.svc.Update(ctx, b, n2.ID, Patch{Swap: true}); err != nil || got.AssigneeID != a.UserID {
		t.Fatalf("swap: %+v %v", got, err)
	}
	if _, err := f.svc.Update(ctx, a, n2.ID, Patch{Status: ptr(StatusDone)}); err != nil {
		t.Fatal(err)
	}
	n3 := next(b.UserID, "2026-12-05")
	// B skips → dismissed, still B's turn next week.
	if got, err := f.svc.Update(ctx, b, n3.ID, Patch{Skip: true}); err != nil || got.Status != StatusDismissed {
		t.Fatalf("skip: %+v %v", got, err)
	}
	n4 := next(b.UserID, "2026-12-12")
	if _, err := f.svc.Update(ctx, b, n4.ID, Patch{Status: ptr(StatusDone)}); err != nil {
		t.Fatal(err)
	}
	next(a.UserID, "2026-12-19")

	// «Who did what» in November: A did two, B none; in December B one.
	nov, err := f.svc.Activity(ctx, b, time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	byUser := map[uuid.UUID]MemberActivity{}
	for _, m := range nov.Members {
		byUser[m.UserID] = m
	}
	// All completions happen "now" (20 Nov) in the fake clock.
	if len(nov.Members) != 2 || byUser[a.UserID].Done != 2 || byUser[b.UserID].Done != 1 || len(nov.Items) != 3 {
		t.Errorf("november = %+v", nov)
	}
	if byUser[a.UserID].Assigned != 2 || byUser[b.UserID].Assigned != 0 {
		t.Errorf("assigned in november = %+v", byUser)
	}

	// Skipping a one-off task or a finished one is refused.
	once, _, _ := f.svc.Create(ctx, a, NewTask{Title: "x", Due: day("2026-12-01"), Origin: OriginUser})
	if _, err := f.svc.Update(ctx, a, once.ID, Patch{Skip: true}); !errors.Is(err, ErrInvalid) {
		t.Errorf("skip one-off: %v", err)
	}
}

func TestAssigneeRules(t *testing.T) {
	f, _ := newClockFixture(t, t0)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	if _, _, err := f.svc.Create(ctx, a, NewTask{Title: "x", Origin: OriginUser, Assign: AssignMember}); !errors.Is(err, ErrInvalid) {
		t.Errorf("private task with assignee: %v", err)
	}
	if _, _, err := f.svc.Create(ctx, a, NewTask{Title: "x", Origin: OriginUser, Visibility: scope.Household,
		Rotation: RotationRoundRobin}); !errors.Is(err, ErrInvalid) {
		t.Errorf("rotation without assignee: %v", err)
	}
	shared, _, err := f.svc.Create(ctx, a, NewTask{Title: "Müll", Origin: OriginUser, Visibility: scope.Household, Assign: AssignMember})
	if err != nil || shared.AssigneeID != b.UserID {
		t.Fatalf("partner: %+v %v", shared, err)
	}
	// B sees it as theirs ("me" from B's side is B).
	got, err := f.svc.Update(ctx, b, shared.ID, Patch{Assign: ptr(AssignMe), Rotation: ptr(RotationRoundRobin)})
	if err != nil || got.AssigneeID != b.UserID || got.Rotation != RotationRoundRobin {
		t.Fatalf("B assigns self: %+v %v", got, err)
	}
	// Going private drops the assignee and the rotation.
	got, err = f.svc.Update(ctx, a, shared.ID, Patch{Visibility: ptr(scope.Private)})
	if err != nil || got.AssigneeID != uuid.Nil || got.Rotation != RotationNone {
		t.Fatalf("private: %+v %v", got, err)
	}
	if _, err := f.svc.Update(ctx, a, shared.ID, Patch{Assign: ptr(AssignMe)}); !errors.Is(err, ErrInvalid) {
		t.Errorf("assign a private task: %v", err)
	}
	if _, err := f.svc.Update(ctx, a, shared.ID, Patch{Swap: true}); !errors.Is(err, ErrInvalid) {
		t.Errorf("swap unassigned: %v", err)
	}
	// A private done task never shows in «who did what».
	if _, err := f.svc.Update(ctx, a, shared.ID, Patch{Status: ptr(StatusDone)}); err != nil {
		t.Fatal(err)
	}
	act, err := f.svc.Activity(ctx, a, t0)
	if err != nil || len(act.Items) != 0 {
		t.Errorf("activity = %+v %v", act, err)
	}
}

func templateState(t *testing.T, f *fixture, s scope.Scope, key string) TemplateState {
	t.Helper()
	all, err := f.svc.Templates(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range all {
		if st.Key == key {
			return st
		}
	}
	t.Fatalf("no template %s", key)
	return TemplateState{}
}

// TestElsterTemplate: the renewal to-do is due 80 days before the stored expiry, hidden until
// then, private to the member; a new expiry replaces it.
func TestElsterTemplate(t *testing.T) {
	f, c := newClockFixture(t, t0) // 2026-11-20
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	if _, err := f.svc.SetTemplate(ctx, a, TplElsterCert, TemplateChange{Enabled: true}); !errors.Is(err, ErrInvalid) {
		t.Errorf("no expiry: %v", err)
	}
	st, err := f.svc.SetTemplate(ctx, a, TplElsterCert, TemplateChange{Enabled: true, CertExpiresOn: day("2027-03-01")})
	if err != nil || !st.Enabled || st.Next == nil {
		t.Fatalf("enable: %+v %v", st, err)
	}
	task := *st.Next
	if task.Due.Format(time.DateOnly) != "2026-12-11" || task.SnoozedUntil == nil || !task.SnoozedUntil.Equal(*task.Due) ||
		task.Visibility != scope.Private || task.Recurrence != RecurNone || task.Title != "Продлить сертификат ELSTER (действует до 01.03.2027)" {
		t.Fatalf("elster task = %+v", task)
	}
	// Hidden from the open list until 11 Dec, then it appears.
	if open, _ := f.svc.List(ctx, a, ListFilter{Open: true}); len(open) != 0 {
		t.Errorf("visible before the day: %+v", open)
	}
	c.Set(time.Date(2026, 12, 11, 8, 0, 0, 0, time.UTC))
	if open, _ := f.svc.List(ctx, a, ListFilter{Open: true}); len(open) != 1 || open[0].ID != task.ID {
		t.Errorf("not visible on the day: %+v", open)
	}
	// B sees neither the template nor the to-do.
	if st := templateState(t, f, b, TplElsterCert); st.Enabled || st.Next != nil {
		t.Errorf("B sees A's ELSTER: %+v", st)
	}
	if _, err := f.svc.Get(ctx, b, task.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("B reads A's ELSTER to-do: %v", err)
	}
	// Saving the same date again changes nothing; a renewed certificate replaces the to-do.
	if st, err := f.svc.SetTemplate(ctx, a, TplElsterCert, TemplateChange{Enabled: true}); err != nil || st.Next.ID != task.ID {
		t.Fatalf("same date: %+v %v", st, err)
	}
	st, err = f.svc.SetTemplate(ctx, a, TplElsterCert, TemplateChange{Enabled: true, CertExpiresOn: day("2030-03-01")})
	if err != nil || st.Next == nil || st.Next.ID == task.ID || st.Next.Due.Format(time.DateOnly) != "2029-12-11" {
		t.Fatalf("renewed: %+v %v", st, err)
	}
	if old, _ := f.svc.Get(ctx, a, task.ID); old.Status != StatusDismissed {
		t.Errorf("old to-do = %s", old.Status)
	}
	if _, err := f.svc.SetTemplate(ctx, a, TplSmokeAlarms, TemplateChange{Enabled: true, CertExpiresOn: day("2030-03-01")}); !errors.Is(err, ErrInvalid) {
		t.Errorf("expiry on another template: %v", err)
	}
	if _, err := f.svc.SetTemplate(ctx, a, "nope", TemplateChange{Enabled: true}); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown: %v", err)
	}
}

func TestHouseholdAndPrivateTemplates(t *testing.T) {
	f, _ := newClockFixture(t, t0)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	st, err := f.svc.SetTemplate(ctx, a, TplDescaling, TemplateChange{Enabled: true})
	if err != nil || st.Next == nil || st.Next.Visibility != scope.Household || st.Next.Recurrence != RecurQuarterly ||
		st.Next.RecurFrom != FromCompletion || st.Next.Due.Format(time.DateOnly) != "2026-11-27" {
		t.Fatalf("descaling: %+v %v", st, err)
	}
	// B sees it switched on by A; switching it on again makes no second series.
	bst := templateState(t, f, b, TplDescaling)
	if !bst.Enabled || bst.EnabledByMe || bst.Next == nil || bst.Next.ID != st.Next.ID {
		t.Fatalf("B view: %+v", bst)
	}
	if again, err := f.svc.SetTemplate(ctx, b, TplDescaling, TemplateChange{Enabled: true}); err != nil || again.Next.ID != st.Next.ID {
		t.Fatalf("B enables again: %+v %v", again, err)
	}
	// B switches it off: the open to-do is dismissed for both.
	if off, err := f.svc.SetTemplate(ctx, b, TplDescaling, TemplateChange{Enabled: false}); err != nil || off.Enabled || off.Next != nil {
		t.Fatalf("off: %+v %v", off, err)
	}
	if got, _ := f.svc.Get(ctx, a, st.Next.ID); got.Status != StatusDismissed {
		t.Errorf("after off: %s", got.Status)
	}
	// On again with a chosen day: a fresh series.
	on, err := f.svc.SetTemplate(ctx, a, TplDescaling, TemplateChange{Enabled: true, FirstDue: day("2027-01-10")})
	if err != nil || on.Next == nil || on.Next.ID == st.Next.ID || on.Next.Due.Format(time.DateOnly) != "2027-01-10" {
		t.Fatalf("on again: %+v %v", on, err)
	}
	// Private yearly checks: one per member, each private.
	sa, err := f.svc.SetTemplate(ctx, a, TplSchufa, TemplateChange{Enabled: true})
	if err != nil || sa.Next.Visibility != scope.Private || sa.Next.Recurrence != RecurYearly {
		t.Fatalf("schufa A: %+v %v", sa, err)
	}
	sb, err := f.svc.SetTemplate(ctx, b, TplSchufa, TemplateChange{Enabled: true})
	if err != nil || sb.Next.ID == sa.Next.ID || sb.Next.OwnerID != b.UserID {
		t.Fatalf("schufa B: %+v %v", sb, err)
	}
	if _, err := f.svc.Get(ctx, b, sa.Next.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("B sees A's Schufa to-do: %v", err)
	}
	// Dental: 1 October has passed on 20 Nov, so this year's check is due in a week.
	dent, err := f.svc.SetTemplate(ctx, a, TplDentalBonusheft, TemplateChange{Enabled: true})
	if err != nil || dent.Next.Due.Format(time.DateOnly) != "2026-11-27" {
		t.Fatalf("dental: %+v %v", dent, err)
	}
	if got := dentalDue(*day("2027-03-01")).Format(time.DateOnly); got != "2027-10-01" {
		t.Errorf("dental in March = %s", got)
	}
	if got := nextOn(time.March, 15)(*day("2026-11-20")).Format(time.DateOnly); got != "2027-03-15" {
		t.Errorf("bike = %s", got)
	}
}

func TestTaskTemplatesIsolation(t *testing.T) {
	d := dbtest.New(t)
	dbtest.AssertIsolation(t, d,
		func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			var id uuid.UUID
			err := tx.QueryRow(ctx, `INSERT INTO task_templates (owner_id, household_id, visibility, template_key)
				VALUES ($1, $2, $3, $4) RETURNING id`, s.UserID, s.HouseholdID, string(v), "k"+uuid.NewString()[:8]).Scan(&id)
			return id, err
		},
		func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
			var n int
			err := tx.QueryRow(ctx, `SELECT count(*) FROM task_templates WHERE id = $1`, id).Scan(&n)
			return n == 1, err
		})
}

type fakeBookings struct {
	items []fport.Booking
	calls int
}

func (f *fakeBookings) Bookings(_ context.Context, _ scope.Scope, fl fport.BookingFilter) ([]fport.Booking, error) {
	f.calls++
	return f.items, nil
}

func rf(shared bool, account uuid.UUID, date, purpose string) fport.Booking {
	return fport.Booking{ID: uuid.New(), AccountID: account, Shared: shared, BookingDate: *day(date),
		Amount: decimal.RequireFromString("-55.08"), Name: "Rundfunk ARD, ZDF, DRadio", Purpose: purpose}
}

func TestAnalyzeRundfunk(t *testing.T) {
	since := *day("2025-11-01")
	acc1, acc2, priv := uuid.New(), uuid.New(), uuid.New()
	one := []fport.Booking{
		rf(true, acc1, "2026-01-15", "Beitragsnummer 123 456 789 Rundfunkbeitrag 01.2026-03.2026"),
		rf(true, acc1, "2026-04-15", "Beitragsnummer 123 456 789 Rundfunkbeitrag 04.2026-06.2026"),
		// The other member's private account is never looked at.
		rf(false, priv, "2026-01-16", "Beitragsnr. 987654321"),
		// Not Rundfunk, and a refund.
		{AccountID: acc1, Shared: true, BookingDate: *day("2026-02-01"), Amount: decimal.RequireFromString("-10"), Name: "REWE"},
		{AccountID: acc1, Shared: true, BookingDate: *day("2026-02-01"), Amount: decimal.RequireFromString("55.08"), Name: "Beitragsservice"},
	}
	f := analyzeRundfunk(one, since)
	if f.Double || f.Debits != 2 || f.Accounts != 1 || len(f.Numbers) != 1 || f.Numbers[0] != "123456789" {
		t.Errorf("one payer = %+v", f)
	}
	two := append(one, rf(true, acc2, "2026-04-20", "ARD ZDF Deutschlandradio Beitragsservice"))
	if f := analyzeRundfunk(two, since); !f.Double || f.Accounts != 2 {
		t.Errorf("two accounts in one quarter = %+v", f)
	}
	nums := append(one, rf(true, acc1, "2026-07-15", "BNR 111222333"))
	if f := analyzeRundfunk(nums, since); !f.Double || len(f.Numbers) != 2 {
		t.Errorf("two numbers = %+v", f)
	}
	// A move to another account months later is not a double payment.
	moved := append(one, rf(true, acc2, "2026-10-15", "Rundfunkbeitrag"))
	if f := analyzeRundfunk(moved, since); f.Double {
		t.Errorf("moved account = %+v", f)
	}
}

func TestCheckRundfunkMakesOneHouseholdTask(t *testing.T) {
	f, _ := newClockFixture(t, t0)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	acc1, acc2 := uuid.New(), uuid.New()
	fb := &fakeBookings{items: []fport.Booking{rf(true, acc1, "2026-10-15", "Beitragsnummer 123456789"),
		rf(true, acc2, "2026-10-16", "Beitragsnummer 999888777")}}
	// Off: no check, no read.
	if _, created, err := f.svc.CheckRundfunk(ctx, a); err != nil || created {
		t.Fatalf("unwired: %v %v", created, err)
	}
	f.svc.bookings = fb
	if _, created, err := f.svc.CheckRundfunk(ctx, a); err != nil || created || fb.calls != 0 {
		t.Fatalf("template off: %v %v %d", created, err, fb.calls)
	}
	if _, err := f.svc.SetTemplate(ctx, a, TplRundfunkCheck, TemplateChange{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	finding, created, err := f.svc.CheckRundfunk(ctx, a)
	if err != nil || !created || !finding.Double {
		t.Fatalf("check: %+v %v %v", finding, created, err)
	}
	// B's check (or a second run) makes no second one.
	if _, created, err := f.svc.CheckRundfunk(ctx, b); err != nil || created {
		t.Fatalf("second: %v %v", created, err)
	}
	open, _ := f.svc.List(ctx, b, ListFilter{Open: true, Scope: ListHousehold})
	var flagged []Task
	for _, t := range open {
		if t.DedupeKey == "tpl.rundfunk_double:2026" {
			flagged = append(flagged, t)
		}
	}
	if len(flagged) != 1 || flagged[0].Priority != PriorityHigh || flagged[0].Visibility != scope.Household {
		t.Fatalf("flagged = %+v", flagged)
	}
	st := templateState(t, f, b, TplRundfunkCheck)
	if st.Rundfunk == nil || !st.Rundfunk.Double || st.Rundfunk.Debits != 2 {
		t.Errorf("template finding = %+v", st.Rundfunk)
	}
}

// TestDocumentGoingPrivateDropsAssignee: an assigned shared document to-do follows its document
// private (the assignee goes, tasks_assignee_check holds).
func TestDocumentGoingPrivateDropsAssignee(t *testing.T) {
	f, _ := newClockFixture(t, t0)
	ctx := context.Background()
	a := f.hh.A
	doc := uuid.New()
	task, _, err := f.svc.Create(ctx, a, NewTask{Title: "Einspruch", Due: day("2026-12-20"), SourceKind: SourceDocument,
		SourceID: doc, DedupeKey: "doc.appeal:" + doc.String(), Visibility: scope.Household, Origin: OriginModule,
		Assign: AssignMember})
	if err != nil || task.AssigneeID != f.hh.B.UserID {
		t.Fatalf("create: %+v %v", task, err)
	}
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		return DocumentDerived{}.SetSubjectVisibility(ctx, tx, SourceDocument, doc, scope.Private)
	}); err != nil {
		t.Fatal(err)
	}
	got, err := f.svc.Get(ctx, a, task.ID)
	if err != nil || got.Visibility != scope.Private || got.AssigneeID != uuid.Nil {
		t.Fatalf("after private: %+v %v", got, err)
	}
}

// Regression: the other member skipping a shared document to-do would end its series (the
// owner's sync carries on done occurrences only), so only the owner may skip it.
func TestSpouseCannotSkipDocumentTask(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	docs := &fakeDocs{docs: map[uuid.UUID][]DeadlineDocument{}}
	f.svc.documents = docs
	docs.set(a.UserID, DeadlineDocument{ID: uuid.New(), Visibility: scope.Household, DocType: "letter", Title: "Jobcenter",
		Deadline: day("2026-12-15"), ActionRequired: "Monatlich Nachweis einreichen", CreatedAt: t0})
	syncAt(t, f, a, "2026-11-20")
	first := taskByKey(t, f, a, keyDocDeadline)
	if _, err := f.svc.Update(ctx, b, first.ID, Patch{Skip: true}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("spouse skip: %v", err)
	}
	if got, _ := f.svc.Get(ctx, a, first.ID); got.Status != StatusOpen {
		t.Fatalf("after refused skip: %s", got.Status)
	}
	// The owner may skip: the next occurrence is made at once.
	if _, err := f.svc.Update(ctx, a, first.ID, Patch{Skip: true}); err != nil {
		t.Fatal(err)
	}
	open := 0
	for _, x := range docTasks(t, f, a) {
		if x.Status == StatusOpen {
			open++
			if x.Due.Format(time.DateOnly) != "2027-01-15" {
				t.Errorf("next = %+v", x)
			}
		}
	}
	if open != 1 {
		t.Fatalf("open after owner skip = %d", open)
	}
}

// Regression: a household template's to-do cannot be made private (the other member would see
// the template on with nothing open, and switching it on again made a second to-do).
func TestHouseholdTemplateTaskStaysShared(t *testing.T) {
	f, _ := newClockFixture(t, t0)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	st, err := f.svc.SetTemplate(ctx, a, TplSmokeAlarms, TemplateChange{Enabled: true})
	if err != nil || st.Next == nil {
		t.Fatalf("on: %+v %v", st, err)
	}
	if _, err := f.svc.Update(ctx, a, st.Next.ID, Patch{Visibility: ptr(scope.Private)}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("make private: %v", err)
	}
	if again, err := f.svc.SetTemplate(ctx, b, TplSmokeAlarms, TemplateChange{Enabled: true}); err != nil || again.Next == nil || again.Next.ID != st.Next.ID {
		t.Fatalf("B enables again: %+v %v", again, err)
	}
	// A private template's to-do is the member's own and may stay private (no change).
	sa, err := f.svc.SetTemplate(ctx, a, TplSchufa, TemplateChange{Enabled: true})
	if err != nil || sa.Next == nil {
		t.Fatalf("schufa: %+v %v", sa, err)
	}
	if _, err := f.svc.Update(ctx, a, sa.Next.ID, Patch{Title: ptr("SCHUFA")}); err != nil {
		t.Fatal(err)
	}
}

// TestDismissRecordsWhoClosedIt: a person's dismissal records them (notify counts only the
// member's own dismissals towards a mute suggestion); reopening clears it.
func TestDismissRecordsWhoClosedIt(t *testing.T) {
	f, _ := newClockFixture(t, t0)
	ctx := context.Background()
	a := f.hh.A
	x, _, err := f.svc.Create(ctx, a, NewTask{Title: "Beleg prüfen", Origin: OriginUser})
	if err != nil {
		t.Fatal(err)
	}
	out, err := f.svc.Update(ctx, a, x.ID, Patch{Status: ptr(StatusDismissed)})
	if err != nil || out.CompletedBy != a.UserID {
		t.Fatalf("dismissed by %s %v", out.CompletedBy, err)
	}
	out, err = f.svc.Update(ctx, a, x.ID, Patch{Status: ptr(StatusOpen)})
	if err != nil || out.CompletedBy != uuid.Nil {
		t.Fatalf("reopened by %s %v", out.CompletedBy, err)
	}
}
