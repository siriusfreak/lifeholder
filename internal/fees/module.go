package fees

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	prefs "github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
)

// Deps are the ports the module is built from; every source is optional (nil: not read).
type Deps struct {
	DB        ModuleDB
	Publisher events.Publisher
	Jobs      JobClient
	// Bookings are finance's payments (finance/port.FeeBookings).
	Bookings Bookings
	// Brokers are invest's broker fees (invest/port.FeeReader).
	Brokers Brokers
	// Subscriptions: price changes and confirmed insurances with their cadence.
	Subscriptions Subscriptions
	// Dunning: the fees of the caller's own dunning letters.
	Dunning Dunning
	// Rates: ECB reference rates (nil: no FX markup is computed).
	Rates Rates
	// Tasks creates and closes to-dos (tasks/port), so notify and the ICS feeds pick them up.
	Tasks    Tasks
	Clock    clock.Clock
	Location *time.Location
	Logger   *slog.Logger
}

// Module is the fee audit bounded context («Комиссии»).
type Module struct {
	module.Base
	svc  *Service
	deps Deps
}

var _ module.Module = (*Module)(nil)

// New wires the module (server/wire_fees.go).
func New(d Deps) (*Module, error) {
	if d.DB == nil || d.Publisher == nil || d.Jobs == nil || d.Logger == nil {
		return nil, errors.New("fees: db, publisher, jobs and logger are required")
	}
	if d.Clock == nil {
		d.Clock = clock.System{}
	}
	if d.Location == nil {
		d.Location = time.UTC
	}
	svc := &Service{db: d.DB, publisher: d.Publisher, jobs: d.Jobs, bookings: d.Bookings, brokers: d.Brokers,
		subs: d.Subscriptions, dunning: d.Dunning, rates: d.Rates, tasks: d.Tasks, clock: d.Clock, loc: d.Location,
		logger: d.Logger}
	return &Module{svc: svc, deps: d}, nil
}

// Service returns the use cases.
func (m *Module) Service() *Service { return m.svc }

// EventHandler queues the owner's run after bookings, broker events, subscriptions or letters change.
func (m *Module) EventHandler() events.Handler {
	return &EventHandler{db: m.deps.DB, ins: m.deps.Jobs, now: m.deps.Clock.Now}
}

// Name implements module.Module.
func (m *Module) Name() string { return "fees" }

// Resolvers implements module.Module: a hint as the source of its to-do.
func (m *Module) Resolvers() []prefs.Resolver { return []prefs.Resolver{Resolver{}} }

// Routes implements module.Module.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) {
	Mount(mux, mw, NewServer(m.svc), m.deps.Logger)
}

// Jobs implements module.Module.
func (m *Module) Jobs(r jobs.Registry) error {
	if err := jobs.AddWorker(r, &RunWorker{svc: m.svc, logger: m.deps.Logger}); err != nil {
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

// RPC implements module.Module: lifeholder.fees.v1 next to /api/fees (ARCH-V2 §7.2: both APIs
// serve until the web app has moved over).
func (m *Module) RPC(s *rpc.Servers) { NewRPCServer(m.svc).Register(s.Public) }
