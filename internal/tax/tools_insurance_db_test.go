package tax

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// plan_insurance_update's action: plan (dry run, nothing changes), apply (type and share set by
// the person, the years re-evaluated), revert (back unless edited since), and the spouse reaches
// a shared policy but never a private one.
func TestInsuranceSetPlanApplyRevert(t *testing.T) {
	d := dbtest.New(t)
	hh := seedCouple(t, d)
	a, b := hh.A, hh.B
	ctx := context.Background()
	insert := func(s scope.Scope, in Insurance) uuid.UUID {
		t.Helper()
		var id uuid.UUID
		if err := d.InScope(ctx, s, func(tx pgx.Tx) error {
			if _, _, err := ensureYear(ctx, tx, s, 2025); err != nil {
				return err
			}
			var err error
			id, err = insStore.Insert(ctx, tx, s, in)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	unknown := insert(a, Insurance{Visibility: scope.Household, Insurer: "Example Rechtsschutz", InsurerNorm: "example",
		Name: "Rechtsschutz", Type: InsUnknown, Origin: "transaction", TypeSource: "rule", Status: InsuranceDetected})
	private := insert(a, Insurance{Visibility: scope.Private, Insurer: "Example KK", InsurerNorm: "examplekk",
		Name: "Krankenversicherung", Type: InsUnknown, Origin: "transaction", TypeSource: "rule", Status: InsuranceDetected})
	get := func(s scope.Scope, id uuid.UUID) Insurance {
		t.Helper()
		var in Insurance
		if err := d.InScope(ctx, s, func(tx pgx.Tx) error {
			var err error
			in, err = insStore.Get(ctx, tx, id, false)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return in
	}
	client, err := river.NewClient(riverpgxv5.New(nil), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	ins := &recordingInserter{}
	act := InsuranceSetAction{ins: ins, now: func() int { return 2026 }, store: insStore}
	reg, err := actions.NewRegistry(act)
	if err != nil {
		t.Fatal(err)
	}
	if !reg.Applicable(ActionInsuranceSet) {
		t.Fatal("tax.insurance_set is not MCP-applicable")
	}
	props := actions.NewProposals(d, reg, client)
	ref := actions.MCPRef(dbtest.MCPToken(t, d, a))
	typ, share := InsRechtsschutz, "0.4"
	params, _ := json.Marshal(InsuranceSetParams{ID: unknown, Type: &typ, RechtsschutzWorkShare: &share})
	plan, err := props.Plan(ctx, a, actions.NewProposal{Kind: ActionInsuranceSet, Params: params, Origin: actions.OriginMCP, OriginRef: ref})
	if err != nil {
		t.Fatal(err)
	}
	if got := get(a, unknown); got.Type != InsUnknown {
		t.Fatal("the plan changed the policy")
	}
	var preview InsuranceSetResult
	if err := json.Unmarshal(plan.Preview, &preview); err != nil || preview.Outcome != "changed" || preview.To.Type != InsRechtsschutz {
		t.Fatalf("preview = %s", plan.Preview)
	}
	res, err := props.ApplyNow(ctx, a, []uuid.UUID{plan.ID}, ref)
	if err != nil || res[0].Status != actions.ApplyExecuted {
		t.Fatalf("apply = %+v, %v", res, err)
	}
	got := get(a, unknown)
	if got.Type != InsRechtsschutz || got.TypeSource != "user" || got.RechtsschutzWorkShare == nil ||
		got.RechtsschutzWorkShare.StringFixed(2) != "0.40" {
		t.Fatalf("applied = %+v", got)
	}
	evals := 0
	for _, j := range ins.args {
		if _, ok := j.(EvaluateArgs); ok {
			evals++
		}
	}
	if evals == 0 {
		t.Error("no re-evaluation queued")
	}
	if _, err := props.RevertNow(ctx, a, plan.ID); err != nil {
		t.Fatal(err)
	}
	if got := get(a, unknown); got.Type != InsUnknown || got.TypeSource != "rule" || got.RechtsschutzWorkShare != nil {
		t.Fatalf("revert = %+v", got)
	}
	// The spouse may set a shared policy's type (as on the page)…
	kv := InsGKVVoluntary
	bParams, _ := json.Marshal(InsuranceSetParams{ID: unknown, Type: &kv})
	refB := actions.MCPRef(dbtest.MCPToken(t, d, b))
	bPlan, err := props.Plan(ctx, b, actions.NewProposal{Kind: ActionInsuranceSet, Params: bParams, Origin: actions.OriginMCP, OriginRef: refB})
	if err != nil {
		t.Fatal(err)
	}
	if res, err := props.ApplyNow(ctx, b, []uuid.UUID{bPlan.ID}, refB); err != nil || res[0].Status != actions.ApplyExecuted {
		t.Fatalf("spouse apply = %+v %v", res, err)
	}
	// …but never reaches the owner's private one.
	pParams, _ := json.Marshal(InsuranceSetParams{ID: private, Type: &kv})
	if p, err := props.Plan(ctx, b, actions.NewProposal{Kind: ActionInsuranceSet, Params: pParams, Origin: actions.OriginMCP,
		OriginRef: ref}); err == nil {
		res, _ := props.ApplyNow(ctx, b, []uuid.UUID{p.ID}, ref)
		if len(res) == 1 && res[0].Status == actions.ApplyExecuted {
			t.Fatal("the spouse changed a private policy")
		}
	}
	if got := get(a, private); got.Type != InsUnknown {
		t.Fatalf("private policy changed: %+v", got)
	}
	// The read tool lists unknown types first and only what the caller sees.
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	fc := clock.NewFake(time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC))
	svc := withModules(NewService(d, events.NewOutbox(catalog, ins, fc), Sources{}, fc, discard))
	out, err := listInsurancesForAgent(ctx, svc, b, 2025)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range out.Insurances {
		if o.ID == private.String() {
			t.Fatal("list_insurances shows the spouse a private policy")
		}
	}
	outA, err := listInsurancesForAgent(ctx, svc, a, 2025)
	if err != nil || len(outA.Insurances) != 2 || outA.Insurances[0].Type != InsUnknown {
		t.Fatalf("list = %+v %v", outA, err)
	}
}
