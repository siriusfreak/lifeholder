package pipelines

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func validDraft() Draft {
	return Draft{Name: "Pickup → task", TriggerKind: "shipment.status_changed", Visibility: scope.Private,
		Condition: `shipment.status == "ready_for_pickup"`,
		Steps:     []Step{taskStep(map[string]any{"title": "Pick up"})}}
}

func TestCompileProblems(t *testing.T) {
	c := testCompiler(t)
	tests := []struct {
		name   string
		change func(*Draft)
		field  string
		msg    string
	}{
		{"unknown field", func(d *Draft) { d.Condition = `event.nope == 1` }, "condition", "1:7: unknown field nope"},
		{"type mismatch", func(d *Draft) { d.Condition = `shipment.status + 1 > 0` }, "condition", "mismatched types string and int"},
		{"not a bool", func(d *Draft) { d.Condition = `event.depth` }, "condition", "expected bool"},
		{"unknown name", func(d *Draft) { d.Condition = `email.from == "x"` }, "condition", "unknown name email"},
		{"undeclared payload", func(d *Draft) { d.Condition = `payload.status == "x"` }, "condition", "unknown field status"},
		{"syntax", func(d *Draft) { d.Condition = `event.kind ==` }, "condition", "1:"},
		{"unknown trigger", func(d *Draft) { d.TriggerKind = "nope.happened" }, "trigger_kind", "unknown event kind"},
		{"own events", func(d *Draft) { d.TriggerKind = KindRunRecorded; d.Condition = "" }, "trigger_kind", "cannot react to pipeline events"},
		{"no steps", func(d *Draft) { d.Steps = nil }, "steps", "1..5 steps"},
		{"too many steps", func(d *Draft) {
			for range 5 {
				d.Steps = append(d.Steps, taskStep(map[string]any{"title": "x"}))
			}
		}, "steps", "1..5 steps"},
		{"unknown action", func(d *Draft) { d.Steps[0].Action = "mail.send" }, "steps[0].action", "unknown action"},
		{"household external", func(d *Draft) {
			d.Visibility = scope.Household
			d.Steps = []Step{{Action: "gmail.label", Params: map[string]any{"label": "lh/x"}}}
		}, "steps[0].action", "household rules may only use"},
		{"auto not allowed", func(d *Draft) {
			d.Steps = []Step{{Action: "gmail.label", Params: map[string]any{"label": "lh/x"}, Auto: true}}
		}, "steps[0].auto", "always waits for approval"},
		{"static params invalid", func(d *Draft) { d.Steps[0].Params = map[string]any{"title": ""} }, "steps[0].params", "title"},
		{"param expression", func(d *Draft) { d.Steps[0].Params = map[string]any{"title": "=shipment.nope"} }, "steps[0].params.title", "unknown field nope"},
		{"function types", func(d *Draft) { d.Steps[0].Params = map[string]any{"title": "x", "due": "=day(event.kind)"} }, "steps[0].params.due", "cannot use string"},
		{"name", func(d *Draft) { d.Name = " " }, "name", "1..200"},
		{"visibility", func(d *Draft) { d.Visibility = "public" }, "visibility", "private or household"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d := validDraft()
			tc.change(&d)
			_, err := c.Compile(d)
			var ve *ValidationError
			if !errors.As(err, &ve) || !errors.Is(err, ErrInvalid) {
				t.Fatalf("err = %v, want a ValidationError", err)
			}
			for _, p := range ve.Problems {
				if p.Field == tc.field && strings.Contains(p.Message, tc.msg) {
					return
				}
			}
			t.Fatalf("problems = %+v, want %s: %q", ve.Problems, tc.field, tc.msg)
		})
	}
}

func TestCompileValid(t *testing.T) {
	c := testCompiler(t)
	for _, d := range []Draft{
		validDraft(),
		{Name: "always", TriggerKind: "document.created", Visibility: scope.Household,
			Steps: []Step{taskStep(map[string]any{"title": "=\"Doc \" + event.subject_id", "due": "=day(addDays(today, 3))"})}},
		{Name: "consent", TriggerKind: "finance.consent_expiring", Visibility: scope.Private,
			Condition: `payload.expires_at < addDays(today, 14) && event.mine`,
			Steps:     []Step{{Action: "task.create", Auto: true, Params: map[string]any{"title": "==literal"}}}},
	} {
		if _, err := c.Compile(d); err != nil {
			t.Errorf("%s: %v", d.Name, err)
		}
	}
	for _, r := range SystemRules {
		if err := compilesInAllLocales(c, r); err != nil && r.Key != "tax.deadline_upcoming" && !feedGuardSeed(r.Key) {
			t.Errorf("system rule %s: %v", r.Key, err)
		}
	}
	// tax.deadline_upcoming is not in the test catalog: it is skipped, not an error.
	if got := usableSeeds(c, SystemRules, discard); len(got) != 2 {
		t.Errorf("usable seeds = %d, want 2", len(got))
	}
}

