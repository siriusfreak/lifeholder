package server

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// TestOptionalComponents pins which components may be disabled (ADR 0001 §6). None of the
// never-optional list may be; the others are optional once every unit that needs them tolerates
// their absence. A change here is a change of what an installation may leave out: review it with
// the gating test.
func TestOptionalComponents(t *testing.T) {
	never := []string{"identity", "documents", "finance", "tasks", "search", "agent", "pipelines", "notify", "mcp",
		"history", "fx", "syshealth", "comments", "export", "llmlog", "share", "cash", "budget", "networth", "reports",
		"forecast", "mail"}
	// Not on the list, but still needed by a never-optional unit (or, for drive and calendar, by
	// syshealth's table of health sources): optional once those consumers tolerate their absence.
	notYet := []string{"drive", "invest", "shipments", "payroll", "calendar", "subscriptions", "receivables"}
	want := []string{"tax", "taxworkroom", "taxpurchases", "taxinsurance", "taxextras", "taxunterhalt", "taxbescheid",
		"taxtrips", "health", "inventory", "cases", "prices", "dunning", "rent", "pension", "permits", "emergency", "fees",
		"retention", "utilities", "settle"}
	got := optionalUnits(components())
	if !slices.Equal(got, want) {
		t.Errorf("optional components\n got %v\nwant %v", got, want)
	}
	for _, c := range components() {
		switch {
		case slices.Contains(never, c.name) && c.optional:
			t.Errorf("%s is never optional (ADR 0001 §6)", c.name)
		case !slices.Contains(never, c.name) && !slices.Contains(notYet, c.name) && !c.optional:
			t.Errorf("%s is neither optional nor listed as not optional yet", c.name)
		}
	}
	// Every optional component can go alone: no never-optional unit requires it, directly or not.
	for _, name := range want {
		if _, err := planUnits(components(), profileOfficial, name); err != nil {
			t.Errorf("disable %s: %v", name, err)
		}
	}
}

// probeComponents is a small graph for the planner: b requires a, c wants a, d uses b, e is
// never optional and requires f; f is optional.
func probeComponents() []component {
	return []component{
		{name: "a", optional: true},
		{name: "b", optional: true, requires: []string{"a"}},
		{name: "c", optional: true, wants: []string{"a"}},
		{name: "d", uses: []string{"b"}},
		{name: "e", requires: []string{"f"}},
		{name: "f", optional: true},
	}
}

func TestPlanUnits(t *testing.T) {
	t.Run("nothing disabled", func(t *testing.T) {
		p, err := planUnits(probeComponents(), profileOfficial, "  ")
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(p.enabled, []string{"a", "b", "c", "d", "e", "f"}) || len(p.off) != 0 || len(p.absentUnits()) != 0 {
			t.Fatalf("plan = %+v", p)
		}
	})
	t.Run("a requires edge propagates, wants and uses do not", func(t *testing.T) {
		p, err := planUnits(probeComponents(), profileOfficial, "A")
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(p.enabled, []string{"c", "d", "e", "f"}) {
			t.Errorf("enabled = %v", p.enabled)
		}
		if want := []unitOff{{unit: "a"}, {unit: "b", requires: "a"}}; !slices.Equal(p.off, want) {
			t.Errorf("off = %+v, want %+v", p.off, want)
		}
		if p.off[0].reason() != "configuration" || p.off[1].reason() != "dependency" {
			t.Errorf("reasons %q %q", p.off[0].reason(), p.off[1].reason())
		}
		if !p.absent("a") || !p.absent("b") || p.absent("c") || p.absent("actions") {
			t.Errorf("absent: a %v b %v c %v actions %v", p.absent("a"), p.absent("b"), p.absent("c"), p.absent("actions"))
		}
		// The graph's view: c no longer requires a, d no longer uses b.
		for _, hc := range p.graphComponents(probeComponents()) {
			if (hc.Name == "c" || hc.Name == "d") && len(slices.Concat(hc.Requires, hc.Uses)) > 0 {
				t.Errorf("%s keeps edges %v %v", hc.Name, hc.Requires, hc.Uses)
			}
		}
		if mods := p.EnabledModules(context.Background(), scope.Scope{}); !slices.Equal(mods, []string{"c", "d", "e", "f"}) {
			t.Errorf("enabled modules %v", mods)
		}
	})
	t.Run("wanted units are built first when they are there", func(t *testing.T) {
		p, err := planUnits(probeComponents(), profileOfficial, "")
		if err != nil {
			t.Fatal(err)
		}
		for _, hc := range p.graphComponents(probeComponents()) {
			if hc.Name == "c" && !slices.Equal(hc.Requires, []string{"a"}) {
				t.Errorf("c requires %v, want [a]", hc.Requires)
			}
			if hc.Name == "d" && !slices.Equal(hc.Uses, []string{"b"}) {
				t.Errorf("d uses %v, want [b]", hc.Uses)
			}
		}
	})
	t.Run("lists", func(t *testing.T) {
		if got := parseUnitList("a, b\tc,,a  B\r\nd"); !slices.Equal(got, []string{"a", "b", "c", "d"}) {
			t.Errorf("parse = %v", got)
		}
	})
	for _, tc := range []struct{ name, disable, want string }{
		{"unknown unit", "a,zz", `LIFEHOLDER_DISABLE: unknown unit "zz" (the units that may be disabled: a, b, c, f)`},
		{"never optional", "d", "LIFEHOLDER_DISABLE: unit d may not be disabled"},
		{"a never-optional unit's hard dependency", "f", "LIFEHOLDER_DISABLE: unit e requires f, which is disabled, and e may not be disabled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := planUnits(probeComponents(), profileOfficial, tc.disable)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %v, want %q", err, tc.want)
			}
		})
	}
	t.Run("a profile without a hard dependency", func(t *testing.T) {
		noA := buildProfile{name: "probe", has: func(c component) bool { return c.name != "a" }}
		_, err := planUnits(probeComponents(), noA, "")
		if err == nil || !strings.Contains(err.Error(), "profile probe: unit b requires a, which the profile leaves out") {
			t.Fatalf("error %v", err)
		}
		noAB := buildProfile{name: "probe", has: func(c component) bool { return c.name != "a" && c.name != "b" }}
		p, err := planUnits(probeComponents(), noAB, "")
		if err != nil {
			t.Fatal(err)
		}
		// Left out by the profile is not disabled: the binary does not hold it.
		if len(p.off) != 0 || !p.absent("a") || !slices.Equal(p.absentUnits(), []string{"a", "b"}) {
			t.Errorf("plan = %+v", p)
		}
		if _, err := planUnits(probeComponents(), noAB, "a"); err == nil || !strings.Contains(err.Error(), `unknown unit "a"`) {
			t.Errorf("disabling a unit the profile leaves out: %v", err)
		}
	})
}

// TestDisableStopsTheStart: a LIFEHOLDER_DISABLE the planner refuses stops newApp first, before
// the configuration is read or the database touched (no migration on a misconfigured start).
func TestDisableStopsTheStart(t *testing.T) {
	for _, v := range []string{"finance", "nosuchunit"} {
		_, err := newApp(context.Background(), func(k string) string {
			if k == disableEnv {
				return v
			}
			return ""
		}, &strings.Builder{})
		if err == nil || !strings.Contains(err.Error(), "LIFEHOLDER_DISABLE") {
			t.Errorf("LIFEHOLDER_DISABLE=%s: %v", v, err)
		}
	}
}
