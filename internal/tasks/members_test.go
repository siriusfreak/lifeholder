package tasks

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Tasks by member id (ADR 0008 §4) in households of one and three adults; the two-member suites
// (TestRotationSwapSkip, TestAssigneeRules and the rest) are the N = 2 case and stay as they were.

type fixtureN struct {
	db  *dbtest.DB
	hh  dbtest.HouseholdN
	svc *Service
	// order is the household's member order (users.created_at, id): a round robin's default.
	order []scope.Scope
}

func newFixtureN(t *testing.T, adults int) *fixtureN {
	t.Helper()
	d := dbtest.New(t)
	cat, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	c := clock.NewFake(t0)
	f := &fixtureN{db: d, hh: d.SeedHouseholdN(t, adults, 0), svc: NewService(d, events.NewOutbox(cat, &nopInserter{}, c), c, discard)}
	var ids []uuid.UUID
	if err := d.InScope(context.Background(), f.hh.Owner(), func(tx pgx.Tx) error {
		rows, err := tx.Query(context.Background(), `SELECT id FROM users ORDER BY created_at, id`)
		if err != nil {
			return err
		}
		ids, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		i := slices.IndexFunc(f.hh.Adults, func(s scope.Scope) bool { return s.UserID == id })
		f.order = append(f.order, f.hh.Adults[i])
	}
	if len(f.order) != adults {
		t.Fatalf("member order %v", f.order)
	}
	return f
}

// open is the open occurrence of series as s sees it.
func (f *fixtureN) open(t *testing.T, s scope.Scope, series uuid.UUID) Task {
	t.Helper()
	var out []Task
	if err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		rows, err := tx.Query(context.Background(), `SELECT `+taskColumns+` FROM tasks WHERE series_id = $1 AND status = 'open'`, series)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Task, error) { return scanTask(r) })
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(out) != 1 {
		t.Fatalf("open occurrences of %s: %+v", series, out)
	}
	return out[0]
}

// done ticks the open occurrence off as s and returns the next one.
func (f *fixtureN) done(t *testing.T, s scope.Scope, series uuid.UUID) Task {
	t.Helper()
	cur := f.open(t, s, series)
	if _, err := f.svc.Update(context.Background(), s, cur.ID, Patch{Status: ptr(StatusDone)}); err != nil {
		t.Fatal(err)
	}
	return f.open(t, s, series)
}

func chore(assignee uuid.UUID, rotation Rotation, members []uuid.UUID) NewTask {
	return NewTask{Title: "Bad putzen", Due: day("2026-11-21"), Origin: OriginUser, Visibility: scope.Household,
		RecurEvery: 1, RecurUnit: UnitWeek, Assign: AssignMember, AssignMemberID: assignee, Rotation: rotation,
		RotationMembers: members}
}

func TestOneMemberHousehold(t *testing.T) {
	f := newFixtureN(t, 1)
	ctx := context.Background()
	a := f.hh.Owner()
	// A round robin of one: every occurrence stays with the only member.
	c, _, err := f.svc.Create(ctx, a, chore(a.UserID, RotationRoundRobin, nil))
	if err != nil || c.AssigneeID != a.UserID {
		t.Fatalf("create: %+v %v", c, err)
	}
	for range 2 {
		if next := f.done(t, a, c.ID); next.AssigneeID != a.UserID || next.Rotation != RotationRoundRobin {
			t.Fatalf("next: %+v", next)
		}
	}
	// Nobody to swap with, nobody else to assign to: invalid, not ambiguous.
	if _, err := f.svc.Update(ctx, a, f.open(t, a, c.ID).ID, Patch{Swap: true}); !errors.Is(err, ErrInvalid) {
		t.Errorf("swap: %v", err)
	}
	_, _, err = f.svc.Create(ctx, a, NewTask{Title: "x", Origin: OriginUser, Visibility: scope.Household, Assign: AssignMember})
	if !errors.Is(err, ErrInvalid) || errors.Is(err, ErrAmbiguousMember) {
		t.Errorf("the other member of one: %v", err)
	}
}

