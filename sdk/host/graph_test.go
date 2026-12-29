package host_test

import (
	"errors"
	"log/slog"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/blob"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/crypto"
	"github.com/siriusfreak/lifeholder/sdk/db"
	"github.com/siriusfreak/lifeholder/sdk/embed"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/pack"
	"github.com/siriusfreak/lifeholder/sdk/region"
)

// fakeHost is a Host without platform services: the graph tests use the port vocabulary only.
type fakeHost struct {
	unit  string
	ports *host.Ports
}

func (h fakeHost) Unit() string                              { return h.unit }
func (h fakeHost) Ports() *host.Ports                        { return h.ports }
func (fakeHost) Getenv(string) string                        { return "" }
func (fakeHost) DB() db.DB                                   { return nil }
func (fakeHost) Scoped() db.Scoped                           { return nil }
func (fakeHost) Blobs() blob.Store                           { return nil }
func (fakeHost) Sealer() *crypto.Sealer                      { return nil }
func (fakeHost) Events() events.Publisher                    { return nil }
func (fakeHost) Jobs() *jobs.Deferred                        { return nil }
func (fakeHost) LLM() *llm.Extractor                         { return nil }
func (fakeHost) Embedder() (embed.Embedder, bool)            { return nil, false }
func (fakeHost) HTTPClient(time.Duration) *http.Client       { return nil }
func (fakeHost) PublicHTTPClient(time.Duration) *http.Client { return nil }
func (fakeHost) Regions() region.Resolver                    { return nil }
func (fakeHost) Packs() pack.Resolver                        { return nil }
func (fakeHost) Planner() agenttools.Planner                 { return nil }
func (fakeHost) Clock() clock.Clock                          { return clock.System{} }
func (fakeHost) Location() *time.Location                    { return time.UTC }
func (fakeHost) Logger() *slog.Logger                        { return slog.Default() }
func (fakeHost) Tracer() trace.TracerProvider                { return nil }

var _ host.Host = fakeHost{}

// unit is a module named after its component. A built module is a port of its unit under its
// concrete type, so every unit of a test has a type of its own: K tells them apart (mod).
type unit[K any] struct {
	module.Base
	name string
}

func (u *unit[K]) Name() string                       { return u.name }
func (u *unit[K]) Routes(*http.ServeMux, httpx.Chain) {}

type (
	kA     struct{}
	kB     struct{}
	kC     struct{}
	kD     struct{}
	kE     struct{}
	kOther struct{}
)

// mod is the module of the unit name, of a type no other unit name shares.
func mod(name string) module.Module {
	switch name {
	case "a", "finance":
		return &unit[kA]{name: name}
	case "b", "tasks":
		return &unit[kB]{name: name}
	case "c", "fx", "search":
		return &unit[kC]{name: name}
	case "d", "budget", "export":
		return &unit[kD]{name: name}
	case "e", "mail":
		return &unit[kE]{name: name}
	}
	return &unit[kOther]{name: name}
}

// peered is a module that read another unit's module (the Lazy test).
type peered[K any] struct {
	unit[K]
	peer func() (module.Module, bool)
}

// greeting is a port a unit publishes.
type greeting interface{ Hello() string }

type hello string

func (h hello) Hello() string { return string(h) }

// part is an extension point the tests contribute to.
type part struct{ name string }

