package share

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
	"github.com/siriusfreak/lifeholder/sdk/rpc"
)

// Deps are the ports the module is built from.
type Deps struct {
	DB        ModuleDB
	Publisher events.Publisher
	Jobs      JobClient
	Documents Documents
	// Summaries are the generated summaries a bundle may carry (emergency binder, tax sheet).
	Summaries []Summaries
	Tasks     Tasks
	// Stamper stamps watermarked documents outside this process (the parse worker).
	Stamper Stamper
	// PublicOrigin prefixes the links (https://lifeholder.…).
	PublicOrigin string
	Clock        clock.Clock
	Location     *time.Location
	Logger       *slog.Logger
}

// Module is the share bounded context.
type Module struct {
	module.Base
	svc  *Service
	deps Deps
}

var _ module.Module = (*Module)(nil)

// New wires the module.
func New(d Deps) (*Module, error) {
	if d.DB == nil || d.Publisher == nil || d.Jobs == nil || d.Documents == nil || d.Tasks == nil || d.Stamper == nil ||
		d.Logger == nil {
		return nil, errors.New("share: db, publisher, jobs, documents, tasks, stamper and logger are required")
	}
	if d.Clock == nil {
		d.Clock = clock.System{}
	}
	if d.Location == nil {
		d.Location = time.UTC
	}
	svc := &Service{db: d.DB, publisher: d.Publisher, docs: d.Documents, summaries: d.Summaries, tasks: d.Tasks,
		stamper: d.Stamper, origin: d.PublicOrigin, clock: d.Clock, loc: d.Location, logger: d.Logger}
	return &Module{svc: svc, deps: d}, nil
}

// Service returns the use cases.
func (m *Module) Service() *Service { return m.svc }

// Name implements module.Module.
func (m *Module) Name() string { return "share" }

// Routes implements module.Module.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) {
	Mount(mux, mw, NewServer(m.svc), m.deps.Logger)
}

// RPC implements module.Module: lifeholder.share.v1 next to /api/share (ARCH-V2 §7.2: both APIs
// serve until the web app has moved over).
func (m *Module) RPC(s *rpc.Servers) { NewRPCServer(m.svc).Register(s.Public) }

// PublicRoutes mounts the session-less link pages (/share/…), next to the calendar feeds.
func (m *Module) PublicRoutes(mux *http.ServeMux) { PublicRoutes(mux, m.svc, m.deps.Logger) }

// Jobs implements module.Module.
func (m *Module) Jobs(r jobs.Registry) error {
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
