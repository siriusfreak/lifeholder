package health

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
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
	// KV is payroll's KV contributions (payroll/port); nil: no Zusatzbeitrag watch.
	KV payport.KVContributions
	// Calendar lists the person's calendar events; nil: no proposals.
	Calendar CalendarSource
	// Bookings are finance's bookings (finance/port); nil: no payout matching.
	Bookings finport.Bookings
	// Tasks creates and closes to-dos (tasks/port); nil: no to-dos.
	Tasks    Tasks
	Clock    clock.Clock
	Location *time.Location
	Logger   *slog.Logger
}

// Module is the health (Krankenkasse) bounded context.
type Module struct {
	module.Base
	svc  *Service
	deps Deps
}

var _ module.Module = (*Module)(nil)

// New wires the module (server/wire_health.go).
func New(d Deps) (*Module, error) {
	if d.DB == nil || d.Publisher == nil || d.Jobs == nil || d.Logger == nil {
		return nil, errors.New("health: db, publisher, jobs and logger are required")
	}
	if d.Clock == nil {
		d.Clock = clock.System{}
	}
	if d.Location == nil {
		d.Location = time.UTC
	}
	svc := &Service{db: d.DB, publisher: d.Publisher, jobs: d.Jobs, kv: d.KV, calendar: d.Calendar, bookings: d.Bookings,
		tasks: d.Tasks, clock: d.Clock, loc: d.Location, logger: d.Logger}
	return &Module{svc: svc, deps: d}, nil
}

// Service returns the use cases (health/port.BonusPayouts for tax).
func (m *Module) Service() *Service { return m.svc }

// EventHandler queues the owner's check after a payslip, a calendar sync or a bank import.
func (m *Module) EventHandler() events.Handler {
	return &EventHandler{db: m.deps.DB, ins: m.deps.Jobs, now: m.deps.Clock.Now}
}

// Name implements module.Module.
func (m *Module) Name() string { return "health" }

// Pack marks health as a module of the German pack (ADR 0004 §6). The core profile leaves
// it out; the composition root still builds it in every build until it drops a pack module whose
// pack is not enabled (a root request of K10). The module name and its API stay as they were.
func (*Module) Pack() string { return PackID }

// PackID is the pack health belongs to.
const PackID = "de"

// Routes implements module.Module.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) {
	Mount(mux, mw, NewServer(m.svc), m.deps.Logger)
}

// RPC implements module.Module: lifeholder.health.v1 next to /api/health (ARCH-V2 §7.2: both APIs
// serve until the web app has moved over).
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
