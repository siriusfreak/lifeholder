package history

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
)

// Deps are the ports the module is built from.
type Deps struct {
	DB       ModuleDB
	Jobs     JobClient
	Clock    clock.Clock
	Location *time.Location
	Logger   *slog.Logger
}

// Module is the history bounded context (§9.55).
type Module struct {
	module.Base
	svc  *Service
	deps Deps
}

var _ module.Module = (*Module)(nil)

// New wires the module.
func New(d Deps) (*Module, error) {
	if d.DB == nil || d.Jobs == nil || d.Logger == nil {
		return nil, errors.New("history: db, jobs and logger are required")
	}
	if d.Clock == nil {
		d.Clock = clock.System{}
	}
	if d.Location == nil {
		d.Location = time.UTC
	}
	return &Module{svc: NewService(d.DB, d.Clock, d.Logger), deps: d}, nil
}

// Service returns the use cases.
func (m *Module) Service() *Service { return m.svc }

// Name implements module.Module.
func (m *Module) Name() string { return "history" }

// Routes implements module.Module.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) {
	Mount(mux, mw, NewServer(m.svc), m.deps.Logger)
}

// RPC implements module.Module: lifeholder.history.v1 over the REST handlers (rpc.go).
func (m *Module) RPC(s *rpc.Servers) { NewRPCServer(NewServer(m.svc)).Register(s.Public) }

// Jobs implements module.Module.
func (m *Module) Jobs(r jobs.Registry) error {
	if err := jobs.AddWorker(r, &PruneWorker{svc: m.svc, logger: m.deps.Logger}); err != nil {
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
