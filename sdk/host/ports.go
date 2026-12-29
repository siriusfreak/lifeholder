package host

import (
	"cmp"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
)

// Platform is the provider name of the ports the platform publishes (Publish): the registries it
// builds from the modules' capabilities after the units are bound. They need no declaration.
const Platform = ""

// Phase is where the graph is: which calls of the vocabulary are allowed.
type Phase int

const (
	// Declared: the graph exists, nothing is built.
	Declared Phase = iota
	// Building: units run their Build in dependency order.
	Building
	// Binding: every unit is built; units run their Bind in the declared order.
	Binding
	// Bound: the units are composed; only the platform publishes and Lazy getters resolve.
	Bound
)

func (p Phase) String() string {
	switch p {
	case Declared:
		return "declared"
	case Building:
		return "build"
	case Binding:
		return "bind"
	case Bound:
		return "bound"
	}
	return fmt.Sprintf("phase(%d)", int(p))
}

// Error is a misuse of the port vocabulary: a wiring bug the call panics with, and Graph.Build and
// Graph.Bind return as an error.
type Error struct {
	// Unit is the unit that made the call ("" the platform); Step its Build or Bind, when the graph
	// caught it there; Op the call (Provide, Require, ...); Port the port's type.
	Unit string
	Step string
	Op   string
	Port reflect.Type
	Msg  string
}

func (e *Error) Error() string {
	who := "unit " + e.Unit
	if e.Unit == Platform {
		who = "the platform"
	}
	if e.Step != "" {
		who += ": " + e.Step
	}
	op := e.Op
	if e.Port != nil {
		op += "[" + e.Port.String() + "]"
	}
	return fmt.Sprintf("host: %s: %s: %s", who, op, e.Msg)
}

// Ports is a graph's registry of ports and contributions. Its methods are the vocabulary's backend;
// units call the generic functions below.
type Ports struct {
	mu       sync.RWMutex
	phase    Phase
	units    map[string]*unitDecl
	provided map[reflect.Type]provided
	contribs map[reflect.Type][]contribution
	seq      int
	lazies   []lazyUse
	// misses are the Use calls during Build that found no port: checked at the end of Build, so
	// that a port a unit built later provides is a wiring error, not an absent port by build order.
	misses []lazyUse
}

// unitDecl is what a unit declared: its position in the declared order and its edges.
type unitDecl struct {
	index    int
	requires map[string]bool
	uses     map[string]bool
}

type provided struct {
	unit  string
	value any
}

type contribution struct {
	unit  string
	index int // the unit's declared position
	seq   int // the order of the calls
	value any
}

type lazyUse struct {
	unit string
	port reflect.Type
}

func newPorts() *Ports {
	return &Ports{units: map[string]*unitDecl{}, provided: map[reflect.Type]provided{},
		contribs: map[reflect.Type][]contribution{}}
}

// Phase reports where the graph is.
func (p *Ports) Phase() Phase {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.phase
}

func (p *Ports) setPhase(ph Phase) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.phase = ph
}

// declare adds a unit with its edges (NewGraph).
func (p *Ports) declare(name string, index int, requires, uses []string) {
	d := &unitDecl{index: index, requires: map[string]bool{}, uses: map[string]bool{}}
	for _, r := range requires {
		d.requires[r] = true
	}
	for _, u := range uses {
		d.uses[u] = true
	}
	p.units[name] = d
}

// Provider names the unit that provides port t ("" for the platform), false when nobody does yet.
func (p *Ports) Provider(t reflect.Type) (string, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	e, ok := p.provided[t]
	return e.unit, ok
}

// fail panics with the vocabulary's error.
func fail(unit, op string, t reflect.Type, format string, args ...any) {
	panic(&Error{Unit: unit, Op: op, Port: t, Msg: fmt.Sprintf(format, args...)})
}

// isNil reports a nil interface or a typed nil of a nillable kind.
func isNil(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan, reflect.UnsafePointer:
		return rv.IsNil()
	}
	return false
}

// provide records v as unit's port t.
func (p *Ports) provide(unit, op string, t reflect.Type, v any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if unit != Platform && p.phase != Building {
		fail(unit, op, t, "a unit publishes its ports during Build, not during %s", p.phase)
	}
	if unit != Platform && p.units[unit] == nil {
		fail(unit, op, t, "not a unit of this graph")
	}
	if isNil(v) {
		fail(unit, op, t, "refused a nil value (a port that is not there is not provided)")
	}
	if prev, ok := p.provided[t]; ok {
		if prev.unit == unit {
			fail(unit, op, t, "provided twice")
		}
		fail(unit, op, t, "already provided by %s", providerName(prev.unit))
	}
	p.provided[t] = provided{unit: unit, value: v}
}

func providerName(unit string) string {
	if unit == Platform {
		return "the platform"
	}
	return "unit " + unit
}

