package dunning

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/dunninglaw"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	prefs "github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
)

// Deps are the ports the module is built from; every source is optional (nil: not read).
type Deps struct {
	DB        ModuleDB
	Publisher events.Publisher
	Jobs      JobClient
	// Documents and Mail are the caller's own documents and emails that may be dunning letters.
	Documents Documents
	Mail      Mail
	// Invoices are the caller's own invoices (documents and mail extractions) for the original claim.
	Invoices Invoices
	// Contracts is the contracts register (subscriptions).
	Contracts Contracts
	// Bookings are finance's bookings (the payment of the claim).
	Bookings Bookings
	// Tasks creates and closes to-dos (tasks/port), so notify and the ICS feeds pick them up.
	Tasks    Tasks
	Clock    clock.Clock
	Location *time.Location
	Logger   *slog.Logger
	// Regions resolves the deadline rules of the caller's household (ADR 0005): the court
	// deadlines. nil: the installation default (region.Default).
	Regions region.Resolver
	// Law resolves the dunning law of the caller's household (ADR 0004 §5; the root builds it with
	// regimes.FromPacks). nil, or none for the household: the register without legal checks — it
	// reads no letter from documents or mail, reports no legal finding or statutory deadline and
	// writes no reply.
	Law regimes.Resolver[dunninglaw.Law]
}

// Module is the dunning bounded context («Mahnungen»).
type Module struct {
	module.Base
	svc  *Service
	deps Deps
}

var _ module.Module = (*Module)(nil)

// New wires the module (server/wire_dunning.go).
func New(d Deps) (*Module, error) {
	if d.DB == nil || d.Publisher == nil || d.Jobs == nil || d.Logger == nil {
		return nil, errors.New("dunning: db, publisher, jobs and logger are required")
	}
	if d.Clock == nil {
		d.Clock = clock.System{}
	}
	if d.Location == nil {
		d.Location = time.UTC
	}
	svc := &Service{db: d.DB, publisher: d.Publisher, jobs: d.Jobs, docs: d.Documents, mail: d.Mail, invoices: d.Invoices,
		contracts: d.Contracts, bookings: d.Bookings, tasks: d.Tasks, regions: d.Regions, laws: d.Law, clock: d.Clock, loc: d.Location,
		logger: d.Logger}
	return &Module{svc: svc, deps: d}, nil
}

// Service returns the use cases.
func (m *Module) Service() *Service { return m.svc }

// EventHandler queues the owner's run after documents, mail, bookings or contracts change.
func (m *Module) EventHandler() events.Handler {
	return &EventHandler{db: m.deps.DB, ins: m.deps.Jobs, now: m.deps.Clock.Now}
}

// Name implements module.Module.
func (m *Module) Name() string { return "dunning" }

// Resolvers implements module.Module: a letter as an item of a case (§9.44).
func (m *Module) Resolvers() []prefs.Resolver { return []prefs.Resolver{Resolver{}} }

// Routes implements module.Module.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) {
	Mount(mux, mw, NewServer(m.svc), m.deps.Logger)
}

// RPC implements module.Module: lifeholder.dunning.v1 next to /api/dunning (ARCH-V2 §7.2: both
// APIs serve until the web app has moved over).
func (m *Module) RPC(s *rpc.Servers) { NewRPCServer(m.svc).Register(s.Public) }

// Jobs implements module.Module.
func (m *Module) Jobs(r jobs.Registry) error {
	if err := jobs.AddWorker(r, &CheckWorker{svc: m.svc, logger: m.deps.Logger}); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, &PeriodicWorker{db: m.deps.DB, ins: m.deps.Jobs}); err != nil {
		return err
	}
	for _, p := range periodicJobs(m.deps.Location) {
		r.AddPeriodic(p)
	}
	return nil
}

// EventKinds implements module.Module.
func (m *Module) EventKinds() []events.KindSpec { return KindSpecs() }
