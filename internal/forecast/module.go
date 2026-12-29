package forecast

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/forecast/v1/forecastv1connect"
	budgetport "github.com/siriusfreak/lifeholder/internal/budget/port"
	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
)

// Deps are the ports the module is built from.
type Deps struct {
	DB      ModuleDB
	Jobs    jobs.ManyInserter
	Sources Sources
	// Tasks opens and closes the «мало денег на счёте» to-dos; nil = no to-dos (and no daily check).
	Tasks Tasks
	// Location is the household's zone: the forecast's "today" and the daily check (default UTC).
	Location *time.Location
	Clock    clock.Clock
	Logger   *slog.Logger
	// Regions resolves the calendar of the caller's household (ADR 0005): pay days and the
	// Vorauszahlung days move off its days off. nil: the installation default (region.Default).
	Regions region.Resolver
}

// Module is the forecast bounded context.
type Module struct {
	module.Base
	svc  *Service
	deps Deps
}

var _ module.Module = (*Module)(nil)

// New wires the module (server/wire_forecast.go).
func New(d Deps) (*Module, error) {
	if d.DB == nil || d.Sources.Finance == nil || d.Sources.Bookings == nil || d.Logger == nil {
		return nil, errors.New("forecast: missing dependency")
	}
	if d.Clock == nil {
		d.Clock = clock.System{}
	}
	if d.Location == nil {
		d.Location = time.UTC
	}
	svc := NewService(d.DB, d.Sources, d.Tasks, d.Clock, d.Location, d.Logger)
	svc.regions = d.Regions
	return &Module{svc: svc, deps: d}, nil
}

// UseBudget binds the budget module's planner (built after the forecast's other sources).
func (m *Module) UseBudget(p budgetport.Planner) { m.svc.src.Budget = p }

// UseFX converts payments and accounts in other currencies at the ECB rates (fx/port, §9.53).
func (m *Module) UseFX(r fxport.Reader) { m.svc.UseFX(r) }

// Service returns the use cases.
func (m *Module) Service() *Service { return m.svc }

// Name implements module.Module.
func (m *Module) Name() string { return "forecast" }

// Routes implements module.Module.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) {
	Mount(mux, mw, NewServer(m.svc), m.deps.Logger)
}

// RPC implements module.Module: the web app's ForecastService next to /api/forecast.
func (m *Module) RPC(s *rpc.Servers) {
	forecastv1connect.RegisterForecastServiceHandler(s.Public, NewRPCServer(m.svc))
}

// Jobs implements module.Module.
func (m *Module) Jobs(r jobs.Registry) error {
	if m.deps.Tasks == nil || m.deps.Jobs == nil {
		return nil
	}
	if err := jobs.AddWorker(r, &CheckWorker{svc: m.svc, logger: m.deps.Logger}); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, &CheckPeriodicWorker{db: m.deps.DB, ins: m.deps.Jobs}); err != nil {
		return err
	}
	r.AddPeriodic(checkPeriodic(m.deps.Location))
	return nil
}