// reads reports whether unit may read a port of provider in the current phase: its own, the
// platform's, a required unit's, and in Bind also a used unit's.
func (p *Ports) reads(unit, provider string, bind bool) bool {
	if provider == Platform || provider == unit || unit == Platform {
		return true
	}
	d := p.units[unit]
	if d == nil {
		return false
	}
	return d.requires[provider] || (bind && d.uses[provider])
}

// lookup is Require and Use: the port's value, false when nobody provides it. A provider the unit
// did not declare is a wiring error. A unit's Use that finds nothing during Build is remembered for
// checkMisses.
func (p *Ports) lookup(unit, op string, t reflect.Type) (any, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case unit == Platform:
	case p.phase == Building || p.phase == Binding:
	default:
		fail(unit, op, t, "a unit reads ports during Build and Bind (Lazy after that), not when %s", p.phase)
	}
	e, ok := p.provided[t]
	if !ok {
		if unit != Platform && op == "Use" && p.phase == Building {
			p.misses = append(p.misses, lazyUse{unit: unit, port: t})
		}
		return nil, false
	}
	if !p.reads(unit, e.unit, p.phase != Building) {
		d := p.units[unit]
		if p.phase == Building && d != nil && d.uses[e.unit] {
			fail(unit, op, t, "unit %s is only used (soft): read its ports in Bind or through Lazy", e.unit)
		}
		fail(unit, op, t, "provided by unit %s, which unit %s neither requires nor uses", e.unit, unit)
	}
	return e.value, true
}

// lazy returns the getter of a Lazy port; its declaration is checked at the end of Bind.
func (p *Ports) lazy(unit string, t reflect.Type) func() (any, bool) {
	p.mu.Lock()
	if unit != Platform && p.phase != Building && p.phase != Binding {
		p.mu.Unlock()
		fail(unit, "Lazy", t, "a unit asks for its Lazy ports during Build or Bind, not when %s", p.phase)
	}
	p.lazies = append(p.lazies, lazyUse{unit: unit, port: t})
	p.mu.Unlock()
	var got atomic.Pointer[any]
	return func() (any, bool) {
		if v := got.Load(); v != nil {
			return *v, true
		}
		p.mu.RLock()
		e, ok := p.provided[t]
		p.mu.RUnlock()
		if !ok {
			return nil, false
		}
		got.Store(&e.value)
		return e.value, true
	}
}

// checkLazies refuses a Lazy port whose provider the unit did not declare (end of Bind): the edge
// is soft, but it is part of the graph.
func (p *Ports) checkLazies() *Error {
	p.mu.RLock()
	defer p.mu.RUnlock()
	for _, l := range p.lazies {
		e, ok := p.provided[l.port]
		if ok && !p.reads(l.unit, e.unit, true) {
			return &Error{Unit: l.unit, Step: "bind", Op: "Lazy", Port: l.port,
				Msg: fmt.Sprintf("provided by unit %s, which unit %s neither requires nor uses", e.unit, l.unit)}
		}
	}
	return nil
}

// checkMisses refuses a Use during Build that found nothing although a unit built later provides
// the port (end of Build): the unit read it before its provider existed, so it saw the port absent
// only because of the build order. Its provider must be required, or the port read in Bind or
// through Lazy.
func (p *Ports) checkMisses() *Error {
	p.mu.RLock()
	defer p.mu.RUnlock()
	for _, m := range p.misses {
		e, ok := p.provided[m.port]
		if !ok || e.unit == Platform {
			continue
		}
		msg := fmt.Sprintf("found nothing, but unit %s, built later, provides it: require it, or read it in Bind or through Lazy", e.unit)
		if e.unit == m.unit {
			msg = "found nothing: the unit provides it itself, later in its Build"
		}
		return &Error{Unit: m.unit, Step: "build", Op: "Use", Port: m.port, Msg: msg}
	}
	return nil
}

// Unresolved lists the Lazy ports nobody provides, as "unit: port" ("platform: port" for the
// platform's own), in the order they were asked for. Once the platform has published everything,
// an entry is a getter that will never answer.
func (p *Ports) Unresolved() []string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	var out []string
	seen := map[lazyUse]bool{}
	for _, l := range p.lazies {
		if _, ok := p.provided[l.port]; ok || seen[l] {
			continue
		}
		seen[l] = true
		who := l.unit
		if who == Platform {
			who = "platform"
		}
		out = append(out, who+": "+l.port.String())
	}
	return out
}

// drop forgets what unit provided, contributed and asked for during its Build: a unit that turned
// out absent (ErrAbsent) leaves nothing behind.
func (p *Ports) drop(unit string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for t, e := range p.provided {
		if e.unit == unit {
			delete(p.provided, t)
		}
	}
	for t, cs := range p.contribs {
		p.contribs[t] = slices.DeleteFunc(cs, func(c contribution) bool { return c.unit == unit })
	}
	keep := func(l lazyUse) bool { return l.unit == unit }
	p.lazies = slices.DeleteFunc(p.lazies, keep)
	p.misses = slices.DeleteFunc(p.misses, keep)
}