func newGraph(t *testing.T, comps ...host.Component) *host.Graph {
	t.Helper()
	g, err := host.NewGraph(comps...)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func build(g *host.Graph) error {
	return g.Build(func(name string) host.Host { return fakeHost{unit: name, ports: g.Ports()} })
}

func compose(t *testing.T, g *host.Graph) {
	t.Helper()
	if err := build(g); err != nil {
		t.Fatal(err)
	}
	if err := g.Bind(); err != nil {
		t.Fatal(err)
	}
}

func plain(name string, requires ...string) host.Component {
	return host.Component{Name: name, Requires: requires,
		Build: func(host.Host) (module.Module, error) { return mod(name), nil }}
}

func TestBuildOrderIsTopologicalWithDeclaredTies(t *testing.T) {
	var built []string
	c := func(name string, requires ...string) host.Component {
		return host.Component{Name: name, Requires: requires, Build: func(host.Host) (module.Module, error) {
			built = append(built, name)
			return mod(name), nil
		}}
	}
	// d needs c, which is declared after it; a and b have no edges and keep their order.
	g := newGraph(t, c("a"), c("d", "c"), c("b"), c("c", "a"), c("e", "d", "b"))
	want := []string{"a", "b", "c", "d", "e"}
	if got := g.Order(); !slices.Equal(got, want) {
		t.Fatalf("order %v, want %v", got, want)
	}
	compose(t, g)
	if !slices.Equal(built, want) {
		t.Fatalf("built %v, want %v", built, want)
	}
	var names []string
	for _, m := range g.Modules() {
		names = append(names, m.Name())
	}
	if want := []string{"a", "d", "b", "c", "e"}; !slices.Equal(names, want) || !slices.Equal(g.Names(), want) {
		t.Fatalf("modules %v, names %v: want the declared order %v", names, g.Names(), want)
	}
}

func TestNewGraphRefusesBadDeclarations(t *testing.T) {
	ok := func(host.Host) (module.Module, error) { return nil, nil }
	for name, tc := range map[string]struct {
		comps []host.Component
		want  string
	}{
		"name":         {[]host.Component{{Name: "Finance", Build: ok}}, `invalid unit name "Finance"`},
		"duplicate":    {[]host.Component{{Name: "a", Build: ok}, {Name: "a", Build: ok}}, "unit a declared twice"},
		"no build":     {[]host.Component{{Name: "a"}}, "unit a has no Build"},
		"unknown":      {[]host.Component{{Name: "a", Requires: []string{"x"}, Build: ok}}, "requires x, which is not a unit"},
		"unknown uses": {[]host.Component{{Name: "a", Uses: []string{"x"}, Build: ok}}, "uses x, which is not a unit"},
		"self":         {[]host.Component{{Name: "a", Uses: []string{"a"}, Build: ok}}, "unit a uses itself"},
		"twice": {[]host.Component{{Name: "a", Build: ok}, {Name: "b", Requires: []string{"a"}, Uses: []string{"a"}, Build: ok}},
			"unit b names a twice"},
		"cycle": {[]host.Component{plain("a", "c"), plain("b", "a"), plain("c", "b"), plain("d")},
			"cycle: a → c → b → a"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := host.NewGraph(tc.comps...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err %v, want %q", err, tc.want)
			}
		})
	}
}

// TestLazyCyclesResolve: two units that each need the other cannot both be built first. One
// requires the other (a hard edge), the other uses it back through a Lazy getter, which answers once
// the cycle's second unit is built, and from the end of Bind on.
func TestLazyCyclesResolve(t *testing.T) {
	var early bool
	g := newGraph(t,
		host.Component{Name: "finance", Uses: []string{"tasks"}, Build: func(h host.Host) (module.Module, error) {
			get := host.Lazy[*peered[kB]](h)
			_, early = get() // tasks is not built yet
			return &peered[kA]{unit: unit[kA]{name: "finance"}, peer: func() (module.Module, bool) { return get() }}, nil
		}},
		host.Component{Name: "tasks", Requires: []string{"finance"}, Build: func(h host.Host) (module.Module, error) {
			fin := host.Require[*peered[kA]](h)
			return &peered[kB]{unit: unit[kB]{name: "tasks"}, peer: func() (module.Module, bool) { return fin, true }}, nil
		}},
	)
	compose(t, g)
	if early {
		t.Fatal("the Lazy getter answered before its provider was built")
	}
	mods := g.Modules()
	fin, tasks := mods[0].(*peered[kA]), mods[1].(*peered[kB])
	if got, ok := fin.peer(); !ok || got != tasks {
		t.Fatalf("finance's getter: %v, %v; want tasks", got, ok)
	}
	if got, _ := tasks.peer(); got != fin {
		t.Fatal("tasks did not get finance")
	}
}

