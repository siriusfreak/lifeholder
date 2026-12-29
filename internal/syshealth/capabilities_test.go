package syshealth

import (
	"strings"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/module"
)

// declaredAs is the service's table as modules would declare it.
func declaredAs() []module.HealthSource {
	var out []module.HealthSource
	for _, s := range sources {
		out = append(out, module.HealthSource{Key: s.Key, Kinds: append([]string{}, s.Kinds...), StaleAfter: s.StaleAfter,
			Integration: s.Integration, PerMember: s.PerMember})
	}
	return out
}

func TestCheckSources(t *testing.T) {
	var m Module
	if err := m.CheckSources(declaredAs()); err != nil {
		t.Fatal(err)
	}
	// Order of the sources and of their kinds is the service's business.
	d := declaredAs()
	d[0], d[1] = d[1], d[0]
	d[0].Kinds = append(d[0].Kinds[1:], d[0].Kinds[0])
	if err := m.CheckSources(d); err != nil {
		t.Fatalf("reordered: %v", err)
	}
	for name, change := range map[string]func([]module.HealthSource) []module.HealthSource{
		"missing": func(d []module.HealthSource) []module.HealthSource { return d[1:] },
		"extra": func(d []module.HealthSource) []module.HealthSource {
			return append(d, module.HealthSource{Key: "imap"})
		},
		"kinds":    func(d []module.HealthSource) []module.HealthSource { d[0].Kinds = d[0].Kinds[1:]; return d },
		"stale":    func(d []module.HealthSource) []module.HealthSource { d[0].StaleAfter += time.Hour; return d },
		"member":   func(d []module.HealthSource) []module.HealthSource { d[0].PerMember = !d[0].PerMember; return d },
		"outside":  func(d []module.HealthSource) []module.HealthSource { d[0].Integration = !d[0].Integration; return d },
		"renamed":  func(d []module.HealthSource) []module.HealthSource { d[0].Key += "2"; return d },
		"emptying": func([]module.HealthSource) []module.HealthSource { return nil },
	} {
		if err := m.CheckSources(change(declaredAs())); err == nil || !strings.Contains(err.Error(), "health sources differ") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	// The module's own part of the table.
	for _, s := range m.HealthSources() {
		if def := defOf(s.Key); def.Integration != s.Integration || len(def.Kinds) != 0 {
			t.Errorf("%s differs from the table", s.Key)
		}
	}
}
