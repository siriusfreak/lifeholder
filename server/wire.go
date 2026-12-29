package server

import (
	"log/slog"
	"net/http"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/siriusfreak/lifeholder/internal/agent"
	"github.com/siriusfreak/lifeholder/internal/documents"
	"github.com/siriusfreak/lifeholder/internal/identity"
	identport "github.com/siriusfreak/lifeholder/internal/identity/port"
	"github.com/siriusfreak/lifeholder/internal/platform/config"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/blob"
	"github.com/siriusfreak/lifeholder/sdk/crypto"
	"github.com/siriusfreak/lifeholder/sdk/db"
	"github.com/siriusfreak/lifeholder/sdk/embed"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/observability"
	"github.com/siriusfreak/lifeholder/sdk/pack"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
	"github.com/siriusfreak/lifeholder/sdk/region"
)

// wireDeps is everything the platform hands to modules. Each feature module has its own
// cmd/lifeholder/wire_<module>.go with a `wire<Module>(d wireDeps, ...) (...)` constructor, which
// its component calls (components.go); the component graph builds them in dependency order and
// connects the cross-module ports (internal/<m>/port).
type wireDeps struct {
	Getenv    func(string) string
	Cfg       config.Config
	Pools     *db.Pools // modules take Pools.ForModule() (fan-out) or Pools.ScopedOnly()
	Blobs     blob.Store
	Sealer    *crypto.Sealer
	Publisher events.Publisher
	Jobs      *jobs.Deferred
	Provider  *llm.Provider // never nil in newApp; Configured() is false without an LLM provider
	// Extractor is never nil in newApp (mail and documents need one; without an LLM provider it
	// answers llm.ErrNotConfigured); the modules with a no-LLM path of their own take
	// OptionalExtractor instead.
	Extractor  *llm.Extractor
	Accountant *llm.Accountant
	// Embedder is the platform's client of the embedding server, NewEmbedder makes another one
	// with its own options (search's backlog and queries); both nil without an embedding provider
	// (the tei plugin and EMBED_URL).
	Embedder    embed.Embedder
	NewEmbedder func(embed.Options) (embed.Embedder, error)
	// WebSearch is the agent's web search; nil without a web search provider (the tavily plugin and
	// TAVILY_API_KEY).
	WebSearch agent.WebSearcher
	// HistoryStart is the household's "load data since" date (identity), read by mail and finance.
	HistoryStart identport.HistoryStart
	Tracer       trace.TracerProvider
	Now          func() time.Time
	Loc          *time.Location
	Logger       *slog.Logger
	// Households are the household settings (identity, K2); Regions the region resolver over them
	// (householdRegions, ADR 0005): the host's Households() and Regions().
	Households identport.Settings
	Regions    region.Resolver
	// Packs is the pack resolver over the household settings (householdPacks, ADR 0004 §1): the
	// host's Packs().
	Packs pack.Resolver
	// Planner records the plan_* corrections (§9.67) through the late-bound proposals service;
	// composeUnits sets it.
	Planner agenttools.Planner
	// Calls is the agents' call journal (agent_calls) MCP and the assistant write.
	Calls *actions.CallLog
	// Limiter keeps the agents' call budgets in Postgres (agent_rate_buckets): MCP and the assistant.
	Limiter *actions.RateLimiter
	// Ext is what the root knows of a distribution's own units (extensions.go): its name only.
	Ext extensions
	// Identity is the identity module, which newApp builds before the graph (the members, the
	// household settings and the enabled units are read before any other unit is built); only its
	// component reads it, and hands it to the graph (another unit reads it with host.Require).
	// DocConfig is the documents module's configuration, read by the documents component.
	Identity  *identity.Module
	DocConfig documents.Config
	// For the plugins' hosts (plugins.go): the extractor's default model, the enabled packs (a
	// plugin's countries), the uploads of POST /api/uploads and the callback states.
	ExtractorModel string
	PackSet        *pack.Set
	Uploads        *plugin.UploadStore
	States         plugin.States
}

// OptionalExtractor is the extractor for the modules that run without one (finance, invest,
// payroll, subscriptions, tax, utilities): nil when no LLM provider is configured, so they take
// their own no-LLM path (people's review instead of categorisation, the DATEV parser alone, the
// meter scan and the purchase classification reported as unavailable, a broker PDF import failed
// as extraction_unavailable) instead of offering a feature whose every call fails.
func (d wireDeps) OptionalExtractor() *llm.Extractor {
	if d.Extractor == nil || !d.Provider.Configured() {
		return nil
	}
	return d.Extractor
}

// HTTPClient is a traced outbound client with a timeout, for integration adapters.
func (d wireDeps) HTTPClient(timeout time.Duration) *http.Client {
	return observability.HTTPClient(d.Tracer, timeout)
}

// PublicHTTPClient is HTTPClient for user-supplied URLs: it dials public addresses only.
func (d wireDeps) PublicHTTPClient(timeout time.Duration) *http.Client {
	return observability.PublicHTTPClient(d.Tracer, timeout)
}

// embedderFactory makes clients of the embedding server: the first registered provider
// (embed.RegisterProvider, the tei plugin) whose unit runs and whose configuration sets it up
// (EMBED_URL). nil without one: search is full-text only. EMBED_MODEL and EMBED_DIM are checked
// here in every case (embed.LoadConfig), so a wrong size fails at start. A client without an HTTP
// client of the caller's gets clientFor(60s); each is narrowed to its unit's egress.
func embedderFactory(getenv func(string) string, units providerUnits, clientFor func(time.Duration) *http.Client,
	logger *slog.Logger) (func(embed.Options) (embed.Embedder, error), error) {
	cfg, err := embed.LoadConfig(getenv)
	if err != nil {
		return nil, err
	}
	for _, p := range embed.RegisteredProviders() {
		if !p.Configured(cfg) {
			continue
		}
		if why := units.off(p.Unit); why != "" {
			logger.Warn("embed: provider configured but off", "provider", p.ID, "why", why)
			continue
		}
		return func(o embed.Options) (embed.Embedder, error) {
			if o.HTTPClient == nil {
				o.HTTPClient = clientFor(60 * time.Second)
			}
			o.HTTPClient = units.client(p.Unit, o.HTTPClient)
			return p.New(cfg, o)
		}, nil
	}
	return nil, nil
}

// newWebSearch is the agent's web search: the first registered provider (agent.RegisterWebSearch,
// the tavily plugin) whose unit runs and whose configuration sets it up (TAVILY_API_KEY), on
// client narrowed to the unit's egress. nil without one: the agent has no web_search tool.
func newWebSearch(getenv func(string) string, units providerUnits, client *http.Client, logger *slog.Logger) (agent.WebSearcher, error) {
	for _, p := range agent.RegisteredWebSearch() {
		env := units.env(p.Unit, getenv)
		if why := units.off(p.Unit); why != "" {
			if _, composed := units.defs[p.Unit]; composed && p.Configured(env) {
				logger.Warn("agent: web search provider configured but off", "provider", p.ID, "why", why)
			}
			continue
		}
		if p.Configured(env) {
			return p.New(env, units.client(p.Unit, client))
		}
	}
	return nil, nil
}
