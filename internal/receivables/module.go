package receivables

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/rentlaw"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
)

// Deps are the ports the module is built from.
type Deps struct {
	DB        ModuleDB
	Publisher events.Publisher
	Jobs      JobClient
	// Bookings are finance's bookings (finance/port); nil: no matching, no Kaution proposals.
	Bookings finport.Bookings
	// Calendar lists the person's calendar events; nil: no trip proposals.
	Calendar CalendarSource
	// Contracts lists the rent contracts (subscriptions); nil: the move-out only from the rent stopping.
	Contracts Contracts
	// Stories is finance's story chain; nil: settlements are not attached to stories.
	Stories Stories
	// Tasks creates and closes to-dos (tasks/port); nil: no to-dos.
	Tasks    Tasks
	Clock    clock.Clock
	Location *time.Location
	Logger   *slog.Logger
	// Regions resolves the deadline rules of the caller's household (ADR 0005): the claim
	// deadlines and the Kaution's expected day. nil: the installation default (region.Default).
	Regions region.Resolver
	// RentLaw is the rent law of the caller's household (ADR 0004 §5; the root: regimes.FromPacks
	// over the host's packs): when a Kaution is due back. nil or none: a deposit has no expected day.
	RentLaw regimes.Resolver[rentlaw.Law]
}

// Module is the receivables bounded context.
type Module struct {
	module.Base
	svc  *Service
	deps Deps
}

var _ module.Module = (*Module)(nil)

// New wires the module (server/wire_receivables.go).
func New(d Deps) (*Module, error) {
	if d.DB == nil || d.Publisher == nil || d.Jobs == nil || d.Logger == nil {
		return nil, errors.New("receivables: db, publisher, jobs and logger are required")
	}
	if d.Clock == nil {
		d.Clock = clock.System{}
	}
	if d.Location == nil {
		d.Location = time.UTC
	}
	svc := &Service{db: d.DB, publisher: d.Publisher, jobs: d.Jobs, bookings: d.Bookings, calendar: d.Calendar,
		contracts: d.Contracts, stories: d.Stories, tasks: d.Tasks, regions: d.Regions, rent: d.RentLaw, clock: d.Clock, loc: d.Location,
		logger: d.Logger}
	return &Module{svc: svc, deps: d}, nil
}

// Service returns the use cases (receivables/port.Reader and port.Proposer for other modules).
func (m *Module) Service() *Service { return m.svc }

// EventHandler queues the owner's run after bank imports, calendar syncs and contract changes.
func (m *Module) EventHandler() events.Handler {
	return &EventHandler{db: m.deps.DB, ins: m.deps.Jobs, now: m.deps.Clock.Now}
}

// Name implements module.Module.
func (m *Module) Name() string { return "receivables" }

// Routes implements module.Module.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) {
	Mount(mux, mw, NewServer(m.svc), m.deps.Logger)
}

// RPC implements module.Module: lifeholder.receivables.v1 next to /api/receivables (ARCH-V2 §7.2:
// both APIs serve until the web app has moved over).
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
