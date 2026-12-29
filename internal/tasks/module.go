package tasks

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/tasks/v1/tasksv1connect"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
)

// Deps are the ports the module is built from.
type Deps struct {
	DB        DB
	Publisher events.Publisher
	// Causes links rule-made tasks to their trigger event (the pipelines module); nil = none.
	Causes Causes
	Clock  clock.Clock
	Logger *slog.Logger
	// Documents feeds the documents → tasks sync; nil = no sync (and no sync jobs).
	Documents DocumentSource
	// Upcoming are the other deadline sources of the deadlines list (subscriptions, tax).
	Upcoming []UpcomingSource
	// System is the fan-out path of the daily sync; Jobs enqueues it. Both needed with Documents.
	System SystemDB
	Jobs   JobClient
	// Location is the household's zone (the day a chore was done, «who did what»); default UTC.
	Location *time.Location
	// Planner records plan_task_update plans (§9.67); nil answers the tool with Unimplemented.
	Planner agenttools.Planner
	// Regions gives each household's calendar and deadline rules (ADR 0005 §3 R-3): the days a
	// module's recurring deadline and a Bescheid's appeal period move off. nil = the installation
	// default (DE-BE today), the behaviour before.
	Regions region.Resolver
}

// JobClient enqueues jobs in a transaction (River client or jobs.Deferred).
type JobClient interface {
	Inserter
	jobs.ManyInserter
}

// Module is the tasks bounded context.
type Module struct {
	module.Base
	svc    *Service
	action *CreateAction
	logger *slog.Logger
	deps   Deps
}

var _ module.Module = (*Module)(nil)

// New wires the module.
func New(d Deps) (*Module, error) {
	if d.Clock == nil {
		d.Clock = clock.System{}
	}
	svc := NewService(d.DB, d.Publisher, d.Clock, d.Logger)
	svc.documents, svc.upcoming, svc.regions = d.Documents, d.Upcoming, d.Regions
	if d.Location != nil {
		svc.loc = d.Location
	}
	if d.Documents != nil && (d.System == nil || d.Jobs == nil) {
		return nil, errors.New("tasks: the document sync needs the system db and jobs")
	}
	return &Module{svc: svc, action: NewCreateAction(svc, d.Causes), logger: d.Logger, deps: d}, nil
}

// EventHandler queues the documents → tasks sync when a document is extracted or changed; nil
// when the sync is not wired.
func (m *Module) EventHandler() events.Handler {
	if m.deps.Documents == nil {
		return nil
	}
	return &EventHandler{db: m.deps.DB, ins: m.deps.Jobs, now: m.deps.Clock.Now}
}

// UseBookings wires finance's bookings for the Rundfunkbeitrag check (finance is built after
// tasks); call it before the app starts. nil leaves the check off.
func (m *Module) UseBookings(b Bookings) { m.svc.bookings = b }

// Jobs implements module.Module.
func (m *Module) Jobs(r jobs.Registry) error {
	if m.deps.System != nil && m.deps.Jobs != nil {
		if err := jobs.AddWorker(r, &RundfunkCheckWorker{svc: m.svc}); err != nil {
			return err
		}
		if err := jobs.AddWorker(r, &RundfunkAllWorker{db: m.deps.System, ins: m.deps.Jobs}); err != nil {
			return err
		}
		r.AddPeriodic(PeriodicRundfunkCheck())
	}
	if m.deps.Documents == nil {
		return nil
	}
	if err := jobs.AddWorker(r, &SyncDocumentsWorker{svc: m.svc, logger: m.logger}); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, &SyncAllWorker{db: m.deps.System, ins: m.deps.Jobs}); err != nil {
		return err
	}
	r.AddPeriodic(PeriodicSyncDocuments())
	return nil
}

// Service returns the use cases; main hands it to other modules as a port.Creator.
func (m *Module) Service() *Service { return m.svc }

// Resolvers implements module.Module: tasks as links on a case's timeline (§9.44).
func (m *Module) Resolvers() []refs.Resolver { return []refs.Resolver{Resolver{}} }

// Name implements module.Module.
func (m *Module) Name() string { return "tasks" }

// Routes implements module.Module.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) {
	Mount(mux, mw, NewServer(m.svc), m.logger)
}

// RPC implements module.Module: the web app's TaskService next to /api/tasks, and the
// TasksAgentService (list_tasks, plan_task_update) on the in-process Agent server only. The tools
// themselves are generated (gen/go/lhtools) and wired by the composition root.
func (m *Module) RPC(s *rpc.Servers) {
	tasksv1connect.RegisterTaskServiceHandler(s.Public, NewRPCServer(m.svc))
	tasksv1connect.RegisterTasksAgentServiceHandler(s.Agent, &AgentServer{svc: m.svc, planner: m.deps.Planner})
}

// EventKinds implements module.Module.
func (m *Module) EventKinds() []events.KindSpec { return KindSpecs() }

// Actions implements module.Module.
func (m *Module) Actions() []actions.Action {
	return []actions.Action{m.action, UpdateAction{svc: m.svc}}
}
