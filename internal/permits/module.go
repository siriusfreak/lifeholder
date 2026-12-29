package permits

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/permits/v1/permitsv1connect"
	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/residencelaw"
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
	// Documents lists the member's own identity documents; nil: no proposals from documents.
	Documents DocumentSource
	// Calendar lists the member's calendar events; nil: no trip proposals.
	Calendar CalendarSource
	// RV is payroll's contributions per month (payroll/port); nil: pension months only as typed.
	RV payport.KVContributions
	// Tasks creates and closes to-dos (tasks/port); nil: no to-dos.
	Tasks Tasks
	// Law is the residence law of the caller's household (ADR 0004 §5; the root: regimes.FromPacks
	// over the host's packs); nil or none for the household: the register without legal checks.
	Law regimes.Resolver[residencelaw.Law]
	// Regions resolves the caller's household's region (ADR 0005), whose immigration office's
	// practice the law reads; nil: the installation default (region.Default).
	Regions  region.Resolver
	Clock    clock.Clock
	Location *time.Location
	Logger   *slog.Logger
}

// Module is the identity documents and permits bounded context.
type Module struct {
	module.Base
	svc  *Service
	deps Deps
}

var _ module.Module = (*Module)(nil)

// New wires the module (server/wire_permits.go).
func New(d Deps) (*Module, error) {
	if d.DB == nil || d.Publisher == nil || d.Jobs == nil || d.Logger == nil {
		return nil, errors.New("permits: db, publisher, jobs and logger are required")
	}
	if d.Clock == nil {
		d.Clock = clock.System{}
	}
	if d.Location == nil {
		d.Location = time.UTC
	}
	svc := &Service{db: d.DB, publisher: d.Publisher, jobs: d.Jobs, docs: d.Documents, calendar: d.Calendar, rv: d.RV,
		tasks: d.Tasks, law: d.Law, regions: d.Regions, clock: d.Clock, loc: d.Location, logger: d.Logger}
	return &Module{svc: svc, deps: d}, nil
}

// Service returns the use cases.
func (m *Module) Service() *Service { return m.svc }

// EventHandler queues the owner's check after a payslip, a calendar sync or an extracted document.
func (m *Module) EventHandler() events.Handler {
	return &EventHandler{db: m.deps.DB, ins: m.deps.Jobs, now: m.deps.Clock.Now}
}

// Name implements module.Module.
func (m *Module) Name() string { return "permits" }

// Routes implements module.Module.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) {
	Mount(mux, mw, NewServer(m.svc), m.deps.Logger)
}

// RPC implements module.Module: lifeholder.permits.v1 next to /api/permits (ARCH-V2 §7.2: both APIs
// serve until the web app has moved over), and the PermitsAgentService (permits_deadlines) on the
// in-process Agent server only; the tool itself is generated (gen/go/lhtools).
func (m *Module) RPC(s *rpc.Servers) {
	NewRPCServer(m.svc).Register(s.Public)
	permitsv1connect.RegisterPermitsAgentServiceHandler(s.Agent, &AgentServer{svc: m.svc})
}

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
