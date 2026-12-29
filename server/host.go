package server

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"go.opentelemetry.io/otel/trace"

	identport "github.com/siriusfreak/lifeholder/internal/identity/port"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/blob"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/crypto"
	"github.com/siriusfreak/lifeholder/sdk/db"
	"github.com/siriusfreak/lifeholder/sdk/embed"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/pack"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// hostImpl is the Host a core component is built and bound with (ADR 0001 §3): the composition
// root's wireDeps, which the wire<Module> functions still take as they are, and the graph's ports
// under the unit's name. A component reads another unit's module with host.Require (or Lazy, or in
// its bind) and contributes to extension points with host.Contribute.
type hostImpl struct {
	unit  string
	ports *host.Ports
	deps  wireDeps
	// proposer is the decision engine for the modules built before it (Planner, mail's and
	// subscriptions' proposals, notify's proposal subjects): a Lazy of the platform's port.
	proposer *lateProposer
	// plugin is a plugin's host, which its Build made and its Bind gets again (plugins.go).
	plugin *pluginHost
	// pluginNet answers a plugin's HTTP clients behind the egress check (composeUnits; nil dials).
	pluginNet http.RoundTripper
}

var _ host.Host = (*hostImpl)(nil)

func (h *hostImpl) Unit() string                 { return h.unit }
func (h *hostImpl) Ports() *host.Ports           { return h.ports }
func (h *hostImpl) Getenv(key string) string     { return h.deps.Getenv(key) }
func (h *hostImpl) Scoped() db.Scoped            { return h.deps.Pools.ScopedOnly() }
func (h *hostImpl) Blobs() blob.Store            { return h.deps.Blobs }
func (h *hostImpl) Sealer() *crypto.Sealer       { return h.deps.Sealer }
func (h *hostImpl) Events() events.Publisher     { return h.deps.Publisher }
func (h *hostImpl) Jobs() *jobs.Deferred         { return h.deps.Jobs }
func (h *hostImpl) LLM() *llm.Extractor          { return h.deps.Extractor }
func (h *hostImpl) Regions() region.Resolver     { return h.deps.Regions }
func (h *hostImpl) Packs() pack.Resolver         { return h.deps.Packs }
func (h *hostImpl) Planner() agenttools.Planner  { return h.deps.Planner }
func (h *hostImpl) Clock() clock.Clock           { return clockFunc(h.deps.Now) }
func (h *hostImpl) Location() *time.Location     { return h.deps.Loc }
func (h *hostImpl) Logger() *slog.Logger         { return h.deps.Logger }
func (h *hostImpl) Tracer() trace.TracerProvider { return h.deps.Tracer }

// DB would be the module path with the system role (AsSystem, BYPASSRLS). ADR 0001 §7 hands that
// role to a unit only when it declares a system fan-out (the manifest's system_fanout, F7), and no
// unit built through the host declares one yet: the core's components keep the path their
// wire<Module> function always took from wireDeps (ForModule or ScopedOnly, the same grants as
// before the graph). Asking the host for it is a wiring bug, which Build and Bind report naming the
// unit, so a component cannot widen its own grant by reaching for h.DB().
func (h *hostImpl) DB() db.DB {
	panic(&host.Error{Unit: h.unit, Op: "DB",
		Msg: "the system role goes only to a unit that declares a system fan-out (ADR 0001 §7); use Scoped"})
}

func (h *hostImpl) Embedder() (embed.Embedder, bool) { return h.deps.Embedder, h.deps.Embedder != nil }

func (h *hostImpl) HTTPClient(timeout time.Duration) *http.Client { return h.deps.HTTPClient(timeout) }

func (h *hostImpl) PublicHTTPClient(timeout time.Duration) *http.Client {
	return h.deps.PublicHTTPClient(timeout)
}

// Households is the household settings port (identity, K2): what the core components read where a
// household lives. Not in host.Host yet: the platform cannot name identity's types (ADR 0001 §3
// has it as household.Settings once that type is the platform's).
func (h *hostImpl) Households() identport.Settings { return h.deps.Households }

// supply contributes the capabilities the composition root supplies on the unit's behalf
// (module.Legacy, F1) while its package does not implement them: newApp hands them to the module
// set with Supply.
func (h *hostImpl) supply(values ...any) {
	for _, v := range values {
		host.Contribute(h, module.Legacy{Module: h.unit, Value: v})
	}
}

// householdRegions is the region resolver over the households' own settings (ADR 0005 §3): the
// household's region and time zone from the identity settings port (cached there for 30 s and
// dropped on identity.household_updated), the installation default for a household without one
// or when the settings cannot be read (logged).
func householdRegions(settings identport.Settings, logger *slog.Logger) region.Resolver {
	return region.Household(func(ctx context.Context, sc scope.Scope) (string, string, error) {
		hh, err := settings.Settings(ctx, sc)
		return hh.Region, hh.Timezone, err
	}, logger)
}

// later is a Lazy port read as a value: its zero (a nil registry) until the port exists.
func later[T any](h host.Node) func() T {
	get := host.Lazy[T](h)
	return func() T {
		v, _ := get()
		return v
	}
}
