package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"go.opentelemetry.io/otel/trace"

	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/home/v1/homev1connect"
	"github.com/siriusfreak/lifeholder/internal/agent"
	"github.com/siriusfreak/lifeholder/internal/documents"
	"github.com/siriusfreak/lifeholder/internal/documents/parsebox"
	"github.com/siriusfreak/lifeholder/internal/finance"
	"github.com/siriusfreak/lifeholder/internal/home"
	"github.com/siriusfreak/lifeholder/internal/identity"
	"github.com/siriusfreak/lifeholder/internal/mail"
	"github.com/siriusfreak/lifeholder/internal/mcp"
	"github.com/siriusfreak/lifeholder/internal/notify"
	"github.com/siriusfreak/lifeholder/internal/pipelines"
	"github.com/siriusfreak/lifeholder/internal/platform/config"
	"github.com/siriusfreak/lifeholder/internal/platform/prompts"
	"github.com/siriusfreak/lifeholder/internal/share"
	"github.com/siriusfreak/lifeholder/internal/shipments"
	"github.com/siriusfreak/lifeholder/internal/syshealth"
	"github.com/siriusfreak/lifeholder/internal/web"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/blob"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/crypto"
	"github.com/siriusfreak/lifeholder/sdk/db"
	"github.com/siriusfreak/lifeholder/sdk/embed"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/actions/v1/actionsv1connect"
	agentv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/agent/v1"
	"github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/agent/v1/agentv1connect"
	plhistory "github.com/siriusfreak/lifeholder/sdk/history"
	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/i18n"
	"github.com/siriusfreak/lifeholder/sdk/index"
	"github.com/siriusfreak/lifeholder/sdk/jobctl"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/observability"
	"github.com/siriusfreak/lifeholder/sdk/pack"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/vocab"
)

// sseHeartbeat keeps reverse proxies (their idle timeout) from closing quiet event streams.
const sseHeartbeat = 25 * time.Second

// options are what Main's options set (WithWebFS, WithVersion), and test seams: the integration
// test swaps external services for fakes without build tags or environment switches that a
// production binary would also understand.
type options struct {
	// webFS is the single-page app the server serves (WithWebFS); nil: the bundle embedded in
	// internal/web.
	webFS fs.FS
	// version is the build stamped into the binary (WithVersion); "": the package's version.
	version string
	// overlay names a distribution's own units (WithOverlay); "": none.
	overlay      string
	blobs        blob.Store
	modelBuilder llm.Builder
	// parseWorkers: document parsing runs in worker processes of this binary (only Main sets
	// it: a test binary is no worker).
	parseWorkers bool
	// profile is the build profile the process composes (zero: the official one); the profile
	// matrix composes the others from the test binary.
	profile buildProfile
	// plugins replaces the plugins the binary registered (plugin.Registered) when set: the tests'
	// plugins, which no other test of the binary sees.
	plugins    []plugin.Def
	setPlugins bool
	// pluginTransport answers the plugins' HTTP clients behind their egress check (tests: a fake
	// carrier API); nil dials.
	pluginTransport http.RoundTripper
}

// Option adjusts the server (Main) and the process it composes (newApp).
type Option func(*options)

// WithWebFS serves dist as the web app instead of the bundle embedded in internal/web: a
// distribution's own build of web/ with its plugins' web folders (ADR 0010 §1). dist has
// index.html at its top level.
func WithWebFS(dist fs.FS) Option { return func(o *options) { o.webFS = dist } }

// WithVersion is the build the binary reports (start log, OTel, MCP, system_status, units): the
// value the binary's main package had stamped (-ldflags "-X main.version=..."). Empty keeps "dev".
func WithVersion(v string) Option { return func(o *options) { o.version = v } }

// WithOverlay names the distribution's own units in the start log ("overlay built in") and in
// lifeholder verify's units (ADR 0010 §2): a distribution that replaces an overlay build passes
// that overlay's name, so the two builds' snapshots of one database compare equal. It changes
// nothing that is composed; the official binary passes none.
func WithOverlay(name string) Option { return func(o *options) { o.overlay = name } }

func withBlobs(s blob.Store) Option         { return func(o *options) { o.blobs = s } }
func withModelBuilder(b llm.Builder) Option { return func(o *options) { o.modelBuilder = b } }
func withParseWorkers() Option              { return func(o *options) { o.parseWorkers = true } }
func withProfile(p buildProfile) Option     { return func(o *options) { o.profile = p } }
func withPlugins(defs ...plugin.Def) Option {
	return func(o *options) { o.plugins, o.setPlugins = defs, true }
}
func withPluginTransport(rt http.RoundTripper) Option {
	return func(o *options) { o.pluginTransport = rt }
}

// pluginDefs are the plugins the process composes.
func (o options) pluginDefs() []plugin.Def {
	if o.setPlugins {
		return o.plugins
	}
	return plugin.Registered()
}

