package export

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/export/v1/exportv1connect"
	"github.com/siriusfreak/lifeholder/sdk/blob"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
)

// Deps are the ports the module is built from.
type Deps struct {
	DB        ModuleDB
	Publisher events.Publisher
	Jobs      JobClient
	Blobs     blob.Store
	// Sources export the modules' tables, in this order.
	Sources   []Source
	Documents Documents
	Summaries []Summaries
	Options   Options
	Tasks     Tasks
	Clock     clock.Clock
	Location  *time.Location
	Logger    *slog.Logger
	// TempDir holds a table's files while it is written ("" = os.TempDir()).
	TempDir string
}

// Module is the export bounded context.
type Module struct {
	module.Base
	svc  *Service
	deps Deps
}

var _ module.Module = (*Module)(nil)

// New wires the module (server/wire_export.go).
func New(d Deps) (*Module, error) {
	if d.DB == nil || d.Publisher == nil || d.Jobs == nil || d.Blobs == nil || d.Logger == nil {
		return nil, errors.New("export: db, publisher, jobs, blobs and logger are required")
	}
	if d.Clock == nil {
		d.Clock = clock.System{}
	}
	if d.Location == nil {
		d.Location = time.UTC
	}
	seen := map[string]bool{}
	for _, s := range d.Sources {
		if s == nil || seen[s.Name()] {
			return nil, errors.New("export: a source is nil or named twice")
		}
		seen[s.Name()] = true
	}
	svc := &Service{db: d.DB, publisher: d.Publisher, jobs: d.Jobs, blobs: d.Blobs, sources: d.Sources, docs: d.Documents,
		summaries: d.Summaries, options: d.Options, tasks: d.Tasks, clock: d.Clock, loc: d.Location, logger: d.Logger,
		slots: make(chan struct{}, maxDownloads), tmpDir: d.TempDir}
	return &Module{svc: svc, deps: d}, nil
}

// Service returns the use cases.
func (m *Module) Service() *Service { return m.svc }

// Name implements module.Module.
func (m *Module) Name() string { return "export" }

// Routes implements module.Module.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) {
	Mount(mux, mw, NewServer(m.svc, m.deps.Logger), m.deps.Logger)
}

// maxRPCBody bounds a settings request body, REST and RPC alike.
const maxRPCBody = 4 << 10

// RPC implements module.Module: lifeholder.export.v1 over the REST handlers (rpc.go).
func (m *Module) RPC(s *rpc.Servers) {
	NewRPCServer(NewServer(m.svc, m.deps.Logger)).Register(s.Public)
	s.LimitBody(exportv1connect.ExportServiceName, maxRPCBody) // as the REST routes (httpx.MaxBody)
}

// Jobs implements module.Module.
func (m *Module) Jobs(r jobs.Registry) error {
	if err := jobs.AddWorker(r, &BuildWorker{svc: m.svc}); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, &ExpireWorker{svc: m.svc, logger: m.deps.Logger}); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, &PeriodicWorker{db: m.deps.DB, ins: m.deps.Jobs}); err != nil {
		return err
	}
	for _, p := range periodicJobs() {
		r.AddPeriodic(p)
	}
	return nil
}

// EventKinds implements module.Module.
func (m *Module) EventKinds() []events.KindSpec { return KindSpecs() }
