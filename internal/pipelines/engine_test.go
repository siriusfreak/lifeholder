package pipelines

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func pickupDraft(v scope.Visibility, auto bool) Draft {
	return Draft{Name: "pickup", TriggerKind: "shipment.status_changed", Visibility: v,
		Condition: `shipment.status == "ready_for_pickup"`,
		Steps: []Step{{Action: "task.create", Auto: auto, Params: map[string]any{
			"title": `="Pick up " + shipment.carrier`, "source_id": "=event.subject_id"}}}}
}

func (f *fixture) createRule(t *testing.T, s scope.Scope, d Draft) Rule {
	t.Helper()
	r, err := f.svc.Create(context.Background(), s, d, true)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// TestRuleVisibility checks §9.2: a private rule sees only its owner's events, a household rule only
// household-visible events of either member, and each runs in its owner's scope.
func TestRuleVisibility(t *testing.T) {
	f := newFixture(t).withoutSeeds()
	a, b := f.hh.A, f.hh.B
	privA := f.createRule(t, a, pickupDraft(scope.Private, false))
	shared := f.createRule(t, b, pickupDraft(scope.Household, false))

	tests := []struct {
		name  string
		owner scope.Scope
		vis   scope.Visibility
		want  map[uuid.UUID]uuid.UUID // rule -> scope user of the enqueued job
	}{
		{"A's private event", a, scope.Private, map[uuid.UUID]uuid.UUID{privA.ID: a.UserID}},
		{"A's shared event", a, scope.Household, map[uuid.UUID]uuid.UUID{privA.ID: a.UserID, shared.ID: b.UserID}},
		{"B's private event", b, scope.Private, map[uuid.UUID]uuid.UUID{}},
		{"B's shared event", b, scope.Household, map[uuid.UUID]uuid.UUID{shared.ID: b.UserID}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e := f.publish(t, tc.owner, "shipment.status_changed", "shipment", uuid.New(), tc.vis, "", 0)
			f.jobs.reset()
			if err := f.mod.Handler().HandleEvent(context.Background(), e); err != nil {
				t.Fatal(err)
			}
			got := map[uuid.UUID]uuid.UUID{}
			for _, j := range f.jobs.runs() {
				got[j.RuleID] = j.UserID
				if j.EventID != e.ID || j.HouseholdID != f.hh.ID {
					t.Errorf("job %+v", j)
				}
			}
			if len(got) != len(tc.want) {
				t.Fatalf("jobs = %v, want %v", got, tc.want)
			}
			for rule, user := range tc.want {
				if got[rule] != user {
					t.Errorf("rule %s ran as %s, want %s", rule, got[rule], user)
				}
			}
		})
	}

	// A worker for a private rule never acts on someone else's event, even if a job says so.
	e := f.publish(t, b, "shipment.status_changed", "shipment", uuid.New(), scope.Household, "", 0)
	f.facts.byID[e.SubjectID] = map[string]any{"status": "ready_for_pickup"}
	if err := f.work(t, RunArgs{ScopedArgs: jobs.Scoped(a), RuleID: privA.ID, EventID: e.ID}); err != nil {
		t.Fatal(err)
	}
	if n := f.count(t, a, `SELECT count(*) FROM pipeline_runs WHERE rule_id = $1`, privA.ID); n != 0 {
		t.Errorf("private rule ran on the spouse's event: %d runs", n)
	}
}