// app is the composed process: one handler for the API + UI, one for metrics, and the background
// parts (River, the event hub) that start and stop with it.
type app struct {
	cfg     config.Config
	logger  *slog.Logger
	handler http.Handler
	metrics http.Handler
	health  *httpx.Health
	webFS   fs.FS // the single-page app (WithWebFS; by default internal/web's bundle)

	pools         *db.Pools
	river         *river.Client[pgx.Tx]
	hub           *events.PGHub
	modules       *module.Set
	graph         *host.Graph    // the component graph the modules were built from (ADR 0001 §5)
	plan          unitPlan       // the units the graph was built of (ADR 0001 §6)
	loc           *time.Location // the installation's zone (HOUSEHOLD_TZ, by default the enabled pack's)
	stopTracing   func(context.Context) error
	cancelHub     context.CancelFunc
	hubDone       chan struct{}
	shutdownDrain time.Duration

	// Collected from the modules after module.NewSet; search, agent and calendar read them
	// through late-bound getters.
	proposals *actions.Proposals
	// toolTaint says what each tool's result can carry (module.ToolTaintProvider); the agent holds
	// this map from its construction on, and newApp fills it once the module set exists, before
	// anything runs. mailScope is the owner's mail in every module (module.MailScopeProvider):
	// mail tools, mail job kinds, mail record kinds.
	toolTaint agenttools.SourceTable
	mailScope module.MailScope
	tools     *agenttools.Registry
	// ops are the MCP operator tools (§9.67), served only by /mcp to tokens with allow_write;
	// triggers is the run_job allow-list collected from the modules.
	ops       *agenttools.Registry
	triggers  *jobctl.Set
	refs      *refs.Registry
	chunkers  map[string]index.Chunker
	embedder  embed.Embedder
	webSearch agent.WebSearcher
	// multipartPrefixes are the API paths that accept multipart uploads past the CSRF middleware
	// (module.MultipartRoutes: documents, bank statements, broker exports, the vest schedule,
	// meter photos, the HiBob calendar file); everything else must send JSON.
	// TestMultipartRoutesPassCSRF checks them against api/*.yaml.
	multipartPrefixes []string
	// publicRoutes mounts the session-less routes outside /api: the sign-in's and the modules'
	// (module.PublicRouter: calendar feeds, share links, MCP OAuth metadata).
	publicRoutes func(*http.ServeMux) error
	// apiRoutes mounts the modules' hand-written /api routes behind the session chain
	// (module.APIRouter: the documents bulk edit, §9.57).
	apiRoutes func(*http.ServeMux, httpx.Chain) error
	// pluginRoutes mounts the units' report, the generic upload and the callback routes (plugins.go).
	pluginRoutes func(*http.ServeMux) error
	// mcp serves /mcp outside /api: its own bearer tokens, not the OIDC session (backlog #5).
	mcp http.Handler
	// rpc are the Connect servers: Public mounted next to /api behind the session chain, Agent
	// reached only in process (ARCH-V2 §2.7).
	rpc *rpc.Servers
	// generated are the merged registries of generated tools (module.GeneratedToolsProvider): the
	// Agent server's scopes per procedure (generated.ScopesFor) and the policy defaults.
	generated *module.Generated
	// historyKinds are the procedures whose writes the history reads as imports
	// (module.HistoryKindsProvider: the statement and broker file imports, as their REST routes are).
	historyKinds map[string]plhistory.Kind

	// For the dev seed and the end-to-end tests: the blob store and the event outbox the modules use.
	blobs     blob.Store
	publisher events.Publisher
	// handlerNames are the dispatcher's event handlers (the wiring test checks them).
	handlerNames []string
	// units is the startup report (ADR 0001 §11): GET /api/units and the «units» log line.
	units atomic.Pointer[unitReport]
	// absent are the units the graph left out (not configured, not applicable, or requiring
	// one); identity's Me.enabled_modules leaves them out.
	absent *absentUnits
	// uploads and states are the plugins' generic upload and callback states (plugins.go).
	uploads *plugin.UploadStore
	states  plugin.States
	// restart is the first-run setup's request to restart the process (requestRestart, ADR 0004 §4):
	// serve shuts down in order and run reports restartExit, after which Main re-executes the binary.
	restart chan struct{}
}

// requestRestart asks the serving process to restart itself (identity.SetupConfig.Restart): it
// never blocks, and a second request while one is pending is the same request.
func (a *app) requestRestart() {
	select {
	case a.restart <- struct{}{}:
	default:
	}
}

