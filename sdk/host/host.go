// Package host is the composition kernel of ADR 0001 §3-5: the Host a unit is built from, the port
// vocabulary units publish and read each other's ports with (Provide, Require, Use, Lazy,
// Contribute, All), and the component graph that builds the units in dependency order, binds them
// once every unit is built and hands the composition root their modules in the declared order.
//
// The lifecycle (ADR 0001 §5):
//
//  1. Build, topological by Component.Requires (ties keep the declared order). A unit's Build reads
//     the ports of the units it requires (Require, Use), publishes its own (Provide) and contributes
//     to other units' extension points (Contribute). The module it returns is a port of its own,
//     under the module's concrete type.
//  2. Bind, in the declared order, once every unit is built: the late bindings. A unit reads the
//     ports of the units it uses (Component.Uses) as well, and the contributions to its extension
//     points (All). Lazy getters, the way through a construction cycle, are checked here.
//  3. The composition root collects the modules' capabilities and starts them in the declared
//     order (module.Set); the platform publishes what it builds from them (Publish), which the
//     units read through Lazy getters.
//
// Misuse of the vocabulary (a port nobody provides, a port of a unit not declared as a dependency,
// a typed nil, a second provider, a contribution after Build, All during Build) is a wiring bug: the
// call panics with an *Error, and Graph.Build and Graph.Bind return it as an error naming the unit.
// A Use during Build that found nothing although a unit built later provides the port is one too,
// returned at the end of Build.
//
// Stability: experimental
package host

import (
	"log/slog"
	"net/http"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/blob"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/crypto"
	"github.com/siriusfreak/lifeholder/sdk/db"
	"github.com/siriusfreak/lifeholder/sdk/embed"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/pack"
	"github.com/siriusfreak/lifeholder/sdk/region"
)

// Node is what the port vocabulary needs of a Host: the unit that asks and the graph's registry.
// The Graph is a Node too, for the platform's side (Unit ""), once the units are bound.
type Node interface {
	// Unit is the id of the unit being built or bound (its module name); "" is the platform.
	Unit() string
	// Ports is the registry of the graph the unit belongs to.
	Ports() *Ports
}

// Host is what a unit is built from (ADR 0001 §3): the platform's services, as the composition
// root's dependencies hand them to the core modules today, and the port registry. Later work adds
// what the sketch of ADR 0001 §3 lists beyond these (the manifest and declared configuration with
// F7, household settings and pack resolvers with F4/K4, catalogues and vocabularies with K4/F5,
// messages with I1, the parse box with F7).
type Host interface {
	Node
	// Getenv reads the installation's configuration (F7 narrows it to the unit's declared keys).
	Getenv(key string) string
	// DB is the module path: scoped transactions plus the system role (AsSystem, BYPASSRLS) for
	// fan-outs. ADR 0001 §7 grants it only to a unit that declares a system fan-out (the
	// manifest's system_fanout, F7); a host refuses it to any other unit with an *Error, so Build
	// or Bind fails naming the unit.
	DB() db.DB
	// Scoped is the scoped path alone, for units that never fan out.
	Scoped() db.Scoped
	Blobs() blob.Store
	Sealer() *crypto.Sealer
	// Events is the outbox, written in the caller's transaction.
	Events() events.Publisher
	Jobs() *jobs.Deferred
	// LLM is never nil: without a provider it answers llm.ErrNotConfigured.
	LLM() *llm.Extractor
	// Embedder is the embedding model, false without one.
	Embedder() (embed.Embedder, bool)
	// HTTPClient is a traced outbound client; PublicHTTPClient dials public addresses only.
	HTTPClient(timeout time.Duration) *http.Client
	PublicHTTPClient(timeout time.Duration) *http.Client
	// Regions is the household's legal calendar and deadline rules (ADR 0005): the household's own
	// region and time zone, the installation default for a household without one.
	Regions() region.Resolver
	// Packs is the household's enabled country pack (ADR 0004 §1): the pack of its country, none
	// for a country without an enabled pack (pack.Get answers false; the unit's neutral default).
	Packs() pack.Resolver
	// Planner records plan_* corrections through the decision engine.
	Planner() agenttools.Planner
	Clock() clock.Clock
	// Location is the installation's time zone (HOUSEHOLD_TZ).
	Location() *time.Location
	Logger() *slog.Logger
	Tracer() trace.TracerProvider
}

// Binder is the Host a unit's Bind receives (ADR 0001 §5): every unit is built, so the ports of the
// units it uses are there and All sees every contribution.
type Binder = Host
