package calendar

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
)

// Config is the module's own configuration.
type Config struct {
	// PollInterval between two incremental syncs of every enabled calendar.
	PollInterval time.Duration
}

// DefaultPollInterval follows the research recommendation (10–30 min with a sync token).
const DefaultPollInterval = 15 * time.Minute

// LoadConfig reads CALENDAR_POLL_INTERVAL (5m..6h, default 15m).
func LoadConfig(getenv func(string) string) (Config, error) {
	cfg := Config{PollInterval: DefaultPollInterval}
	if v := strings.TrimSpace(getenv("CALENDAR_POLL_INTERVAL")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 5*time.Minute || d > 6*time.Hour {
			return Config{}, errors.New("calendar: CALENDAR_POLL_INTERVAL must be a duration from 5m to 6h")
		}
		cfg.PollInterval = d
	}
	return cfg, nil
}

// ModuleDB is what the module needs from db.DB: scoped transactions plus the fan-out path.
type ModuleDB interface {
	DB
	SystemDB
}

// Deps are the ports the module is built from.
type Deps struct {
	DB        ModuleDB
	Publisher events.Publisher
	Jobs      interface {
		Inserter
		jobs.ManyInserter
	}
	Tokens  TokenProvider
	Clients ClientFactory
	// Proposals lets the agent propose calendar entries; nil leaves the tool out.
	Proposals agenttools.ProposalCreator
	// Planner records plan_workdays plans (§9.67, §9.80); nil leaves the tool out.
	Planner agenttools.Planner
	// Evidence are the imported workday sources (§9.73): mail's port, the sealer for the HiBob feed
	// URL and the outbound client; empty = imports off (uploads still work without the sealer).
	Evidence EvidenceDeps
	Clock    clock.Clock
	Logger   *slog.Logger
}

// Module is the calendar bounded context.
type Module struct {
	module.Base
	cfg    Config
	deps   Deps
	svc    *Service
	action *CreateEventAction
	// setDays is calendar.workdays_set (plan_workdays).
	setDays *WorkdaysSetAction
	tools   []agenttools.Tool
	logger  *slog.Logger
}

var _ module.Module = (*Module)(nil)

// New wires the module (server/wire_calendar.go).
func New(cfg Config, d Deps) (*Module, error) {
	if d.DB == nil || d.Publisher == nil || d.Jobs == nil || d.Tokens == nil || d.Clients == nil {
		return nil, errors.New("calendar: missing dependency")
	}
	if d.Clock == nil {
		d.Clock = clock.System{}
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = DefaultPollInterval
	}
	svc := NewService(d.DB, d.Publisher, d.Jobs, d.Tokens, d.Clients, d.Clock, d.Logger)
	svc.UseEvidence(d.Evidence)
	stats, err := NewWorkdayStatsTool(svc)
	if err != nil {
		return nil, err
	}
	tools := []agenttools.Tool{stats}
	wdTools, err := newWorkdayTools(svc, d.Planner)
	if err != nil {
		return nil, err
	}
	tools = append(tools, wdTools...)
	if d.Proposals != nil {
		propose, err := NewProposeEventTool(d.DB, d.Proposals)
		if err != nil {
			return nil, err
		}
		tools = append(tools, propose)
	}
	return &Module{cfg: cfg, deps: d, svc: svc, action: NewCreateEventAction(d.DB, d.Tokens, d.Clients),
		setDays: NewWorkdaysSetAction(svc), tools: tools, logger: d.Logger}, nil
}

// Service returns the use cases; main hands it to tax as port.Workdays.
func (m *Module) Service() *Service { return m.svc }

// Name implements module.Module.
func (m *Module) Name() string { return "calendar" }

// Routes implements module.Module.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) {
	Mount(mux, mw, NewServer(m.svc), m.logger)
}

// RPC implements module.Module: lifeholder.calendar.v1 next to /api/calendar (ARCH-V2 §7.2: both APIs
// serve until the web app has moved over).
func (m *Module) RPC(s *rpc.Servers) { NewRPCServer(m.svc).Register(s.Public) }

// Jobs implements module.Module.
func (m *Module) Jobs(r jobs.Registry) error {
	if err := jobs.AddWorker(r, NewSyncWorker(m.svc)); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, NewPollWorker(m.deps.DB, m.deps.Jobs)); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, &EvidenceRefreshWorker{svc: m.svc}); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, &EvidencePollWorker{db: m.deps.DB, ins: m.deps.Jobs}); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, &UploadUpkeepWorker{db: m.deps.DB, ins: m.deps.Jobs}); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, &UploadUpkeepUserWorker{db: m.deps.DB}); err != nil {
		return err
	}
	r.AddPeriodic(PeriodicPoll(m.cfg.PollInterval))
	r.AddPeriodic(PeriodicEvidencePoll())
	r.AddPeriodic(PeriodicUploadUpkeep())
	return nil
}

// EventKinds implements module.Module.
func (m *Module) EventKinds() []events.KindSpec { return KindSpecs() }

// Actions implements module.Module.
func (m *Module) Actions() []actions.Action { return []actions.Action{m.action, m.setDays} }

// Tools implements module.Module.
func (m *Module) Tools() []agenttools.Tool { return m.tools }
