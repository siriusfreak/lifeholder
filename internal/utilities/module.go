package utilities

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/utilities/v1/utilitiesv1connect"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/utilitylaw"
	"github.com/siriusfreak/lifeholder/internal/utilities/port"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobctl"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	prefs "github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Deps are the ports the module is built from; sources are optional (nil: not read).
type Deps struct {
	DB        ModuleDB
	Publisher events.Publisher
	Jobs      JobClient
	Bookings  Bookings
	Bills     Bills
	Tasks     Tasks
	// Extractor reads meter photos and energy letters (nil: neither is offered).
	Extractor Extractor
	// Letters reads documents for the energy-letter pass (nil: no pass).
	Letters Letters
	// Receivables proposes refunds and bonuses and reads their status (nil: none).
	Receivables Receivables
	// Promos reads the subscriptions' bonus promos (nil: no double-bonus check).
	Promos Promos
	// Planner records utilities_plan_reading's plans; nil answers the tool Unimplemented.
	Planner agenttools.Planner
	// Law is the energy-supply law of the caller's household (ADR 0004 §5; the root: regimes.FromPacks
	// over the host's packs); nil or none for the household: contracts and switches without statutory
	// deadlines, normal contracts only.
	Law      regimes.Resolver[utilitylaw.Law]
	Clock    clock.Clock
	Location *time.Location
	Logger   *slog.Logger
}

// Module is the utilities bounded context («Счётчики»).
type Module struct {
	module.Base
	svc  *Service
	deps Deps
	tool agenttools.Tool
}

var _ module.Module = (*Module)(nil)

// New wires the module (server/wire_utilities.go).
func New(d Deps) (*Module, error) {
	if d.DB == nil || d.Publisher == nil || d.Jobs == nil || d.Logger == nil {
		return nil, errors.New("utilities: db, publisher, jobs and logger are required")
	}
	if d.Clock == nil {
		d.Clock = clock.System{}
	}
	if d.Location == nil {
		d.Location = time.UTC
	}
	svc := &Service{db: d.DB, publisher: d.Publisher, jobs: d.Jobs, bookings: d.Bookings, bills: d.Bills, tasks: d.Tasks, law: d.Law,
		extractor: d.Extractor, letters: d.Letters, recv: d.Receivables, promos: d.Promos, clock: d.Clock, loc: d.Location,
		logger: d.Logger}
	tool, err := NewStatusTool(svc)
	if err != nil {
		return nil, err
	}
	return &Module{svc: svc, deps: d, tool: tool}, nil
}

// Service returns the use cases.
func (m *Module) Service() *Service { return m.svc }

// EventHandler queues the owner's run after their bookings change.
func (m *Module) EventHandler() events.Handler {
	return &EventHandler{db: m.deps.DB, ins: m.deps.Jobs, now: m.deps.Clock.Now, publisher: m.deps.Publisher,
		lettersReady: m.deps.Extractor != nil && m.deps.Letters != nil}
}

// Name implements module.Module.
func (m *Module) Name() string { return "utilities" }

// Resolvers implements module.Module: a contract as the source of its to-dos.
func (m *Module) Resolvers() []prefs.Resolver { return []prefs.Resolver{Resolver{}, SwitchResolver{}} }

// Routes implements module.Module.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) {
	Mount(mux, mw, NewServer(m.svc), m.deps.Logger)
}

// RPC implements module.Module: lifeholder.utilities.v1 next to /api/utilities (ARCH-V2 §7.2:
// both APIs serve until the web app has moved over; the meter photo stays a REST upload), and
// the UtilitiesAgentService (utilities_plan_reading) on the in-process Agent server only. The tool
// itself is generated (gen/go/lhtools) and wired by the composition root.
func (m *Module) RPC(s *rpc.Servers) {
	NewRPCServer(m.svc).Register(s.Public)
	utilitiesv1connect.RegisterUtilitiesAgentServiceHandler(s.Agent, &AgentServer{svc: m.svc, planner: m.deps.Planner})
}

// Actions implements module.Module: utilities_plan_reading's readings, utilities_plan_contract's
// contracts and utilities_plan_switch's switches.
func (m *Module) Actions() []actions.Action {
	return []actions.Action{ReadingAction{svc: m.svc}, ContractAction{svc: m.svc}, SwitchAction{svc: m.svc}}
}

// Jobs implements module.Module.
func (m *Module) Jobs(r jobs.Registry) error {
	if err := jobs.AddWorker(r, &RunWorker{svc: m.svc, logger: m.deps.Logger}); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, &PeriodicWorker{db: m.deps.DB, ins: m.deps.Jobs}); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, &LetterWorker{svc: m.svc, logger: m.deps.Logger}); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, &LettersBackfillWorker{svc: m.svc, logger: m.deps.Logger}); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, &LettersStartWorker{db: m.deps.DB, ins: m.deps.Jobs,
		ready: m.deps.Extractor != nil && m.deps.Letters != nil}); err != nil {
		return err
	}
	for _, p := range periodicJobs(m.deps.Location) {
		r.AddPeriodic(p)
	}
	return nil
}

// Triggers implements module.TriggerProvider (run_job, §9.67): the member's run and the letters backfill.
func (m *Module) Triggers() []jobctl.Trigger {
	return []jobctl.Trigger{
		{Name: "utilities.run", Covers: []string{"utilities.run", "utilities.periodic"},
			Summary: "check the meters: Abschläge from bookings, the switch steps and to-dos",
			Run: func(ctx context.Context, sc scope.Scope, _ jobctl.Args) (jobctl.Result, error) {
				return jobctl.Result{Queued: true}, m.svc.RequestRun(ctx, sc)
			}},
		{Name: "utilities.letters_backfill", Covers: []string{"utilities.letters_backfill", "utilities.letter", "utilities.letters_start"},
			Summary: "read the person's energy letters (documents of the last three years) for the supplier switch",
			Run: func(ctx context.Context, sc scope.Scope, _ jobctl.Args) (jobctl.Result, error) {
				return jobctl.Result{Queued: true}, m.svc.RequestBackfill(ctx, sc)
			}},
	}
}

// Tools implements module.Module: energy_status (read-only).
func (m *Module) Tools() []agenttools.Tool { return []agenttools.Tool{m.tool} }

// SupplyEnds implements utilities/port.SupplyEnds for the subscriptions module.
func (m *Module) SupplyEnds() port.SupplyEnds { return m.svc }

// DocumentDerived keeps the letters in step with their documents (documents.Deps.Derived).
func (m *Module) DocumentDerived() DocumentDerived { return DocumentDerived{} }

// EventKinds implements module.Module.
func (m *Module) EventKinds() []events.KindSpec { return KindSpecs() }
