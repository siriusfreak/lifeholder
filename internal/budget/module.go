package budget

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/budget/v1/budgetv1connect"
	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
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
	// Spending is finance's bookings with the stories' netting (finance/port); nil: nothing spent.
	Spending Spending
	// Accounts are finance's accounts with balances (finance/port); nil: no linked pots.
	Accounts Accounts
	// Salary is payroll's salary matches (payroll/port): the pay day; nil: no learning.
	Salary payport.Salary
	// Tasks opens and closes the alert to-dos (tasks/port); nil: no alerts.
	Tasks Tasks
	// CategoryName names a category in the alert titles; nil: the key.
	CategoryName CategoryNamer
	// Planner records budget_plan_change's plans; nil answers the tool Unimplemented.
	Planner  agenttools.Planner
	Clock    clock.Clock
	Location *time.Location
	Logger   *slog.Logger
	// Regions resolves the calendar of the caller's household (ADR 0005): a pay-day period starts
	// before its days off. nil: the installation default (region.Default).
	Regions region.Resolver
}

// Module is the budget bounded context.
type Module struct {
	module.Base
	svc  *Service
	deps Deps
}

var _ module.Module = (*Module)(nil)

// New wires the module (server/wire_budget.go).
func New(d Deps) (*Module, error) {
	if d.DB == nil || d.Publisher == nil || d.Jobs == nil || d.Logger == nil {
		return nil, errors.New("budget: db, publisher, jobs and logger are required")
	}
	if d.Clock == nil {
		d.Clock = clock.System{}
	}
	if d.Location == nil {
		d.Location = time.UTC
	}
	svc := &Service{db: d.DB, publisher: d.Publisher, jobs: d.Jobs, spending: d.Spending, accounts: d.Accounts,
		salary: d.Salary, tasks: d.Tasks, names: d.CategoryName, regions: d.Regions, clock: d.Clock, loc: d.Location,
		logger: d.Logger}
	return &Module{svc: svc, deps: d}, nil
}

// Service returns the use cases (budget/port.Planner for the forecast).
func (m *Module) Service() *Service { return m.svc }

// UseFX converts non-EUR bookings at the ECB rates (fx/port, §9.53).
func (m *Module) UseFX(r fxport.Reader) { m.svc.UseFX(r) }

// EventHandler queues the members' checks after bookings or salary matches change.
func (m *Module) EventHandler() events.Handler {
	return &EventHandler{db: m.deps.DB, ins: m.deps.Jobs, now: m.deps.Clock.Now}
}

// Name implements module.Module.
func (m *Module) Name() string { return "budget" }

// Routes implements module.Module.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) {
	Mount(mux, mw, NewServer(m.svc), m.deps.Logger)
}

// RPC implements module.Module: lifeholder.budget.v1 next to /api/budget (ARCH-V2 §7.2: both APIs
// serve until the web app has moved over), and the BudgetAgentService (budget_status,
// budget_plan_change) on the in-process Agent server only. The tools themselves are generated
// (gen/go/lhtools) and wired by the composition root.
func (m *Module) RPC(s *rpc.Servers) {
	NewRPCServer(m.svc).Register(s.Public)
	budgetv1connect.RegisterBudgetAgentServiceHandler(s.Agent, &AgentServer{svc: m.svc, planner: m.deps.Planner})
}

// Actions implements module.Module: budget_plan_change's envelope changes.
func (m *Module) Actions() []actions.Action { return []actions.Action{ChangeAction{svc: m.svc}} }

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
