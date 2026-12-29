package tax

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// plan_tax_person (§9.86): a person's commute claim of a year is set through a plan — the dry run
// changes nothing, the apply stores pauschale (the Pauschale only, no pass costs), the revert brings
// auto back; one changed again since is left alone.
func TestPersonCommutePlanApplyRevert(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	mode := func(s scope.Scope, user uuid.UUID) CommuteMode {
		t.Helper()
		ov, err := f.svc.Snapshot(ctx, s, 2025)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range ov.Persons {
			if p.UserID == user {
				return p.CommuteMode
			}
		}
		t.Fatalf("person %s missing", user)
		return ""
	}
	if _, err := f.svc.UpdatePerson(ctx, a, 2025, a.UserID, PersonPatch{CommuteKm: ptr(dec("11"))}); err != nil {
		t.Fatal(err)
	}

	client, err := river.NewClient(riverpgxv5.New(nil), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	reg, err := actions.NewRegistry(NewPersonCommuteAction(f.svc))
	if err != nil {
		t.Fatal(err)
	}
	if !reg.Applicable(ActionPersonCommute) {
		t.Fatal("tax.person_commute is not MCP-applicable")
	}
	props := actions.NewProposals(f.db, reg, client)
	ref := actions.MCPRef(dbtest.MCPToken(t, f.db, a))
	params, summary, err := planPerson(ctx, f.svc, a, PlanPersonInput{Year: 2025, Person: "owner", CommuteMode: "pauschale"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(summary, "auto → pauschale") {
		t.Errorf("summary %q", summary)
	}
	raw, _ := json.Marshal(params)
	if err := reg.ValidateParams(ActionPersonCommute, raw); err != nil {
		t.Fatal(err)
	}
	plan, err := props.Plan(ctx, a, actions.NewProposal{Kind: ActionPersonCommute, Params: raw, Summary: summary,
		Origin: actions.OriginMCP, OriginRef: ref})
	if err != nil {
		t.Fatal(err)
	}
	if mode(a, a.UserID) != CommuteAuto {
		t.Fatal("the plan changed the person")
	}
	var preview PersonCommuteResult
	if err := json.Unmarshal(plan.Preview, &preview); err != nil || preview.Outcome != "changed" || preview.From != "auto" ||
		preview.To != "pauschale" {
		t.Fatalf("preview = %s", plan.Preview)
	}
	res, err := props.ApplyNow(ctx, a, []uuid.UUID{plan.ID}, ref)
	if err != nil || res[0].Status != actions.ApplyExecuted {
		t.Fatalf("apply = %+v, %v", res, err)
	}
	// Stored for the household: the spouse sees it; the km and the other person stay.
	if mode(a, a.UserID) != CommutePauschale || mode(b, a.UserID) != CommutePauschale || mode(a, b.UserID) != CommuteAuto {
		t.Fatal("apply changed the wrong person")
	}
	snap, err := f.svc.Snapshot(ctx, a, 2025)
	if err != nil {
		t.Fatal(err)
	}
	for _, pi := range snap.Input().Persons {
		if pi.UserID == a.UserID && (pi.CommuteMode != CommutePauschale || !pi.CommuteKm.Equal(dec("11"))) {
			t.Errorf("input %+v", pi)
		}
	}
	if _, err := props.RevertNow(ctx, a, plan.ID); err != nil {
		t.Fatal(err)
	}
	if mode(a, a.UserID) != CommuteAuto {
		t.Fatal("revert did not restore auto")
	}
	// Already at the target (set on the page): unchanged, and its revert leaves it alone.
	if _, err := f.svc.UpdatePerson(ctx, b, 2025, a.UserID, PersonPatch{CommuteMode: ptr(CommutePauschale)}); err != nil {
		t.Fatal(err)
	}
	plan2, err := props.Plan(ctx, a, actions.NewProposal{Kind: ActionPersonCommute, Params: raw, Origin: actions.OriginMCP, OriginRef: ref})
	if err != nil {
		t.Fatal(err)
	}
	if res, err := props.ApplyNow(ctx, a, []uuid.UUID{plan2.ID}, ref); err != nil || res[0].Status != actions.ApplyExecuted {
		t.Fatalf("apply 2 = %+v, %v", res, err)
	}
	if _, err := props.RevertNow(ctx, a, plan2.ID); err != nil {
		t.Fatal(err)
	}
	if mode(a, a.UserID) != CommutePauschale {
		t.Error("revert of an unchanged plan changed the person")
	}
	// The spouse by name; bad input is refused; B cannot apply A's plan.
	if p, _, err := planPerson(ctx, f.svc, a, PlanPersonInput{Year: 2025, Person: "spouse", CommuteMode: "auto"}); err != nil ||
		p.(PersonCommuteParams).UserID != b.UserID {
		t.Errorf("spouse plan %+v %v", p, err)
	}
	if _, _, err := planPerson(ctx, f.svc, a, PlanPersonInput{Year: 2025, Person: "owner", CommuteMode: "bike"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad mode: %v", err)
	}
	if _, _, err := planPerson(ctx, f.svc, a, PlanPersonInput{Year: 2025, Person: "nobody", CommuteMode: "auto"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("stranger: %v", err)
	}
	plan3, _ := props.Plan(ctx, a, actions.NewProposal{Kind: ActionPersonCommute, Params: raw, Origin: actions.OriginMCP, OriginRef: ref})
	if res, _ := props.ApplyNow(ctx, b, []uuid.UUID{plan3.ID}, ref); res[0].Status != actions.ApplyRefused {
		t.Fatalf("B applied A's plan: %+v", res)
	}
}
