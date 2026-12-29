package pipelines

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
)

// Deps are the ports the module is built from.
type Deps struct {
	DB        DB
	Publisher events.Publisher
	Jobs      Inserter
	// Payloads adds payload schemas to BuiltinPayloads (kinds of modules wired later).
	Payloads []PayloadSchema
	// Facts expose subject facts to conditions (e.g. shipment status), one provider per subject kind.
	Facts    []SubjectFacts
	Clock    clock.Clock
	Location *time.Location // installation zone for `today` and day() (HOUSEHOLD_TZ); nil: region.Default()'s
	Logger   *slog.Logger
	// Proposals records propose_rule's proposals through the platform's proposals (the
	// composition root's: an MCP client's call is origin mcp bound to its token and session, with
	// the summary and the rule's rows). Nil: the module's own insert (origin agent), for tests.
	Proposals agenttools.ProposalCreator
}

// Module is the pipelines bounded context. The event catalog and the action registry are built
// from all modules (this one included), so they arrive after construction through Bind.
type Module struct {
	module.Base
	deps   Deps
	en     *engine
	svc    *Service
	action *CreateRuleAction
	tool   agenttools.Tool
	logger *slog.Logger
	// rules are the built-in rules collected from the modules (UseSystemRules); nil: SystemRules.
	rules []SystemRule
}

var _ module.Module = (*Module)(nil)

// New wires the module; Bind must follow before Start.
func New(d Deps) (*Module, error) {
	if d.Clock == nil {
		d.Clock = clock.System{}
	}
	if d.Location == nil {
		d.Location = region.Default().Calendar.Location()
	}
	en := &engine{db: d.DB, jobs: d.Jobs, publisher: d.Publisher, clock: d.Clock, logger: d.Logger,
		seeds: &seeder{db: d.DB, logger: d.Logger, done: map[uuid.UUID]bool{}}}
	svc := &Service{en: en}
	var creator agenttools.ProposalCreator = proposer{en: en}
	if d.Proposals != nil {
		creator = d.Proposals
	}
	tool, err := newProposeTool(svc, creator)
	if err != nil {
		return nil, err
	}
	return &Module{deps: d, en: en, svc: svc, action: &CreateRuleAction{svc: svc}, tool: tool, logger: d.Logger}, nil
}

// Bind gives the engine the event catalog and the action registry once every module is collected,
// and picks the built-in rules that work with the wired modules. Call it before Start and before
// River starts.
func (m *Module) Bind(catalog *events.Catalog, registry ActionCatalog) error {
	c, err := NewCompiler(catalog, registry, slices.Concat(BuiltinPayloads, m.deps.Payloads), m.deps.Facts, m.deps.Location, m.logger)
	if err != nil {
		return err
	}
	m.en.compiler, m.en.actions = c, registry
	rules := SystemRules
	if m.rules != nil {
		rules = m.rules
	}
	m.en.seeds.rules = usableSeeds(c, rules, m.logger)
	return nil
}

// Handler is the rules engine for events.NewDispatcher.
func (m *Module) Handler() events.Handler { return Handler{en: m.en} }

// Service returns the use cases.
func (m *Module) Service() *Service { return m.svc }

// Name implements module.Module.
func (m *Module) Name() string { return "pipelines" }

// Routes implements module.Module.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) {
	Mount(mux, mw, NewServer(m.svc), m.logger)
}

// RPC implements module.Module: lifeholder.pipelines.v1 over the REST handlers (rpc.go).
func (m *Module) RPC(s *rpc.Servers) { NewRPCServer(NewServer(m.svc)).Register(s.Public) }

// Jobs implements module.Module.
func (m *Module) Jobs(r jobs.Registry) error {
	return jobs.AddWorker(r, &RunWorker{en: m.en})
}

// EventKinds implements module.Module.
func (m *Module) EventKinds() []events.KindSpec { return KindSpecs() }

// Actions implements module.Module.
func (m *Module) Actions() []actions.Action {
	return []actions.Action{m.action}
}

// Tools implements module.Module.
func (m *Module) Tools() []agenttools.Tool {
	return []agenttools.Tool{m.tool}
}

// Start implements module.Module: a wired module must be bound.
func (m *Module) Start(context.Context) error {
	return m.en.ready()
}