func TestEvaluate(t *testing.T) {
	c := testCompiler(t)
	owner, other := uuid.New(), uuid.New()
	subject := uuid.New()
	e := events.Event{ID: uuid.New(), Kind: "shipment.status_changed", SubjectKind: "shipment", SubjectID: subject,
		OwnerID: owner, Visibility: scope.Private, Origin: "ingest", CreatedAt: t0}
	d := validDraft()
	d.Condition = `shipment.status == "ready_for_pickup" && event.mine`
	d.Steps = []Step{taskStep(map[string]any{
		"title":     `="Pick up: " + (shipment.label != "" ? shipment.label : shipment.carrier)`,
		"due":       "=day(addDays(today, 7))",
		"source_id": "=event.subject_id",
		"label":     "==not an expression",
	})}
	cp, err := c.Compile(d)
	if err != nil {
		t.Fatal(err)
	}
	if !cp.needFacts {
		t.Fatal("the condition reads shipment facts")
	}
	tests := []struct {
		name    string
		owner   uuid.UUID
		facts   map[string]any
		matched bool
		params  map[string]any
	}{
		{"match", owner, map[string]any{"status": "ready_for_pickup", "carrier": "Hermes"}, true,
			map[string]any{"title": "Pick up: Hermes", "due": "2026-11-27", "source_id": subject.String(), "label": "=not an expression"}},
		{"label wins", owner, map[string]any{"status": "ready_for_pickup", "carrier": "DHL", "label": "Jacke"}, true,
			map[string]any{"title": "Pick up: Jacke", "due": "2026-11-27", "source_id": subject.String(), "label": "=not an expression"}},
		{"other status", owner, map[string]any{"status": "in_transit"}, false, nil},
		{"subject gone", owner, nil, false, nil},
		{"not mine", other, map[string]any{"status": "ready_for_pickup"}, false, nil},
		{"wrong fact type is zeroed", owner, map[string]any{"status": 42}, false, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			matched, steps, err := cp.evaluate(c.env(cp, e, tc.owner, tc.facts, t0), testRegistry(t))
			if err != nil || matched != tc.matched {
				t.Fatalf("matched=%v err=%v", matched, err)
			}
			if !matched {
				return
			}
			var got map[string]any
			if err := json.Unmarshal(steps[0].Params, &got); err != nil {
				t.Fatal(err)
			}
			for k, v := range tc.params {
				if got[k] != v {
					t.Errorf("%s = %v, want %v", k, got[k], v)
				}
			}
			if steps[0].Action != "task.create" || steps[0].Auto {
				t.Errorf("step = %+v", steps[0])
			}
		})
	}
}

func TestEvaluatePayloadAndRuntimeErrors(t *testing.T) {
	c := testCompiler(t)
	e := events.Event{Kind: "finance.consent_expiring", SubjectKind: "bank_connection", SubjectID: uuid.New(),
		Payload: json.RawMessage(`{"expires_at":"2026-12-01T00:00:00Z"}`), Visibility: scope.Private}
	d := Draft{Name: "c", TriggerKind: e.Kind, Visibility: scope.Private, Condition: `payload.expires_at < addDays(today, 14)`,
		Steps: []Step{{Action: "task.create", Auto: true, Params: map[string]any{"title": "x", "due": "=day(payload.expires_at)"}}}}
	cp, err := c.Compile(d)
	if err != nil {
		t.Fatal(err)
	}
	if cp.needFacts {
		t.Error("payload-only rule must not fetch facts")
	}
	matched, steps, err := cp.evaluate(c.env(cp, e, uuid.Nil, nil, t0), testRegistry(t))
	if err != nil || !matched || !steps[0].Auto || !strings.Contains(string(steps[0].Params), `"due":"2026-12-01"`) {
		t.Fatalf("matched=%v steps=%+v err=%v", matched, steps, err)
	}
	// 30 days out: the condition is false.
	matched, _, _ = cp.evaluate(c.env(cp, e, uuid.Nil, nil, t0.Add(-30*24*time.Hour)), testRegistry(t))
	if matched {
		t.Error("a consent ending in 41 days must not match")
	}
	// Rendered params that break the action schema fail at runtime.
	d.Steps[0].Params = map[string]any{"title": `=""`}
	cp, err = c.Compile(d)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := cp.evaluate(c.env(cp, e, uuid.Nil, nil, t0), testRegistry(t)); err == nil || !strings.Contains(err.Error(), "step 1") {
		t.Fatalf("err = %v", err)
	}
}

func TestTriggersCatalog(t *testing.T) {
	c := testCompiler(t)
	var shipment *TriggerInfo
	for _, tr := range c.Triggers() {
		if strings.HasPrefix(tr.Kind, "pipeline.") {
			t.Errorf("pipeline kind %s offered as trigger", tr.Kind)
		}
		if tr.Kind == "shipment.status_changed" {
			shipment = &tr
		}
	}
	if shipment == nil {
		t.Fatal("shipment.status_changed missing")
	}
	var names []string
	for _, f := range shipment.Fields {
		names = append(names, f.Name)
	}
	joined := strings.Join(names, ",")
	for _, want := range []string{"event.kind", "event.mine", "shipment.status", "shipment.pickup_point"} {
		if !strings.Contains(joined, want) {
			t.Errorf("fields %s lack %s", joined, want)
		}
	}
}

func TestNewCompilerRejectsBadWiring(t *testing.T) {
	cat, _ := events.NewCatalog(testSpecs...)
	reg := testRegistry(t)
	if _, err := NewCompiler(cat, reg, nil, []SubjectFacts{&fakeFacts{}, &fakeFacts{}}, time.UTC, discard); err == nil {
		t.Error("two providers for one subject kind accepted")
	}
	bad := []PayloadSchema{{Kind: "document.created", Fields: Fields{"x": "blob"}}}
	if _, err := NewCompiler(cat, reg, bad, nil, time.UTC, discard); err == nil {
		t.Error("unknown field type accepted")
	}
}