func TestRunCreatesProposals(t *testing.T) {
	f := newFixture(t).withoutSeeds()
	a := f.hh.A
	manual := f.createRule(t, a, pickupDraft(scope.Private, false))
	auto := f.createRule(t, a, pickupDraft(scope.Private, true))
	e := f.publish(t, a, "shipment.status_changed", "shipment", uuid.New(), scope.Private, "", 0)
	f.facts.byID[e.SubjectID] = map[string]any{"status": "ready_for_pickup", "carrier": "Hermes"}

	f.dispatch(t, e)
	type prop struct {
		status, kind, ref string
		params            json.RawMessage
	}
	props := map[uuid.UUID]prop{}
	runs, err := f.svc.Runs(context.Background(), a, nil, 0)
	if err != nil || len(runs) != 2 {
		t.Fatalf("runs = %+v, %v", runs, err)
	}
	err = f.db.InScope(context.Background(), a, func(tx pgx.Tx) error {
		rows, err := tx.Query(context.Background(), `SELECT id, status, action_kind, origin_ref, params FROM proposed_actions WHERE origin = 'rule'`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			var p prop
			if err := rows.Scan(&id, &p.status, &p.kind, &p.ref, &p.params); err != nil {
				return err
			}
			props[id] = p
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range runs {
		if r.Status != RunMatched || len(r.Steps) != 1 || r.EventID != e.ID {
			t.Fatalf("run %+v", r)
		}
		p := props[r.Steps[0].ProposalID]
		wantStatus := "proposed"
		if r.RuleID == auto.ID {
			wantStatus = "approved"
		}
		if p.status != wantStatus || p.kind != "task.create" || p.ref != originRef(r.ID) || r.Steps[0].Status != wantStatus {
			t.Errorf("rule %s proposal %+v (step status %s)", r.RuleName, p, r.Steps[0].Status)
		}
		if !json.Valid(p.params) || string(p.params) == "{}" {
			t.Errorf("params = %s", p.params)
		}
	}
	if ex := f.jobs.executes(); len(ex) != 1 || ex[0].UserID != a.UserID {
		t.Errorf("execute jobs = %+v, want one for the auto rule", ex)
	}
	if got, _ := f.svc.Get(context.Background(), a, manual.ID); got.RunCount != 1 || got.LastRunAt == nil {
		t.Errorf("run count not updated: %+v", got)
	}
	// The run event is a consequence of the trigger.
	if n := f.count(t, a, `SELECT count(*) FROM events WHERE kind = $1 AND causation_id = $2 AND depth = 1`, KindRunRecorded, e.ID); n != 2 {
		t.Errorf("run events = %d", n)
	}

	// The cause of a rule-made proposal is the trigger event (actions publish one level deeper).
	for id := range props {
		var c struct {
			id    uuid.UUID
			depth int
			ok    bool
		}
		err := f.db.InScope(context.Background(), a, func(tx pgx.Tx) error {
			cause, ok, err := Causes{}.CauseOf(context.Background(), tx, id)
			c.id, c.depth, c.ok = cause.EventID, cause.Depth, ok
			return err
		})
		if err != nil || !c.ok || c.id != e.ID || c.depth != 0 {
			t.Errorf("cause of %s = %+v %v", id, c, err)
		}
	}

	// Retried dispatch and worker: still one run per rule, no new proposals.
	f.dispatch(t, e)
	if n := f.count(t, a, `SELECT count(*) FROM proposed_actions`); n != 2 {
		t.Errorf("proposals after retry = %d", n)
	}
	if n := f.count(t, a, `SELECT count(*) FROM pipeline_runs`); n != 2 {
		t.Errorf("runs after retry = %d", n)
	}
}

func TestRunNonMatchingDisabledAndFailures(t *testing.T) {
	f := newFixture(t).withoutSeeds()
	a := f.hh.A
	r := f.createRule(t, a, pickupDraft(scope.Private, false))
	e := f.publish(t, a, "shipment.status_changed", "shipment", uuid.New(), scope.Private, "", 0)

	// Not at the pickup point: nothing recorded.
	f.facts.byID[e.SubjectID] = map[string]any{"status": "in_transit"}
	f.dispatch(t, e)
	if n := f.count(t, a, `SELECT count(*) FROM pipeline_runs`); n != 0 {
		t.Fatalf("runs = %d", n)
	}

	// Disabled rules get no job.
	off := false
	if _, err := f.svc.Update(context.Background(), a, r.ID, Patch{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	f.facts.byID[e.SubjectID] = map[string]any{"status": "ready_for_pickup"}
	f.jobs.reset()
	if err := f.mod.Handler().HandleEvent(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	if len(f.jobs.runs()) != 0 {
		t.Fatal("disabled rule enqueued")
	}

	// A runtime failure (rendered params break the action schema) is journaled as failed.
	bad := Draft{Name: "bad", TriggerKind: "shipment.status_changed", Visibility: scope.Private,
		Steps: []Step{taskStep(map[string]any{"title": `=shipment.label`})}}
	br := f.createRule(t, a, bad)
	f.dispatch(t, e)
	runs, err := f.svc.Runs(context.Background(), a, &br.ID, 10)
	if err != nil || len(runs) != 1 || runs[0].Status != RunFailed || runs[0].Error == "" || len(runs[0].Steps) != 0 {
		t.Fatalf("runs = %+v %v", runs, err)
	}
	if n := f.count(t, a, `SELECT count(*) FROM proposed_actions`); n != 0 {
		t.Errorf("failed run made %d proposals", n)
	}
}

// TestLoopCut: an event at depth >= 3 is journaled as loop_cut and proposes nothing, and the
// dispatcher hook enqueues nothing for it.
func TestLoopCut(t *testing.T) {
	f := newFixture(t).withoutSeeds()
	a := f.hh.A
	r := f.createRule(t, a, Draft{Name: "always", TriggerKind: "document.created", Visibility: scope.Private,
		Steps: []Step{{Action: "task.create", Auto: true, Params: map[string]any{"title": "x"}}}})
	for depth, wantRun := range map[int]RunStatus{2: RunMatched, 3: RunLoopCut} {
		e := f.publish(t, a, "document.created", "document", uuid.New(), scope.Private, "", depth)
		f.jobs.reset()
		if err := f.mod.Handler().HandleEvent(context.Background(), e); err != nil {
			t.Fatal(err)
		}
		if enqueued := len(f.jobs.runs()); (depth < events.MaxDepth) != (enqueued == 1) {
			t.Errorf("depth %d: %d jobs", depth, enqueued)
		}
		if err := f.work(t, RunArgs{ScopedArgs: jobs.Scoped(a), RuleID: r.ID, EventID: e.ID}); err != nil {
			t.Fatal(err)
		}
		runs, err := f.svc.Runs(context.Background(), a, &r.ID, 50)
		if err != nil {
			t.Fatal(err)
		}
		var got *Run
		for i := range runs {
			if runs[i].EventID == e.ID {
				got = &runs[i]
			}
		}
		if got == nil || got.Status != wantRun {
			t.Fatalf("depth %d: run %+v", depth, got)
		}
		if wantRun == RunLoopCut && (len(got.Steps) != 0 || len(f.jobs.executes()) != 0) {
			t.Errorf("loop-cut run acted: %+v", got)
		}
	}
	if n := f.count(t, a, `SELECT count(*) FROM proposed_actions`); n != 1 {
		t.Errorf("proposals = %d, want 1 (depth 2 only)", n)
	}
}

func TestHandlerIgnoresPipelineEvents(t *testing.T) {
	f := newFixture(t).withoutSeeds()
	e := events.Event{ID: uuid.New(), Kind: KindRunRecorded, OwnerID: f.hh.A.UserID, HouseholdID: f.hh.ID, Visibility: scope.Private}
	if err := f.mod.Handler().HandleEvent(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	if len(f.jobs.args) != 0 {
		t.Error("pipeline event enqueued work")
	}
}

func TestUnboundModule(t *testing.T) {
	m, err := New(Deps{Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Start(context.Background()); err == nil {
		t.Error("Start before Bind must fail")
	}
	if err := m.Handler().HandleEvent(context.Background(), events.Event{}); err == nil {
		t.Error("unbound handler must fail (and retry) rather than drop events")
	}
	if _, err := m.Service().Catalog(); err == nil {
		t.Error("unbound catalog")
	}
}

// TestSharedRuleHidesPrivateRunCounters is the §9.11 regression: A's private rule fires on her private
// mail events, then A shares the rule. B must not learn from the rule row how many emails A received or
// when the last one arrived; the counters only count runs the reader may see.
func TestSharedRuleHidesPrivateRunCounters(t *testing.T) {
	f := newFixture(t).withoutSeeds()
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	rule := f.createRule(t, a, Draft{Name: "mail watcher", TriggerKind: "mail.email_received", Visibility: scope.Private,
		Steps: []Step{taskStep(map[string]any{"title": "mail"})}})
	const mails = 3
	for range mails {
		f.dispatch(t, f.publish(t, a, "mail.email_received", "email", uuid.New(), scope.Private, "", 0))
	}
	if got, err := f.svc.Get(ctx, a, rule.ID); err != nil || got.RunCount != mails || got.LastRunAt == nil {
		t.Fatalf("owner's counters = %+v, %v; want %d runs", got, err, mails)
	}

	household := scope.Household
	if _, err := f.svc.Update(ctx, a, rule.ID, Patch{Visibility: &household}); err != nil {
		t.Fatal(err)
	}
	got, err := f.svc.Get(ctx, b, rule.ID)
	if err != nil {
		t.Fatalf("spouse cannot see the shared rule: %v", err)
	}
	if got.RunCount != 0 || got.LastRunAt != nil {
		t.Errorf("spouse sees mail-derived counters: runs=%d last=%v", got.RunCount, got.LastRunAt)
	}
	for _, ls := range []ListScope{ListHousehold, ListAll} {
		rules, err := f.svc.List(ctx, b, ls)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rules {
			if r.ID == rule.ID && (r.RunCount != 0 || r.LastRunAt != nil) {
				t.Errorf("List(%s): spouse sees runs=%d last=%v", ls, r.RunCount, r.LastRunAt)
			}
		}
	}
	// The owner still sees her own history on the shared rule.
	if got, _ := f.svc.Get(ctx, a, rule.ID); got.RunCount != mails || got.LastRunAt == nil {
		t.Errorf("owner's counters after sharing = runs=%d last=%v", got.RunCount, got.LastRunAt)
	}
	// Nothing on the rule row itself carries the counters any more.
	if n := f.count(t, b, `SELECT count(*) FROM information_schema.columns
		WHERE table_name = 'pipeline_rules' AND column_name IN ('run_count', 'last_run_at')`); n != 0 {
		t.Errorf("pipeline_rules still stores %d counter columns", n)
	}
}
