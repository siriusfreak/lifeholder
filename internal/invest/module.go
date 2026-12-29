package invest

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	identport "github.com/siriusfreak/lifeholder/internal/identity/port"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/index"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
)

// Config is the module's own configuration. The Flex Web Service's address is the ibkr plugin's
// (IBKR_FLEX_URL, alias INVEST_IBKR_FLEX_URL); the daily sync is invest's job.
type Config struct {
	// SyncHour and SyncMinute are the daily IBKR sync time in the app's time zone
	// (INVEST_IBKR_SYNC_TIME, default 06:05).
	SyncHour, SyncMinute int
}

// LoadConfig reads INVEST_IBKR_SYNC_TIME.
func LoadConfig(getenv func(string) string) (Config, error) {
	cfg := Config{SyncHour: 6, SyncMinute: 5}
	if v := strings.TrimSpace(getenv("INVEST_IBKR_SYNC_TIME")); v != "" {
		t, err := time.Parse("15:04", v)
		if err != nil {
			return Config{}, errors.New("invest: INVEST_IBKR_SYNC_TIME must be HH:MM")
		}
		cfg.SyncHour, cfg.SyncMinute = t.Hour(), t.Minute()
	}
	return cfg, nil
}

// ModuleDB is what the module needs from db.DB: scoped transactions plus the system path for the
// daily fan-out over IBKR connections.
type ModuleDB interface {
	DB
	SystemDB
}

// Deps are the ports the module is built from. Sealer, Docs and Extractor may be nil: IBKR
// linking and PDF import then answer "not configured".
type Deps struct {
	DB        ModuleDB
	Publisher events.Publisher
	Jobs      interface {
		Inserter
		jobs.ManyInserter
	}
	Sealer    Sealer
	Docs      DocumentSink
	Extractor Extractor
	// HistoryStart is the household's "load data since" date (identity/port): the first IBKR
	// sync backfills from it. Nil = identport.DefaultHistoryStart.
	HistoryStart identport.HistoryStart
	// Planner records plan_fund_type plans (§9.67, §9.84); nil leaves the tool out.
	Planner agenttools.Planner
	Clock   clock.Clock
	Loc     *time.Location
	Logger  *slog.Logger
}

// Module is the invest bounded context.
type Module struct {
	module.Base
	svc    *Service
	srv    *Server
	deps   Deps
	cfg    Config
	tool   agenttools.Tool
	plan   agenttools.Tool
	logger *slog.Logger
}

var _ module.Module = (*Module)(nil)

// New wires the module.
func New(cfg Config, d Deps) (*Module, error) {
	if d.DB == nil || d.Publisher == nil || d.Jobs == nil {
		return nil, errors.New("invest: DB, Publisher and Jobs are required")
	}
	if d.Clock == nil {
		d.Clock = clock.System{}
	}
	if d.Loc == nil {
		d.Loc = time.UTC
	}
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	svc := NewService(d.DB, d.Publisher, d.Jobs, d.Sealer, d.Docs, d.Clock, d.Logger)
	tool, err := NewQueryTool(svc, d.Clock.Now)
	if err != nil {
		return nil, err
	}
	m := &Module{svc: svc, deps: d, cfg: cfg, tool: tool, logger: d.Logger}
	m.srv = NewServer(svc, d.Clock.Now, m.schedule())
	if d.Sealer != nil {
		m.srv.uploads = NewUploadStore(d.DB, d.Sealer, d.Clock.Now)
	}
	if d.Planner != nil {
		if m.plan, err = NewPlanFundTypeTool(svc, d.Planner); err != nil {
			return nil, err
		}
	}
	return m, nil
}

// UseBrokerSources hands the module the broker plugins' sources (invest's Bind, roadmap X5).
func (m *Module) UseBrokerSources(srcs ...BrokerSource) error { return m.svc.UseBrokerSources(srcs...) }

// Service returns the use cases; main hands it to the tax module as a port.CapitalIncomeReader.
func (m *Module) Service() *Service { return m.svc }

// Name implements module.Module.
func (m *Module) Name() string { return "invest" }

// schedule is the daily sync time as shown in Settings.
func (m *Module) schedule() string { return fmt.Sprintf("%02d:%02d", m.cfg.SyncHour, m.cfg.SyncMinute) }

// Routes implements module.Module.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) {
	Mount(mux, mw, m.srv, m.logger)
}

// RPC implements module.Module: lifeholder.invest.v1 next to /api/invest (ARCH-V2 §7.2: both
// APIs while the web app moves over), on the same Server and its uploads.
func (m *Module) RPC(s *rpc.Servers) { NewRPCServer(m.srv).Register(s.Public) }

// Jobs implements module.Module.
func (m *Module) Jobs(r jobs.Registry) error {
	if err := jobs.AddWorker(r, NewIBKRSyncWorker(m.deps.DB, m.svc, nil, m.logger).WithHistoryStart(m.deps.HistoryStart)); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, NewIBKRDailyWorker(m.deps.DB, m.deps.Jobs).WithEnabled(func() bool { return m.svc.flexFeed() != nil })); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, NewPDFWorker(m.deps.DB, m.svc, m.deps.Extractor, m.logger)); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, NewUploadUpkeepWorker(m.deps.DB, m.deps.Jobs)); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, NewUploadUpkeepUserWorker(m.deps.DB)); err != nil {
		return err
	}
	r.AddPeriodic(PeriodicIBKR(DailyAt{Hour: m.cfg.SyncHour, Minute: m.cfg.SyncMinute, Loc: m.deps.Loc}))
	r.AddPeriodic(PeriodicUploadUpkeep(m.deps.Loc))
	return nil
}

// EventKinds implements module.Module.
func (m *Module) EventKinds() []events.KindSpec {
	return KindSpecs()
}

// Tools implements module.Module.
func (m *Module) Tools() []agenttools.Tool {
	if m.tool == nil {
		return nil
	}
	out := []agenttools.Tool{m.tool}
	if m.plan != nil {
		out = append(out, m.plan)
	}
	return out
}

// Actions implements module.Module: the fund type plan_fund_type records (§9.84).
func (m *Module) Actions() []actions.Action { return []actions.Action{NewFundTypeAction(m.svc)} }

// Chunkers implements module.Module.
func (m *Module) Chunkers() []index.Chunker {
	return []index.Chunker{Chunker{}}
}

// Resolvers implements module.Module.
func (m *Module) Resolvers() []refs.Resolver {
	return []refs.Resolver{AccountResolver{}, EventResolver{}}
}