// contribute records v as one of unit's contributions to the extension point t.
func (p *Ports) contribute(unit string, t reflect.Type, v any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.phase != Building {
		fail(unit, "Contribute", t, "a unit contributes during Build (so that every Bind sees it), not during %s", p.phase)
	}
	d := p.units[unit]
	if d == nil {
		fail(unit, "Contribute", t, "not a unit of this graph")
	}
	if isNil(v) {
		fail(unit, "Contribute", t, "refused a nil contribution")
	}
	p.seq++
	p.contribs[t] = append(p.contribs[t], contribution{unit: unit, index: d.index, seq: p.seq, value: v})
}

// Contribution is one contribution with the unit that made it.
type Contribution[T any] struct {
	Unit  string
	Value T
}

// all lists the contributions to t in the declared order of their units, each unit's in the order
// of its calls.
func (p *Ports) all(unit string, t reflect.Type) []contribution {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.phase == Declared || p.phase == Building {
		fail(unit, "All", t, "contributions are complete only once every unit is built (Bind), not during %s", p.phase)
	}
	out := slices.Clone(p.contribs[t])
	slices.SortStableFunc(out, func(a, b contribution) int { return cmp.Or(cmp.Compare(a.index, b.index), cmp.Compare(a.seq, b.seq)) })
	return out
}

// Provide publishes v as h's unit's port T during Build (ADR 0001 §4). A nil value is refused: a
// port that is not there is not provided, so Use reports it absent instead of handing out a typed
// nil. One unit provides each port.
func Provide[T any](h Node, v T) {
	h.Ports().provide(h.Unit(), "Provide", reflect.TypeFor[T](), v)
}

// Publish is Provide for the platform: what it builds from the modules once they are bound (the
// refs registry, the tool registries, the decision engine), read by the units through Lazy.
func Publish[T any](p *Ports, v T) {
	p.provide(Platform, "Publish", reflect.TypeFor[T](), v)
}

// Require reads port T, which a unit h's unit requires (or, in Bind, uses) provides, or the
// platform. Nobody providing it is a wiring error.
func Require[T any](h Node) T {
	t := reflect.TypeFor[T]()
	p := h.Ports()
	v, ok := p.lookup(h.Unit(), "Require", t)
	if !ok {
		if p.Phase() == Building {
			fail(h.Unit(), "Require", t, "no unit provides it so far (a unit built later does only if this one requires it)")
		}
		fail(h.Unit(), "Require", t, "no unit provides it")
	}
	return v.(T)
}

// Use reads port T as a soft dependency: (zero, false) when no unit provides it. During Build it
// sees the required units only; the used ones are read in Bind or through Lazy. A Use during Build
// that finds nothing although a unit built later provides T is a wiring error, which Graph.Build
// returns once every unit is built (the answer must not depend on the build order).
func Use[T any](h Node) (T, bool) {
	v, ok := h.Ports().lookup(h.Unit(), "Use", reflect.TypeFor[T]())
	if !ok {
		var zero T
		return zero, false
	}
	return v.(T), true
}

// Lazy returns a getter of port T for a unit that cannot wait for its provider to be built: the
// way through a construction cycle (two units that each need the other) and to what the platform
// publishes after Bind. The getter answers (zero, false) until the port exists, then the port. The
// provider must be a unit h's unit requires or uses (checked at the end of Bind), or the platform.
func Lazy[T any](h Node) func() (T, bool) {
	get := h.Ports().lazy(h.Unit(), reflect.TypeFor[T]())
	return func() (T, bool) {
		v, ok := get()
		if !ok {
			var zero T
			return zero, false
		}
		return v.(T), true
	}
}

// Contribute adds v to the extension point T during Build: one of many providers (ADR 0001 §4: a
// derived-record hook, an export part, a notification subject, a Home card). The unit owning the
// extension point reads them with All in its Bind.
func Contribute[T any](h Node, v T) {
	h.Ports().contribute(h.Unit(), reflect.TypeFor[T](), v)
}

// All reads the contributions to the extension point T, once every unit is built (Bind and
// after): in the declared order of the contributing units, each unit's in the order it made them.
func All[T any](h Node) []T {
	cs := h.Ports().all(h.Unit(), reflect.TypeFor[T]())
	out := make([]T, len(cs))
	for i, c := range cs {
		out[i] = c.value.(T)
	}
	return out
}

// Contributions is All with the contributing units.
func Contributions[T any](h Node) []Contribution[T] {
	cs := h.Ports().all(h.Unit(), reflect.TypeFor[T]())
	out := make([]Contribution[T], len(cs))
	for i, c := range cs {
		out[i] = Contribution[T]{Unit: c.unit, Value: c.value.(T)}
	}
	return out
}
