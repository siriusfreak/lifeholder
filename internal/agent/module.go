package agent

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
)

// LoadConfig reads LLM_MODEL_AGENT (shared with the extractor, default claude-sonnet-5-5) and
// AGENT_MAX_STEPS (model calls per turn, 2..30, default 10).
func LoadConfig(getenv func(string) string) (Config, error) {
	cfg := Config{ModelID: strings.TrimSpace(getenv("LLM_MODEL_AGENT")), MaxSteps: DefaultMaxSteps}
	if cfg.ModelID == "" {
		cfg.ModelID = DefaultModel
	}
	if v := strings.TrimSpace(getenv("AGENT_MAX_STEPS")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 2 || n > 30 {
			return Config{}, errors.New("agent: AGENT_MAX_STEPS must be 2..30")
		}
		cfg.MaxSteps = n
	}
	return cfg, nil
}

// Module is the agent bounded context.
type Module struct {
	module.Base
	svc       *Service
	heartbeat time.Duration
	logger    *slog.Logger
	system    jobs.SystemDB
	ins       jobs.ManyInserter
}

var _ module.Module = (*Module)(nil)

// New wires the module. Models, WebSearch and Rules may be nil: no model means the chat answers
// 503, no web search or rules means those tools are not offered.
func New(cfg Config, d ServiceDeps) (*Module, error) {
	if d.DB == nil || d.Tools == nil || d.Refs == nil || d.Proposals == nil || d.Publisher == nil || d.Logger == nil {
		return nil, errors.New("agent: DB, Tools, Refs, Proposals, Publisher and Logger are required")
	}
	svc, err := NewService(d, cfg)
	if err != nil {
		return nil, err
	}
	return &Module{svc: svc, heartbeat: Heartbeat, logger: d.Logger, system: d.System, ins: d.Jobs}, nil
}

// Jobs implements module.Module: scheduled runs (agent.schedule_tick every minute fans out
// agent.scheduled_run) and the call journal's daily retention (agent.calls_prune_tick fans out
// agent.calls_prune), when the module has the system path and an inserter.
func (m *Module) Jobs(r jobs.Registry) error {
	if m.system == nil || m.ins == nil {
		return nil
	}
	if err := jobs.AddWorker(r, &ScheduleTickWorker{db: m.system, ins: m.ins}); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, &ScheduledRunWorker{svc: m.svc}); err != nil {
		return err
	}
	r.AddPeriodic(schedulePeriodic())
	// The call journal's retention, when the journal can prune (actions.CallLog).
	if p, ok := m.svc.calls.(CallPruner); ok {
		if err := jobs.AddWorker(r, &CallsPruneTickWorker{db: m.system, ins: m.ins}); err != nil {
			return err
		}
		if err := jobs.AddWorker(r, &CallsPruneWorker{calls: p, logger: m.logger}); err != nil {
			return err
		}
		r.AddPeriodic(callsPrunePeriodic())
	}
	return nil
}

// Service returns the chat use cases.
func (m *Module) Service() *Service { return m.svc }

// Name implements module.Module.
func (m *Module) Name() string { return "agent" }

// Routes implements module.Module.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) {
	Mount(mux, mw, m.svc, m.logger, m.heartbeat)
}

// RPC implements module.Module: lifeholder.agent.v1 over the REST handlers (rpc.go).
func (m *Module) RPC(s *rpc.Servers) {
	NewRPCServer(NewServer(m.svc)).Register(s.Public)
	NewSystemRPC(m.svc).Register(s.Public)
}

// EventKinds implements module.Module.
func (m *Module) EventKinds() []events.KindSpec {
	return []events.KindSpec{{Kind: KindSessionUpdated, SubjectKind: SubjectKind,
		Description: "a chat session got new messages (a finished turn or approved web search results)"}}
}

// Actions implements module.Module: an approved web search, when web search is configured.
func (m *Module) Actions() []actions.Action {
	if m.svc.web == nil {
		return nil
	}
	return []actions.Action{WebSearchAction{svc: m.svc}}
}