// newApp composes the process (§3, §9.7): config → observability → db (migrate as owner, then the
// app and system pools) → blob/crypto/llm/embed/tavily → events/jobs/actions → modules → mux.
// Nothing runs in the background until start.
func newApp(ctx context.Context, getenv func(string) string, stdout io.Writer, opts ...Option) (a *app, err error) {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	// The units of this process (ADR 0001 §6), before anything is configured, migrated or built:
	// a wrong LIFEHOLDER_DISABLE stops the start here.
	if o.profile.name == "" {
		o.profile = profileOfficial
	}
	if o.webFS == nil {
		o.webFS = web.Dist()
	}
	plan, err := planUnits(allComponents(o.pluginDefs()), o.profile, getenv(disableEnv))
	if err != nil {
		return nil, err
	}
	cfg, err := config.Load(getenv)
	if err != nil {
		return nil, err
	}
	logger := observability.NewLogger(stdout, cfg.LogLevel)
	logger.Info("lifeholder starting", "config", cfg, "dev_build", devBuild)
	for _, off := range plan.off {
		if off.requires == "" {
			logger.Info("unit disabled", "unit", off.unit, "reason", off.reason())
		} else {
			logger.Info("unit disabled", "unit", off.unit, "reason", off.reason(), "requires", off.requires)
		}
	}
	reg := observability.NewRegistry()
	httpMetrics := observability.NewHTTPMetrics(reg)
	jobMetrics := observability.NewJobMetrics(reg)
	dbMetrics := observability.NewDBMetrics(reg)
	parseMetrics := observability.NewParseMetrics(reg)
	// PARSE_SANDBOX=off runs document parsing in this process again (a way back should the
	// workers' limits prove too tight; their pre-checks still bound the parsers).
	if o.parseWorkers && getenv("PARSE_SANDBOX") != "off" {
		r, err := parsebox.Enable(parsebox.Options{Logger: logger, Stopped: func(op, reason string) {
			parseMetrics.Stops.WithLabelValues(op, reason).Inc()
		}})
		if err != nil {
			return nil, err
		}
		// A worker that cannot even start under its limits would fail every document: parse in
		// this process then, loudly (the parsers' own bounds still hold) — an ERROR log and
		// lifeholder_documents_parse_workers_enabled 0, which the post-deploy check and an alert
		// watch. One retry first: a single failed start is no verdict on the system.
		err = r.Check(ctx)
		if err != nil && ctx.Err() == nil {
			err = r.Check(ctx)
		}
		if err != nil {
			parsebox.Disable()
			logger.Error("parse workers unusable; parsing documents in the main process", "error", err)
		}
	}
	if parsebox.Active() != nil {
		parseMetrics.Enabled.Set(1)
	}
	tp, stopTracing, err := observability.NewTracerProvider(ctx, observability.TracingConfig{
		Endpoint: cfg.OTel.Endpoint, ServiceName: cfg.OTel.ServiceName, Version: version,
	})
	if err != nil {
		return nil, err
	}
	a = &app{cfg: cfg, logger: logger, plan: plan, webFS: o.webFS, stopTracing: stopTracing, metrics: observability.MetricsHandler(reg),
		health: httpx.NewHealth("started", "serving"), shutdownDrain: 5 * time.Second, absent: &absentUnits{},
		restart: make(chan struct{}, 1)}
	// A failing return has already set a to nil: close what was built through its own pointer.
	built := a
	defer func() {
		if err != nil {
			built.close(context.WithoutCancel(ctx))
			a = nil
		}
	}()
	if v := getenv("SHUTDOWN_DRAIN"); v != "" {
		if a.shutdownDrain, err = time.ParseDuration(v); err != nil {
			return nil, fmt.Errorf("SHUTDOWN_DRAIN: %w", err)
		}
	}

	// --- database ---
	// The core's ledger and the enabled plugins' (ADR 0003 §1); the enabled packs' follow once
	// pack.Startup has chosen them.
	if err := db.MigrateSources(ctx, cfg.MigrateDatabaseURL, migrationSources(plan.comps, plan.has, nil), logger); err != nil {
		return nil, err
	}
	if a.pools, err = db.Open(ctx, cfg.DatabaseURL, cfg.SystemDatabaseURL, logger, db.Options{OnSystem: dbMetrics.ObserveSystemTx}); err != nil {
		return nil, err
	}
	// The installation's packs (ADR 0004 §4), before anything reads a zone, a region or a pack:
	// LIFEHOLDER_PACKS, else the households' countries, else the country a fresh database's first
	// household gets (identity's defaults).
	householdDefaults, err := identity.LoadDefaults(getenv)
	if err != nil {
		return nil, err
	}
	packsEnv := o.profile.packsEnv(getenv)
	// The first-run setup (ADR 0004 §4, H5b): an owner who chose no country pack is LIFEHOLDER_PACKS=none
	// while the operator names none.
	startEnv, err := firstRunPacksEnv(ctx, packsEnv, a.pools, logger)
	if err != nil {
		return nil, err
	}
	packs, err := pack.Startup(ctx, startEnv, a.pools, householdDefaults.Country, logger)
	if err != nil {
		return nil, err
	}
	// The pack modules of a pack that is not enabled are left out (ADR 0004 §6).
	before := len(plan.off)
	if plan, err = plan.withPacks(packs.IDs()); err != nil {
		return nil, err
	}
	a.plan = plan
	for _, off := range plan.off[before:] {
		if off.pack != "" {
			logger.Info("unit disabled", "unit", off.unit, "reason", off.reason(), "pack", off.pack)
		} else {
			logger.Info("unit disabled", "unit", off.unit, "reason", off.reason(), "requires", off.requires)
		}
	}
	if sources := migrationSources(plan.comps, plan.has, packs.IDs()); len(sources) > len(migrationSources(plan.comps, plan.has, nil)) {
		if err := db.MigrateSources(ctx, cfg.MigrateDatabaseURL, sources, logger); err != nil {
			return nil, err
		}
	}
	syncPackLanguages(packs)
	if err := installCatalogs(packs); err != nil {
		return nil, err
	}
	if err := bindCatalogs(packs); err != nil {
		return nil, err
	}
	// Budget days, quota days and DHL's offset-less timestamps follow the household's time zone
	// (HOUSEHOLD_TZ; by default the enabled pack's zone, Europe/Berlin for de, UTC without a pack),
	// not the container's UTC.
	loc, err := time.LoadLocation(envOr(getenv, "HOUSEHOLD_TZ", packs.Defaults().TimeZone))
	if err != nil {
		return nil, fmt.Errorf("HOUSEHOLD_TZ: %w", err)
	}
	now := func() time.Time { return time.Now().In(loc) }
	a.loc = loc
	if cfg.Demo || cfg.AuthMode == config.AuthDemo {
		// Before identity seeds anyone (modules.Start): the demo signs anyone in as any member,
		// and identity puts the demo's people into the database's first household. On a database
		// a real configuration used, that would be the real one.
		if err := demoDatabaseOnly(ctx, a.pools); err != nil {
			return nil, err
		}
	}

	// --- secrets, blobs ---
	sealer, err := crypto.NewSealer(cfg.SealKeys, cfg.SealActiveKey)
	if err != nil {
		return nil, err
	}
	blobs, err := newBlobs(ctx, cfg, sealer, o.blobs)
	if err != nil {
		return nil, err
	}
	a.blobs = blobs

	// --- LLM, embeddings, web search ---
	// Each is a provider plugin's (anthropic, openaicompat, tei, tavily: X3), built here, before any
	// unit, while the plan enables its unit.
	units := newProviderUnits(o.pluginDefs(), plan.has)
	llmCfg, err := loadLLMConfigFor(getenv, units)
	if err != nil {
		return nil, err
	}
	meter, err := llm.NewPromMeter(reg)
	if err != nil {
		return nil, err
	}
	budgetUSD := cfg.LLMDailyBudgetUSD.InexactFloat64()
	accountant := llm.NewAccountant(meter, nil, budgetUSD, now, append(llmCfg.priceOptions(),
		llm.WithSpendStore(llm.NewPGSpend(a.pools.ForModule()), func(ctx context.Context, err error) {
			logger.WarnContext(ctx, "llm budget store failed; counting in memory", "error", err)
		}))...)
	provider, err := newProvider(llmCfg, getenv, accountant, budgetUSD, logger, o.modelBuilder, observability.HTTPClient(tp, 0),
		cfg.Demo && cfg.AuthMode == config.AuthDemo)
	if err != nil {
		return nil, err
	}
	extractor := llm.NewExtractor(provider, llmCfg.agentModel, logger, llm.WithTracerProvider(tp))
	newEmbedder, err := embedderFactory(getenv, units, func(t time.Duration) *http.Client { return observability.HTTPClient(tp, t) }, logger)
	if err != nil {
		return nil, err
	}
	if newEmbedder != nil {
		if a.embedder, err = newEmbedder(embed.Options{HTTPClient: observability.HTTPClient(tp, 60*time.Second)}); err != nil {
			return nil, err
		}
	}
	if a.webSearch, err = newWebSearch(getenv, units, observability.HTTPClient(tp, 60*time.Second), logger); err != nil {
		return nil, err
	}

	// --- events, jobs, modules ---
	inserter := &jobs.Deferred{}
	publisher := &deferredPublisher{}
	if err := configureLocales(getenv); err != nil {
		return nil, err
	}
	// Me.enabled_modules and Me.packs: the modules the plan enables, the packs Startup enabled.
	setup, err := firstRunSetup(cfg, getenv, packsEnv, packs, a.requestRestart)
	if err != nil {
		return nil, err
	}
	identitySvc := identity.NewService(a.pools.ForModule(), identity.Config{Members: cfg.HouseholdMembers, CacheTTL: 30 * time.Second,
		Defaults: householdDefaults},
		clock.System{}, logger, identity.WithPublisher(publisher), identity.WithUnits(installUnits{plan: plan, packs: packs,
			absent: a.absent}), identity.WithSetup(setup))
	docCfg, err := documents.LoadConfig(getenv)
	if err != nil {
		return nil, err
	}
	ext := overlay()
	if ext.name != "" {
		logger.Info("overlay built in", "overlay", ext.name)
	}
	wd := wireDeps{Getenv: getenv, Cfg: cfg, Pools: a.pools, Blobs: blobs, Sealer: sealer, Publisher: publisher, Ext: ext,
		Identity: identity.NewModule(identitySvc, logger), DocConfig: docCfg,
		Jobs: inserter, Provider: provider, Extractor: extractor, Accountant: accountant, Embedder: a.embedder,
		NewEmbedder: newEmbedder, WebSearch: a.webSearch, HistoryStart: identitySvc, Households: identitySvc, Regions: householdRegions(identitySvc, logger),
		Packs: householdPacks(packs, identitySvc, logger), Tracer: tp, Now: now, Loc: loc, Logger: logger,
		Calls: actions.NewCallLog(a.pools.ScopedOnly(), now, logger), Limiter: actions.NewRateLimiter(a.pools.ScopedOnly()),
		ExtractorModel: llmCfg.agentModel, PackSet: packs,
		Uploads: &plugin.UploadStore{Blobs: blobs, Sealer: sealer, Now: now, Logger: logger},
		States:  plugin.States{Sealer: sealer, Now: now}}
	// The prompts' pack fragments and the redaction recognisers follow each household's country and
	// content languages (ADR 0004 §1, ADR 0002 §5, K8): a pack fragment that does not fit its base
	// prompt, or a glossary in another language than the pack's legal terms, stops the start.
	if err := prompts.Check(packs); err != nil {
		return nil, err
	}
	// The mail signals the packs contribute (port.Signals: ELSTER notices, dunning) are checked
	// once here: a tax-notice signal without a verified sender, or a broken pattern, stops the start
	// naming the pack (roadmap X6).
	if err := mail.CheckPackSignals(packs); err != nil {
		return nil, err
	}
	prompts.Use(prompts.NewResolver(wd.Packs, func(ctx context.Context, sc scope.Scope) (string, []string, error) {
		hh, err := identitySvc.Settings(ctx, sc)
		return hh.Country, hh.ContentLanguages, err
	}, logger))
	provider.UseLocality(prompts.Locality)
	a.toolTaint = agenttools.SourceTable{}
	// The units (ADR 0001 §5): built in dependency order and bound. What the platform builds from
	// them below reaches them through Lazy ports as it is published.
	g, err := composeUnits(wd, plan, a.toolTaint, o.pluginTransport)
	if err != nil {
		return nil, err
	}
	a.graph = g
	a.uploads, a.states = wd.Uploads, wd.States
	a.absent.set(g.Absent())
	// A plugin's manifest and code must say the same (ADR 0001 §2).
	if err := checkPlugins(g, plan.comps); err != nil {
		return nil, err
	}
	mcpMod := host.Require[*mcp.Module](g)
	a.mcp = mcpMod.Endpoint()
	if a.mcp != nil {
		a.mcp = plhistory.MCP(a.mcp) // MCP writes are attributed to the MCP client (§9.55)
	}
	a.modules, err = module.NewSet(g.Modules()...)
	if err != nil {
		return nil, err
	}
	// What the root supplies on behalf of the modules (module.Legacy), from their components.
	if err := a.modules.Supply(host.All[module.Legacy](g)...); err != nil {
		return nil, err
	}
	if err := a.collectMail(mcpMod, coreTools{absent: plan.absent}); err != nil {
		return nil, err
	}
	host.Publish(g.Ports(), a.mailScope)
	derived, err := a.modules.Derived()
	if err != nil {
		return nil, err
	}
	host.Require[*documents.Module](g).UseDerived(derived)
	host.Require[*finance.Module](g).UseDerived(derived)
	host.Require[*mail.Module](g).UseDerived(derived)
	healthSources, err := a.modules.HealthSources()
	if err != nil {
		return nil, err
	}
	sysh := host.Require[*syshealth.Module](g)
	if err := sysh.CheckSources(healthSources); err != nil {
		return nil, err
	}
	catalog, err := a.modules.EventCatalog(actions.KindSpecs()...)
	if err != nil {
		return nil, err
	}
	publisher.bind(events.NewOutbox(catalog, inserter, clock.System{}))
	a.publisher = publisher
	// The modules' actions plus the platform's own: a change of the household's approval policy
	// (ADR 0008 §2), which ActionsService.SetApprovalPolicy plans.
	actionRegistry, err := a.modules.ActionRegistry(actions.NewApprovalPolicyAction())
	if err != nil {
		return nil, err
	}
	// The Connect services (ARCH-V2 §2.7): the Agent server's methods need the scopes their
	// (lifeholder.agent.v1.tool) options name, collected with the generated registries
	// (module.GeneratedToolsProvider; the core's is coreTools). The generated tools call it in
	// process and join the hand-written ones: the chat agent's and MCP's registry, operator tools
	// MCP's ops registry. CommitImport's writes are imports in the history, as POST
	// /api/finance/imports' and /api/invest/imports' are.
	gen, err := a.modules.Generated(coreTools{absent: plan.absent})
	if err != nil {
		return nil, err
	}
	a.generated = gen
	if a.historyKinds, err = a.modules.HistoryKinds(); err != nil {
		return nil, err
	}
	if a.rpc, err = rpc.New(rpc.Config{Logger: logger, TracerProvider: tp, Now: now, AgentScopes: gen.ScopesFor,
		HistoryKinds: a.historyKinds}); err != nil {
		return nil, err
	}
	if err := a.modules.RegisterRPC(a.rpc); err != nil {
		return nil, err
	}
	generated, generatedOps, err := generatedTools(gen, a.rpc)
	if err != nil {
		return nil, err
	}
	if a.tools, err = a.modules.ToolRegistry(generated...); err != nil {
		return nil, err
	}
	host.Publish(g.Ports(), agentTools{a.tools})
	rep := buildUnitReport(plan, g.Absent(), packs, a.tools)
	a.units.Store(&rep)
	logUnitReport(ctx, logger, rep)
	if a.refs, err = a.modules.RefRegistry(); err != nil {
		return nil, err
	}
	host.Publish(g.Ports(), a.refs)
	kinds, err := recordKinds(a.modules)
	if err != nil {
		return nil, err
	}
	host.Publish(g.Ports(), kinds)
	// The open value sets (ADR 0002 §3): the write paths of the modules that store them check
	// against the composition's registry, syshealth reports stored values no unit registers.
	vocabReg, err := vocabulary(a.modules, kinds)
	if err != nil {
		return nil, err
	}
	host.Publish(g.Ports(), vocabReg)
	useVocabulary(a.modules, vocabReg)
	if err := vocab.CheckMailKinds(a.mailScope.SubjectKinds); err != nil {
		return nil, err
	}
	if err := checkErrorReasons(a.modules); err != nil {
		return nil, err
	}
	if a.chunkers, err = a.modules.Chunkers(); err != nil {
		return nil, err
	}
	host.Publish(g.Ports(), a.chunkers)
	facts, err := module.Capabilities[pipelines.SubjectFactsProvider](a.modules)
	if err != nil {
		return nil, err
	}
	collected, err := pipelines.CollectFacts(facts)
	if err != nil {
		return nil, err
	}
	pipes := host.Require[*pipelines.Module](g)
	pipes.UseFacts(collected...)
	ruleProviders, err := module.Capabilities[pipelines.SystemRulesProvider](a.modules)
	if err != nil {
		return nil, err
	}
	rules, err := pipelines.CollectRules(ruleProviders)
	if err != nil {
		return nil, err
	}
	pipes.UseSystemRules(rules)
	if err := pipes.Bind(catalog, actionRegistry); err != nil {
		return nil, err
	}
	// The autonomy policy's defaults come from the tools' proto options (be-Q15), per registry.
	defaults := map[string]agentv1.Mode{}
	for kind, d := range gen.ActionDefaults() {
		defaults[kind] = d.Mode
	}
	actionRegistry.UseDefaultModes(actions.ModesFromDefaults(defaults))
	a.proposals = actions.NewProposals(a.pools, actionRegistry, inserter)
	a.proposals.UsePublisher(publisher)
	a.proposals.UseRefs(a.refs)
	a.proposals.UseDecideBase(cfg.PublicOrigin)
	host.Publish(g.Ports(), a.proposals)
	// The decision queue and Home (ARCH-V2 Этап 2): Connect services of the platform, next to the
	// modules' ones; GET /api/actions stays for the clients of today. Home's figures are the cards
	// the units contribute (home.Card: finance, forecast, syshealth).
	sessions := actions.NewSessions(a.pools, now)
	homeDeps := home.Deps{Proposals: a.proposals, Sessions: sessions, Now: now}
	if err := homeDeps.UseCards(host.All[home.Card](g)...); err != nil {
		return nil, err
	}
	homeSvc, err := home.NewService(homeDeps)
	if err != nil {
		return nil, err
	}
	actionsv1connect.RegisterActionsServiceHandler(a.rpc.Public, actions.NewRPCServer(a.proposals))
	// «Система → Агенты»: the call journal and the autonomy policy.
	agentsRPC := actions.NewAgentsRPC(wd.Calls, actions.NewPolicies(a.pools, actionRegistry))
	agentv1connect.RegisterAgentCallServiceHandler(a.rpc.Public, agentsRPC)
	agentv1connect.RegisterAgentPolicyServiceHandler(a.rpc.Public, agentsRPC)
	homev1connect.RegisterHomeServiceHandler(a.rpc.Public, home.NewRPCServer(homeSvc))
	if a.triggers, err = a.modules.Triggers(); err != nil {
		return nil, err
	}
	host.Publish(g.Ports(), a.triggers)
	if a.ops, err = mcpOps(a.proposals, sysh.Service(), a.triggers, generatedOps...); err != nil {
		return nil, err
	}
	host.Publish(g.Ports(), opsTools{a.ops})

	collector := jobs.NewCollector()
	if err := a.modules.RegisterJobs(collector); err != nil {
		return nil, err
	}
	if err := actions.Register(collector, a.proposals, logger); err != nil {
		return nil, err
	}
	// The dispatcher's in-process consumers, in module order (module.EventHandlerProvider).
	handlers, err := a.modules.EventHandlers()
	if err != nil {
		return nil, err
	}
	if handlers, err = uniqueHandlers(handlers); err != nil {
		return nil, err
	}
	for _, h := range handlers {
		a.handlerNames = append(a.handlerNames, h.Name())
	}
	if err := jobs.AddWorker(collector, events.NewDispatcher(a.pools, logger, jobMetrics, handlers...)); err != nil {
		return nil, err
	}
	a.river, err = jobs.NewClient(a.pools.App(), collector, jobs.ClientConfig{
		Logger: logger, TracerProvider: tp, Metrics: jobMetrics,
		Budget: budgetGate{budget: accountant, now: now},
		Extra:  []rivertype.Middleware{&noLLMMiddleware{}},
	})
	if err != nil {
		return nil, err
	}
	inserter.Bind(a.river)

	a.hub = events.NewHub(func(ctx context.Context) (*pgx.Conn, error) { return pgx.Connect(ctx, cfg.DatabaseURL) }, logger)

	// --- HTTP ---
	auth, err := newAuth(ctx, cfg, identitySvc, identity.NewSessions(a.pools.ForModule(), clock.System{}, 30*time.Second),
		sealer, getenv, logger, identitySvc)
	if err != nil {
		return nil, err
	}
	if err := enableMCPOAuth(mcpMod, auth.verifier, identitySvc, cfg, logger); err != nil {
		return nil, err
	}
	// CSRF runs on every unsafe request of the chain, bearer or session cookie alike.
	if a.multipartPrefixes, err = a.modules.MultipartPrefixes(); err != nil {
		return nil, err
	}
	// POST /api/uploads, the generic upload of the units (ADR 0001 §9), takes multipart bodies too;
	// it is the platform's route, not a module's (multipartPrefixes are the modules').
	chain := httpx.Chain{auth.mw, plhistory.Middleware,
		httpx.CSRFFor(cfg.Origins(), append(slices.Clone(a.multipartPrefixes), plugin.UploadsPath)...), idempotencyMiddleware(wd)}
	a.pluginRoutes = func(mux *http.ServeMux) error {
		mux.Handle("GET "+UnitsPath, chain.Then(unitsHandler(&a.units)))
		return mountPluginRoutes(mux, chain, a, wd.Uploads, wd.States)
	}
	a.publicRoutes = func(mux *http.ServeMux) error {
		auth.mount(mux) // GET /api/auth/config; /auth/* in login mode
		// /ics/{file} (notify), /.well-known/oauth-protected-resource(/mcp) with MCP OAuth (§9.70),
		// /share/{token}: share links (§9.45).
		if err := a.modules.MountPublic(mux); err != nil {
			return err
		}
		captureShareFallback(mux) // /capture/share without a service worker (§9.59)
		return nil
	}
	a.apiRoutes = a.modules.MountAPI
	if a.handler, err = newMux(a, chain, a.proposals, tp, httpMetrics); err != nil {
		return nil, err
	}
	// Every collector has run (the routes too): a legacy entry none of them read would be lost.
	if err := a.modules.CheckSupplied(); err != nil {
		return nil, err
	}
	// The units' own translations onto their catalogues (ADR 0009 §2): before anything renders.
	if err := loadUnitLocales(a.modules, plan.comps, packs); err != nil {
		return nil, err
	}

	if err := a.modules.Start(ctx); err != nil {
		return nil, err
	}
	return a, nil
}

