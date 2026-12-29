package host_test

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/module"
)

// TestAbsentUnitLeavesNothingBehind: a Build that answers ErrAbsent takes its ports and
// contributions with it, its Bind does not run, the units requiring it are left out unbuilt, and
// the others go on.
func TestAbsentUnitLeavesNothingBehind(t *testing.T) {
	var built, bound []string
	comp := func(name string, absent bool, requires ...string) host.Component {
		return host.Component{Name: name, Requires: requires,
			Build: func(h host.Host) (module.Module, error) {
				built = append(built, name)
				host.Contribute(h, part{name: name})
				if absent {
					host.Provide[greeting](h, hello(name))
					return nil, fmt.Errorf("%w: not configured", host.ErrAbsent)
				}
				return mod(name), nil
			},
			Bind: func(b host.Binder) error {
				bound = append(bound, name)
				if _, ok := host.Use[greeting](b); ok {
					t.Errorf("%s sees the absent unit's port", name)
				}
				return nil
			}}
	}
	g := newGraph(t, comp("a", false), comp("b", true, "a"), comp("c", false, "b"), comp("d", false, "a"))
	compose(t, g)
	if !slices.Equal(built, []string{"a", "b", "d"}) || !slices.Equal(bound, []string{"a", "d"}) {
		t.Fatalf("built %v, bound %v", built, bound)
	}
	var names []string
	for _, m := range g.Modules() {
		names = append(names, m.Name())
	}
	if !slices.Equal(names, []string{"a", "d"}) {
		t.Fatalf("modules %v", names)
	}
	var parts []string
	for _, p := range host.All[part](g) {
		parts = append(parts, p.name)
	}
	if !slices.Equal(parts, []string{"a", "d"}) {
		t.Fatalf("contributions %v", parts)
	}
	abs := g.Absent()
	if len(abs) != 2 || abs[0].Unit != "b" || !errors.Is(abs[0].Err, host.ErrAbsent) || abs[1].Unit != "c" || abs[1].Requires != "b" {
		t.Fatalf("absent %+v", abs)
	}
}
