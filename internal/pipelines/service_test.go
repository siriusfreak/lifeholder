package pipelines

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestSystemRulesSeeded(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.db.MustExec(t, f.hh.B, `UPDATE users SET locale = 'en' WHERE id = lh_user_id()`)
	a, err := f.svc.List(ctx, f.hh.A, ListMine)
	if err != nil {
		t.Fatal(err)
	}
	b, err := f.svc.List(ctx, f.hh.B, ListMine)
	if err != nil {
		t.Fatal(err)
	}
	if len(a) != 2 || len(b) != 2 {
		t.Fatalf("seeded A=%d B=%d, want 2 each (tax kind is not wired in the test catalog)", len(a), len(b))
	}
	names := map[string]string{}
	for _, r := range a {
		if r.Origin != OriginSystem || !r.Enabled || r.Visibility != scope.Private || r.SystemKey == "" {
			t.Errorf("seed %+v", r)
		}
		names[r.SystemKey] = r.Name
	}
	if names["shipment.ready_for_pickup"] != "Посылка в пункте выдачи → задача" {
		t.Errorf("ru names = %v", names)
	}
	if b[0].Name != "Bank consent expiring → task 14 days ahead" && b[1].Name != "Bank consent expiring → task 14 days ahead" {
		t.Errorf("B (en) names = %s, %s", b[0].Name, b[1].Name)
	}

	// Built-in rules switch off but cannot be edited or deleted; the choice survives re-seeding.
	sys := a[0]
	off := false
	got, err := f.svc.Update(ctx, f.hh.A, sys.ID, Patch{Enabled: &off})
	if err != nil || got.Enabled {
		t.Fatalf("disable: %+v %v", got, err)
	}
	name := "mine now"
	if _, err := f.svc.Update(ctx, f.hh.A, sys.ID, Patch{Name: &name}); !errors.Is(err, ErrSystem) {
		t.Errorf("edit system rule: %v", err)
	}
	if err := f.svc.Delete(ctx, f.hh.A, sys.ID); !errors.Is(err, ErrSystem) {
		t.Errorf("delete system rule: %v", err)
	}
	f.mod.en.seeds.done = map[uuid.UUID]bool{} // a restart
	if err := f.mod.en.seeds.ensure(ctx, f.hh.A); err != nil {
		t.Fatal(err)
	}
	if again, _ := f.svc.Get(ctx, f.hh.A, sys.ID); again.Enabled {
		t.Error("re-seeding switched the rule back on")
	}
}

// TestSeededPickupRule runs the built-in "parcel at pickup point" rule end to end.
func TestSeededPickupRule(t *testing.T) {
	f := newFixture(t)
	e := f.publish(t, f.hh.A, "shipment.status_changed", "shipment", uuid.New(), scope.Household, "", 0)
	f.facts.byID[e.SubjectID] = map[string]any{"status": "ready_for_pickup", "carrier": "Hermes", "pickup_point": "Kiosk Müller",
		"days_since_event": 2}
	// A pickup status the carrier reported weeks ago (an old mail read again) is no news.
	old := f.publish(t, f.hh.A, "shipment.status_changed", "shipment", uuid.New(), scope.Household, "", 0)
	f.facts.byID[old.SubjectID] = map[string]any{"status": "ready_for_pickup", "carrier": "DHL", "pickup_point": "Packstation",
		"days_since_event": 120}
	f.dispatch(t, old)
	f.dispatch(t, e)
	var params json.RawMessage
	var status string
	err := f.db.InScope(context.Background(), f.hh.A, func(tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(context.Background(), `SELECT count(*) FROM proposed_actions WHERE origin = 'rule'`).Scan(&n); err != nil || n != 1 {
			return fmt.Errorf("rule proposals = %d (%v), want 1: the stale pickup makes none", n, err)
		}
		return tx.QueryRow(context.Background(), `SELECT params, status FROM proposed_actions WHERE origin = 'rule'`).Scan(&params, &status)
	})
	if err != nil {
		t.Fatal(err)
	}
	var p map[string]string
	if err := json.Unmarshal(params, &p); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"title": "Забрать посылку: Hermes · Kiosk Müller", "due": "2026-11-27", "visibility": "household",
		"source_kind": "shipment", "source_id": e.SubjectID.String(), "dedupe_key": "pickup:" + e.SubjectID.String()}
	for k, v := range want {
		if p[k] != v {
			t.Errorf("%s = %q, want %q", k, p[k], v)
		}
	}
	if status != "approved" || len(f.jobs.executes()) != 1 {
		t.Errorf("status %s, execute jobs %d: task.create auto-approves", status, len(f.jobs.executes()))
	}
}