// collectMail fills what the agents' surfaces know about tools and mail from the modules (ADR 0002
// list 6): the taint table the agent already holds, the mail scope syshealth reads late, and MCP's
// policy. Search took its mail record kinds when it was built; they must be the modules'. The
// generated tools' taint is their proto declarations (core, ADR 0001 §9); a tool named both there
// and by a module is an error.
func (a *app) collectMail(m *mcp.Module, core module.ToolTaintProvider) error {
	taint, err := a.modules.ToolTaint()
	if err != nil {
		return err
	}
	declared := core.ToolTaint()
	for _, name := range slices.Sorted(maps.Keys(declared)) {
		if _, dup := taint[name]; dup {
			return fmt.Errorf("taint of tool %q: declared in its proto options and claimed by a module", name)
		}
		if _, dup := a.toolTaint[name]; dup {
			return fmt.Errorf("taint of tool %q: declared in its proto options and supplied by the root", name)
		}
	}
	maps.Copy(a.toolTaint, taint)
	maps.Copy(a.toolTaint, declared)
	if a.mailScope, err = a.modules.MailScope(); err != nil {
		return err
	}
	if !sameKinds(a.mailScope.SubjectKinds, mailSubjectKinds) {
		return fmt.Errorf("mail record kinds: search was built with %v, the modules declare %v", mailSubjectKinds,
			a.mailScope.SubjectKinds)
	}
	m.UsePolicy(mcpPolicy(a.mailScope.Tools, a.toolTaint))
	return nil
}

