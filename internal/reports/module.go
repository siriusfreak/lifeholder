package reports

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
)

// Deps are the ports the module is built from.
type Deps struct {
	DB      ModuleDB
	Jobs    jobs.ManyInserter
	Sources Sources
	// Tasks opens the monthly review to-do; nil = no to-dos (and no monthly job).
	Tasks Tasks
	// Location is the household's zone: "today" and the monthly job (default UTC).
	Location *time.Location
	Clock    clock.Clock
	Logger   *slog.Logger
}

// Module is the reports bounded context.
type Module struct {
	module.Base
	svc  *Service
	deps Deps
}

var _ module.Module = (*Module)(nil)

// New wires the module (server/wire_reports.go).
func New(d Deps) (*Module, error) {
	if d.DB == nil || d.Sources.Bookings == nil || d.Logger == nil {
		return nil, errors.New("reports: missing dependency")
	}
	if d.Clock == nil {
		d.Clock = clock.System{}
	}
	if d.Location == nil {
		d.Location = time.UTC
	}
	return &Module{svc: NewService(d.DB, d.Sources, d.Tasks, d.Clock, d.Location, d.Logger), deps: d}, nil
}

// Service returns the use cases.
func (m *Module) Service() *Service { return m.svc }

// UseFX converts non-EUR bookings at the ECB rates (fx/port, §9.53).
func (m *Module) UseFX(r fxport.Reader) { m.svc.UseFX(r) }

// Name implements module.Module.
func (m *Module) Name() string { return "reports" }

// Routes implements module.Module.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) {
	Mount(mux, mw, NewServer(m.svc), m.deps.Logger)
}

// Jobs implements module.Module.
func (m *Module) Jobs(r jobs.Registry) error {
	if m.deps.Tasks == nil || m.deps.Jobs == nil {
		return nil
	}
	if err := jobs.AddWorker(r, &ReviewTaskWorker{svc: m.svc, logger: m.deps.Logger}); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, &ReviewTaskPeriodicWorker{db: m.deps.DB, ins: m.deps.Jobs}); err != nil {
		return err
	}
	r.AddPeriodic(reviewTaskPeriodic(m.deps.Location))
	return nil
}

// RPC implements module.Module: lifeholder.reports.v1 next to /api/reports (ARCH-V2 §7.2: both APIs
// serve until the web app has moved over).
func (m *Module) RPC(s *rpc.Servers) { NewRPCServer(m.svc).Register(s.Public) }
