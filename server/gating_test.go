package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/siriusfreak/lifeholder/internal/pipelines"
	"github.com/siriusfreak/lifeholder/sdk/module"
)

// TestGating is the gating test of ADR 0001 §6, per optional component: the app built and started
// with LIFEHOLDER_DISABLE naming it registers exactly the composition golden minus the entries of
// the units it leaves out (the component and those that require it), and nothing of theirs answers:
// their REST paths 404 for every method, their RPC services are unknown (rpc.UnknownService), and
// GetMe's enabled_modules leaves them out. The golden-minus covers the rest of "absent everywhere":
// no tools, jobs, periodic jobs, event kinds or handlers, actions, triggers, record kinds, chunkers
// or system rules of theirs, and every other unit's entries unchanged. A last case disables every
// optional component at once.
func TestGating(t *testing.T) {
	golden := compReadGolden(t)
	owners := compOwnersOf(t, newE2E(t))
	var optional []string
	for _, c := range components() {
		if c.optional {
			optional = append(optional, c.name)
		}
	}
	if len(optional) == 0 {
		t.Fatal("no optional component")
	}
	cases := map[string][]string{"all": optional}
	names := slices.Clone(optional)
	for _, name := range optional {
		cases[name] = []string{name}
	}
	for _, name := range append(names, "all") {
		named := cases[name]
		t.Run(name, func(t *testing.T) {
			e := newE2E(t, disableEnv, strings.Join(named, ","))
			if err := e.app.start(e.ctx); err != nil {
				t.Fatalf("start without %v: %v", named, err)
			}
			off := e.app.plan.absentUnits()
			for _, n := range named {
				if !slices.Contains(off, n) {
					t.Fatalf("%s is still built (absent: %v)", n, off)
				}
			}
			for _, o := range e.app.plan.off {
				if !slices.Contains(named, o.unit) && o.requires == "" {
					t.Errorf("%s is disabled by configuration, only %v were named", o.unit, named)
				}
			}

			// Every Lazy getter answers, but those of the absent units' modules ("tasks: *tax.Module").
			for _, u := range e.app.graph.Ports().Unresolved() {
				_, port, _ := strings.Cut(u, ": ")
				pkg, _, _ := strings.Cut(strings.TrimPrefix(port, "*"), ".")
				if !slices.Contains(off, pkg) {
					t.Errorf("Lazy port nobody provides: %s", u)
				}
			}

			want, err := compEncode(compWithout(golden, owners, off))
			if err != nil {
				t.Fatal(err)
			}
			if got := compositionDump(t, e); !bytes.Equal(want, got) {
				t.Errorf("without %v the composition is not the golden minus their entries:\n%s", off,
					firstDiff(string(want), string(got)))
			}

			anna := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-anna", "anna@example.test")}
			for _, r := range golden.Routes {
				if !slices.Contains(off, r.Module) {
					continue
				}
				method, path := compProbe(r.Route)
				if resp, body := anna.do(method, path, strings.NewReader("{}"), "application/json"); resp.StatusCode != http.StatusNotFound ||
					!strings.HasPrefix(resp.Header.Get("Content-Type"), "application/problem+json") {
					t.Errorf("%s %s of absent %s: %d %s %.80s, want a 404 problem", method, path, r.Module, resp.StatusCode,
						resp.Header.Get("Content-Type"), body)
				}
			}
			for _, p := range golden.RPC {
				if p.Server != "public" || !slices.Contains(off, p.Module) {
					continue
				}
				if resp, body := anna.do(http.MethodPost, p.Procedure, strings.NewReader("{}"), "application/json"); resp.StatusCode != http.StatusNotFound ||
					!strings.HasPrefix(resp.Header.Get("Content-Type"), "application/problem+json") {
					t.Errorf("RPC %s of absent %s: %d %.80s, want the unknown service's 404", p.Procedure, p.Module, resp.StatusCode, body)
				}
			}
			var me struct {
				Modules []string `json:"enabled_modules"`
			}
			anna.json(http.MethodGet, "/api/identity/me", nil, "", http.StatusOK, &me)
			if wantMods := compWithout(golden, owners, off).Modules; !slices.Equal(withoutOverlay(me.Modules), wantMods) {
				t.Errorf("enabled_modules = %v, want %v", me.Modules, wantMods)
			}
		})
	}
}

// TestGatingNothingDisabled: with nothing disabled the golden minus nothing is the golden itself
// (the reader and the encoder agree), and GetMe names every module of the build.
func TestGatingNothingDisabled(t *testing.T) {
	golden := compReadGolden(t)
	raw, err := os.ReadFile(compositionGolden)
	if err != nil {
		t.Fatal(err)
	}
	e := newE2E(t)
	b, err := compEncode(compWithout(golden, compOwnersOf(t, e), nil))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b, raw) {
		t.Fatalf("the golden read back and minus nothing differs:\n%s", firstDiff(string(raw), string(b)))
	}
	if off := e.app.plan.absentUnits(); len(off) != 0 {
		t.Fatalf("absent with nothing disabled: %v", off)
	}
	anna := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-anna", "anna@example.test")}
	var me struct {
		Modules []string `json:"enabled_modules"`
	}
	anna.json(http.MethodGet, "/api/identity/me", nil, "", http.StatusOK, &me)
	if !slices.Equal(withoutOverlay(me.Modules), golden.Modules) {
		t.Errorf("enabled_modules = %v, want the golden's modules %v", me.Modules, golden.Modules)
	}
}

// compReadGolden decodes testdata/composition.golden.json.
func compReadGolden(t *testing.T) compGolden {
	t.Helper()
	raw, err := os.ReadFile(compositionGolden)
	if err != nil {
		t.Fatal(err)
	}
	var g compGolden
	if err := json.Unmarshal(raw, &g); err != nil {
		t.Fatal(err)
	}
	return g
}