// sameKinds compares two lists of kinds as sets.
func sameKinds(x, y []string) bool {
	x, y = slices.Sorted(slices.Values(x)), slices.Sorted(slices.Values(y))
	return slices.Equal(slices.Compact(x), slices.Compact(y))
}

func newMux(a *app, chain httpx.Chain, proposals actions.Decider, tp trace.TracerProvider, m *observability.HTTPMetrics) (http.Handler, error) {
	mux := http.NewServeMux()
	a.modules.Mount(mux, chain)
	if a.rpc != nil {
		if err := a.rpc.Mount(mux, chain); err != nil {
			return nil, err
		}
	}
	mux.Handle("GET /api/events/stream", chain.Then(events.StreamHandler(a.hub, a.pools, a.logger, sseHeartbeat)))
	actions.Routes(mux, chain, proposals, a.logger)
	if a.mcp != nil {
		mux.Handle(mcp.Path, a.mcp)
	}
	mux.Handle("GET /healthz", a.health.Healthz())
	mux.Handle("GET /readyz", a.health.Readyz())
	if a.publicRoutes != nil {
		if err := a.publicRoutes(mux); err != nil {
			return nil, err
		}
	}
	if a.apiRoutes != nil {
		if err := a.apiRoutes(mux, chain); err != nil {
			return nil, err
		}
	}
	if a.pluginRoutes != nil {
		if err := a.pluginRoutes(mux); err != nil {
			return nil, err
		}
	}
	// A /lifeholder.<service> no mounted service claims is a 404, not the SPA's index.html.
	mux.Handle("/", rpc.UnknownService(chain, httpx.SPA(a.webFS)))
	// ClientAddr resolves the client address once (TRUSTED_PROXIES) for every handler below it:
	// the bank's PSU address, share link attempts, the MCP failed-auth buckets.
	h := httpx.ClientAddr(a.cfg.TrustedProxies, a.logger)(notify.RedactFeedPath(share.RedactPath(observability.HTTP(mux, a.logger, m, tp))))
	return httpx.SecurityHeadersFor(a.cfg.PublicOrigin)(h), nil
}

