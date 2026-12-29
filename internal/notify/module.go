package notify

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
	DB     ModuleDB
	Jobs   JobClient
	Sealer Sealer
	// Sender delivers messages; nil = HTTPSender over HTTPClient.
	Sender     Sender
	HTTPClient *http.Client
	// AllowedHosts is NOTIFY_ALLOWED_HOSTS (comma-separated hosts for webhooks and own ntfy servers).
	AllowedHosts string
	// Deadlines and Subjects are read in the recipient's scope (adapters over tasks, subscriptions,
	// tax and finance in server). Subjects may be left nil when the units contribute their
	// subject sources instead (UseSubjects); until then no event has a subject.
	Deadlines DeadlineSource
	Subjects  SubjectReader
	// Agents tells agent-made subjects apart (template-only pushes); optional.
	Agents AgentRuns
	// PublicOrigin makes deep links and feed URLs absolute.
	PublicOrigin string
	Clock        clock.Clock
	Location     *time.Location
	Logger       *slog.Logger
}

// Module is the notifications bounded context.
type Module struct {
	module.Base
	svc  *Service
	deps Deps
}

var _ module.Module = (*Module)(nil)

// New wires the module (server/wire_notify.go).
func New(d Deps) (*Module, error) {
	if d.DB == nil || d.Jobs == nil || d.Sealer == nil || d.Deadlines == nil || d.Logger == nil {
		return nil, errors.New("notify: db, jobs, sealer, deadlines and logger are required")
	}
	if d.Subjects == nil {
		d.Subjects = &Subjects{}
	}
	if d.Clock == nil {
		d.Clock = clock.System{}
	}
	if d.Location == nil {
		d.Location = time.UTC
	}
	policy := NewHostPolicy(d.AllowedHosts)
	if d.Sender == nil {
		if d.HTTPClient == nil {
			d.HTTPClient = &http.Client{}
		}
		d.Sender = NewHTTPSender(d.HTTPClient, policy, d.Clock.Now)
	}
	svc := &Service{db: d.DB, jobs: d.Jobs, sealer: d.Sealer, sender: d.Sender, policy: policy, deadlines: d.Deadlines,
		subjects: d.Subjects, agents: d.Agents, origin: d.PublicOrigin, clock: d.Clock, loc: d.Location, logger: d.Logger,
		vocab: newVocab()}
	return &Module{svc: svc, deps: d}, nil
}

// Service returns the use cases.
func (m *Module) Service() *Service { return m.svc }

// EventHandler fans the allowlisted events out to their recipients.
func (m *Module) EventHandler() events.Handler { return &EventHandler{db: m.deps.DB, ins: m.deps.Jobs} }

// PublicRoutes mounts the calendar feed outside /api and outside the session (calendar apps
// poll it with the token alone).
func (m *Module) PublicRoutes(mux *http.ServeMux) {
	mux.Handle("GET /ics/{file}", ICSHandler(m.svc, m.deps.Logger))
}

// Name implements module.Module.
func (m *Module) Name() string { return "notify" }

// Routes implements module.Module.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) { Mount(mux, mw, m.svc, m.deps.Logger) }

// RPC implements module.Module: lifeholder.notify.v1 over the REST handlers (rpc.go).
func (m *Module) RPC(s *rpc.Servers) { NewRPCServer(&Server{svc: m.svc}).Register(s.Public) }

// Jobs implements module.Module.
func (m *Module) Jobs(r jobs.Registry) error {
	for _, add := range []func() error{
		func() error { return jobs.AddWorker(r, &SendWorker{svc: m.svc}) },
		func() error { return jobs.AddWorker(r, &RouteWorker{svc: m.svc}) },
		func() error { return jobs.AddWorker(r, &DueWorker{svc: m.svc, logger: m.deps.Logger}) },
		func() error { return jobs.AddWorker(r, &DigestWorker{svc: m.svc}) },
		func() error { return jobs.AddWorker(r, &PeriodicWorker{db: m.deps.DB, ins: m.deps.Jobs, svc: m.svc}) },
	} {
		if err := add(); err != nil {
			return err
		}
	}
	for _, p := range periodicJobs(m.deps.Location) {
		r.AddPeriodic(p)
	}
	return nil
}
