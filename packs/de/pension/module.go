package pension

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
)

// Deps are the ports the module is built from. Every source is optional (nil: that part is off).
type Deps struct {
	DB        ModuleDB
	Publisher events.Publisher
	Jobs      JobClient
	// Documents lists the caller's own candidate DRV letters (cmd adapter over documents).
	Documents DocumentSource
	// Register lists the caller's bAV / Riester / Rürup policies (cmd adapter over tax's insurance register).
	Register RegisterSource
	// KV gives the payslips' RV contributions and Entgeltumwandlung (payroll/port, read through the
	// German accessors of payroll/port/de).
	KV payport.KVContributions
	// Wages gives the Lohnsteuerbescheinigungen's employee RV (line 23a) per year (payroll/port,
	// de.RV of the summary).
	Wages payport.Wages
	// Salary gives the Auszahlungsbeträge for a share-of-net target (payroll/port).
	Salary payport.Salary
	// Tasks creates and closes to-dos (tasks/port).
	Tasks    Tasks
	Clock    clock.Clock
	Location *time.Location
	Logger   *slog.Logger
}

// Module is the pension bounded context.
type Module struct {
	module.Base
	svc  *Service
	deps Deps
}

var _ module.Module = (*Module)(nil)

// New wires the module (server/wire_pension.go).
func New(d Deps) (*Module, error) {
	if d.DB == nil || d.Publisher == nil || d.Jobs == nil || d.Logger == nil {
		return nil, errors.New("pension: db, publisher, jobs and logger are required")
	}
	if d.Clock == nil {
		d.Clock = clock.System{}
	}
	if d.Location == nil {
		d.Location = time.UTC
	}
	svc := &Service{db: d.DB, publisher: d.Publisher, jobs: d.Jobs, docs: d.Documents, register: d.Register, kv: d.KV,
		wages: d.Wages, salary: d.Salary, tasks: d.Tasks, clock: d.Clock, loc: d.Location, logger: d.Logger}
	return &Module{svc: svc, deps: d}, nil
}

// Service returns the use cases (pension/port.Contributions for other modules).
func (m *Module) Service() *Service { return m.svc }

// EventHandler queues the owner's run after a document or payslip change.
func (m *Module) EventHandler() events.Handler {
	return &EventHandler{db: m.deps.DB, ins: m.deps.Jobs, now: m.deps.Clock.Now}
}

// Name implements module.Module.
func (m *Module) Name() string { return "pension" }

// Pack marks pension as a module of the German pack (ADR 0004 §6). The core profile leaves
// it out; the composition root still builds it in every build until it drops a pack module whose
// pack is not enabled (a root request of K10). The module name and its API stay as they were.
func (*Module) Pack() string { return PackID }

// PackID is the pack pension belongs to.
const PackID = "de"

// Routes implements module.Module.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) {
	Mount(mux, mw, NewServer(m.svc), m.deps.Logger)
}

// RPC implements module.Module: lifeholder.pension.v1 next to /api/pension (ARCH-V2 §7.2: both APIs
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
