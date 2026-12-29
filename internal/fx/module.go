package fx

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
	DB DB
	// Fetcher reads the ECB files (nil: no syncing; stored rates still convert).
	Fetcher  Fetcher
	Clock    clock.Clock
	Location *time.Location
	Logger   *slog.Logger
}

// Module is the reference rates bounded context.
type Module struct {
	module.Base
	svc  *Service
	deps Deps
}

var _ module.Module = (*Module)(nil)

// fullAfter: a store whose newest fixing is older than this reloads the whole history (the 90-day
// file would leave a gap).
const fullAfter = 80 * 24 * time.Hour

// New wires the module (server/wire_fx.go).
func New(d Deps) (*Module, error) {
	if d.DB == nil || d.Logger == nil {
		return nil, errors.New("fx: db and logger are required")
	}
	if d.Clock == nil {
		d.Clock = clock.System{}
	}
	if d.Location == nil {
		d.Location = time.UTC
	}
	svc := &Service{db: d.DB, fetch: d.Fetcher, clock: d.Clock, loc: d.Location, logger: d.Logger, fullAge: fullAfter}
	return &Module{svc: svc, deps: d}, nil
}

// Service returns the use cases (also fx/port.Reader).
func (m *Module) Service() *Service { return m.svc }

// Name implements module.Module.
func (m *Module) Name() string { return "fx" }

// Routes implements module.Module.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) {
	Mount(mux, mw, NewServer(m.svc), m.deps.Logger)
}

// Jobs implements module.Module.
func (m *Module) Jobs(r jobs.Registry) error {
	if err := jobs.AddWorker(r, &SyncWorker{svc: m.svc, logger: m.deps.Logger}); err != nil {
		return err
	}
	if m.deps.Fetcher == nil {
		return nil
	}
	for _, p := range periodicJobs(m.deps.Location) {
		r.AddPeriodic(p)
	}
	return nil
}

// RPC implements module.Module: lifeholder.fx.v1 next to /api/fx (ARCH-V2 §7.2: both APIs
// serve until the web app has moved over).
func (m *Module) RPC(s *rpc.Servers) { NewRPCServer(m.svc).Register(s.Public) }
