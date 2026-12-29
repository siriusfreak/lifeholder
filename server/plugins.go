package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/siriusfreak/lifeholder/internal/documents/parsebox"
	"github.com/siriusfreak/lifeholder/internal/export"
	"github.com/siriusfreak/lifeholder/migrations"
	"github.com/siriusfreak/lifeholder/sdk/db"
	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/pack"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Plugins (ADR 0001 §2-3, §7, §9): every definition a package of the binary registered from its
// init (plugin.Register) is an optional component of the graph after the core's, sorted by id, so
// the core's declared and build order stay those of the composition golden. The official build
// links the first-party plugins with a blank import each (plugin_<id>.go: the carriers dhl, gls
// and track17); the tests compose theirs instead with withPlugins.

// allComponents are the core's components and the plugins'.
func allComponents(defs []plugin.Def) []component {
	return append(components(), pluginComponents(defs)...)
}

// pluginComponents turn the plugins' definitions into components: optional, with their manifest's
// requires as hard edges, built on a pluginHost.
func pluginComponents(defs []plugin.Def) []component {
	out := make([]component, 0, len(defs))
	for _, d := range defs {
		c := component{name: d.Manifest.ID, requires: d.Manifest.RequiredUnits(), optional: true, plugin: &d,
			build: func(h *hostImpl) (module.Module, error) { return buildPlugin(h, d) }}
		if d.Bind != nil {
			c.bind = func(h *hostImpl) error { return d.Bind(h.plugin) }
		}
		out = append(out, c)
	}
	return out
}

// Reasons a plugin is left out at build time (host.ErrAbsent), in the startup report's words.
var (
	errNotConfigured = fmt.Errorf("%w: not_configured", host.ErrAbsent)
	errNotApplicable = fmt.Errorf("%w: not_applicable", host.ErrAbsent)
)

// buildPlugin builds a plugin on its own host. A plugin whose countries none of the enabled packs
// is for does not apply; with activation when_configured, one that misses a required key, or whose
// Build answers plugin.ErrNotConfigured, is not configured. Both leave it out of the process
// (host.ErrAbsent), and every unit that requires it with it. A plugin with activation always that
// answers ErrNotConfigured stops the start.
func buildPlugin(h *hostImpl, d plugin.Def) (module.Module, error) {
	m := d.Manifest
	ph := newPluginHost(h, d)
	h.plugin = ph
	if len(m.Countries) > 0 && !slices.ContainsFunc(m.Countries, func(c string) bool {
		_, ok := h.deps.PackSet.ForCountry(c)
		return ok
	}) {
		return nil, errNotApplicable
	}
	if missing := ph.cfg.Missing(); len(missing) > 0 {
		if m.Activation != plugin.ActivationWhenConfigured {
			return nil, fmt.Errorf("unit %s: required configuration missing: %s", m.ID, strings.Join(missing, ", "))
		}
		return nil, errNotConfigured
	}
	mod, err := d.Build(ph)
	if errors.Is(err, plugin.ErrNotConfigured) {
		if m.Activation != plugin.ActivationWhenConfigured {
			return nil, fmt.Errorf("unit %s answers not configured, but its activation is %s: %w", m.ID, m.Activation, err)
		}
		return nil, errNotConfigured
	}
	return mod, err
}

// pluginHost is a plugin's Host (plugin.Host): the core's host narrowed by its manifest (ADR 0001
// §7). Getenv and Config answer only declared keys; DB, the system role, only with system_fanout;
// the HTTP clients dial only the declared egress; the LLM logs every call under the unit.
type pluginHost struct {
	*hostImpl
	def plugin.Def
	cfg plugin.ConfigReader
	llm *llm.Extractor
}

var _ plugin.Host = (*pluginHost)(nil)

func newPluginHost(h *hostImpl, d plugin.Def) *pluginHost {
	ph := &pluginHost{hostImpl: h, def: d, cfg: plugin.NewConfig(d.Manifest, h.deps.Getenv)}
	if h.deps.Provider != nil {
		ph.llm = llm.NewExtractor(h.deps.Provider, h.deps.ExtractorModel, h.deps.Logger.With("unit", d.Manifest.ID),
			llm.WithTracerProvider(h.deps.Tracer))
	} else {
		ph.llm = h.deps.Extractor
	}
	return ph
}

func (p *pluginHost) Manifest() plugin.Manifest   { return p.def.Manifest }
func (p *pluginHost) Config() plugin.ConfigReader { return p.cfg }
func (p *pluginHost) Getenv(key string) string    { return p.cfg.Get(key) }
func (p *pluginHost) LLM() *llm.Extractor         { return p.llm }
func (p *pluginHost) ParseBox() plugin.ParseBox   { return parseBox{} }
func (p *pluginHost) Uploads() plugin.Uploads     { return p.deps.Uploads }
func (p *pluginHost) HTTPClient(t time.Duration) *http.Client {
	return plugin.EgressClient(p.def.Manifest, p.net(p.deps.HTTPClient(t)))
}

func (p *pluginHost) PublicHTTPClient(t time.Duration) *http.Client {
	return plugin.EgressClient(p.def.Manifest, p.net(p.deps.PublicHTTPClient(t)))
}