// A built module is its unit's port under its concrete type: two units of one module type are a
// wiring error.
func TestModulesArePortsOfTheirConcreteType(t *testing.T) {
	same := func(name string) host.Component {
		return host.Component{Name: name, Build: func(host.Host) (module.Module, error) { return &unit[kOther]{name: name}, nil }}
	}
	g := newGraph(t, same("x"), same("y"))
	err := build(g)
	// The type's name carries the module path (lifeholder/sdk/host_test.kOther before the publication rename).
	want := "unit y: build: Build[" + reflect.TypeFor[*unit[kOther]]().String() + "]: already provided by unit x"
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("err %v", err)
	}
	g = newGraph(t, plain("a"), host.Component{Name: "b", Requires: []string{"a"}, Build: func(h host.Host) (module.Module, error) {
		if host.Require[*unit[kA]](h).Name() != "a" {
			t.Error("b read another module")
		}
		return mod("b"), nil
	}})
	compose(t, g)
}

func TestRequireUseAndTheirEdges(t *testing.T) {
	provider := host.Component{Name: "fx", Build: func(h host.Host) (module.Module, error) {
		host.Provide[greeting](h, hello("rates"))
		return mod("fx"), nil
	}}
	t.Run("require", func(t *testing.T) {
		var got string
		g := newGraph(t, provider, host.Component{Name: "budget", Requires: []string{"fx"},
			Build: func(h host.Host) (module.Module, error) {
				got = host.Require[greeting](h).Hello()
				return mod("budget"), nil
			}})
		compose(t, g)
		if got != "rates" {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("missing", func(t *testing.T) {
		g := newGraph(t, host.Component{Name: "budget", Build: func(h host.Host) (module.Module, error) {
			host.Require[greeting](h)
			return mod("budget"), nil
		}})
		err := build(g)
		var e *host.Error
		if !errors.As(err, &e) || e.Unit != "budget" || e.Step != "build" || e.Op != "Require" || !strings.Contains(err.Error(), "no unit provides it") {
			t.Fatalf("err %v", err)
		}
	})
	t.Run("undeclared", func(t *testing.T) {
		g := newGraph(t, provider, host.Component{Name: "budget", Build: func(h host.Host) (module.Module, error) {
			host.Require[greeting](h)
			return mod("budget"), nil
		}})
		if err := build(g); err == nil || !strings.Contains(err.Error(), "provided by unit fx, which unit budget neither requires nor uses") {
			t.Fatalf("err %v", err)
		}
	})
	t.Run("use absent", func(t *testing.T) {
		var ok bool
		g := newGraph(t, host.Component{Name: "budget", Build: func(h host.Host) (module.Module, error) {
			_, ok = host.Use[greeting](h)
			return mod("budget"), nil
		}})
		compose(t, g)
		if ok {
			t.Fatal("Use found a port nobody provides")
		}
	})
	t.Run("soft in build", func(t *testing.T) {
		g := newGraph(t, provider, host.Component{Name: "budget", Uses: []string{"fx"}, Build: func(h host.Host) (module.Module, error) {
			host.Use[greeting](h)
			return mod("budget"), nil
		}})
		if err := build(g); err == nil || !strings.Contains(err.Error(), "unit fx is only used (soft): read its ports in Bind or through Lazy") {
			t.Fatalf("err %v", err)
		}
	})
	// The same soft edge with the provider built after the user: Use answered «absent» only because
	// of the build order, which Build refuses once every unit is built.
	t.Run("soft in build, provider later", func(t *testing.T) {
		g := newGraph(t, host.Component{Name: "budget", Uses: []string{"fx"}, Build: func(h host.Host) (module.Module, error) {
			if _, ok := host.Use[greeting](h); ok {
				t.Error("Use found a port of a unit not built yet")
			}
			return mod("budget"), nil
		}}, provider)
		err := build(g)
		var e *host.Error
		if !errors.As(err, &e) || e.Unit != "budget" || e.Step != "build" || e.Op != "Use" ||
			!strings.Contains(err.Error(), "found nothing, but unit fx, built later, provides it") {
			t.Fatalf("err %v", err)
		}
	})
	t.Run("undeclared, provider later", func(t *testing.T) {
		g := newGraph(t, host.Component{Name: "budget", Build: func(h host.Host) (module.Module, error) {
			host.Use[greeting](h)
			return mod("budget"), nil
		}}, provider)
		if err := build(g); err == nil || !strings.Contains(err.Error(), "unit budget: build: Use[host_test.greeting]: found nothing, but unit fx") {
			t.Fatalf("err %v", err)
		}
	})
	t.Run("soft in bind", func(t *testing.T) {
		var got string
		g := newGraph(t, host.Component{Name: "budget", Uses: []string{"fx"},
			Build: func(host.Host) (module.Module, error) { return mod("budget"), nil },
			Bind: func(b host.Binder) error {
				if v, ok := host.Use[greeting](b); ok {
					got = v.Hello()
				}
				return nil
			}}, provider)
		compose(t, g)
		if got != "rates" {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("after bind", func(t *testing.T) {
		var h host.Host
		g := newGraph(t, provider, host.Component{Name: "budget", Requires: []string{"fx"},
			Build: func(hh host.Host) (module.Module, error) { h = hh; return mod("budget"), nil }})
		compose(t, g)
		defer func() {
			if e, ok := recover().(*host.Error); !ok || !strings.Contains(e.Error(), "not when bound") {
				t.Fatalf("recovered %v", e)
			}
		}()
		host.Require[greeting](h)
	})
}

func TestProvideRefusesNilAndTwice(t *testing.T) {
	var nilPtr *unit[kA]
	for name, tc := range map[string]struct {
		build func(h host.Host)
		want  string
	}{
		"typed nil":     {func(h host.Host) { host.Provide[greeting](h, (*hello)(nil)) }, "refused a nil value"},
		"nil pointer":   {func(h host.Host) { host.Provide(h, nilPtr) }, "refused a nil value"},
		"nil interface": {func(h host.Host) { host.Provide[greeting](h, nil) }, "refused a nil value"},
		"twice":         {func(h host.Host) { host.Provide[greeting](h, hello("x")); host.Provide[greeting](h, hello("y")) }, "provided twice"},
		"nil part":      {func(h host.Host) { host.Contribute[*part](h, nil) }, "refused a nil contribution"},
	} {
		t.Run(name, func(t *testing.T) {
			g := newGraph(t, host.Component{Name: "a", Build: func(h host.Host) (module.Module, error) {
				tc.build(h)
				return mod("a"), nil
			}})
			if err := build(g); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err %v, want %q", err, tc.want)
			}
		})
	}
}

// TestContributionsInDeclaredOrder: All lists the contributions by the declared order of their
// units, each unit's in the order it made them, whatever the build order.
func TestContributionsInDeclaredOrder(t *testing.T) {
	contrib := func(name string, requires []string, parts ...string) host.Component {
		return host.Component{Name: name, Requires: requires, Build: func(h host.Host) (module.Module, error) {
			for _, p := range parts {
				host.Contribute(h, &part{name: p})
			}
			return mod(name), nil
		}}
	}
	var got []string
	var units []string
	export := host.Component{Name: "export", Build: func(host.Host) (module.Module, error) { return mod("export"), nil },
		Bind: func(b host.Binder) error {
			for _, p := range host.All[*part](b) {
				got = append(got, p.name)
			}
			for _, c := range host.Contributions[*part](b) {
				units = append(units, c.Unit)
			}
			return nil
		}}
	// mail is declared first but built after finance (it requires it).
	g := newGraph(t, contrib("mail", []string{"finance"}, "mail"), export, contrib("finance", nil, "accounts", "bookings"),
		contrib("tasks", nil))
	compose(t, g)
	if want := []string{"mail", "accounts", "bookings"}; !slices.Equal(got, want) {
		t.Fatalf("parts %v, want %v", got, want)
	}
	if want := []string{"mail", "finance", "finance"}; !slices.Equal(units, want) {
		t.Fatalf("units %v, want %v", units, want)
	}
	if after := host.All[*part](g); len(after) != 3 {
		t.Fatalf("the platform reads %d parts after Bind", len(after))
	}
}

func TestContributionPhases(t *testing.T) {
	t.Run("all in build", func(t *testing.T) {
		g := newGraph(t, host.Component{Name: "export", Build: func(h host.Host) (module.Module, error) {
			host.All[*part](h)
			return mod("export"), nil
		}})
		if err := build(g); err == nil || !strings.Contains(err.Error(), "contributions are complete only once every unit is built") {
			t.Fatalf("err %v", err)
		}
	})
	t.Run("contribute in bind", func(t *testing.T) {
		g := newGraph(t, host.Component{Name: "export", Build: func(host.Host) (module.Module, error) { return mod("export"), nil },
			Bind: func(b host.Binder) error { host.Contribute(b, &part{}); return nil }})
		if err := build(g); err != nil {
			t.Fatal(err)
		}
		err := g.Bind()
		var e *host.Error
		if !errors.As(err, &e) || e.Step != "bind" || !strings.Contains(err.Error(), "a unit contributes during Build") {
			t.Fatalf("err %v", err)
		}
	})
}

func TestLazyEdgesAreChecked(t *testing.T) {
	provider := host.Component{Name: "fx", Build: func(h host.Host) (module.Module, error) {
		host.Provide[greeting](h, hello("rates"))
		return mod("fx"), nil
	}}
	g := newGraph(t, host.Component{Name: "budget", Build: func(h host.Host) (module.Module, error) {
		host.Lazy[greeting](h)
		return mod("budget"), nil
	}}, provider)
	if err := build(g); err != nil {
		t.Fatal(err)
	}
	if err := g.Bind(); err == nil || !strings.Contains(err.Error(), "unit budget: bind: Lazy[host_test.greeting]: provided by unit fx") {
		t.Fatalf("err %v", err)
	}
}

// What the platform publishes after Bind reaches the units' Lazy getters, and needs no edge.
func TestPlatformPortsReachLazyGetters(t *testing.T) {
	var get func() (greeting, bool)
	g := newGraph(t, host.Component{Name: "search", Build: func(h host.Host) (module.Module, error) {
		get = host.Lazy[greeting](h)
		return mod("search"), nil
	}})
	compose(t, g)
	if _, ok := get(); ok {
		t.Fatal("answered before the platform published")
	}
	if got := g.Ports().Unresolved(); !slices.Equal(got, []string{"search: host_test.greeting"}) {
		t.Fatalf("unresolved %v", got)
	}
	host.Publish[greeting](g.Ports(), hello("refs"))
	if got := g.Ports().Unresolved(); len(got) != 0 {
		t.Fatalf("unresolved after Publish: %v", got)
	}
	if v, ok := get(); !ok || v.Hello() != "refs" {
		t.Fatalf("got %v, %v", v, ok)
	}
	if v := host.Require[greeting](g); v.Hello() != "refs" {
		t.Fatalf("the platform reads %v", v)
	}
	if p, ok := g.Ports().Provider(reflect.TypeFor[greeting]()); !ok || p != host.Platform {
		t.Fatalf("provider %q, %v", p, ok)
	}
}

func TestBuildFailures(t *testing.T) {
	for name, tc := range map[string]struct {
		build func(host.Host) (module.Module, error)
		want  string
	}{
		"error":    {func(host.Host) (module.Module, error) { return nil, errors.New("SEARCH_X: bad") }, "unit a: build: SEARCH_X: bad"},
		"nil":      {func(host.Host) (module.Module, error) { return (*unit[kA])(nil), nil }, "unit a: build returned no module"},
		"misnamed": {func(host.Host) (module.Module, error) { return mod("b"), nil }, `unit a: build returned module "b"`},
	} {
		t.Run(name, func(t *testing.T) {
			g := newGraph(t, host.Component{Name: "a", Build: tc.build})
			if err := build(g); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err %v, want %q", err, tc.want)
			}
		})
	}
	t.Run("foreign host", func(t *testing.T) {
		g := newGraph(t, plain("a"))
		if err := g.Build(func(string) host.Host { return fakeHost{unit: "b", ports: g.Ports()} }); err == nil ||
			!strings.Contains(err.Error(), "its host does not belong to it") {
			t.Fatalf("err %v", err)
		}
	})
	t.Run("other panics go on", func(t *testing.T) {
		g := newGraph(t, host.Component{Name: "a", Build: func(host.Host) (module.Module, error) { panic("bug") }})
		defer func() {
			if recover() != "bug" {
				t.Fatal("a bug's panic was swallowed")
			}
		}()
		_ = build(g)
	})
	t.Run("bind twice", func(t *testing.T) {
		g := newGraph(t, plain("a"))
		compose(t, g)
		if err := g.Bind(); err == nil {
			t.Fatal("bound twice")
		}
		if err := build(g); err == nil {
			t.Fatal("built twice")
		}
	})
}
