package server

import (
	"slices"
	"testing"

	"github.com/siriusfreak/lifeholder/gen/go/lhtools"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
)

// The generated tools' taint is declared in their proto options (ADR 0001 §9): every generated tool
// has a declaration, and it is what the composed app marks a session with when the tool is called
// (the hand entries it replaces said the same), so no tool's taint changes.
func TestDeclaredTaintIsTheComposedTaint(t *testing.T) {
	declared := coreTools{}.ToolTaint()
	if len(declared) != len(lhtools.Specs) {
		t.Fatalf("%d declarations for %d generated tools", len(declared), len(lhtools.Specs))
	}
	e := newE2E(t)
	composed := mcpPolicy(e.app.mailScope.Tools, e.app.toolTaint).Sources
	for _, s := range lhtools.Specs {
		name := s.Tool.GetName()
		d, ok := declared[name]
		if !ok {
			t.Errorf("%s: no declaration", name)
			continue
		}
		got, want := agenttools.SourceTable{name: d}.Of(name), composed.Of(name)
		if got.Mail != want.Mail || !slices.Equal(got.Untrusted, want.Untrusted) {
			t.Errorf("%s: declared %+v, the composed app marks %+v", name, got, want)
		}
	}
}

// A unit the process does not build takes its tools' declarations with it (ADR 0001 §6).
func TestDeclaredTaintOfAbsentUnits(t *testing.T) {
	got := coreTools{absent: func(unit string) bool { return unit == "budget" }}.ToolTaint()
	for _, name := range []string{"budget_status", "budget_plan_change"} {
		if _, ok := got[name]; ok {
			t.Errorf("%s of the absent budget unit is declared", name)
		}
	}
	if _, ok := got["list_tasks"]; !ok {
		t.Error("list_tasks is missing")
	}
}