func TestRuleCRUD(t *testing.T) {
	f := newFixture(t).withoutSeeds()
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B

	_, err := f.svc.Create(ctx, a, Draft{Name: "x", TriggerKind: "shipment.status_changed", Condition: "shipment.nope",
		Steps: []Step{taskStep(map[string]any{"title": "t"})}}, false)
	var ve *ValidationError
	if !errors.As(err, &ve) || ve.Problems[0].Field != "condition" {
		t.Fatalf("invalid rule: %v", err)
	}

	r, err := f.svc.Create(ctx, a, pickupDraft(scope.Household, false), false)
	if err != nil || r.Enabled || r.Origin != OriginUser || r.Visibility != scope.Household {
		t.Fatalf("create: %+v %v", r, err)
	}
	if n := f.count(t, a, `SELECT count(*) FROM events WHERE kind = $1 AND subject_id = $2`, KindRuleChanged, r.ID); n != 1 {
		t.Errorf("rule events = %d", n)
	}
	// B sees the household rule but may not change it.
	if got, err := f.svc.Get(ctx, b, r.ID); err != nil || got.ID != r.ID {
		t.Fatalf("B get: %v", err)
	}
	on := true
	if _, err := f.svc.Update(ctx, b, r.ID, Patch{Enabled: &on}); !errors.Is(err, ErrForbidden) {
		t.Errorf("B update: %v", err)
	}
	if err := f.svc.Delete(ctx, b, r.ID); !errors.Is(err, ErrForbidden) {
		t.Errorf("B delete: %v", err)
	}
	// Changing to an external action is refused for a household rule.
	steps := []Step{{Action: "gmail.label", Params: map[string]any{"label": "lh/x"}}}
	if _, err := f.svc.Update(ctx, a, r.ID, Patch{Steps: &steps}); !errors.As(err, &ve) {
		t.Errorf("household + gmail.label: %v", err)
	}
	priv := scope.Private
	upd, err := f.svc.Update(ctx, a, r.ID, Patch{Steps: &steps, Visibility: &priv, Enabled: &on})
	if err != nil || !upd.Enabled || upd.Steps[0].Action != "gmail.label" {
		t.Fatalf("update: %+v %v", upd, err)
	}
	if _, err := f.svc.Get(ctx, b, r.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("B still sees the now private rule: %v", err)
	}
	if err := f.svc.Delete(ctx, a, r.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Get(ctx, a, r.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("deleted rule: %v", err)
	}
}

// TestDryRunHasNoSideEffects evaluates over past events and writes nothing.
func TestDryRunHasNoSideEffects(t *testing.T) {
	f := newFixture(t).withoutSeeds()
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	var ready []uuid.UUID
	for i := range 5 {
		e := f.publish(t, a, "shipment.status_changed", "shipment", uuid.New(), scope.Private, "", 0)
		status := "in_transit"
		if i%2 == 0 {
			status = "ready_for_pickup"
			ready = append(ready, e.SubjectID)
		}
		f.facts.byID[e.SubjectID] = map[string]any{"status": status, "carrier": "DHL"}
	}
	// B's private event is invisible to A's rule; B's shared one is not seen by a private rule.
	f.publish(t, b, "shipment.status_changed", "shipment", uuid.New(), scope.Private, "", 0)
	f.publish(t, b, "shipment.status_changed", "shipment", uuid.New(), scope.Household, "", 0)

	r := f.createRule(t, a, pickupDraft(scope.Private, true))
	counts := func() [3]int {
		return [3]int{
			f.count(t, a, `SELECT count(*) FROM proposed_actions`),
			f.count(t, a, `SELECT count(*) FROM events`),
			f.count(t, a, `SELECT count(*) FROM pipeline_runs`),
		}
	}
	before := counts()
	f.jobs.reset()

	res, err := f.svc.DryRun(ctx, a, r.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if res.Evaluated != 5 || res.Matched != 3 || res.Failed != 0 || len(res.Samples) != 3 {
		t.Fatalf("dry run = %+v", res)
	}
	if res.Samples[0].SubjectID != ready[len(ready)-1] || !res.Samples[0].Steps[0].Auto {
		t.Errorf("newest sample = %+v", res.Samples[0])
	}
	draft := pickupDraft(scope.Private, false)
	draft.Condition = `shipment.carrier == "DHL"`
	res, err = f.svc.DryRunDraft(ctx, a, draft, 2)
	if err != nil || res.Evaluated != 2 || res.Matched != 2 {
		t.Fatalf("draft dry run = %+v %v", res, err)
	}
	draft.Condition = "shipment.weight > 1"
	if _, err := f.svc.DryRunDraft(ctx, a, draft, 0); !errors.Is(err, ErrInvalid) {
		t.Errorf("invalid draft: %v", err)
	}
	if after := counts(); after != before || len(f.jobs.args) != 0 {
		t.Errorf("dry run wrote something: before %v after %v, jobs %d", before, after, len(f.jobs.args))
	}
}

func TestAgentProposesTrialRule(t *testing.T) {
	f := newFixture(t).withoutSeeds()
	ctx := context.Background()
	a := f.hh.A
	reg, err := actions.NewRegistry(fakeAction{kind: "task.create", auto: true, internal: true}, labelAction{}, f.mod.Actions()[0])
	if err != nil {
		t.Fatal(err)
	}
	f.mod.en.actions = reg
	params, _ := json.Marshal(RuleParams{Name: "Amazon → label", TriggerKind: "shipment.status_changed",
		Condition: `shipment.carrier == "Amazon Logistics"`, Steps: []StepInput{{Action: "gmail.label", Params: map[string]any{"label": "lh/amazon"}}}})
	id, err := proposer{en: f.mod.en}.Propose(ctx, a, agenttools.Proposal{Kind: ActionCreateRule, Params: params, Origin: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (proposer{en: f.mod.en}).Propose(ctx, a, agenttools.Proposal{Kind: ActionCreateRule, Params: json.RawMessage(`{"name":1}`)}); err == nil {
		t.Error("invalid params proposed")
	}

	// Approval executes the action in the owner's transaction (what actions.Executor does).
	var res json.RawMessage
	err = f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		var err error
		res, err = f.mod.action.Execute(ctx, actions.Run{ProposalID: id, Scope: a, Params: params, Tx: tx})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	var out CreateRuleResult
	_ = json.Unmarshal(res, &out)
	r, err := f.svc.Get(ctx, a, out.RuleID)
	if err != nil || r.Enabled || !r.Trial || r.Origin != OriginAgent || r.Steps[0].Auto {
		t.Fatalf("agent rule = %+v %v", r, err)
	}
	on := true
	if r, err = f.svc.Update(ctx, a, r.ID, Patch{Enabled: &on}); err != nil || r.Trial || !r.Enabled {
		t.Fatalf("accepting the trial: %+v %v", r, err)
	}
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		return f.mod.action.Revert(ctx, actions.Run{ProposalID: id, Scope: a, Tx: tx}, res)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Get(ctx, a, r.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("revert left the rule: %v", err)
	}

	// Through the platform's proposals (as the composition root wires propose_rule): an MCP
	// client's proposal is its own, with the rule's name, trigger, condition and steps as rows.
	props := actions.NewProposals(f.db, reg, f.jobs)
	pr, err := props.Propose(ctx, a, actions.NewProposal{Kind: ActionCreateRule, Params: params, Origin: actions.OriginMCP,
		OriginRef: actions.MCPRef(uuid.NewString()), Summary: "Amazon → label"})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range pr.Diff {
		got[r.Field] = r.After
	}
	if pr.Origin != actions.OriginMCP || got["name"] != "Amazon → label" || got["trigger"] != "shipment.status_changed" ||
		got["condition"] != `shipment.carrier == "Amazon Logistics"` || got["step_1"] != `gmail.label {"label":"lh/amazon"}` {
		t.Fatalf("proposal = %s %+v", pr.Origin, pr.Diff)
	}

	// The propose_rule tool's describe step rejects rules that do not compile.
	if _, err := newProposeTool(f.svc, proposer{en: f.mod.en}); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.Check(RuleParams{Name: "x", TriggerKind: "nope.kind"}.draft()); !errors.Is(err, ErrInvalid) {
		t.Errorf("check: %v", err)
	}
}

func TestIsolation(t *testing.T) {
	d := dbtest.New(t)
	insertRuleAs := func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
		r, err := insertRule(ctx, tx, s, newRule{draft: Draft{Name: "r", TriggerKind: "document.created", Visibility: v}, origin: OriginUser})
		return r.ID, err
	}
	t.Run("pipeline_rules", func(t *testing.T) {
		dbtest.AssertIsolation(t, d, insertRuleAs, func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
			_, err := getRule(ctx, tx, id)
			if errors.Is(err, ErrNotFound) {
				return false, nil
			}
			return err == nil, err
		})
	})
	t.Run("pipeline_runs", func(t *testing.T) {
		dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			ruleID, err := insertRuleAs(ctx, tx, s, v)
			if err != nil {
				return uuid.Nil, err
			}
			eventID := uuid.New()
			if _, err := tx.Exec(ctx, `INSERT INTO events (id, kind, subject_kind, subject_id, owner_id, household_id, visibility, correlation_id, origin)
				VALUES ($1, 'document.created', 'document', $2, $3, $4, $5, $1, 'user')`, eventID, uuid.New(), s.UserID, s.HouseholdID, string(v)); err != nil {
				return uuid.Nil, err
			}
			runID := uuid.New()
			_, err = insertRun(ctx, tx, s, newRun{id: runID, rule: Rule{ID: ruleID, Visibility: v}, status: RunMatched,
				event: eventRef{id: eventID, kind: "document.created", subjectKind: "document", subjectID: uuid.New()}})
			return runID, err
		}, func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
			var ok bool
			err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pipeline_runs WHERE id = $1)`, id).Scan(&ok)
			return ok, err
		})
	})
}