// compOwners attributes the golden's entries that carry no module to the module that registers
// them, read from the full composition: event handlers by name, the record kinds that are mail and
// the taint entries by the module that declares them, subject facts by their provider. The rest
// is attributed by name: a system rule by its trigger's event kind, an RPC body limit and a history
// kind by the proto package of their service (lifeholder.<unit>.v1).
type compOwners struct {
	handlers, mailKinds, taint, facts map[string]string
}

func compOwnersOf(t *testing.T, e *e2eEnv) compOwners {
	t.Helper()
	set := e.app.modules
	o := compOwners{handlers: map[string]string{}, mailKinds: map[string]string{}, taint: map[string]string{},
		facts: map[string]string{}}
	hs, err := module.Capabilities[module.EventHandlerProvider](set)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range hs {
		for _, h := range p.Value.EventHandlers() {
			if h != nil {
				o.handlers[h.Name()] = p.Module
			}
		}
	}
	ms, err := module.Capabilities[module.MailScopeProvider](set)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ms {
		for _, k := range p.Value.MailScope().SubjectKinds {
			o.mailKinds[k] = p.Module
		}
	}
	ts, err := module.Capabilities[module.ToolTaintProvider](set)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ts {
		for name := range p.Value.ToolTaint() {
			o.taint[name] = p.Module
		}
	}
	fs, err := module.Capabilities[pipelines.SubjectFactsProvider](set)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range fs {
		for _, f := range p.Value.SubjectFacts() {
			o.facts[f.SubjectKind()] = p.Module
		}
	}
	return o
}

// compWithout is g without the entries of the units off: what the golden says a composition
// without them registers.
func compWithout(g compGolden, o compOwners, off []string) compGolden {
	gone := func(module string) bool { return module != "" && slices.Contains(off, module) }
	keep := func(names []string, owner func(string) string) []string {
		out := []string{}
		for _, n := range names {
			if !gone(owner(n)) {
				out = append(out, n)
			}
		}
		return out
	}
	self := func(n string) string { return n }
	eventModule := map[string]string{}
	for _, k := range g.EventKinds {
		eventModule[k.Kind] = k.Module
	}
	out := g
	out.Modules = keep(g.Modules, self)
	out.StartOrder = keep(g.StartOrder, self)
	out.EventHandlers = keep(g.EventHandlers, func(n string) string { return o.handlers[n] })
	out.Routes = compKeep(g.Routes, func(r compRoute) bool { return !gone(r.Module) })
	out.PublicRoutes = slices.Clone(g.PublicRoutes)
	out.APIRoutes = slices.Clone(g.APIRoutes)
	out.MultipartPrefixes = keep(g.MultipartPrefixes, func(p string) string {
		unit, _, _ := strings.Cut(strings.TrimPrefix(p, "/api/"), "/")
		return unit
	})
	out.RPC = compKeep(g.RPC, func(p compProcedure) bool { return !gone(p.Module) })
	out.RPCBodyLimits = map[string]int64{}
	for svc, n := range g.RPCBodyLimits {
		if !gone(procedureUnit("/" + svc)) {
			out.RPCBodyLimits[svc] = n
		}
	}
	out.HistoryKinds = map[string]string{}
	for proc, k := range g.HistoryKinds {
		if !gone(procedureUnit(proc)) {
			out.HistoryKinds[proc] = k
		}
	}
	out.Tools = compKeep(g.Tools, func(tl compTool) bool { return !gone(tl.Module) })
	out.TaintWithoutTool = keep(g.TaintWithoutTool, func(n string) string { return o.taint[n] })
	out.Actions = compKeep(g.Actions, func(a compAction) bool { return !gone(a.Module) })
	out.Jobs = compKeep(g.Jobs, func(j compJob) bool { return !gone(j.Module) })
	out.PeriodicJobs = compKeep(g.PeriodicJobs, func(j compPeriodic) bool { return !gone(j.Module) })
	out.EventKinds = compKeep(g.EventKinds, func(k compEventKind) bool { return !gone(k.Module) })
	out.Triggers = compKeep(g.Triggers, func(tr compTrigger) bool { return !gone(tr.Module) })
	out.RecordKinds = compKeep(g.RecordKinds, func(k compRecordKind) bool { return !gone(k.Module) })
	out.ChunkerKinds = compKeep(g.ChunkerKinds, func(k compOwned) bool { return !gone(k.Module) })
	out.MailSubjectKinds = keep(g.MailSubjectKinds, func(k string) string { return o.mailKinds[k] })
	out.SystemRules = compKeep(g.SystemRules, func(r compRule) bool { return !gone(eventModule[r.Trigger]) })
	out.SubjectFacts = compKeep(g.SubjectFacts, func(f compFacts) bool { return !gone(o.facts[f.Kind]) })
	return out
}

// compKeep is the entries of in that keep accepts, never nil (the encoder refuses null).
func compKeep[T any](in []T, keep func(T) bool) []T {
	out := []T{}
	for _, v := range in {
		if keep(v) {
			out = append(out, v)
		}
	}
	return out
}

var compWildcard = regexp.MustCompile(`\{[^}]*\}`)

// compProbe is a request for a route pattern ("GET /api/x/{id}"): its method (POST for a pattern
// without one) and its path with every wildcard filled.
func compProbe(pattern string) (method, path string) {
	method, path, ok := strings.Cut(pattern, " ")
	if !ok {
		method, path = http.MethodPost, pattern
	}
	path = compWildcard.ReplaceAllString(strings.ReplaceAll(path, "{$}", ""), "00000000-0000-0000-0000-000000000001")
	return method, path
}