// newShipments wires the shipments module: polling cadence, refunds and the household postcode
// of SHIPMENTS_RECIPIENT_PLZ; withdrawal and warranty dates follow the household's deadline rules
// (regions; nil: the installation default). It starts with every carrier from mail: the carrier
// adapters arrive in its bind (bindCarriers).
func newShipments(getenv func(string) string, d shipments.ModuleDB, pub events.Publisher, ins *jobs.Deferred,
	now func() time.Time, regions region.Resolver, logger *slog.Logger) (*shipments.Module, error) {
	cfg, err := shipments.LoadConfig(getenv)
	if err != nil {
		return nil, err
	}
	if getenv("SHIPMENTS_DHL_RECIPIENT_PLZ") != "" && getenv("SHIPMENTS_RECIPIENT_PLZ") == "" {
		logger.Info("shipments: SHIPMENTS_DHL_RECIPIENT_PLZ is the old name of SHIPMENTS_RECIPIENT_PLZ; it still works")
	}
	return shipments.NewModule(cfg, shipments.Deps{DB: d, Publisher: pub, Jobs: ins, Clock: clockFunc(now), Logger: logger,
		Regions: regions})
}

// bindCarriers hands the shipments module its carrier adapters once every unit is built: the
// carrier plugins' (shipments.Adapter contributions of dhl, gls, track17: each its own
// configuration, the old SHIPMENTS_* names as aliases) and the optional adapters an overlay build
// adds (extra: each reads its own settings and is nil while off; a plugin's adapter of the same
// carrier wins). 17TRACK takes the carriers no direct adapter covers; every other carrier comes
// from mail. The overlay's adapters dial public addresses only, with strict timeouts, and get the
// postcode of SHIPMENTS_RECIPIENT_PLZ; the DHL plugin reads the household's address itself.
func bindCarriers(m *shipments.Module, adapters []shipments.Adapter, extra []shipments.AdapterFactory,
	getenv func(string) string, tp trace.TracerProvider, now func() time.Time, loc *time.Location, logger *slog.Logger) error {
	publicClient := func(timeout time.Duration) *http.Client { return observability.PublicHTTPClient(tp, timeout) }
	env := shipments.AdapterEnv{Getenv: getenv, HTTPClient: publicClient, Now: now, Location: loc, Logger: logger}
	if err := m.BindAdapters(adapters, extra, env); err != nil {
		return err
	}
	if !m.Service().Carriers().APITracked(shipments.DHL) {
		logger.Warn("shipments: DHL_API_KEY (or SHIPMENTS_DHL_API_KEY) not set; DHL and Deutsche Post statuses come from mail only (system_status: shipments.dhl_api not_configured)")
	}
	return nil
}

