// Package moduletest checks the rules of the module contract that only a test can see. It is for
// tests: the composition root's over the composed app, a unit's over its own module.
//
// Stability: experimental
package moduletest

import (
	"reflect"
	"slices"
	"testing"

	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
)

// JobKinds lists the River job kinds m registers (its workers, aliases included), sorted. River
// keeps them to itself (Workers.workersMap), so they are read by reflection; a River version that
// moves them fails the test loudly instead of passing it.
func JobKinds(t testing.TB, m module.Module) []string {
	t.Helper()
	c := jobs.NewCollector()
	if err := m.Jobs(c); err != nil {
		t.Fatalf("module %s: jobs: %v", m.Name(), err)
	}
	return workerKinds(t, c.Workers())
}

func workerKinds(t testing.TB, w *river.Workers) []string {
	t.Helper()
	v := reflect.ValueOf(w).Elem().FieldByName("workersMap")
	if !v.IsValid() || v.Kind() != reflect.Map || v.Type().Key().Kind() != reflect.String {
		t.Fatal("river.Workers has no workersMap of kinds: update moduletest.JobKinds for this River version")
	}
	var out []string
	for _, k := range v.MapKeys() {
		out = append(out, k.String())
	}
	slices.Sort(out)
	return out
}

// CheckJobKinds fails t for every job kind of a module of s outside its namespace (ADR 0002 §2: a
// module's kinds start with "<module>.", as its event kinds do), unless grandfathered lists it for
// that module. A grandfathered kind the module no longer registers fails too, so the table only
// shrinks.
func CheckJobKinds(t testing.TB, s *module.Set, grandfathered map[string][]string) {
	t.Helper()
	seen := map[string]bool{}
	for _, m := range s.Modules() {
		for _, k := range JobKinds(t, m) {
			switch {
			case module.OwnsJobKind(m.Name(), k):
			case slices.Contains(grandfathered[m.Name()], k):
				seen[m.Name()+" "+k] = true
			default:
				t.Errorf("module %s: job kind %q outside its namespace %q", m.Name(), k, m.Name()+".")
			}
		}
	}
	for mod, kinds := range grandfathered {
		for _, k := range kinds {
			if !seen[mod+" "+k] {
				t.Errorf("grandfathered job kind %q of module %s is gone (or inside the namespace now): delete its entry", k, mod)
			}
		}
	}
}