func TestThreeMemberRoundRobin(t *testing.T) {
	f := newFixtureN(t, 3)
	ctx := context.Background()
	m := f.order
	// Every adult in member order: 0 → 1 → 2 → 0, whoever ticks it off.
	c, _, err := f.svc.Create(ctx, m[1], chore(m[0].UserID, RotationRoundRobin, nil))
	if err != nil || c.AssigneeID != m[0].UserID || c.RotationMembers != nil {
		t.Fatalf("create: %+v %v", c, err)
	}
	for i, want := range []int{1, 2, 0, 1} {
		next := f.done(t, m[i%3], c.ID)
		if next.AssigneeID != m[want].UserID || next.RotationMembers != nil {
			t.Fatalf("turn %d: %s, want member %d", i, next.AssigneeID, want)
		}
	}
	// A swap passes it on to the next in turn (1 → 2); the rotation goes on from there.
	cur := f.open(t, m[0], c.ID)
	if got, err := f.svc.Update(ctx, m[0], cur.ID, Patch{Swap: true}); err != nil || got.AssigneeID != m[2].UserID {
		t.Fatalf("swap: %+v %v", got, err)
	}
	if next := f.done(t, m[2], c.ID); next.AssigneeID != m[0].UserID {
		t.Errorf("after the swap: %s", next.AssigneeID)
	}
	// A skip keeps the turn.
	cur = f.open(t, m[0], c.ID)
	if _, err := f.svc.Update(ctx, m[0], cur.ID, Patch{Skip: true}); err != nil {
		t.Fatal(err)
	}
	if next := f.open(t, m[0], c.ID); next.AssigneeID != m[0].UserID {
		t.Errorf("after a skip: %s", next.AssigneeID)
	}
}

func TestThreeMemberTurnOrder(t *testing.T) {
	f := newFixtureN(t, 3)
	ctx := context.Background()
	m := f.order
	// Members 2 and 0 take turns, 1 never; the order is the list's, and it goes with the series.
	order := []uuid.UUID{m[2].UserID, m[0].UserID}
	c, _, err := f.svc.Create(ctx, m[1], chore(m[0].UserID, RotationRoundRobin, order))
	if err != nil || !slices.Equal(c.RotationMembers, order) {
		t.Fatalf("create: %+v %v", c, err)
	}
	for i, want := range []int{2, 0, 2} {
		next := f.done(t, m[0], c.ID)
		if next.AssigneeID != m[want].UserID || !slices.Equal(next.RotationMembers, order) {
			t.Fatalf("turn %d: %s %v, want member %d", i, next.AssigneeID, next.RotationMembers, want)
		}
	}
	cur := f.open(t, m[0], c.ID)
	// Handed to someone outside the list, the next turn is the list's first.
	if _, err := f.svc.Update(ctx, m[0], cur.ID, Patch{AssignMemberID: m[1].UserID}); err != nil {
		t.Fatal(err)
	}
	if next := f.done(t, m[1], c.ID); next.AssigneeID != m[2].UserID {
		t.Errorf("from outside the list: %s", next.AssigneeID)
	}
	// Back to every adult; set again; a rotation switched off drops the list, switched on again it
	// starts from every adult.
	cur = f.open(t, m[0], c.ID)
	got, err := f.svc.Update(ctx, m[0], cur.ID, Patch{ClearRotationMembers: true})
	if err != nil || got.RotationMembers != nil || got.Rotation != RotationRoundRobin {
		t.Fatalf("clear: %+v %v", got, err)
	}
	if got, err = f.svc.Update(ctx, m[0], cur.ID, Patch{RotationMembers: order}); err != nil || !slices.Equal(got.RotationMembers, order) {
		t.Fatalf("set: %+v %v", got, err)
	}
	if got, err = f.svc.Update(ctx, m[0], cur.ID, Patch{Rotation: ptr(RotationNone)}); err != nil || got.RotationMembers != nil {
		t.Fatalf("off: %+v %v", got, err)
	}
	if got, err = f.svc.Update(ctx, m[0], cur.ID, Patch{Rotation: ptr(RotationRoundRobin)}); err != nil || got.RotationMembers != nil {
		t.Fatalf("on again: %+v %v", got, err)
	}
	// A list needs a round robin, and members of the household.
	if _, err := f.svc.Update(ctx, m[0], cur.ID, Patch{Rotation: ptr(RotationNone), RotationMembers: order}); !errors.Is(err, ErrInvalid) {
		t.Errorf("list without a round robin: %v", err)
	}
	stranger := f.db.SeedHouseholdN(t, 1, 0).Owner().UserID
	if _, err := f.svc.Update(ctx, m[0], cur.ID, Patch{RotationMembers: []uuid.UUID{m[0].UserID, stranger}}); !errors.Is(err, ErrInvalid) {
		t.Errorf("a stranger in the list: %v", err)
	}
	if _, err := f.svc.Update(ctx, m[0], cur.ID, Patch{RotationMembers: []uuid.UUID{m[0].UserID, m[0].UserID}}); !errors.Is(err, ErrInvalid) {
		t.Errorf("a member twice: %v", err)
	}
	// Going private drops assignee, rotation and list.
	if got, err = f.svc.Update(ctx, m[1], cur.ID, Patch{RotationMembers: order}); err != nil {
		t.Fatal(err)
	}
	got, err = f.svc.Update(ctx, m[1], cur.ID, Patch{Visibility: ptr(scope.Private)})
	if err != nil || got.AssigneeID != uuid.Nil || got.Rotation != RotationNone || got.RotationMembers != nil {
		t.Fatalf("private: %+v %v", got, err)
	}
}

