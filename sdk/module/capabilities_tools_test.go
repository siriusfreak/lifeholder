package module_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	agentv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/agent/v1"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// genRegistry is a GeneratedToolsProvider with the given tools, scopes and defaults.
type genRegistry struct {
	tools    []string
	scopes   map[string][]string
	defaults map[string]agenttools.ActionDefault
	err      error
}

func (r genRegistry) GeneratedTools(*connect.Client) ([]agenttools.Tool, error) {
	var out []agenttools.Tool
	for _, n := range r.tools {
		t, err := agenttools.NewFunc(n, n, func(context.Context, scope.Scope, struct{}) (struct{}, error) { return struct{}{}, nil })
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, r.err
}
func (r genRegistry) AgentScopes() map[string][]string                    { return r.scopes }
func (r genRegistry) ActionDefaults() map[string]agenttools.ActionDefault { return r.defaults }

// genModule is a module with its own generated registry.
type genModule struct {
	capModule
	genRegistry
}

func toolNames(ts []agenttools.Tool) []string {
	var out []string
	for _, t := range ts {
		out = append(out, t.Name())
	}
	return out
}

func TestGeneratedMergesRegistries(t *testing.T) {
	apply := agenttools.ActionDefault{Mode: agentv1.Mode_MODE_AGENT_APPLY}
	s, _ := module.NewSet(
		&genModule{capModule{name: "budget"}, genRegistry{tools: []string{"budget_status"},
			scopes:   map[string][]string{"/lifeholder.budget.v1.BudgetAgentService/BudgetStatus": {"records:read"}},
			defaults: map[string]agenttools.ActionDefault{"budget.change": apply}}},
		&capModule{name: "mail"},
	)
	core := genRegistry{tools: []string{"list_tasks"},
		scopes:   map[string][]string{"/lifeholder.tasks.v1.TasksAgentService/ListTasks": {"records:read"}},
		defaults: map[string]agenttools.ActionDefault{"tasks.update": apply}}
	g, err := s.Generated(core)
	if err != nil {
		t.Fatal(err)
	}
	for proc, want := range map[string][]string{
		"/lifeholder.budget.v1.BudgetAgentService/BudgetStatus": {"records:read"},
		"/lifeholder.tasks.v1.TasksAgentService/ListTasks":      {"records:read"},
		"/lifeholder.tasks.v1.TasksAgentService/Other":          nil,
	} {
		if got := g.ScopesFor(connect.Spec{Procedure: proc}); !slices.Equal(got, want) {
			t.Errorf("scopes of %s = %v, want %v", proc, got, want)
		}
	}
	if d := g.ActionDefaults(); len(d) != 2 || d["budget.change"].Mode != apply.Mode {
		t.Errorf("defaults = %v", d)
	}
	ts, err := g.Tools(nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := toolNames(ts); !slices.Equal(got, []string{"budget_status", "list_tasks"}) {
		t.Fatalf("tools = %v", got)
	}
}

func TestGeneratedRefusesDuplicates(t *testing.T) {
	proc := "/lifeholder.budget.v1.BudgetAgentService/BudgetStatus"
	mod := func(r genRegistry) *genModule { return &genModule{capModule{name: "budget"}, r} }
	for _, tc := range []struct {
		name string
		mod  *genModule
		core genRegistry
		want string
	}{
		{"procedure", mod(genRegistry{scopes: map[string][]string{proc: {"records:read"}}}),
			genRegistry{scopes: map[string][]string{proc: {"records:read"}}}, "agent procedure"},
		{"action kind", mod(genRegistry{defaults: map[string]agenttools.ActionDefault{"budget.change": {}}}),
			genRegistry{defaults: map[string]agenttools.ActionDefault{"budget.change": {}}}, "action default"},
		{"foreign procedure", mod(genRegistry{scopes: map[string][]string{"/lifeholder.tasks.v1.TasksAgentService/ListTasks": nil}}),
			genRegistry{}, "outside /lifeholder.budget."},
	} {
		s, _ := module.NewSet(tc.mod)
		if _, err := s.Generated(tc.core); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", tc.name, err, tc.want)
		}
	}
	s, _ := module.NewSet(mod(genRegistry{tools: []string{"budget_status"}}))
	g, err := s.Generated(genRegistry{tools: []string{"budget_status"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Tools(nil); err == nil || !strings.Contains(err.Error(), "generated tool") {
		t.Errorf("duplicate tool = %v", err)
	}
	boom := errors.New("boom")
	s, _ = module.NewSet(mod(genRegistry{err: boom}))
	if g, err = s.Generated(); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Tools(nil); !errors.Is(err, boom) {
		t.Errorf("tools error = %v", err)
	}
}

// taintModule implements ToolTaintProvider and MailScopeProvider.
type taintModule struct {
	capModule
	taint agenttools.SourceTable
	mail  module.MailScope
}

func (m *taintModule) ToolTaint() agenttools.SourceTable { return m.taint }
func (m *taintModule) MailScope() module.MailScope       { return m.mail }

func TestToolTaintAndMailScope(t *testing.T) {
	s, _ := module.NewSet(
		&taintModule{capModule: capModule{name: "mail"}, taint: agenttools.SourceTable{"read_mail": {Mail: true}},
			mail: module.MailScope{Tools: []string{"read_mail"}, JobKinds: []string{"mail.", "gmail."}, SubjectKinds: []string{"email"}}},
		&capModule{name: "tax"},
		&taintModule{capModule: capModule{name: "payroll"}, taint: agenttools.SourceTable{"payroll_status": {Untrusted: []string{"scan"}}}},
	)
	_ = s.Supply(module.Legacy{Module: "tax", Value: module.Taint{"tax_bescheid": {Untrusted: []string{"scan"}}}},
		module.Legacy{Module: "tax", Value: module.MailScope{JobKinds: []string{"tax.elster_refresh"}}})
	taint, err := s.ToolTaint()
	if err != nil {
		t.Fatal(err)
	}
	if len(taint) != 3 || !taint["read_mail"].Mail || !slices.Equal(taint.Of("tax_bescheid").Untrusted, []string{"scan"}) {
		t.Fatalf("taint = %v", taint)
	}
	ms, err := s.MailScope()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ms.Tools, []string{"read_mail"}) || !slices.Equal(ms.SubjectKinds, []string{"email"}) {
		t.Fatalf("mail scope = %+v", ms)
	}
	for kind, want := range map[string]bool{"mail.sync_account": true, "gmail.label": true, "tax.elster_refresh": true,
		"tax.elster_refresh_all": false, "mailbox.x": false, "gmail": false, "finance.match_receipts": false} {
		if got := ms.Job(kind); got != want {
			t.Errorf("Job(%q) = %v, want %v", kind, got, want)
		}
	}

	dup, _ := module.NewSet(
		&taintModule{capModule: capModule{name: "a"}, taint: agenttools.SourceTable{"x": {}}, mail: module.MailScope{SubjectKinds: []string{"email"}}},
		&taintModule{capModule: capModule{name: "b"}, taint: agenttools.SourceTable{"x": {}}, mail: module.MailScope{SubjectKinds: []string{"email"}}},
	)
	if _, err := dup.ToolTaint(); err == nil || !strings.Contains(err.Error(), "taint of tool") {
		t.Errorf("duplicate taint = %v", err)
	}
	if _, err := dup.MailScope(); err == nil || !strings.Contains(err.Error(), "mail record kind") {
		t.Errorf("duplicate mail kind = %v", err)
	}
}
