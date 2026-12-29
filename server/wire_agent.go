package server

import (
	"context"
	"time"

	"github.com/google/uuid"

	"google.golang.org/adk/tool"

	"github.com/siriusfreak/lifeholder/internal/agent"
	"github.com/siriusfreak/lifeholder/internal/mcp"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// wireAgent builds the chat agent. Its tools (every module's, search_records and pipelines'
// propose_rule included), the refs registry and the proposals service exist only after
// module.NewSet, so they are getters read per turn (see components.go). The module contributes the
// agent.web_search action when TAVILY_API_KEY is set.
//
// No LLM provider configured (d.Provider.Configured() false) ⇒ the chat answers 503
// llm_unavailable («no language model is configured»); d.WebSearch nil (no TAVILY_API_KEY) ⇒ no
// web_search tool and no agent.web_search action. LLM_MODEL_AGENT names the model the primary
// provider runs (a Claude id on another provider runs as that provider's default), so the agent
// info and the stored answers carry the model that actually answers.
func wireAgent(d wireDeps, tools func() *agenttools.Registry, refsReg func() *refs.Registry,
	proposals func() *actions.Proposals, sources agenttools.SourceTable) (*agent.Module, error) {
	cfg, err := agent.LoadConfig(d.Getenv)
	if err != nil {
		return nil, err
	}
	deps := agent.ServiceDeps{DB: d.Pools.ScopedOnly(), Tools: lazyTools(tools), Refs: lazyRefs(refsReg),
		Proposals: lazyProposals(proposals), Budget: d.Accountant, Publisher: d.Publisher, Now: d.Now, Logger: d.Logger,
		Sessions: actions.NewSessions(d.Pools, d.Now), Sources: sources, Codes: toolCodes(),
		System: d.Pools.ForModule(), Jobs: d.Jobs, Supersede: lazyProposals(proposals)}
	if d.Calls != nil {
		deps.Calls = d.Calls
	}
	// The household sentence counts the persons through identity's published port (ADR 0008 §1).
	if d.Identity != nil {
		deps.Persons = d.Identity.Service()
	}
	// The member's limits are the MCP module's configuration: one budget over every surface.
	mcfg, err := mcp.LoadConfig(d.Getenv)
	if err != nil {
		return nil, err
	}
	deps.Rates = mcfg.Limits.Rates()
	if d.Limiter != nil {
		deps.Limiter = d.Limiter
	}
	if d.Provider.Configured() {
		deps.Models = d.Provider
		cfg.ModelID = d.Provider.ResolveModel(cfg.ModelID)
	}
	if d.WebSearch != nil {
		deps.WebSearch = d.WebSearch
	}
	return agent.New(cfg, deps)
}

// lazyTools is agent.Tools over the tool registry newApp builds after the modules.
type lazyTools func() *agenttools.Registry

func (l lazyTools) BuildWhere(s scope.Scope, keep func(agenttools.Tool) bool) []tool.Tool {
	if r := l(); r != nil {
		return r.BuildWhere(s, keep)
	}
	return nil
}

// SupersedeSchedule implements agent.Superseder.
func (l lazyProposals) SupersedeSchedule(ctx context.Context, s scope.Scope, ref string, before time.Time) ([]uuid.UUID, error) {
	p := l()
	if p == nil {
		return nil, errNotBound
	}
	return p.SupersedeSchedule(ctx, s, ref, before)
}

// lazyProposals is agent.Proposer over the proposals service newApp builds after the modules.
type lazyProposals func() *actions.Proposals

func (l lazyProposals) Propose(ctx context.Context, s scope.Scope, in actions.NewProposal) (actions.Proposal, error) {
	p := l()
	if p == nil {
		return actions.Proposal{}, errNotBound
	}
	return p.Propose(ctx, s, in)
}
