package server

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"maps"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unsafe"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"
	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/gen/go/lhtools"
	"github.com/siriusfreak/lifeholder/internal/pipelines"
	"github.com/siriusfreak/lifeholder/internal/syshealth"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var updateComposition = flag.Bool("update", false, "rewrite testdata/composition.golden.json from the composed app")

// compositionGolden is the composition golden (docs/roadmap.md G1, ADR 0002 §1): what the
// composition root registers, as a sorted dump. Refactors of the framework (capabilities,
// collectors, the component graph, optional modules) must leave it byte-identical; a change to it
// is reviewed like code.
const compositionGolden = "testdata/composition.golden.json"

// compRef is the instant the periodic schedules are read from (a Monday, outside summer time), so
// their next runs are offsets that do not depend on when or where the test runs.
var compRef = time.Date(2026, time.January, 5, 0, 0, 0, 0, time.UTC)

// TestCompositionGolden builds the app the way the end-to-end tests do (newE2E) and compares the
// dump of every registry with testdata/composition.golden.json. Entries carry the module that
// registered them; an entry without a module is registered by the composition root or the
// platform. The list order of a registry is not pinned (the dump sorts), except start_order: the
// order modules start and mount their routes in.
func TestCompositionGolden(t *testing.T) {
	e := newE2E(t)
	got := compositionDump(t, e)
	if again := compositionDump(t, e); !bytes.Equal(got, again) {
		t.Fatalf("two dumps of one app differ (a registry is read in map order):\n%s", firstDiff(string(got), string(again)))
	}
	if *updateComposition {
		if err := os.WriteFile(compositionGolden, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(compositionGolden)
	if err != nil {
		t.Fatalf("%v (create it with go test -run TestCompositionGolden -update)", err)
	}
	if !bytes.Equal(want, got) {
		t.Errorf("the composed app differs from %s: a registry gained, lost or changed an entry. If that is the "+
			"intent, rewrite it (go test ./server -run TestCompositionGolden -update) and review its diff "+
			"with the change.\n%s", compositionGolden, firstDiff(string(want), string(got)))
	}
}

// The registries, one key each. Every list is sorted by its first field (ties by the next), except
// start_order.
type compGolden struct {
	Modules    []string `json:"modules"`
	StartOrder []string `json:"start_order"`
	// EventHandlers are the dispatcher's in-process consumers, by name (list 2).
	EventHandlers []string `json:"event_handlers"`
	// Routes are the modules' /api routes (Module.Routes); PublicRoutes the session-less ones
	// outside /api and APIRoutes the hand-written ones behind the session chain (list 3).
	Routes       []compRoute `json:"routes"`
	PublicRoutes []string    `json:"public_routes"`
	APIRoutes    []string    `json:"api_routes"`
	// MultipartPrefixes pass the CSRF middleware with multipart bodies (list 4).
	MultipartPrefixes []string `json:"multipart_prefixes"`
	// RPC are the Connect procedures of the Public (HTTP) and Agent (in-process) servers, an Agent
	// one with the scopes it requires (list 7); RPCBodyLimits the services below
	// rpc.MaxMessageBytes; HistoryKinds the procedures whose
	// writes the history reads as imports (list 5).
	RPC           []compProcedure   `json:"rpc"`
	RPCBodyLimits map[string]int64  `json:"rpc_body_limits"`
	HistoryKinds  map[string]string `json:"history_kinds"`
	// Tools are the chat agent's and MCP's registry ("agent") and MCP's operator registry ("ops")
	// with the scopes a token needs, the untrusted sources a result can carry and the default mode
	// of the action a generated tool records (lists 6, 7). TaintWithoutTool are entries of the
	// taint table that name no registered tool.
	Tools            []compTool `json:"tools"`
	TaintWithoutTool []string   `json:"taint_without_tool"`
	// Actions are the kinds rules, chat and agents may propose, with the autonomy policy's base
	// class and default mode.
	Actions []compAction `json:"actions"`
	// Jobs are River's job kinds with their queue and system health source (list 11), and whether
	// they read mail (list 6); PeriodicJobs the scheduled ones, as offsets of their next two runs
	// from compRef.
	Jobs         []compJob       `json:"jobs"`
	PeriodicJobs []compPeriodic  `json:"periodic_jobs"`
	EventKinds   []compEventKind `json:"event_kinds"`
	// Triggers are run_job's allow-list.
	Triggers     []compTrigger    `json:"triggers"`
	RecordKinds  []compRecordKind `json:"record_kinds"`
	ChunkerKinds []compOwned      `json:"chunker_kinds"`
	// MailSubjectKinds are the record kinds that are mail (list 6).
	MailSubjectKinds []string `json:"mail_subject_kinds"`
	// SystemRules are the built-in rules seeded for a member (list 13); SubjectFacts the subject
	// kinds rule conditions can read fields of (list 12).
	SystemRules  []compRule  `json:"system_rules"`
	SubjectFacts []compFacts `json:"subject_facts"`
}

type compRoute struct {
	Route  string `json:"route"`
	Module string `json:"module"`
}

type compProcedure struct {
	Procedure   string `json:"procedure"`
	Server      string `json:"server"`
	Module      string `json:"module,omitempty"`
	Stream      string `json:"stream,omitempty"`
	Idempotency string `json:"idempotency,omitempty"`
	// Scopes an Agent procedure requires (rpc.AgentAuth; none: denied to every caller).
	Scopes []string `json:"scopes,omitempty"`
}

type compTool struct {
	Name     string `json:"name"`
	Registry string `json:"registry"`
	Module   string `json:"module,omitempty"`
	// Class: read, plan (a correction plan), propose (an approval card) or op (MCP operator tool).
	Class       string   `json:"class"`
	Scopes      []string `json:"scopes"`
	Mail        bool     `json:"mail,omitempty"`
	Taint       []string `json:"taint"`
	Procedure   string   `json:"procedure,omitempty"`
	ActionKind  string   `json:"action_kind,omitempty"`
	DefaultMode string   `json:"default_mode,omitempty"`
}

type compAction struct {
	Kind        string   `json:"kind"`
	Module      string   `json:"module,omitempty"`
	Risk        string   `json:"risk"`
	Mode        string   `json:"mode"`
	MCPApply    bool     `json:"mcp_apply,omitempty"`
	AutoApprove bool     `json:"auto_approve,omitempty"`
	External    bool     `json:"external,omitempty"`
	Surfaces    []string `json:"surfaces,omitempty"`
}

type compJob struct {
	Kind    string `json:"kind"`
	Module  string `json:"module,omitempty"`
	Queue   string `json:"queue"`
	Source  string `json:"source"`
	Mail    bool   `json:"mail,omitempty"`
	AliasOf string `json:"alias_of,omitempty"`
}

type compPeriodic struct {
	Kind       string   `json:"kind"`
	Module     string   `json:"module,omitempty"`
	Queue      string   `json:"queue"`
	Next       []string `json:"next"`
	RunOnStart bool     `json:"run_on_start,omitempty"`
	ID         string   `json:"id,omitempty"`
}

type compEventKind struct {
	Kind    string `json:"kind"`
	Subject string `json:"subject"`
	Module  string `json:"module,omitempty"`
}

type compTrigger struct {
	Name   string   `json:"name"`
	Module string   `json:"module,omitempty"`
	Needs  string   `json:"needs"`
	Covers []string `json:"covers"`
	Mail   bool     `json:"mail,omitempty"`
}

type compRecordKind struct {
	Kind   string `json:"kind"`
	Module string `json:"module"`
	Proto  string `json:"proto"`
}

type compOwned struct {
	Kind   string `json:"kind"`
	Module string `json:"module"`
}

type compRule struct {
	Key        string `json:"key"`
	Trigger    string `json:"trigger"`
	Visibility string `json:"visibility"`
	// Condition is the rule's CEL condition (none: every event of the trigger).
	Condition string `json:"condition,omitempty"`
	// Steps are the actions, ":auto" when approved right away.
	Steps   []string `json:"steps"`
	Enabled bool     `json:"enabled"`
}

type compFacts struct {
	Kind   string   `json:"kind"`
	Fields []string `json:"fields"`
}

// compositionDump reads every registry of e's app and encodes it (compEncode).
// coreModulePrefix is this module's path and a slash ("lifeholder/"), from package server's own
// import path, so it follows a rename of the module.
var coreModulePrefix = strings.TrimSuffix(reflect.TypeFor[options]().PkgPath(), "server")

// isOverlayPlugin reports whether d is a plugin of a distribution (ADR 0010 §1): its package is
// outside this module. A distribution's tests of this package link its plugins (lhbuild -test, go
// test -overlay); the official build has none.
func isOverlayPlugin(d plugin.Def) bool { return !strings.HasPrefix(d.Package(), coreModulePrefix) }

// overlayPluginIDs are the ids of the distribution's registered plugins (none in the official
// build).
func overlayPluginIDs() []string {
	var out []string
	for _, d := range plugin.Registered() {
		if isOverlayPlugin(d) {
			out = append(out, d.Manifest.ID)
		}
	}
	return out
}

// withoutOverlay is names without the overlay's plugins: the module lists the tests compare with
// the golden are the same in both builds.
func withoutOverlay(names []string) []string {
	ids := overlayPluginIDs()
	return slices.DeleteFunc(slices.Clone(names), func(n string) bool { return slices.Contains(ids, n) })
}

func compositionDump(t *testing.T, e *e2eEnv) []byte {
	t.Helper()
	a := e.app
	var g compGolden
	mods := a.modules.Modules()

	// A distribution's plugins (outside this module) are units that only contribute adapters to
	// the extension points of shipments, mail and calendar (ADR 0010 §2): they are left out of the
	// module lists, so a distribution has the same golden; anything else they registered
	// would still show below under their names.
	g.StartOrder = withoutOverlay(a.modules.Names())
	g.Modules = compSorted(g.StartOrder)
	g.EventHandlers = compSorted(a.handlerNames)

	// --- routes: each module's on a mux of its own, as TestWiringNoDuplicates mounts them ---
	for _, m := range mods {
		mux := http.NewServeMux()
		m.Routes(mux, nil)
		for _, p := range compMuxPatterns(t, mux) {
			g.Routes = append(g.Routes, compRoute{Route: p, Module: m.Name()})
		}
	}
	slices.SortFunc(g.Routes, func(x, y compRoute) int {
		return cmp.Or(strings.Compare(x.Route, y.Route), strings.Compare(x.Module, y.Module))
	})

	// --- RPC: the app's servers; the module of a procedure is the one registering it alone ---
	procModule := map[string]string{}
	for _, m := range mods {
		s, err := rpc.New(rpc.Config{Logger: discardLogger()})
		if err != nil {
			t.Fatal(err)
		}
		m.RPC(s)
		for _, srv := range []*connect.Server{s.Public, s.Agent} {
			for spec := range srv.Specs() {
				procModule[spec.Procedure] = m.Name()
			}
		}
	}
	for name, srv := range map[string]*connect.Server{"public": a.rpc.Public, "agent": a.rpc.Agent} {
		for spec := range srv.Specs() {
			p := compProcedure{Procedure: spec.Procedure, Server: name, Module: procModule[spec.Procedure]}
			if spec.StreamType != connect.StreamTypeUnary {
				p.Stream = spec.StreamType.String()
			}
			if spec.IdempotencyLevel != connect.IdempotencyUnknown {
				p.Idempotency = spec.IdempotencyLevel.String()
			}
			if name == "agent" {
				p.Scopes = compSorted(a.generated.ScopesFor(spec))
			}
			g.RPC = append(g.RPC, p)
		}
	}
	slices.SortFunc(g.RPC, func(x, y compProcedure) int {
		return cmp.Or(strings.Compare(x.Procedure, y.Procedure), strings.Compare(x.Server, y.Server))
	})
	g.RPCBodyLimits = maps.Clone(compUnexported[map[string]int64](t, a.rpc, "limits"))
	if g.RPCBodyLimits == nil {
		g.RPCBodyLimits = map[string]int64{}
	}

	compositionRootLists(t, a, &g)

	// --- actions: the app's registry (base class, default mode), the rule editor's flags ---
	actionModule := map[string]string{}
	for _, m := range mods {
		for _, act := range m.Actions() {
			if act != nil {
				actionModule[act.Kind()] = m.Name()
			}
		}
	}
	pipe := compModule[*pipelines.Module](t, mods)
	catalog, err := pipe.Service().Catalog()
	if err != nil {
		t.Fatal(err)
	}
	ruleFlags := map[string]pipelines.ActionInfo{}
	for _, ai := range catalog.Actions {
		ruleFlags[ai.Kind] = ai
	}
	reg := a.proposals.Registry()
	for _, k := range reg.Kinds() {
		act := compAction{Kind: k, Module: actionModule[k], Risk: string(reg.BaseRisk(k)), Mode: string(reg.DefaultMode(k)),
			MCPApply: reg.Applicable(k), AutoApprove: ruleFlags[k].AutoApprove, External: ruleFlags[k].External}
		if d, ok := lhtools.ActionDefaults[k]; ok {
			for _, s := range d.Surfaces {
				act.Surfaces = append(act.Surfaces, s.String())
			}
			slices.Sort(act.Surfaces)
		}
		g.Actions = append(g.Actions, act)
	}
	slices.SortFunc(g.Actions, func(x, y compAction) int { return strings.Compare(x.Kind, y.Kind) })

	// --- tools: both registries as the MCP endpoint and the assistant see them ---
	toolModule := map[string]string{}
	for _, m := range mods {
		for _, tl := range m.Tools() {
			if tl != nil {
				toolModule[tl.Name()] = m.Name()
			}
		}
	}
	policy := mcpPolicy(a.mailScope.Tools, a.toolTaint)
	served := map[string]bool{}
	addTools := func(r *agenttools.Registry, registry string) {
		r.NamesWhere(func(tl agenttools.Tool) bool {
			ct := compTool{Name: tl.Name(), Registry: registry, Module: toolModule[tl.Name()], Class: compToolClass(tl),
				Mail: slices.Contains(policy.MailTools, tl.Name()), Taint: policy.Sources.Of(tl.Name()).Untrusted}
			// The scopes an MCP token needs (mcp.Endpoint.scopesOf).
			ct.Scopes = agenttools.NeededScopes(tl)
			if ct.Mail && !slices.Contains(ct.Scopes, agenttools.ScopeMailReadSelf) {
				ct.Scopes = append(ct.Scopes, agenttools.ScopeMailReadSelf)
			}
			if spec, ok := agenttools.ProtoSpec(tl); ok {
				ct.Procedure = spec.Procedure
				ct.Module = procModule[spec.Procedure]
				if k := spec.Tool.GetActionKind(); k != "" {
					ct.ActionKind, ct.DefaultMode = k, string(reg.DefaultMode(k))
				}
			}
			ct.Scopes = compSorted(ct.Scopes)
			ct.Taint = compSorted(ct.Taint)
			served[tl.Name()] = true
			g.Tools = append(g.Tools, ct)
			return false
		})
	}
	addTools(a.tools, "agent")
	addTools(a.ops, "ops")
	slices.SortFunc(g.Tools, func(x, y compTool) int {
		return cmp.Or(strings.Compare(x.Name, y.Name), strings.Compare(x.Registry, y.Registry))
	})
	g.TaintWithoutTool = []string{}
	for name := range policy.Sources {
		if !served[name] {
			g.TaintWithoutTool = append(g.TaintWithoutTool, name)
		}
	}
	slices.Sort(g.TaintWithoutTool)

	compJobs(t, a, mods, &g)

	// --- event kinds: the catalog the outbox checks every Publish against ---
	kindModule := map[string]string{}
	for _, m := range mods {
		for _, k := range m.EventKinds() {
			kindModule[k.Kind] = m.Name()
		}
	}
	outbox := a.publisher.(*deferredPublisher).outbox
	for _, s := range compUnexported[*events.Catalog](t, outbox, "catalog").Specs() {
		g.EventKinds = append(g.EventKinds, compEventKind{Kind: s.Kind, Subject: s.SubjectKind, Module: kindModule[s.Kind]})
	}
	slices.SortFunc(g.EventKinds, func(x, y compEventKind) int { return strings.Compare(x.Kind, y.Kind) })

	// --- run_job triggers ---
	triggerModule := map[string]string{}
	for _, m := range mods {
		if tp, ok := m.(module.TriggerProvider); ok {
			for _, tr := range tp.Triggers() {
				triggerModule[tr.Name] = m.Name()
			}
		}
	}
	for _, name := range a.triggers.Names() {
		tr, _ := a.triggers.Get(name)
		g.Triggers = append(g.Triggers, compTrigger{Name: name, Module: triggerModule[name], Needs: string(tr.Needs),
			Covers: compSorted(tr.Covers), Mail: tr.Mail})
	}
	slices.SortFunc(g.Triggers, func(x, y compTrigger) int { return strings.Compare(x.Name, y.Name) })

	// --- record kinds (citations, links) and chunker kinds (search) ---
	resolverModule, chunkerModule := map[string]string{}, map[string]string{}
	for _, m := range mods {
		for _, r := range m.Resolvers() {
			resolverModule[r.SubjectKind()] = m.Name()
		}
		for _, c := range m.Chunkers() {
			chunkerModule[c.SubjectKind()] = m.Name()
		}
	}
	for _, k := range a.refs.Kinds() {
		// A unit's kind travels as RECORD_KIND_EXTENSION with Ref.kind_name (ADR 0002 §4).
		ref, err := refs.KeyToProto(refs.Key{Kind: k})
		if err != nil {
			t.Fatalf("record kind %q: %v", k, err)
		}
		g.RecordKinds = append(g.RecordKinds, compRecordKind{Kind: k, Module: resolverModule[k], Proto: ref.GetKind().String()})
	}
	slices.SortFunc(g.RecordKinds, func(x, y compRecordKind) int { return strings.Compare(x.Kind, y.Kind) })
	for _, k := range slices.Sorted(maps.Keys(a.chunkers)) {
		g.ChunkerKinds = append(g.ChunkerKinds, compOwned{Kind: k, Module: chunkerModule[k]})
	}

	// --- pipelines: the built-in rules a member gets, the subject facts conditions read ---
	sc := compMember(t, e)
	rules, err := pipe.Service().List(e.ctx, sc, pipelines.ListMine)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rules {
		if r.SystemKey == "" {
			continue
		}
		cr := compRule{Key: r.SystemKey, Trigger: r.TriggerKind, Visibility: string(r.Visibility), Condition: r.Condition,
			Steps: []string{}, Enabled: r.Enabled}
		for _, s := range r.Steps {
			step := s.Action
			if s.Auto {
				step += ":auto"
			}
			cr.Steps = append(cr.Steps, step)
		}
		g.SystemRules = append(g.SystemRules, cr)
	}
	slices.SortFunc(g.SystemRules, func(x, y compRule) int { return strings.Compare(x.Key, y.Key) })
	facts := map[string]map[string]bool{}
	for _, tr := range catalog.Triggers {
		for _, f := range tr.Fields {
			if strings.HasPrefix(f.Name, tr.SubjectKind+".") {
				if facts[tr.SubjectKind] == nil {
					facts[tr.SubjectKind] = map[string]bool{}
				}
				facts[tr.SubjectKind][strings.TrimPrefix(f.Name, tr.SubjectKind+".")+":"+string(f.Type)] = true
			}
		}
	}
	for _, k := range slices.Sorted(maps.Keys(facts)) {
		g.SubjectFacts = append(g.SubjectFacts, compFacts{Kind: k, Fields: slices.Sorted(maps.Keys(facts[k]))})
	}

	b, err := compEncode(g)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// compositionRootLists reads ADR 0002 lists 3-6 as the app collected them from the modules'
// capabilities (F1); the tools read the mail scope and the taint table of list 6 too, and the
// Agent procedures the scopes of the merged generated registries (list 7). When a list moves again
// (a contribution, a registry per unit), read the new collected value here: the golden must not
// change.
func compositionRootLists(t *testing.T, a *app, g *compGolden) {
	t.Helper()
	pub := http.NewServeMux()
	a.publicRoutes(pub)
	g.PublicRoutes = compMuxPatterns(t, pub)
	api := http.NewServeMux()
	a.apiRoutes(api, nil)
	g.APIRoutes = compMuxPatterns(t, api)
	g.MultipartPrefixes = compSorted(a.multipartPrefixes)
	g.HistoryKinds = map[string]string{}
	for p, k := range a.historyKinds {
		g.HistoryKinds[p] = string(k)
	}
	g.MailSubjectKinds = compSorted(a.mailScope.SubjectKinds)
}

// compJobs reads River's workers and periodic jobs from the app's client and attributes each to
// the module whose Jobs registers it (on a collector of its own, as TestWiringNoDuplicates does).
func compJobs(t *testing.T, a *app, mods []module.Module, g *compGolden) {
	t.Helper()
	jobModule := map[string]string{}
	var periodicPool []compPeriodic
	for _, m := range mods {
		c := jobs.NewCollector()
		if err := m.Jobs(c); err != nil {
			t.Fatalf("module %s: jobs: %v", m.Name(), err)
		}
		for kind := range compWorkerArgs(t, c.Workers()) {
			jobModule[kind] = m.Name()
		}
		for _, p := range c.Periodic() {
			cp := compPeriodicOf(t, p)
			cp.Module = m.Name()
			periodicPool = append(periodicPool, cp)
		}
	}
	cfg := compUnexported[*river.Config](t, a.river, "config")
	for kind, args := range compWorkerArgs(t, cfg.Workers) {
		j := compJob{Kind: kind, Module: jobModule[kind], Queue: compQueue(args, nil), Mail: a.mailScope.Job(kind)}
		j.Source = syshealth.SourceOf(kind, j.Queue)
		if args.Kind() != kind {
			j.AliasOf = args.Kind()
		}
		g.Jobs = append(g.Jobs, j)
	}
	slices.SortFunc(g.Jobs, func(x, y compJob) int { return strings.Compare(x.Kind, y.Kind) })
	for _, p := range cfg.PeriodicJobs {
		cp := compPeriodicOf(t, p)
		// The module whose collector produced the same job; none: the root added it.
		if i := slices.IndexFunc(periodicPool, func(q compPeriodic) bool {
			q.Module = ""
			return reflect.DeepEqual(q, cp)
		}); i >= 0 {
			cp.Module = periodicPool[i].Module
			periodicPool = slices.Delete(periodicPool, i, i+1)
		}
		g.PeriodicJobs = append(g.PeriodicJobs, cp)
	}
	slices.SortFunc(g.PeriodicJobs, func(x, y compPeriodic) int {
		return cmp.Or(strings.Compare(x.Kind, y.Kind), slices.Compare(x.Next, y.Next), strings.Compare(x.Module, y.Module))
	})
	if len(periodicPool) > 0 {
		t.Errorf("periodic jobs a module registers that the River client does not run: %+v", periodicPool)
	}
}

// compPeriodicOf describes a periodic job: the kind and queue its constructor builds, its options,
// and its next two runs as offsets from compRef.
func compPeriodicOf(t *testing.T, p *river.PeriodicJob) compPeriodic {
	t.Helper()
	build := compUnexported[river.PeriodicJobConstructor](t, p, "constructorFunc")
	schedule := compUnexported[river.PeriodicSchedule](t, p, "scheduleFunc")
	opts := compUnexported[*river.PeriodicJobOpts](t, p, "opts")
	args, insert := build()
	next := schedule.Next(compRef)
	cp := compPeriodic{Kind: args.Kind(), Queue: compQueue(args, insert),
		Next: []string{next.Sub(compRef).String(), schedule.Next(next).Sub(compRef).String()}}
	if opts != nil {
		cp.RunOnStart, cp.ID = opts.RunOnStart, opts.ID
	}
	return cp
}

// compQueue is the queue a job of args goes to: the insert options', else the args' own, else
// River's default.
func compQueue(args river.JobArgs, opts *river.InsertOpts) string {
	if opts != nil && opts.Queue != "" {
		return opts.Queue
	}
	if a, ok := args.(river.JobArgsWithInsertOpts); ok {
		if q := a.InsertOpts().Queue; q != "" {
			return q
		}
	}
	return river.QueueDefault
}

// compWorkerArgs lists the kinds of a River worker bundle (aliases included) with a zero value of
// each kind's args. River keeps them unexported (Workers.workersMap); the zero value is built from
// the args type, so nothing registered is touched.
func compWorkerArgs(t *testing.T, w *river.Workers) map[string]river.JobArgs {
	t.Helper()
	m := reflect.ValueOf(w).Elem().FieldByName("workersMap")
	if !m.IsValid() || m.Kind() != reflect.Map {
		t.Fatal("river.Workers has no workersMap: update compWorkerArgs for this River version")
	}
	out := map[string]river.JobArgs{}
	for it := m.MapRange(); it.Next(); {
		info := it.Value().FieldByName("jobArgs")
		if !info.IsValid() || info.Kind() != reflect.Interface || info.IsNil() {
			t.Fatal("river.Workers entries have no jobArgs: update compWorkerArgs for this River version")
		}
		typ := info.Elem().Type()
		var zero any
		if typ.Kind() == reflect.Pointer {
			zero = reflect.New(typ.Elem()).Interface()
		} else {
			zero = reflect.New(typ).Elem().Interface()
		}
		args, ok := zero.(river.JobArgs)
		if !ok {
			t.Fatalf("job kind %s: %s is no river.JobArgs", it.Key().String(), typ)
		}
		out[it.Key().String()] = args
	}
	return out
}

// compMuxPatterns lists the patterns registered on mux. net/http keeps them unexported: every
// pattern is in the routing index (ServeMux.index), by segment or, for one ending in a multi
// wildcard, in its list of those.
func compMuxPatterns(t *testing.T, mux *http.ServeMux) []string {
	t.Helper()
	read := func(mux *http.ServeMux) []string {
		idx := reflect.ValueOf(mux).Elem().FieldByName("index")
		if !idx.IsValid() {
			t.Fatal("net/http.ServeMux has no index: update compMuxPatterns for this Go version")
		}
		seen := map[string]bool{}
		add := func(list reflect.Value) {
			for i := range list.Len() {
				str := list.Index(i).Elem().FieldByName("str")
				if !str.IsValid() || str.Kind() != reflect.String {
					t.Fatal("net/http patterns have no str: update compMuxPatterns for this Go version")
				}
				seen[str.String()] = true
			}
		}
		for it := idx.FieldByName("segments").MapRange(); it.Next(); {
			add(it.Value())
		}
		add(idx.FieldByName("multis"))
		return compSorted(slices.Collect(maps.Keys(seen)))
	}
	// The reader must find exactly what was registered, on a mux of every shape.
	probe := http.NewServeMux()
	want := []string{"/a/", "GET /b/{id}", "GET /{$}", "POST /c", "PUT /d/{rest...}"}
	for _, p := range want {
		probe.Handle(p, http.NotFoundHandler())
	}
	if got := read(probe); !slices.Equal(got, want) {
		t.Fatalf("compMuxPatterns read %q, want %q: update it for this Go version", got, want)
	}
	return read(mux)
}

// compUnexported returns the unexported field name of the struct ptr points to, as T. It is for
// registries that keep their entries to themselves (River's client config and periodic jobs,
// the event catalog the outbox holds, the RPC body limits); the value is only read.
func compUnexported[T any](t *testing.T, ptr any, name string) T {
	t.Helper()
	v := reflect.ValueOf(ptr)
	if v.Kind() != reflect.Pointer || v.IsNil() {
		t.Fatalf("compUnexported: %T is not a non-nil pointer", ptr)
	}
	f := v.Elem().FieldByName(name)
	if !f.IsValid() || !f.CanAddr() {
		t.Fatalf("%T has no field %s: update the composition golden's reader", ptr, name)
	}
	out, ok := reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem().Interface().(T)
	if !ok {
		var zero T
		t.Fatalf("%T.%s is %s, not %T: update the composition golden's reader", ptr, name, f.Type(), zero)
	}
	return out
}

// compSorted is a sorted copy of in, never nil (the encoder refuses null).
func compSorted(in []string) []string {
	out := append([]string{}, in...)
	slices.Sort(out)
	return out
}

// compModule finds the module of type T in mods.
func compModule[T module.Module](t *testing.T, mods []module.Module) T {
	t.Helper()
	for _, m := range mods {
		if x, ok := m.(T); ok {
			return x
		}
	}
	var zero T
	t.Fatalf("no module of type %T", zero)
	return zero
}

// compToolClass is what a tool does: read, plan (correction plans), propose (approval cards) or
// op (MCP operator tools).
func compToolClass(tl agenttools.Tool) string {
	if _, op := agenttools.Op(tl); op {
		return "op"
	}
	switch {
	case agenttools.IsCorrection(tl):
		return "plan"
	case tl.Mutating():
		return "propose"
	}
	return "read"
}

// compMember signs the first member in and returns their scope (the built-in rules are seeded per
// member).
func compMember(t *testing.T, e *e2eEnv) scope.Scope {
	t.Helper()
	anna := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-anna", "anna@example.test")}
	var me struct {
		ID        string `json:"id"`
		Household struct {
			ID string `json:"id"`
		} `json:"household"`
	}
	anna.json("GET", "/api/identity/me", nil, "", http.StatusOK, &me)
	return scope.Scope{UserID: uuid.MustParse(me.ID), HouseholdID: uuid.MustParse(me.Household.ID)}
}

// compEncode writes v as indented JSON, one registry entry per line: an element of a list that is
// a struct of scalars (or lists of scalars) stays on one line, in its field order; maps are written
// with sorted keys. A nil list is an error (the golden would say null where a registry is empty).
func compEncode(v any) ([]byte, error) {
	var b bytes.Buffer
	if err := compWrite(&b, reflect.ValueOf(v), "", false); err != nil {
		return nil, err
	}
	b.WriteByte('\n')
	return b.Bytes(), nil
}

func compWrite(b *bytes.Buffer, v reflect.Value, indent string, element bool) error {
	switch v.Kind() {
	case reflect.Struct:
		if element && compFlat(v.Type()) {
			return compInline(b, v.Interface())
		}
		b.WriteString("{")
		first := true
		for i := range v.NumField() {
			f := v.Type().Field(i)
			name, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
			if name == "" || name == "-" || (opts == "omitempty" && v.Field(i).IsZero()) {
				continue
			}
			if !first {
				b.WriteByte(',')
			}
			first = false
			b.WriteString("\n" + indent + "  ")
			if err := compInline(b, name); err != nil {
				return err
			}
			b.WriteString(": ")
			if err := compWrite(b, v.Field(i), indent+"  ", false); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
		}
		b.WriteString("\n" + indent + "}")
	case reflect.Map:
		if v.IsNil() {
			return errors.New("composition golden: a nil map")
		}
		if v.Len() == 0 {
			b.WriteString("{}")
			return nil
		}
		keys := v.MapKeys()
		slices.SortFunc(keys, func(x, y reflect.Value) int { return strings.Compare(x.String(), y.String()) })
		b.WriteString("{")
		for i, k := range keys {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString("\n" + indent + "  ")
			if err := compInline(b, k.String()); err != nil {
				return err
			}
			b.WriteString(": ")
			if err := compWrite(b, v.MapIndex(k), indent+"  ", false); err != nil {
				return err
			}
		}
		b.WriteString("\n" + indent + "}")
	case reflect.Slice:
		if v.IsNil() {
			return errors.New("composition golden: a nil list")
		}
		if v.Len() == 0 {
			b.WriteString("[]")
			return nil
		}
		b.WriteString("[")
		for i := range v.Len() {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString("\n" + indent + "  ")
			if err := compWrite(b, v.Index(i), indent+"  ", true); err != nil {
				return err
			}
		}
		b.WriteString("\n" + indent + "]")
	default:
		return compInline(b, v.Interface())
	}
	return nil
}

// compFlat: every field is a scalar or a list of scalars.
func compFlat(t reflect.Type) bool {
	for i := range t.NumField() {
		ft := t.Field(i).Type
		if ft.Kind() == reflect.Slice {
			ft = ft.Elem()
		}
		switch ft.Kind() {
		case reflect.Struct, reflect.Map, reflect.Slice, reflect.Array, reflect.Pointer, reflect.Interface:
			return false
		}
	}
	return true
}

// compInline writes v as compact JSON without HTML escaping; a null in it (a nil list of an entry)
// is an error.
func compInline(b *bytes.Buffer, v any) error {
	var tmp bytes.Buffer
	enc := json.NewEncoder(&tmp)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return err
	}
	out := bytes.TrimSuffix(tmp.Bytes(), []byte("\n"))
	if bytes.Contains(out, []byte(":null")) || bytes.Equal(out, []byte("null")) {
		return fmt.Errorf("composition golden: null in %s", out)
	}
	b.Write(out)
	return nil
}
