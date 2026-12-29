package pipelines

import (
	"context"
	"errors"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
)

// propose_rule for a caller without mail (an MCP token or a schedule without allow_mail) refuses
// a rule that reacts to mail events or acts on mail, so mail cannot reach a task it can list; the
// chat agent and a caller with mail are not narrowed.
func TestRuleWithoutMail(t *testing.T) {
	f := newFixture(t)
	sum := ruleSummary(f.svc)
	step := func(a string) StepInput { return StepInput{Action: a, Params: map[string]any{"title": "x"}} }
	noMail := []context.Context{
		agenttools.WithCaller(context.Background(), agenttools.Caller{Surface: agenttools.SurfaceSchedule, Ref: "s"}),
		agenttools.WithCaller(context.Background(), agenttools.Caller{Surface: agenttools.SurfaceMCP, Ref: "t"}),
	}
	for _, tc := range []struct {
		name string
		in   RuleParams
		mail bool
	}{
		{"mail trigger", RuleParams{Name: "r", TriggerKind: "mail.receipt_extracted", Steps: []StepInput{step("task.create")}}, true},
		{"mail trigger, padded", RuleParams{Name: "r", TriggerKind: " Mail.email_received", Steps: []StepInput{step("task.create")}}, true},
		{"gmail label", RuleParams{Name: "r", TriggerKind: "task.created", Steps: []StepInput{step("task.create"), step("gmail.label")}}, true},
		{"gmail archive", RuleParams{Name: "r", TriggerKind: "task.created", Steps: []StepInput{step("gmail.archive")}}, true},
		{"task rule", RuleParams{Name: "r", TriggerKind: "shipment.status_changed", Steps: []StepInput{step("task.create")}}, false},
		{"no steps", RuleParams{Name: "r", TriggerKind: "task.created"}, false},
	} {
		if got := tc.in.touchesMail(); got != tc.mail {
			t.Errorf("%s: touchesMail = %v", tc.name, got)
		}
		if !tc.mail {
			continue
		}
		for _, ctx := range noMail {
			_, err := sum(ctx, f.hh.A, tc.in)
			if te, ok := errors.AsType[*agenttools.ToolError](err); !ok || te.Code != agenttools.CodeForbiddenScope {
				t.Errorf("%s: %v", tc.name, err)
			}
		}
		for _, ctx := range []context.Context{context.Background(), agenttools.WithCaller(context.Background(), agenttools.ChatCaller)} {
			if _, err := sum(ctx, f.hh.A, tc.in); err != nil {
				if te, ok := errors.AsType[*agenttools.ToolError](err); ok && te.Code == agenttools.CodeForbiddenScope {
					t.Errorf("%s with mail: %v", tc.name, err)
				}
			}
		}
	}
}