// configureLocales applies the installation's languages to the locale registry (ADR 0009 §1):
// LIFEHOLDER_LOCALES narrows the locales members may choose (en is always offered), and
// LIFEHOLDER_LOCALE_COVERAGE is the share of interface texts a locale needs (default 80 %). A value
// that is not a locale or a percentage, or a locale without texts in this build, stops the start.
// Identity checks members' and households' locales through the registry, so this runs before it.
func configureLocales(getenv func(string) string) error {
	cfg, err := i18n.LoadConfig(getenv)
	if err != nil {
		return err
	}
	return i18n.Default().Configure(cfg)
}

// clockFunc adapts a now func to clock.Clock.
type clockFunc func() time.Time

func (f clockFunc) Now() time.Time { return f() }

func newBlobs(ctx context.Context, cfg config.Config, sealer *crypto.Sealer, override blob.Store) (blob.Store, error) {
	if override != nil {
		return override, nil
	}
	var env blob.Envelope
	if cfg.BlobSeal {
		env = sealer
	}
	switch cfg.BlobBackend {
	case "memory":
		if !devBuild {
			return nil, errors.New("BLOB_BACKEND=memory needs a binary built with -tags dev")
		}
		return blob.NewMemory(env), nil
	case "fs":
		fs, err := blob.NewFS(cfg.BlobFSDir, env)
		if err != nil {
			return nil, err
		}
		if err := fs.Check(ctx); err != nil {
			return nil, err
		}
		return fs, nil
	}
	s3, err := blob.NewS3(blob.S3Config{Endpoint: cfg.S3.Endpoint, Bucket: cfg.S3.Bucket, AccessKey: cfg.S3.AccessKey,
		SecretKey: cfg.S3.SecretKey, Region: cfg.S3.Region, UseSSL: cfg.S3.UseSSL, PathStyle: cfg.S3.PathStyle,
		CAFile: cfg.S3.CAFile}, env)
	if err != nil {
		return nil, err
	}
	if err := s3.Check(ctx); err != nil {
		return nil, fmt.Errorf("blob: %w", err)
	}
	return s3, nil
}

// authSetup is the sign-in of cfg.AuthMode.
type authSetup struct {
	mw httpx.Middleware
	// verifier checks bearer tokens of the provider (nil without one: dev); the MCP OAuth sign-in
	// narrows it to its own client (§9.70).
	verifier *httpx.JWTVerifier
	// login is the app's own sign-in (AUTH_MODE=login only): /auth/login, /auth/callback,
	// /auth/logout.
	login *httpx.Login
	// demo is the demo's sign-in (AUTH_MODE=demo only): /auth/demo, /auth/logout.
	demo *httpx.Demo
	// info is what GET /api/auth/config tells the SPA.
	info httpx.AuthInfo
}

// mount registers the session-less sign-in routes.
func (s authSetup) mount(mux *http.ServeMux) {
	mux.Handle("GET "+httpx.AuthConfigPath, httpx.AuthConfigHandler(s.info))
	if s.login != nil {
		s.login.Mount(mux)
	}
	if s.demo != nil {
		s.demo.Mount(mux)
	}
}

