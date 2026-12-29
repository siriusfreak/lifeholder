package comments

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
)

// Deps are the ports the module is built from.
type Deps struct {
	DB        ModuleDB
	Publisher events.Publisher
	Jobs      JobClient
	// Refs names and links the records (refs.Registry, late-bound); nil: no titles.
	Refs Refs
	// Tasks makes the to-do of the person asked (tasks/port); nil: requests make no to-do.
	Tasks    Tasks
	Clock    clock.Clock
	Location *time.Location
	Logger   *slog.Logger
}

// Module is the comments bounded context («Что это за списание?»).
type Module struct {
	module.Base
	svc  *Service
	deps Deps
}

var _ module.Module = (*Module)(nil)

// New wires the module (server/wire_comments.go).
func New(d Deps) (*Module, error) {
	if d.DB == nil || d.Publisher == nil || d.Jobs == nil || d.Logger == nil {
		return nil, errors.New("comments: db, publisher, jobs and logger are required")
	}
	if d.Clock == nil {
		d.Clock = clock.System{}
	}
	if d.Location == nil {
		d.Location = time.UTC
	}
	svc := &Service{db: d.DB, publisher: d.Publisher, jobs: d.Jobs, refs: d.Refs, tasks: d.Tasks, clock: d.Clock, logger: d.Logger,
		vocab: newVocab()}
	return &Module{svc: svc, deps: d}, nil
}

// Service returns the use cases.
func (m *Module) Service() *Service { return m.svc }

// EventHandler queues a member's sweep after a record's sharing may have changed.
func (m *Module) EventHandler() events.Handler {
	return &EventHandler{db: m.deps.DB, ins: m.deps.Jobs, now: m.deps.Clock.Now}
}

// Name implements module.Module.
func (m *Module) Name() string { return "comments" }

// Routes implements module.Module.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) {
	Mount(mux, mw, NewServer(m.svc), m.deps.Logger)
}

// RPC implements module.Module: lifeholder.comments.v1 over the REST handlers (rpc.go).
func (m *Module) RPC(s *rpc.Servers) { NewRPCServer(NewServer(m.svc)).Register(s.Public) }

// Jobs implements module.Module.
func (m *Module) Jobs(r jobs.Registry) error {
	if err := jobs.AddWorker(r, &RequestTaskWorker{svc: m.svc, logger: m.deps.Logger}); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, &CloseTaskWorker{svc: m.svc}); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, &SweepWorker{svc: m.svc, logger: m.deps.Logger}); err != nil {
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

// Resolvers implements module.Module: a request's to-do links to its record.
func (m *Module) Resolvers() []refs.Resolver { return []refs.Resolver{Resolver{}} }
