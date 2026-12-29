package retention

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
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
)

// Deps are the ports the module is built from; sources are optional (nil: not read).
type Deps struct {
	DB        DB
	Publisher events.Publisher
	Jobs      Inserter
	Documents Documents
	Locations Locations
	Pension   Pension
	Deposits  Deposits
	Clock     clock.Clock
	Location  *time.Location
	Logger    *slog.Logger
	// Regions resolves the deadline rules of the caller's household (ADR 0005): the
	// Einspruchsfrist a tax document is kept for at least. nil: the installation default
	// (region.Default).
	Regions region.Resolver
}

// Module is the retention bounded context («Хранить до»).
type Module struct {
	module.Base
	svc    *Service
	logger *slog.Logger
}

var _ module.Module = (*Module)(nil)

// New wires the module (server/wire_retention.go).
func New(d Deps) (*Module, error) {
	if d.DB == nil || d.Publisher == nil || d.Jobs == nil || d.Logger == nil {
		return nil, errors.New("retention: db, publisher, jobs and logger are required")
	}
	if d.Clock == nil {
		d.Clock = clock.System{}
	}
	if d.Location == nil {
		d.Location = time.UTC
	}
	svc := &Service{db: d.DB, publisher: d.Publisher, jobs: d.Jobs, docs: d.Documents, locations: d.Locations,
		pension: d.Pension, deposits: d.Deposits, regions: d.Regions, clock: d.Clock, loc: d.Location, logger: d.Logger}
	return &Module{svc: svc, logger: d.Logger}, nil
}

// Service returns the use cases.
func (m *Module) Service() *Service { return m.svc }

// Name implements module.Module.
func (m *Module) Name() string { return "retention" }

// Routes implements module.Module.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) {
	Mount(mux, mw, NewServer(m.svc), m.logger)
}

// RPC implements module.Module: lifeholder.retention.v1 over the REST handlers (rpc.go).
func (m *Module) RPC(s *rpc.Servers) { NewRPCServer(NewServer(m.svc)).Register(s.Public) }

// Jobs implements module.Module.
func (m *Module) Jobs(r jobs.Registry) error { return jobs.AddWorker(r, &ClearWorker{svc: m.svc}) }

// EventKinds implements module.Module.
func (m *Module) EventKinds() []events.KindSpec { return KindSpecs() }
