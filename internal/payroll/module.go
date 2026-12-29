package payroll

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/payroll/v1/payrollv1connect"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobctl"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Deps are the ports the module is built from.
type Deps struct {
	DB        ModuleDB
	Publisher events.Publisher
	Jobs      JobClient
	Documents DocumentReader
	// Bookings reads the bank credits for the payslip ↔ salary matching (finance/port); nil = off.
	Bookings finport.Bookings
	// Location is the household's zone for the daily matching run (default UTC).
	Location *time.Location
	// Extractor is the LLM fallback for payslips the DATEV layout parser cannot read; nil = none.
	Extractor Extractor
	// Tasks creates the "download the payslip" and «Зарплата не совпадает» to-dos (and closes the
	// latter when it also implements tasks/port.Closer); nil = no to-dos.
	Tasks tasksport.Creator
	// MailDates dates payslip notices by their mail (nil: by the classification).
	MailDates MailDates
	Clock     clock.Clock
	Logger    *slog.Logger
}

// Module is the payroll bounded context.
type Module struct {
	module.Base
	svc      *Service
	tool     agenttools.Tool
	coverage agenttools.Tool
	deps     Deps
	logger   *slog.Logger
}

var _ module.Module = (*Module)(nil)

// New wires the module (server/wire_payroll.go).
func New(d Deps) (*Module, error) {
	if d.DB == nil || d.Publisher == nil || d.Jobs == nil || d.Documents == nil {
		return nil, errors.New("payroll: missing dependency")
	}
	if d.Clock == nil {
		d.Clock = clock.System{}
	}
	if d.Location == nil {
		d.Location = time.UTC
	}
	svc := NewService(d.DB, d.Publisher, d.Jobs, d.Documents, d.Extractor, d.Tasks, d.Clock, d.Logger)
	if d.MailDates != nil {
		svc.WithMailDates(d.MailDates)
	}
	if d.Bookings != nil {
		svc.WithBookings(d.Bookings)
	}
	tool, err := NewListTool(svc)
	if err != nil {
		return nil, err
	}
	coverage, err := NewCoverageTool(svc)
	if err != nil {
		return nil, err
	}
	return &Module{svc: svc, tool: tool, coverage: coverage, deps: d, logger: d.Logger}, nil
}

// Service returns the use cases: port.Wages for tax, port.PayslipNotices for mail, port.Salary for
// finance and the overview.
func (m *Module) Service() *Service { return m.svc }

// EventHandler is the dispatcher handler (document.extracted, mail.email_classified).
func (m *Module) EventHandler() events.Handler {
	return EventHandler{svc: m.svc, db: m.deps.DB, ins: m.deps.Jobs, now: m.deps.Clock.Now}
}

// Name implements module.Module.
func (m *Module) Name() string { return "payroll" }

// Routes implements module.Module.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) {
	Mount(mux, mw, NewServer(m.svc), m.logger)
}

// RPC implements module.Module: lifeholder.payroll.v1 next to /api/payroll (ARCH-V2 §7.2: both APIs
// serve until the web app has moved over), and the PayrollAgentService (payroll_status) on the
// in-process Agent server only; the tool itself is generated (gen/go/lhtools).
func (m *Module) RPC(s *rpc.Servers) {
	NewRPCServer(m.svc).Register(s.Public)
	payrollv1connect.RegisterPayrollAgentServiceHandler(s.Agent, &AgentServer{svc: m.svc})
}

// Jobs implements module.Module.
func (m *Module) Jobs(r jobs.Registry) error {
	if err := jobs.AddWorker(r, NewParseWorker(m.svc, m.logger)); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, &ReparseWorker{svc: m.svc, logger: m.logger}); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, &ReparsePeriodicWorker{db: m.deps.DB, ins: m.deps.Jobs}); err != nil {
		return err
	}
	r.AddPeriodic(reparsePeriodic())
	if m.deps.Bookings == nil {
		return nil
	}
	if err := jobs.AddWorker(r, &SalaryWorker{svc: m.svc, logger: m.logger}); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, &SalaryPeriodicWorker{db: m.deps.DB, ins: m.deps.Jobs}); err != nil {
		return err
	}
	r.AddPeriodic(salaryPeriodic(m.deps.Location))
	return nil
}

// EventKinds implements module.Module.
func (m *Module) EventKinds() []events.KindSpec { return KindSpecs() }

// Tools implements module.Module.
func (m *Module) Tools() []agenttools.Tool { return []agenttools.Tool{m.tool, m.coverage} }

// Resolvers implements module.Module.
func (m *Module) Resolvers() []refs.Resolver { return []refs.Resolver{Resolver{}} }

// Triggers implements module.TriggerProvider (run_job, §9.67).
func (m *Module) Triggers() []jobctl.Trigger {
	return []jobctl.Trigger{
		{Name: "payroll.reparse", Needs: jobctl.NeedsOptionalYear, Covers: []string{"payroll.reparse"},
			Summary: "read the person's payslips and certificates again that an older parser wrote (optionally one year)",
			Run: func(ctx context.Context, sc scope.Scope, a jobctl.Args) (jobctl.Result, error) {
				return m.svc.RequestReparse(ctx, sc, a.Year)
			}},
		{Name: "payroll.parse_document", Needs: jobctl.NeedsID, Covers: []string{"payroll.parse"},
			Summary: "read one of the person's documents as a payslip or wage certificate",
			Run: func(ctx context.Context, sc scope.Scope, a jobctl.Args) (jobctl.Result, error) {
				return jobctl.Result{Queued: true}, m.svc.RequestParse(ctx, sc, a.ID)
			}},
		{Name: "payroll.salary_check", Covers: []string{"payroll.match_salary"},
			Summary: "match the person's payslips to their salary credits",
			Run: func(ctx context.Context, sc scope.Scope, _ jobctl.Args) (jobctl.Result, error) {
				return jobctl.Result{Queued: true}, m.svc.RequestSalaryCheck(ctx, sc)
			}},
	}
}
