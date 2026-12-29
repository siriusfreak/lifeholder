package syshealth

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobctl"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Deps are the ports the module is built from.
type Deps struct {
	DB        ModuleDB
	Publisher events.Publisher
	Jobs      JobClient
	// Tasks opens and closes the «source failing» to-dos (nil: none).
	Tasks Tasks
	// Feed is finance's per-account sync health (nil: the bank source is River's jobs only).
	Feed finport.FeedHealth
	// LLM is the household's LLM spend (nil: not shown).
	LLM LLMUsage
	// MailKind tells the River kinds of mail (nil: mail.* and gmail.*), hidden from MCP tokens
	// without allow_mail (§9.11).
	MailKind func(string) bool
	// Triggers is the run_job allow-list (late-bound; nil: no run_job fix hints).
	Triggers func() *jobctl.Set
	// Build is the deployed commit, reported by system_status.
	Build string
	// Integrations reports outbound APIs whose health is not a River job's (shipments' carrier
	// APIs: on or off, backoff, today's quota). nil: none.
	Integrations func() []Integration
	Clock        clock.Clock
	Location     *time.Location
	Logger       *slog.Logger
}

// Module is the source health bounded context.
type Module struct {
	module.Base
	svc  *Service
	deps Deps
}

var _ module.Module = (*Module)(nil)

// New wires the module (server/wire_syshealth.go).
func New(d Deps) (*Module, error) {
	if d.DB == nil || d.Publisher == nil || d.Jobs == nil || d.Logger == nil {
		return nil, errors.New("syshealth: db, publisher, jobs and logger are required")
	}
	if d.Clock == nil {
		d.Clock = clock.System{}
	}
	if d.Location == nil {
		d.Location = time.UTC
	}
	svc := &Service{db: d.DB, publisher: d.Publisher, jobs: d.Jobs, tasks: d.Tasks, feed: d.Feed, llm: d.LLM, clock: d.Clock,
		loc: d.Location, logger: d.Logger, mailKind: d.MailKind, triggers: d.Triggers, build: d.Build,
		integrations: d.Integrations}
	return &Module{svc: svc, deps: d}, nil
}

// Service returns the use cases.
func (m *Module) Service() *Service { return m.svc }

// Name implements module.Module.
func (m *Module) Name() string { return "syshealth" }

// Routes implements module.Module.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) {
	Mount(mux, mw, NewServer(m.svc), m.deps.Logger)
}

// RPC implements module.Module: lifeholder.syshealth.v1 over the REST handlers (rpc.go).
func (m *Module) RPC(s *rpc.Servers) { NewRPCServer(NewServer(m.svc)).Register(s.Public) }

// Jobs implements module.Module.
func (m *Module) Jobs(r jobs.Registry) error {
	if err := jobs.AddWorker(r, &ScanWorker{svc: m.svc, logger: m.deps.Logger}); err != nil {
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

// Tools implements module.Module: system_status.
func (m *Module) Tools() []agenttools.Tool {
	ts, err := m.svc.Tools()
	if err != nil {
		panic(err) // static schemas: a wiring bug, caught by the module tests
	}
	return ts
}

// Triggers implements module.TriggerProvider: the source health scan.
func (m *Module) Triggers() []jobctl.Trigger {
	return []jobctl.Trigger{{Name: "syshealth.scan", Summary: "re-reads job outcomes into source health now",
		Covers: []string{"syshealth.scan"}, Run: func(ctx context.Context, sc scope.Scope, _ jobctl.Args) (jobctl.Result, error) {
			return jobctl.Result{Queued: true}, m.svc.RequestScan(ctx, sc)
		}}}
}

// EventKinds implements module.Module.
func (m *Module) EventKinds() []events.KindSpec { return KindSpecs() }
