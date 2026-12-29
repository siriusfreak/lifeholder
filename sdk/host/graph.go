package host

import (
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/siriusfreak/lifeholder/sdk/module"
)

// Component is one unit of the graph (ADR 0001 §5): a core module of the composition root today,
// later a pack or plugin from its manifest.
type Component struct {
	// Name is the unit id and its module's name (^[a-z][a-z0-9]*$).
	Name string
	// Requires are the units built before this one, whose ports Build reads (hard edges).
	Requires []string
	// Uses are the units read only in Bind or through Lazy (soft edges): they order nothing, so two
	// units may use each other.
	Uses []string
	// Build makes the unit's module from h. The module is a port of the unit under its concrete
	// type (Require[*finance.Module]).
	Build func(h Host) (module.Module, error)
	// Bind runs once every unit is built, in the declared order (nil: nothing to bind).
	Bind func(b Binder) error
}

var namePattern = regexp.MustCompile(`^[a-z][a-z0-9]*$`)

// ErrAbsent from a unit's Build leaves the unit out of the process instead of failing it (a plugin
// that is not configured or does not apply, ADR 0001 §3): what it provided or contributed during
// its Build is dropped, its Bind does not run, and every unit that requires it is left out too
// without being built. Wrap it with the reason (fmt.Errorf("%w: ...", ErrAbsent)).
var ErrAbsent = errors.New("host: unit absent")

// Absent is a unit the graph left out: Err is its Build's ErrAbsent, or Requires names the absent
// unit it requires.
type Absent struct {
	Unit     string
	Requires string
	Err      error
}

// Graph builds its components in dependency order and binds them. Its declared order is the order
// of the modules (module.Set: start, routes, capabilities) and of the contributions; the build order
// is topological by Requires, ties in the declared order.
type Graph struct {
	comps   []Component
	order   []int
	ports   *Ports
	hosts   []Host
	modules []module.Module
	absent  []Absent
}

// NewGraph checks the components: valid, unique names; Requires and Uses name components of the
// graph, never the component itself or the same one twice; no cycle of Requires (a cycle is broken
// with Uses and Lazy).
func NewGraph(comps ...Component) (*Graph, error) {
	g := &Graph{comps: slices.Clone(comps), ports: newPorts()}
	index := map[string]int{}
	for i, c := range g.comps {
		if !namePattern.MatchString(c.Name) {
			return nil, fmt.Errorf("host: invalid unit name %q", c.Name)
		}
		if _, dup := index[c.Name]; dup {
			return nil, fmt.Errorf("host: unit %s declared twice", c.Name)
		}
		if c.Build == nil {
			return nil, fmt.Errorf("host: unit %s has no Build", c.Name)
		}
		index[c.Name] = i
	}
	for i, c := range g.comps {
		seen := map[string]string{}
		for _, edge := range []struct {
			kind  string
			names []string
		}{{"requires", c.Requires}, {"uses", c.Uses}} {
			for _, n := range edge.names {
				if _, ok := index[n]; !ok {
					return nil, fmt.Errorf("host: unit %s %s %s, which is not a unit of the graph", c.Name, edge.kind, n)
				}
				if n == c.Name {
					return nil, fmt.Errorf("host: unit %s %s itself", c.Name, edge.kind)
				}
				if prev, dup := seen[n]; dup {
					return nil, fmt.Errorf("host: unit %s names %s twice (%s and %s)", c.Name, n, prev, edge.kind)
				}
				seen[n] = edge.kind
			}
		}
		g.ports.declare(c.Name, i, c.Requires, c.Uses)
	}
	order, err := buildOrder(g.comps, index)
	if err != nil {
		return nil, err
	}
	g.order = order
	return g, nil
}

// buildOrder is Kahn's order over Requires, always taking the first ready unit in the declared
// order; a cycle is reported along its path.
func buildOrder(comps []Component, index map[string]int) ([]int, error) {
	waiting := make([]int, len(comps))
	dependents := make([][]int, len(comps))
	for i, c := range comps {
		waiting[i] = len(c.Requires)
		for _, r := range c.Requires {
			dependents[index[r]] = append(dependents[index[r]], i)
		}
	}
	done := make([]bool, len(comps))
	order := make([]int, 0, len(comps))
	for len(order) < len(comps) {
		next := -1
		for i := range comps {
			if !done[i] && waiting[i] == 0 {
				next = i
				break
			}
		}
		if next < 0 {
			return nil, fmt.Errorf("host: the requires edges form a cycle: %s (break it with uses and Lazy)",
				cyclePath(comps, index, done))
		}
		done[next] = true
		order = append(order, next)
		for _, d := range dependents[next] {
			waiting[d]--
		}
	}
	return order, nil
}