// net puts the composition's plugin transport (a test's fake API) under c, when there is one.
func (p *pluginHost) net(c *http.Client) *http.Client {
	if p.pluginNet != nil {
		c.Transport = p.pluginNet
	}
	return c
}

// DB is the module path with the system role, only for a unit whose manifest declares
// system_fanout (ADR 0001 §7); the startup report lists it.
func (p *pluginHost) DB() db.DB {
	if p.def.Manifest.SystemFanout == "" {
		return p.hostImpl.DB()
	}
	return p.deps.Pools.ForModule()
}

func (p *pluginHost) CallbackState(_ context.Context, sc scope.Scope, path string) (string, error) {
	return p.deps.States.Issue(sc, p.def.Manifest.ID, path)
}

// parseBox is the documents' parse workers (parsebox's functions: the workers when they run, this
// process otherwise).
type parseBox struct{}

func (parseBox) PageTexts(ctx context.Context, pdf []byte) ([]string, error) {
	return parsebox.PageTexts(ctx, pdf)
}

func (parseBox) ImageToPDF(ctx context.Context, img []byte) ([]byte, error) {
	return parsebox.ImageToPDF(ctx, img)
}

func (parseBox) Merge(ctx context.Context, parts ...[]byte) ([]byte, error) {
	return parsebox.Merge(ctx, parts...)
}

// checkPlugins compares each built plugin's manifest with what it implements (ADR 0001 §2): its
// module's capabilities, its ledger and locales, its export part. A difference stops the start.
func checkPlugins(g *host.Graph, comps []component) error {
	exported := map[string]bool{}
	for _, c := range host.Contributions[export.Part](g) {
		exported[c.Unit] = true
	}
	defs := map[string]*plugin.Def{}
	for _, c := range comps {
		if c.plugin != nil {
			defs[c.name] = c.plugin
		}
	}
	var errs []error
	for _, m := range g.Modules() {
		d := defs[m.Name()]
		if d == nil {
			continue
		}
		im, err := plugin.Inspect(m)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		im.Set(plugin.CapMigrations, d.Migrations != nil)
		im.Set(plugin.CapMessages, d.Locales != nil)
		im.Set(plugin.CapExport, exported[m.Name()])
		errs = append(errs, plugin.CheckCapabilities(d.Manifest, im))
	}
	return errors.Join(errs...)
}

// migrationSources are the ledgers this process runs (ADR 0003 §1): the core's, then the enabled
// packs' and plugins'. A plugin's ledger is plugin.<id>, after the ledgers of the plugins it
// requires; a pack contributes one through plugin.MigrationsProvider.
func migrationSources(comps []component, on func(string) bool, packs []string) []db.Source {
	sources := []db.Source{migrations.Core()}
	for _, id := range packs {
		if p, ok := pack.Lookup(id); ok {
			if mp, ok := p.(plugin.MigrationsProvider); ok {
				sources = append(sources, mp.Migrations())
			}
		}
	}
	ledger := map[string]bool{}
	for _, c := range comps {
		if c.plugin != nil && c.plugin.Migrations != nil {
			ledger[c.name] = true
		}
	}
	for _, c := range comps {
		if c.plugin == nil || c.plugin.Migrations == nil || !on(c.name) {
			continue
		}
		s := db.Source{Name: "plugin." + c.name, FS: c.plugin.Migrations, RequiresCore: c.plugin.RequiresCore,
			Owns: c.plugin.Manifest.Owns}
		for _, r := range c.requires {
			if ledger[r] && on(r) {
				s.After = append(s.After, "plugin."+r)
			}
		}
		sources = append(sources, s)
	}
	return sources
}

// legacyCallbackOwners are the core units that serve a legacy callback path today: while one is
// built, its route wins and a plugin's alias is not mounted.
var legacyCallbackOwners = map[string]string{"/api/bank/callback": "finance", "/api/google/callback": "mail"}

// mountPluginRoutes mounts the generic upload endpoint and the units' callback routes (ADR 0001 §9)
// behind the session chain: GET /api/<unit>/callback/<path>, its state checked by the host, and a
// legacy path as an alias when its core owner is not built.
func mountPluginRoutes(mux *http.ServeMux, chain httpx.Chain, a *app, uploads *plugin.UploadStore, states plugin.States) error {
	mux.Handle("POST "+plugin.UploadsPath, chain.Then(uploads.Handler()))
	claimed := map[string]string{}
	for _, m := range a.modules.Modules() {
		p, ok := m.(plugin.CallbackRoutesProvider)
		if !ok {
			continue
		}
		routes := p.CallbackRoutes()
		if err := plugin.CheckCallbackRoutes(m.Name(), routes, claimed); err != nil {
			return err
		}
		for _, r := range routes {
			h := chain.Then(states.CallbackHandler(m.Name(), r))
			mux.Handle("GET "+plugin.CallbackPrefix(m.Name())+r.Path, h)
			if r.Legacy == "" {
				continue
			}
			if owner := legacyCallbackOwners[r.Legacy]; a.plan.has(owner) {
				a.logger.Info("callback route: the core serves the legacy path; the unit's alias is not mounted",
					"unit", m.Name(), "path", r.Legacy, "core", owner)
				continue
			}
			mux.Handle("GET "+r.Legacy, h)
		}
	}
	return nil
}