// newAuth builds the session middleware for cfg.AuthMode: proxy (the default; a proxy signs people
// in and forwards the provider's access token), login (the app signs people in itself and keeps a
// session cookie; bearer tokens still work), dev (DEV_AUTH_USER) or demo (a page lists the members,
// no provider, no bearer tokens; config made sure of LIFEHOLDER_DEMO=1 and invented addresses).
func newAuth(ctx context.Context, cfg config.Config, users httpx.UserResolver, sessions httpx.SessionStore,
	sealer httpx.Sealer, getenv func(string) string, logger *slog.Logger, members httpx.DemoMembers) (authSetup, error) {
	switch cfg.AuthMode {
	case config.AuthDev:
		mw, err := httpx.DevAuth(cfg.DevAuthUser, cfg.HTTPAddr, users, getenv, logger)
		return authSetup{mw: mw, info: httpx.AuthInfo{Mode: string(config.AuthDev)}}, err
	case config.AuthDemo:
		if !cfg.Demo || cfg.OIDC.Issuer != "" {
			return authSetup{}, errors.New("AUTH_MODE=demo needs LIFEHOLDER_DEMO=1 and no OIDC_ISSUER")
		}
		for _, m := range cfg.HouseholdMembers {
			if _, domain, _ := strings.Cut(m, "@"); !config.DemoDomain(domain) {
				return authSetup{}, errors.New("AUTH_MODE=demo needs invented HOUSEHOLD_MEMBERS (config.DemoDomain)")
			}
		}
		demo, err := httpx.NewDemo(httpx.DemoConfig{PublicOrigin: cfg.PublicOrigin, Origins: cfg.Origins(),
			SessionTTL: cfg.OIDC.SessionTTL, Members: members, Sessions: sessions, Sealer: sealer, Logger: logger})
		if err != nil {
			return authSetup{}, err
		}
		logger.Warn("DEMO MODE: anyone who reaches " + cfg.PublicOrigin + " signs in as any household member without a " +
			"password (AUTH_MODE=demo, LIFEHOLDER_DEMO=1). Synthetic data only; never expose this installation.")
		return authSetup{mw: demo.Middleware(users, logger), demo: demo, info: httpx.AuthInfo{Mode: string(config.AuthDemo),
			LoginURL: httpx.DemoPath, LogoutURL: httpx.LogoutPath}}, nil
	case config.AuthProxy, config.AuthLogin:
	default:
		return authSetup{}, fmt.Errorf("AUTH_MODE %q is not supported", cfg.AuthMode)
	}
	client := &http.Client{Timeout: 10 * time.Second}
	// The login needs the provider's endpoints; the verifier its keys, unless OIDC_JWKS_URL names them.
	var discovery *httpx.Discovery
	if cfg.OIDC.JWKSURL == "" || cfg.AuthMode == config.AuthLogin {
		discovery = httpx.NewDiscovery(cfg.OIDC.Issuer, client)
	}
	noRole := cfg.OIDC.RequiredRole == ""
	v, err := httpx.NewJWTVerifier(ctx, httpx.VerifierConfig{
		Issuer: cfg.OIDC.Issuer, Audience: cfg.OIDC.Audience, ClientID: cfg.OIDC.ClientID,
		RequiredRole: cfg.OIDC.RequiredRole, NoRoleCheck: noRole, RolesClaim: cfg.OIDC.RolesClaim,
		JWKSURL: cfg.OIDC.JWKSURL, Discovery: discovery, HTTPClient: client, Logger: logger,
	})
	if err != nil {
		return authSetup{}, err
	}
	if noRole {
		logger.Warn("auth: OIDC_REQUIRED_ROLE=none: any account of the provider whose verified email is in HOUSEHOLD_MEMBERS gets in")
	}
	if cfg.AuthMode == config.AuthProxy {
		return authSetup{mw: httpx.Authenticate(v, users, logger), verifier: v, info: httpx.AuthInfo{
			Mode: string(config.AuthProxy), LogoutURL: cfg.ProxyLogoutURL, ProviderName: cfg.OIDC.ProviderName}}, nil
	}
	login, err := httpx.NewLogin(httpx.LoginConfig{
		Issuer: cfg.OIDC.Issuer, ClientID: cfg.OIDC.ClientID, ClientSecret: cfg.OIDC.ClientSecret, Scopes: cfg.OIDC.Scopes,
		PublicOrigin: cfg.PublicOrigin, SessionTTL: cfg.OIDC.SessionTTL,
		RequiredRole: cfg.OIDC.RequiredRole, NoRoleCheck: noRole, RolesClaim: cfg.OIDC.RolesClaim,
		Discovery: discovery, Verifier: v, Sessions: sessions, Users: users, Sealer: sealer, HTTPClient: client, Logger: logger,
	})
	if err != nil {
		return authSetup{}, err
	}
	logger.Info("auth: the app signs people in itself", "redirect_uri", login.RedirectURL(),
		"confidential_client", cfg.OIDC.ClientSecret != "", "session_ttl", cfg.OIDC.SessionTTL.String())
	return authSetup{mw: httpx.Authenticate(v, users, logger, httpx.WithSessions(login)), verifier: v, login: login,
		info: httpx.AuthInfo{Mode: string(config.AuthLogin), LoginURL: httpx.LoginPath, LogoutURL: httpx.LogoutPath,
			ProviderName: cfg.OIDC.ProviderName}}, nil
}

func envOr(getenv func(string) string, k, def string) string {
	if v := strings.TrimSpace(getenv(k)); v != "" {
		return v
	}
	return def
}

// budgetGate adapts the LLM accountant to the jobs budget middleware: over budget, LLM jobs snooze
// until the next local midnight, when the accountant's day rolls over.
type budgetGate struct {
	budget llm.Budget
	now    func() time.Time
}

func (g budgetGate) Exceeded(ctx context.Context) (bool, time.Duration, error) {
	err := g.budget.Allow(ctx)
	if errors.Is(err, llm.ErrBudgetExceeded) {
		now := g.now()
		y, m, d := now.Date()
		return true, time.Date(y, m, d+1, 0, 0, 0, 0, now.Location()).Sub(now), nil
	}
	return false, 0, err
}

// deferredPublisher lets modules be built before the event catalog, which is assembled from the
// modules' own EventKinds.
type deferredPublisher struct{ outbox *events.Outbox }

func (p *deferredPublisher) bind(o *events.Outbox) { p.outbox = o }

func (p *deferredPublisher) Publish(ctx context.Context, tx pgx.Tx, e events.Event) error {
	if p.outbox == nil {
		return errors.New("events: publisher used before the catalog was built")
	}
	return p.outbox.Publish(ctx, tx, e)
}

// start runs the background parts and marks the process ready.
func (a *app) start(ctx context.Context) error {
	hubCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	a.cancelHub = cancel
	a.hubDone = make(chan struct{})
	go func() {
		defer close(a.hubDone)
		_ = a.hub.Run(hubCtx)
	}()
	if err := a.river.Start(context.WithoutCancel(ctx)); err != nil {
		return fmt.Errorf("river: %w", err)
	}
	a.health.Set("started", true)
	a.health.Set("serving", true)
	return nil
}

// beginShutdown is the first step of §9.2's SIGTERM sequence: /readyz turns 503 so the gateway
// stops routing here, then after the drain delay the event streams close so browsers reconnect
// to the next pod with Last-Event-ID.
func (a *app) beginShutdown(ctx context.Context) {
	a.health.Set("serving", false)
	select {
	case <-ctx.Done():
	case <-time.After(a.shutdownDrain):
	}
	if a.cancelHub != nil {
		a.cancelHub()
		<-a.hubDone
	}
}

// stopJobs lets running jobs finish (soft), then cancels them (hard).
func (a *app) stopJobs(ctx context.Context, soft, hard time.Duration) error {
	if a.river == nil {
		return nil
	}
	return jobs.Shutdown(ctx, a.river, soft, hard)
}

// close releases what newApp opened.
func (a *app) close(ctx context.Context) {
	if a.pools != nil {
		a.pools.Close()
	}
	if a.stopTracing != nil {
		if err := a.stopTracing(ctx); err != nil {
			a.logger.WarnContext(ctx, "tracing shutdown", "error", err)
		}
	}
}