// cyclePath walks the Requires of the units left over until one repeats.
func cyclePath(comps []Component, index map[string]int, done []bool) string {
	start := slices.Index(done, false)
	var path []string
	at := map[int]int{}
	for i := start; ; {
		if p, ok := at[i]; ok {
			return strings.Join(append(path[p:], comps[i].Name), " → ")
		}
		at[i] = len(path)
		path = append(path, comps[i].Name)
		for _, r := range comps[i].Requires {
			if j := index[r]; !done[j] {
				i = j
				break
			}
		}
	}
}

// Order lists the units in build order.
func (g *Graph) Order() []string {
	out := make([]string, len(g.order))
	for i, idx := range g.order {
		out[i] = g.comps[idx].Name
	}
	return out
}

// Names lists the units in the declared order.
func (g *Graph) Names() []string {
	out := make([]string, len(g.comps))
	for i, c := range g.comps {
		out[i] = c.Name
	}
	return out
}

// Ports is the graph's registry; Unit is the platform's (""): the Graph is the platform's Node.
func (g *Graph) Ports() *Ports { return g.ports }

// Unit implements Node: the graph speaks for the platform.
func (g *Graph) Unit() string { return Platform }

// Build runs every unit's Build in build order with the Host newHost makes for it (whose Unit must
// be the unit's name and whose Ports the graph's) and records its module. It stops at the first
// failure; once every unit is built it refuses a Use that found nothing a later unit provides.
func (g *Graph) Build(newHost func(unit string) Host) error {
	if g.ports.Phase() != Declared {
		return errors.New("host: the graph is built already")
	}
	g.hosts = make([]Host, len(g.comps))
	g.modules = make([]module.Module, len(g.comps))
	g.ports.setPhase(Building)
	gone := map[string]bool{}
	for _, i := range g.order {
		c := g.comps[i]
		if r := slices.IndexFunc(c.Requires, func(r string) bool { return gone[r] }); r >= 0 {
			gone[c.Name] = true
			g.absent = append(g.absent, Absent{Unit: c.Name, Requires: c.Requires[r]})
			continue
		}
		h := newHost(c.Name)
		if h == nil || h.Unit() != c.Name || h.Ports() != g.ports {
			return fmt.Errorf("host: unit %s: its host does not belong to it", c.Name)
		}
		g.hosts[i] = h
		m, err := run(c.Name, "build", func() (module.Module, error) { return c.Build(h) })
		if errors.Is(err, ErrAbsent) {
			g.ports.drop(c.Name)
			gone[c.Name] = true
			g.absent = append(g.absent, Absent{Unit: c.Name, Err: err})
			continue
		}
		if err != nil {
			return err
		}
		if isNil(m) {
			return fmt.Errorf("host: unit %s: build returned no module", c.Name)
		}
		if m.Name() != c.Name {
			return fmt.Errorf("host: unit %s: build returned module %q", c.Name, m.Name())
		}
		if _, err := run(c.Name, "build", func() (module.Module, error) {
			g.ports.provide(c.Name, "Build", reflect.TypeOf(m), m)
			return nil, nil
		}); err != nil {
			return err
		}
		g.modules[i] = m
	}
	if e := g.ports.checkMisses(); e != nil {
		return e
	}
	g.ports.setPhase(Binding)
	return nil
}

// Bind runs every unit's Bind in the declared order, then checks the units' Lazy ports against
// their declared edges. Afterwards only the platform publishes.
func (g *Graph) Bind() error {
	if g.ports.Phase() != Binding {
		return fmt.Errorf("host: Bind when the graph is %s (Build first, Bind once)", g.ports.Phase())
	}
	for i, c := range g.comps {
		if c.Bind == nil || g.modules[i] == nil {
			continue
		}
		h := g.hosts[i]
		if _, err := run(c.Name, "bind", func() (module.Module, error) { return nil, c.Bind(h) }); err != nil {
			return err
		}
	}
	if e := g.ports.checkLazies(); e != nil {
		return e
	}
	g.ports.setPhase(Bound)
	return nil
}

// Modules are the built modules in the declared order (after Build), the absent units' left out.
func (g *Graph) Modules() []module.Module {
	return slices.DeleteFunc(slices.Clone(g.modules), func(m module.Module) bool { return m == nil })
}

// Absent are the units Build left out, in build order.
func (g *Graph) Absent() []Absent { return slices.Clone(g.absent) }

// run calls f and turns a panic of the vocabulary into its *Error, with the unit's step; any other
// panic is a bug and goes on. An error of the unit itself is wrapped with the unit and step.
func run(unit, step string, f func() (module.Module, error)) (m module.Module, err error) {
	defer func() {
		if p := recover(); p != nil {
			e, ok := p.(*Error)
			if !ok {
				panic(p)
			}
			if e.Step == "" {
				e.Step = step
			}
			m, err = nil, e
		}
	}()
	m, err = f()
	if err != nil {
		var e *Error
		if errors.As(err, &e) {
			return nil, err
		}
		return nil, fmt.Errorf("unit %s: %s: %w", unit, step, err)
	}
	return m, nil
}
