package tasks

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestUpdatePlanApplyRevert(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	mk := func(s scope.Scope, title string, vis scope.Visibility, rec Recurrence) Task {
		t.Helper()
		tk, _, err := f.svc.Create(ctx, s, NewTask{Title: title, Visibility: vis, Origin: OriginUser, Recurrence: rec, Due: day("2026-12-01")})
		if err != nil {
			t.Fatal(err)
		}
		return tk
	}
	own := mk(a, "renew permit", scope.Private, RecurNone)
	shared := mk(a, "water plants", scope.Household, RecurNone)
	spouse := mk(b, "private errand", scope.Private, RecurNone)
	monthly := mk(a, "pay rent", scope.Private, RecurMonthly)
	wrong := mk(a, "obsolete reminder", scope.Private, RecurNone)

	client, err := river.NewClient(riverpgxv5.New(nil), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	reg, err := actions.NewRegistry(UpdateAction{svc: f.svc})
	if err != nil {
		t.Fatal(err)
	}
	props := actions.NewProposals(f.db, reg, client)
	ref := actions.MCPRef(dbtest.MCPToken(t, f.db, a))
	plan := func(s scope.Scope, items ...UpdateItem) (actions.Planned, error) {
		params, _ := json.Marshal(UpdateParams{Items: items})
		return props.Plan(ctx, s, actions.NewProposal{Kind: ActionUpdate, Params: params, Origin: actions.OriginMCP, OriginRef: ref})
	}
	// A cannot plan on B's private to-do, nor tick off a recurring one.
	if _, err := plan(a, UpdateItem{ID: spouse.ID, Op: OpDone}); err == nil {
		t.Fatal("A planned on B's private to-do")
	}
	for _, op := range []string{OpDone, OpDismiss} {
		if _, err := plan(a, UpdateItem{ID: monthly.ID, Op: op}); err == nil {
			t.Fatalf("a recurring to-do was closed (%s) over MCP", op)
		}
	}
	p, err := plan(a, UpdateItem{ID: own.ID, Op: OpDone}, UpdateItem{ID: shared.ID, Op: OpSnooze, Until: "2026-12-24"},
		UpdateItem{ID: wrong.ID, Op: OpDismiss})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := f.svc.Get(ctx, a, own.ID); got.Status != StatusOpen {
		t.Fatal("the plan changed a to-do")
	}
	if res, err := props.ApplyNow(ctx, a, []uuid.UUID{p.ID}, ref); err != nil || res[0].Status != actions.ApplyExecuted {
		t.Fatalf("apply = %+v, %v", res, err)
	}
	got, _ := f.svc.Get(ctx, a, own.ID)
	sh, _ := f.svc.Get(ctx, a, shared.ID)
	wr, _ := f.svc.Get(ctx, a, wrong.ID)
	if got.Status != StatusDone || sh.SnoozedUntil == nil || sh.SnoozedUntil.Format("2006-01-02") != "2026-12-24" ||
		wr.Status != StatusDismissed {
		t.Fatalf("after apply: %+v %+v %+v", got, sh, wr)
	}
	if _, err := props.RevertNow(ctx, a, p.ID); err != nil {
		t.Fatal(err)
	}
	got, _ = f.svc.Get(ctx, a, own.ID)
	sh, _ = f.svc.Get(ctx, a, shared.ID)
	wr, _ = f.svc.Get(ctx, a, wrong.ID)
	if got.Status != StatusOpen || sh.SnoozedUntil != nil || wr.Status != StatusOpen {
		t.Fatalf("after revert: %+v %+v %+v", got, sh, wr)
	}
}