// The previous release switches a rotation off without knowing rotation_members: the stale list
// means nothing, and a rotation switched on again goes round every adult.
func TestTurnOrderAfterThePreviousRelease(t *testing.T) {
	f := newFixtureN(t, 3)
	ctx := context.Background()
	m := f.order
	c, _, err := f.svc.Create(ctx, m[0], chore(m[0].UserID, RotationRoundRobin, []uuid.UUID{m[0].UserID, m[2].UserID}))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.InScope(ctx, m[0], func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE tasks SET rotation = 'none' WHERE id = $1`, c.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	got, err := f.svc.Get(ctx, m[0], c.ID)
	if err != nil || got.RotationMembers != nil {
		t.Fatalf("read: %+v %v", got, err)
	}
	if got, err = f.svc.Update(ctx, m[0], c.ID, Patch{Rotation: ptr(RotationRoundRobin)}); err != nil || got.RotationMembers != nil {
		t.Fatalf("on again: %+v %v", got, err)
	}
	if next := f.done(t, m[0], c.ID); next.AssigneeID != m[1].UserID {
		t.Errorf("next: %s, want member 1 (every adult)", next.AssigneeID)
	}
}

func TestThreeMemberAssign(t *testing.T) {
	f := newFixtureN(t, 3)
	ctx := context.Background()
	a := f.hh.Owner()
	others := f.hh.Others(a)
	// "The other member" is ambiguous with two others: create, update and the REST alias alike.
	_, _, err := f.svc.Create(ctx, a, NewTask{Title: "x", Origin: OriginUser, Visibility: scope.Household, Assign: AssignMember})
	if !errors.Is(err, ErrAmbiguousMember) || !errors.Is(err, ErrInvalid) {
		t.Fatalf("create: %v", err)
	}
	shared, _, err := f.svc.Create(ctx, a, NewTask{Title: "Müll", Origin: OriginUser, Visibility: scope.Household,
		AssignMemberID: others[1].UserID})
	if err != nil || shared.AssigneeID != others[1].UserID {
		t.Fatalf("by member id: %+v %v", shared, err)
	}
	if _, err := f.svc.Update(ctx, others[0], shared.ID, Patch{Assign: ptr(AssignMember)}); !errors.Is(err, ErrAmbiguousMember) {
		t.Errorf("update: %v", err)
	}
	// Any member by id, the caller too; a member of another household is refused.
	for _, s := range f.hh.Adults {
		if got, err := f.svc.Update(ctx, others[0], shared.ID, Patch{Assign: ptr(AssignMember), AssignMemberID: s.UserID}); err != nil ||
			got.AssigneeID != s.UserID {
			t.Fatalf("assign %s: %+v %v", s.UserID, got, err)
		}
	}
	stranger := f.db.SeedHouseholdN(t, 1, 0).Owner().UserID
	if _, err := f.svc.Update(ctx, a, shared.ID, Patch{AssignMemberID: stranger}); !errors.Is(err, ErrInvalid) {
		t.Errorf("a stranger: %v", err)
	}
	if _, _, err := f.svc.Create(ctx, a, NewTask{Title: "x", Origin: OriginUser, Visibility: scope.Household,
		AssignMemberID: stranger}); !errors.Is(err, ErrInvalid) {
		t.Errorf("create for a stranger: %v", err)
	}
	// A member id goes with "member" only; not with a swap.
	if _, err := f.svc.Update(ctx, a, shared.ID, Patch{Assign: ptr(AssignMe), AssignMemberID: others[0].UserID}); !errors.Is(err, ErrInvalid) {
		t.Errorf("me with a member id: %v", err)
	}
	if _, err := f.svc.Update(ctx, a, shared.ID, Patch{Swap: true, AssignMemberID: others[0].UserID}); !errors.Is(err, ErrInvalid) {
		t.Errorf("swap with a member id: %v", err)
	}
	// «Who did what» lists all three.
	act, err := f.svc.Activity(ctx, a, time.Time{})
	if err != nil || len(act.Members) != 3 {
		t.Errorf("activity: %+v %v", act, err)
	}
}

// With two members the other one is unambiguous: AssignMember without an id and with the other
// member's id are the same (the owner's household, ADR 0008 §4).
func TestTwoMembersOtherIsUnambiguous(t *testing.T) {
	f := newFixtureN(t, 2)
	ctx := context.Background()
	a, b := f.hh.Adults[0], f.hh.Adults[1]
	plain, _, err := f.svc.Create(ctx, a, NewTask{Title: "x", Origin: OriginUser, Visibility: scope.Household, Assign: AssignMember})
	if err != nil || plain.AssigneeID != b.UserID {
		t.Fatalf("the other member: %+v %v", plain, err)
	}
	byID, _, err := f.svc.Create(ctx, a, NewTask{Title: "y", Origin: OriginUser, Visibility: scope.Household, AssignMemberID: b.UserID})
	if err != nil || byID.AssigneeID != b.UserID {
		t.Fatalf("by id: %+v %v", byID, err)
	}
	if got, err := f.svc.Update(ctx, b, byID.ID, Patch{Swap: true}); err != nil || got.AssigneeID != a.UserID {
		t.Fatalf("swap: %+v %v", got, err)
	}
}

// The deprecated Go-only AssignPartner keeps the rule before member ids for in-process callers
// (the demo seed): the first other member in member order, in a household of three too. The REST
// API cannot send it.
func TestDeprecatedAssignPartner(t *testing.T) {
	f := newFixtureN(t, 3)
	ctx := context.Background()
	m := f.order
	for _, by := range []int{0, 1, 2} {
		want := m[0]
		if by == 0 {
			want = m[1]
		}
		got, _, err := f.svc.Create(ctx, m[by], NewTask{Title: "Fahrradkeller", Origin: OriginUser, Visibility: scope.Household,
			Assign: AssignPartner})
		if err != nil || got.AssigneeID != want.UserID {
			t.Fatalf("created by member %d: %+v %v", by, got, err)
		}
		if upd, err := f.svc.Update(ctx, m[by], got.ID, Patch{Assign: ptr(AssignPartner)}); err != nil || upd.AssigneeID != want.UserID {
			t.Fatalf("updated by member %d: %+v %v", by, upd, err)
		}
	}
	if _, _, err := f.svc.Create(ctx, m[0], NewTask{Title: "x", Origin: OriginUser, Visibility: scope.Household,
		Assign: AssignPartner, AssignMemberID: m[2].UserID}); !errors.Is(err, ErrInvalid) {
		t.Errorf("with a member id: %v", err)
	}
	solo := f.db.SeedHouseholdN(t, 1, 0).Owner()
	if _, _, err := f.svc.Create(ctx, solo, NewTask{Title: "x", Origin: OriginUser, Visibility: scope.Household,
		Assign: AssignPartner}); !errors.Is(err, ErrInvalid) || errors.Is(err, ErrAmbiguousMember) {
		t.Errorf("household of one: %v", err)
	}

	uc := &fakeUseCases{task: Task{ID: uuid.New(), OwnerID: me.UserID, Visibility: scope.Household, Title: "x",
		Status: StatusOpen, Origin: OriginUser}}
	h := newHTTP(uc, me)
	do(t, h, "POST", "/api/tasks", `{"title":"x","visibility":"household","assignee":"`+string(AssignPartner)+`"}`)
	if uc.in.Assign == AssignPartner || uc.in.Assign.Valid() {
		t.Errorf("REST create passed %q on", uc.in.Assign)
	}
	do(t, h, "PATCH", "/api/tasks/"+uc.task.ID.String(), `{"assignee":"`+string(AssignPartner)+`"}`)
	if uc.patch.Assign == nil || *uc.patch.Assign == AssignPartner || uc.patch.Assign.Valid() {
		t.Errorf("REST update passed %v on", uc.patch.Assign)
	}
}

// A turn order none of whose members is in the household any more goes round every adult, for a
// swap as for the next occurrence (a list written past the service's check).
func TestTurnOrderWithoutMembersLeft(t *testing.T) {
	f := newFixtureN(t, 3)
	ctx := context.Background()
	m := f.order
	c, _, err := f.svc.Create(ctx, m[0], chore(m[0].UserID, RotationRoundRobin, []uuid.UUID{m[0].UserID, m[2].UserID}))
	if err != nil {
		t.Fatal(err)
	}
	stranger := f.db.SeedHouseholdN(t, 1, 0).Owner().UserID
	if err := f.db.InScope(ctx, m[0], func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE tasks SET rotation_members = ARRAY[$2::uuid] WHERE id = $1`, c.ID, stranger)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if got, err := f.svc.Update(ctx, m[0], c.ID, Patch{Swap: true}); err != nil || got.AssigneeID != m[1].UserID {
		t.Fatalf("swap: %+v %v", got, err)
	}
	if next := f.done(t, m[1], c.ID); next.AssigneeID != m[2].UserID || next.RotationMembers != nil {
		t.Errorf("next: %s %v, want member 2 and every adult", next.AssigneeID, next.RotationMembers)
	}
}
