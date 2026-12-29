// Package plugintest is the test kit of a plugin (ADR 0001 §7, §12): it builds the plugin on a host
// of its own and checks it against the rules the composition root applies at startup, and the
// ones only a test can see.
//
//   - CheckUnitFile: the generated Go manifest is the unit's lifeholder.unit.yaml.
//   - Build: the plugin built alone (its required units are stubs that publish the ports the test
//     hands in), with the capability check of the startup (manifest against code).
//   - CheckEgress: the host's HTTP clients refuse every undeclared host, as the composition root's
//     do; Host.Egress lists the refusals and CheckEgress fails on any.
//   - CheckLedger: migtest's static checks of the unit's own ledger (versions.txt, statements,
//     references to its Owns, the system-columns headers).
//   - CheckSchema: on a database migrated with the core and the unit's ledger, the unit created
//     exactly its Owns, every owned table with owner_id has row-level security (dbtest's RLS check)
//     and reaches the export: it is in the manifest's export tables, which an export part the unit
//     contributes writes, or in its derived tables.
//   - CheckTools: agent tool names start with the unit's id, scopes come from the core vocabulary,
//     mail:read:self only with the mail capability, and ToolsGolden pins the list.
//
// Each check has a form that returns its problems (…Problems), so a test can assert that a broken
// unit fails it.
//
// Stability: experimental
package plugintest

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/blob"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/crypto"
	"github.com/siriusfreak/lifeholder/sdk/db"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/embed"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/migtest"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/pack"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
	"github.com/siriusfreak/lifeholder/sdk/ports/export"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// CheckUnitFile fails when def's manifest differs from dir's lifeholder.unit.yaml (run lhgen unit).
func CheckUnitFile(t testing.TB, dir string, def plugin.Def) {
	t.Helper()
	if err := UnitFileProblem(dir, def); err != nil {
		t.Error(err)
	}
}

// UnitFileProblem is CheckUnitFile's error.
func UnitFileProblem(dir string, def plugin.Def) error {
	b, err := os.ReadFile(filepath.Join(dir, plugin.FileName))
	if err != nil {
		return err
	}
	m, err := plugin.Parse(b)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(m, def.Manifest) {
		return fmt.Errorf("%s and the Go manifest differ: run lhgen unit %s", plugin.FileName, dir)
	}
	return def.Check()
}

// Options are what Build needs besides the definition.
type Options struct {
	// Env is the unit's configuration (only declared keys are read).
	Env map[string]string
	// DB is the test database; nil leaves the host without one (DB panics, Scoped's transactions
	// fail).
	DB *dbtest.DB
	// Required builds the stub of each unit the plugin requires: the stub publishes the ports the
	// plugin reads (host.Provide). A required unit without an entry is an empty stub.
	Required map[string]func(h host.Host)
	// Transport answers the host's HTTP clients behind the egress check (nil: every request that
	// passes the check fails with ErrNoNetwork).
	Transport http.RoundTripper
	// Blobs is the blob store (nil: an in-memory one).
	Blobs blob.Store
	// Now is the clock (nil: time.Now).
	Now func() time.Time
	// Countries are the countries of the enabled packs (a plugin that names countries applies when
	// one of them is here).
	Countries []string
}

// ErrNoNetwork answers a request that passed the egress check when the test gave no Transport.
var ErrNoNetwork = errors.New("plugintest: no network in this test (Options.Transport)")

// Built is a plugin built by Build.
type Built struct {
	Module module.Module
	Host   *Host
	Graph  *host.Graph
	// Absent is the graph's answer when the plugin left itself out (not configured): nil Module.
	Absent error
}

