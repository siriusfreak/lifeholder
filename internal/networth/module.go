package networth

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/networth/v1/networthv1connect"
	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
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
	Sources   Sources
	// Tasks opens and closes the savings-term to-dos (tasks/port); nil = none.
	Tasks Tasks
	// Location is the household's zone ("today", the daily run).
	Location *time.Location
	Clock    clock.Clock
	Logger   *slog.Logger
}

// Module is the net worth bounded context.
type Module struct {
	module.Base
	svc  *Service
	deps Deps
}

var _ module.Module = (*Module)(nil)

// New wires the module (server/wire_networth.go).
func New(d Deps) (*Module, error) {
	if d.DB == nil || d.Publisher == nil || d.Jobs == nil || d.Logger == nil || d.Sources.Finance == nil || d.Sources.Bookings == nil {
		return nil, errors.New("networth: missing dependency")
	}
	if d.Clock == nil {
		d.Clock = clock.System{}
	}
	if d.Location == nil {
		d.Location = time.UTC
	}
	svc := &Service{db: d.DB, src: d.Sources, tasks: d.Tasks, jobs: d.Jobs, publisher: d.Publisher, clock: d.Clock,
		loc: d.Location, logger: d.Logger}
	return &Module{svc: svc, deps: d}, nil
}

// UseFX converts non-EUR accounts at the ECB rates (fx/port, §9.53).
func (m *Module) UseFX(r fxport.Reader) { m.svc.UseFX(r) }

// RequestFullSnapshots queues every member's full re-snapshot (ids only on the system path): the
// fx module calls it once its rate history was loaded, so the stored months before the last two
// count the non-EUR accounts too, not only the months written from then on.
func (m *Module) RequestFullSnapshots(ctx context.Context) error {
	_, err := jobs.FanOut(ctx, m.deps.DB, m.deps.Jobs, "networth: full snapshot per member after the rate history",
		`SELECT id, id, household_id FROM users`,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return SnapshotArgs{ScopedArgs: jobs.Scoped(t.Scope), Full: true}, nil
		})
	return err
}

// Service returns the use cases (also networth/port.Plans).
func (m *Module) Service() *Service { return m.svc }

// EventHandler queues rebuilds after account and history-start changes.
func (m *Module) EventHandler() events.Handler {
	return &EventHandler{db: m.deps.DB, ins: m.deps.Jobs, now: m.deps.Clock.Now}
}

// Name implements module.Module.
func (m *Module) Name() string { return "networth" }

// Routes implements module.Module.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) {
	Mount(mux, mw, NewServer(m.svc), m.deps.Logger)
}

// RPC implements module.Module: lifeholder.networth.v1 next to /api/networth (ARCH-V2 §7.2: both
// APIs serve until the web app has moved over), and the NetWorthAgentService (networth_status) on
// the in-process Agent server only; the tool itself is generated (gen/go/lhtools).
func (m *Module) RPC(s *rpc.Servers) {
	NewRPCServer(m.svc).Register(s.Public)
	networthv1connect.RegisterNetWorthAgentServiceHandler(s.Agent, &AgentServer{uc: m.svc})
}

// Jobs implements module.Module.
func (m *Module) Jobs(r jobs.Registry) error {
	if err := jobs.AddWorker(r, &SnapshotWorker{svc: m.svc, logger: m.deps.Logger}); err != nil {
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
