package settle

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/settle/v1/settlev1connect"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
)

// Deps are the ports the module is built from.
type Deps struct {
	DB        ModuleDB
	Publisher events.Publisher
	Jobs      JobClient
	// Accounts lists the accounts the caller sees with their IBANs (finance).
	Accounts Accounts
	// Bookings are finance's bookings (finance/port.TaxPurchases.Outflows).
	Bookings Bookings
	// Income is the caller's average net pay (payroll); nil: the split by income stays equal.
	Income Income
	// Sealer seals the net income in the member's row; nil: the split by income stays equal.
	Sealer   Sealer
	Tasks    Tasks
	Clock    clock.Clock
	Location *time.Location
	Logger   *slog.Logger
}

// Module is the settle-up bounded context («Кто кому должен»).
type Module struct {
	module.Base
	svc  *Service
	deps Deps
}

var _ module.Module = (*Module)(nil)

// New wires the module (server/wire_settle.go).
func New(d Deps) (*Module, error) {
	if d.DB == nil || d.Publisher == nil || d.Jobs == nil || d.Logger == nil {
		return nil, errors.New("settle: db, publisher, jobs and logger are required")
	}
	if d.Clock == nil {
		d.Clock = clock.System{}
	}
	if d.Location == nil {
		d.Location = time.UTC
	}
	svc := &Service{db: d.DB, publisher: d.Publisher, jobs: d.Jobs, accounts: d.Accounts, bookings: d.Bookings,
		income: d.Income, tasks: d.Tasks, sealer: d.Sealer, clock: d.Clock, loc: d.Location, logger: d.Logger}
	return &Module{svc: svc, deps: d}, nil
}

// Service returns the use cases.
func (m *Module) Service() *Service { return m.svc }

// useCases are the use cases the APIs serve: the service behind the settle gate (gate.go). The RPC
// API serves any household of two or more (N-way); REST and settle_balance keep the two-member shape.
func (m *Module) useCases() UseCases { return gate(m.svc, m.deps.DB, exactlyTwo) }

func (m *Module) useCasesN() UseCases { return gate(m.svc, m.deps.DB, atLeastTwo) }

// EventHandler queues the owner's run after their bookings or pay change.
func (m *Module) EventHandler() events.Handler {
	return &EventHandler{db: m.deps.DB, ins: m.deps.Jobs, now: m.deps.Clock.Now}
}

// Name implements module.Module.
func (m *Module) Name() string { return "settle" }

// Routes implements module.Module.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) {
	Mount(mux, mw, NewServer(m.useCases()), m.deps.Logger)
}

// RPC implements module.Module: lifeholder.settle.v1 next to /api/settle (ARCH-V2 §7.2: both APIs
// serve until the web app has moved over), and the SettleAgentService (settle_balance) on the
// in-process Agent server only; the tool itself is generated (gen/go/lhtools).
func (m *Module) RPC(s *rpc.Servers) {
	NewRPCServer(m.useCasesN()).Register(s.Public)
	settlev1connect.RegisterSettleAgentServiceHandler(s.Agent, &AgentServer{uc: m.useCases()})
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