// Build builds def alone, the way the composition root does: its countries, its activation and
// its required configuration first, then Build and Bind on a Host of its own, then the startup's
// capability check. A failure is fatal.
func Build(t testing.TB, def plugin.Def, o Options) Built {
	t.Helper()
	b, err := BuildErr(def, o)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// BuildErr is Build's error.
func BuildErr(def plugin.Def, o Options) (Built, error) {
	if err := def.Check(); err != nil {
		return Built{}, err
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Blobs == nil {
		o.Blobs = blob.NewMemory(nil)
	}
	m := def.Manifest
	var comps []host.Component
	if len(m.RequiredUnits()) > len(stubs) {
		return Built{}, fmt.Errorf("plugintest: unit %s requires %d units; the kit stubs at most %d", m.ID, len(m.RequiredUnits()), len(stubs))
	}
	for i, r := range m.RequiredUnits() {
		provide := o.Required[r]
		comps = append(comps, host.Component{Name: r, Build: func(h host.Host) (module.Module, error) {
			if provide != nil {
				provide(h)
			}
			return stubs[i](r), nil
		}})
	}
	var ph *Host
	comps = append(comps, host.Component{Name: m.ID, Requires: m.RequiredUnits(),
		Build: func(h host.Host) (module.Module, error) {
			ph = h.(*Host)
			if len(m.Countries) > 0 && !slices.ContainsFunc(m.Countries, func(c string) bool { return slices.Contains(o.Countries, c) }) {
				return nil, fmt.Errorf("%w: not_applicable", host.ErrAbsent)
			}
			if missing := ph.cfg.Missing(); len(missing) > 0 {
				if m.Activation != plugin.ActivationWhenConfigured {
					return nil, fmt.Errorf("required configuration missing: %s", strings.Join(missing, ", "))
				}
				return nil, fmt.Errorf("%w: not_configured", host.ErrAbsent)
			}
			mod, err := def.Build(ph)
			if errors.Is(err, plugin.ErrNotConfigured) && m.Activation == plugin.ActivationWhenConfigured {
				return nil, fmt.Errorf("%w: not_configured", host.ErrAbsent)
			}
			return mod, err
		},
		Bind: func(b host.Binder) error {
			if def.Bind == nil {
				return nil
			}
			return def.Bind(b.(*Host))
		}})
	g, err := host.NewGraph(comps...)
	if err != nil {
		return Built{}, err
	}
	sealer, err := crypto.NewSealer(map[string][]byte{"plugintest": []byte("plugintest-sealer-key-32-bytes!!")}, "plugintest")
	if err != nil {
		return Built{}, err
	}
	shared := &shared{opts: o, sealer: sealer}
	shared.uploads = &plugin.UploadStore{Blobs: o.Blobs, Sealer: sealer, Now: o.Now}
	if err := g.Build(func(unit string) host.Host {
		return &Host{unit: unit, ports: g.Ports(), def: def, cfg: plugin.NewConfig(def.Manifest, envOf(o.Env, unit == m.ID)),
			shared: shared}
	}); err != nil {
		return Built{}, err
	}
	if err := g.Bind(); err != nil {
		return Built{}, err
	}
	out := Built{Graph: g, Host: ph}
	for _, a := range g.Absent() {
		if a.Unit == m.ID {
			out.Absent = a.Err
			return out, nil
		}
	}
	for _, mod := range g.Modules() {
		if mod.Name() == m.ID {
			out.Module = mod
		}
	}
	if err := CapabilityProblem(out); err != nil {
		return out, err
	}
	return out, nil
}

// CapabilityProblem compares the built plugin's manifest with what it implements, as the startup
// does.
func CapabilityProblem(b Built) error {
	im, err := plugin.Inspect(b.Module)
	if err != nil {
		return err
	}
	d := b.Host.def
	im.Set(plugin.CapMigrations, d.Migrations != nil)
	im.Set(plugin.CapMessages, d.Locales != nil)
	im.Set(plugin.CapExport, len(b.ExportParts()) > 0)
	return plugin.CheckCapabilities(d.Manifest, im)
}

// ExportParts are the export parts the plugin contributed.
func (b Built) ExportParts() []export.Part {
	var out []export.Part
	for _, c := range host.Contributions[export.Part](b.Graph) {
		if c.Unit == b.Host.def.Manifest.ID {
			out = append(out, c.Value)
		}
	}
	return out
}

func envOf(env map[string]string, own bool) func(string) string {
	return func(k string) string {
		if !own {
			return ""
		}
		return env[k]
	}
}

// stub is a required unit's module in a plugin's test. The graph publishes every module under its
// type, so each required unit's stub has a type of its own (stub[sN]).
type stub[K any] struct {
	module.Base
	name string
}

func (s *stub[K]) Name() string                       { return s.name }
func (s *stub[K]) Routes(*http.ServeMux, httpx.Chain) {}

type (
	s0 struct{}
	s1 struct{}
	s2 struct{}
	s3 struct{}
	s4 struct{}
	s5 struct{}
	s6 struct{}
	s7 struct{}
)

// stubs make the stub of the i-th required unit.
var stubs = []func(name string) module.Module{
	func(n string) module.Module { return &stub[s0]{name: n} }, func(n string) module.Module { return &stub[s1]{name: n} },
	func(n string) module.Module { return &stub[s2]{name: n} }, func(n string) module.Module { return &stub[s3]{name: n} },
	func(n string) module.Module { return &stub[s4]{name: n} }, func(n string) module.Module { return &stub[s5]{name: n} },
	func(n string) module.Module { return &stub[s6]{name: n} }, func(n string) module.Module { return &stub[s7]{name: n} },
}

// shared are the services every unit of a test graph shares.
type shared struct {
	opts    Options
	sealer  *crypto.Sealer
	uploads *plugin.UploadStore

	mu     sync.Mutex
	egress []string
}

// Host is the plugin.Host of a test: the platform's services as fakes or the test database, the
// manifest's narrowing as in the composition root.
type Host struct {
	unit   string
	ports  *host.Ports
	def    plugin.Def
	cfg    plugin.ConfigReader
	shared *shared
}

var _ plugin.Host = (*Host)(nil)

func (h *Host) Unit() string                 { return h.unit }
func (h *Host) Ports() *host.Ports           { return h.ports }
func (h *Host) Manifest() plugin.Manifest    { return h.def.Manifest }
func (h *Host) Config() plugin.ConfigReader  { return h.cfg }
func (h *Host) Getenv(key string) string     { return h.cfg.Get(key) }
func (h *Host) Blobs() blob.Store            { return h.shared.opts.Blobs }
func (h *Host) Sealer() *crypto.Sealer       { return h.shared.sealer }
func (h *Host) Events() events.Publisher     { return recorder{} }
func (h *Host) Jobs() *jobs.Deferred         { return &jobs.Deferred{} }
func (h *Host) LLM() *llm.Extractor          { return llm.NewExtractor(llm.NewProvider(llm.Backend{}), "", nil) }
func (h *Host) Regions() region.Resolver     { return nil }
func (h *Host) Packs() pack.Resolver         { return nil }
func (h *Host) Planner() agenttools.Planner  { return nil }
func (h *Host) Clock() clock.Clock           { return clockFunc(h.shared.opts.Now) }
func (h *Host) Location() *time.Location     { return time.UTC }
func (h *Host) Logger() *slog.Logger         { return slog.New(slog.DiscardHandler) }
func (h *Host) Tracer() trace.TracerProvider { return noop.NewTracerProvider() }
func (h *Host) ParseBox() plugin.ParseBox    { return nil }
func (h *Host) Uploads() plugin.Uploads      { return h.shared.uploads }

func (h *Host) Embedder() (embed.Embedder, bool) { return nil, false }

// UploadStore is the host's uploads, for a test that uploads a file first.
func (h *Host) UploadStore() *plugin.UploadStore { return h.shared.uploads }

// DB is the test database's module path, only with system_fanout (ADR 0001 §7).
func (h *Host) DB() db.DB {
	if h.def.Manifest.SystemFanout == "" || h.unit != h.def.Manifest.ID {
		panic(&host.Error{Unit: h.unit, Op: "DB", Msg: "the system role goes only to a unit that declares a system fan-out"})
	}
	return h.database().ForModule()
}

// Scoped is the test database's scoped path; without one, every transaction fails with ErrNoDB.
func (h *Host) Scoped() db.Scoped {
	if h.shared.opts.DB == nil {
		return noDB{}
	}
	return h.shared.opts.DB.ScopedOnly()
}

// ErrNoDB answers a transaction of a test that gave no database.
var ErrNoDB = errors.New("plugintest: the test gave no database (plugintest.Options.DB)")

type noDB struct{}

func (noDB) InScope(context.Context, scope.Scope, func(pgx.Tx) error) error { return ErrNoDB }

func (h *Host) database() *dbtest.DB {
	if h.shared.opts.DB == nil {
		panic(&host.Error{Unit: h.unit, Op: "DB", Msg: "the test gave no database (plugintest.Options.DB)"})
	}
	return h.shared.opts.DB
}

func (h *Host) HTTPClient(timeout time.Duration) *http.Client       { return h.client(timeout) }
func (h *Host) PublicHTTPClient(timeout time.Duration) *http.Client { return h.client(timeout) }

func (h *Host) client(timeout time.Duration) *http.Client {
	c := plugin.EgressClient(h.def.Manifest, &http.Client{Timeout: timeout, Transport: egressAnswer{h: h}})
	c.Transport = egressRefusals{h: h, next: c.Transport}
	return c
}

// egressAnswer answers what passed the egress check (the test's Transport); egressRefusals, in
// front of the check, records what it refused.
type egressAnswer struct{ h *Host }

func (e egressAnswer) RoundTrip(r *http.Request) (*http.Response, error) {
	if t := e.h.shared.opts.Transport; t != nil {
		return t.RoundTrip(r)
	}
	return nil, ErrNoNetwork
}

type egressRefusals struct {
	h    *Host
	next http.RoundTripper
}

func (e egressRefusals) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := e.next.RoundTrip(r)
	var refused *plugin.ErrEgress
	if errors.As(err, &refused) {
		e.h.shared.mu.Lock()
		e.h.shared.egress = append(e.h.shared.egress, refused.Host)
		e.h.shared.mu.Unlock()
	}
	return resp, err
}

// CallbackState is a state the test's callback requests carry.
func (h *Host) CallbackState(_ context.Context, sc scope.Scope, path string) (string, error) {
	return h.States().Issue(sc, h.def.Manifest.ID, path)
}

// States are the host's callback states, for a test that calls a callback route.
func (h *Host) States() plugin.States {
	return plugin.States{Sealer: h.shared.sealer, Now: h.shared.opts.Now}
}

// Egress lists the hosts the unit tried to dial against its manifest, in order.
func (h *Host) Egress() []string {
	h.shared.mu.Lock()
	defer h.shared.mu.Unlock()
	return slices.Clone(h.shared.egress)
}

// CheckEgress fails when the unit tried to dial a host its manifest does not declare.
func CheckEgress(t testing.TB, b Built) {
	t.Helper()
	if p := EgressProblem(b); p != nil {
		t.Error(p)
	}
}

// EgressProblem is CheckEgress's error.
func EgressProblem(b Built) error {
	if hosts := b.Host.Egress(); len(hosts) > 0 {
		return fmt.Errorf("unit %s dialled %s, which its manifest's egress does not declare (ADR 0001 §7)",
			b.Host.def.Manifest.ID, strings.Join(hosts, ", "))
	}
	return nil
}

type recorder struct{}

func (recorder) Publish(context.Context, pgx.Tx, events.Event) error { return nil }

type clockFunc func() time.Time

func (f clockFunc) Now() time.Time { return f() }

// Source is the unit's ledger as the composition root runs it.
func Source(def plugin.Def) db.Source {
	return db.Source{Name: "plugin." + def.Manifest.ID, FS: def.Migrations, RequiresCore: def.RequiresCore,
		Owns: def.Manifest.Owns}
}

// CheckLedger runs migtest's static checks on the unit's ledger; versions is its versions.txt.
func CheckLedger(t testing.TB, def plugin.Def, versions []byte) {
	t.Helper()
	if def.Migrations == nil {
		t.Fatalf("unit %s has no ledger", def.Manifest.ID)
	}
	migtest.CheckSource(t, Source(def), migtest.SourceOptions{Ledger: versions})
}

// Database is a test database migrated with the core and the unit's ledger.
func Database(t testing.TB, def plugin.Def) *dbtest.DB {
	t.Helper()
	return dbtest.New(t, dbtest.Sources(append(dbtest.DefaultSources(), Source(def))...))
}

// CheckSchema checks the unit's tables on d (Database): RLS (dbtest.SchemaRLSCheck, allowlist for
// tables without owner_id), exactly the Owns created, and export coverage against b's parts.
func CheckSchema(t testing.TB, d *dbtest.DB, b Built, allowlist map[string]string) {
	t.Helper()
	dbtest.SchemaRLSCheck(t, d, allowlist)
	for _, p := range SchemaProblems(t, d, b) {
		t.Error(p)
	}
}

// SchemaProblems are CheckSchema's problems beyond the RLS check: an owned table the ledger does
// not create, a table with the unit's prefix it does not own, an owned table with owner_id that is
// neither exported nor derived, and export tables without an export part.
func SchemaProblems(t testing.TB, d *dbtest.DB, b Built) []string {
	t.Helper()
	m := b.Host.def.Manifest
	ctx := context.Background()
	withOwner := map[string]bool{}
	var created []string
	err := d.AsSystem(ctx, "plugintest schema", func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT c.relname, EXISTS (SELECT 1 FROM pg_attribute a WHERE a.attrelid = c.oid AND a.attname = 'owner_id' AND NOT a.attisdropped)
			  FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
			 WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p') AND c.relname LIKE $1 ORDER BY 1`,
			strings.ReplaceAll(m.ID, "_", `\_`)+`\_%`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var name string
			var owner bool
			if err := rows.Scan(&name, &owner); err != nil {
				return err
			}
			created = append(created, name)
			withOwner[name] = owner
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, o := range m.Owns {
		if !slices.Contains(created, o) {
			out = append(out, fmt.Sprintf("owns %s, which its ledger does not create", o))
		}
	}
	for _, c := range created {
		if !slices.Contains(m.Owns, c) {
			out = append(out, fmt.Sprintf("its ledger creates %s, which its manifest's owns does not list", c))
			continue
		}
		if withOwner[c] && !slices.Contains(m.Export.Tables, c) && !slices.Contains(m.Export.Derived, c) {
			out = append(out, fmt.Sprintf("table %s has owner_id but is neither in export.tables nor in export.derived: "+
				"a member's export would leave its rows out (ADR 0001 §7)", c))
		}
	}
	if len(m.Export.Tables) > 0 && len(b.ExportParts()) == 0 {
		out = append(out, "export.tables are declared, but the unit contributes no export.Part")
	}
	return out
}

// ScopeVocabulary are the token scopes a unit's tools may name (proto/lifeholder/agent/v1).
var ScopeVocabulary = []string{"records:read", "records:plan", "records:apply", "jobs:run", plugin.MailReadScope}

// ToolsProblems checks the unit's agent tools: hand-written ones (Module.Tools) and generated ones
// (their procedures' scopes): the name prefix <unit>_, scopes from the core vocabulary, the mail
// scope only with the mail capability.
func ToolsProblems(b Built) []string {
	m := b.Host.def.Manifest
	var out []string
	for _, tl := range b.Module.Tools() {
		if !strings.HasPrefix(tl.Name(), m.ID+"_") {
			out = append(out, fmt.Sprintf("tool %s: a plugin's tool names start with %s_", tl.Name(), m.ID))
		}
	}
	if g, ok := b.Module.(module.GeneratedToolsProvider); ok {
		for proc, scopes := range g.AgentScopes() {
			for _, s := range scopes {
				switch {
				case !slices.Contains(ScopeVocabulary, s):
					out = append(out, fmt.Sprintf("procedure %s: scope %q is not in the core vocabulary", proc, s))
				case s == plugin.MailReadScope && !m.Has(plugin.CapMail):
					out = append(out, fmt.Sprintf("procedure %s: %s needs the mail capability", proc, s))
				}
			}
		}
	}
	slices.Sort(out)
	return out
}

// CheckTools fails on ToolsProblems and compares the tool names with golden (a file of one name per
// line; GOLDEN_UPDATE=1 rewrites it).
func CheckTools(t testing.TB, b Built, golden string) {
	t.Helper()
	for _, p := range ToolsProblems(b) {
		t.Error(p)
	}
	var names []string
	for _, tl := range b.Module.Tools() {
		names = append(names, tl.Name())
	}
	if g, ok := b.Module.(module.GeneratedToolsProvider); ok {
		for proc := range g.AgentScopes() {
			names = append(names, proc)
		}
	}
	slices.Sort(names)
	got := strings.Join(names, "\n") + "\n"
	if os.Getenv("GOLDEN_UPDATE") == "1" {
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("%v (GOLDEN_UPDATE=1 writes it)", err)
	}
	if string(want) != got {
		t.Errorf("the unit's tools differ from %s (GOLDEN_UPDATE=1 rewrites it):\nwant\n%sgot\n%s", golden, want, got)
	}
}

// FS is a helper for a unit's embedded folder: fs.Sub that fails the test.
func FS(t testing.TB, fsys fs.FS, dir string) fs.FS {
	t.Helper()
	sub, err := fs.Sub(fsys, dir)
	if err != nil {
		t.Fatal(err)
	}
	return sub
}
