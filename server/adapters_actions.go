package server

import (
	"context"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/finance"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// toolProposals is agenttools.ProposalCreator and agenttools.Planner over the late-bound proposals
// service, for modules whose agent tools are built with agenttools.NewProposing (calendar's
// propose_calendar_event) or agenttools.NewPlanning (the plan_* corrections, §9.67). The origin
// follows the caller in the context: an MCP client's call is origin mcp bound to its token, so only
// that token can apply it and the change history names the MCP client; chat keeps origin agent.
type toolProposals struct{ p *lateProposer }

func originOf(ctx context.Context, asked string) (actions.Origin, string) {
	if c, ok := agenttools.CallerFrom(ctx); ok && c.Surface == agenttools.SurfaceMCP && c.Ref != "" {
		return actions.OriginMCP, actions.MCPRef(c.Ref)
	}
	if c, ok := agenttools.CallerFrom(ctx); ok && c.Surface == agenttools.SurfaceSchedule && c.Ref != "" {
		// A scheduled run plans for its schedule: the open plans of one schedule are bounded and a
		// later run replaces them (actions.ScheduleRef).
		return actions.OriginSchedule, actions.ScheduleRef(c.Ref)
	}
	if asked == "" {
		return actions.OriginAgent, ""
	}
	return actions.Origin(asked), ""
}

// sessionOf is the agent session of the call (agenttools.Caller.Session): the plan carries it, and
// with it what the server knows the session read.
func sessionOf(ctx context.Context) uuid.UUID {
	if c, ok := agenttools.CallerFrom(ctx); ok {
		return c.Session
	}
	return uuid.Nil
}

func (a toolProposals) Propose(ctx context.Context, s scope.Scope, in agenttools.Proposal) (uuid.UUID, error) {
	origin, ref := originOf(ctx, in.Origin)
	p, err := a.p.Propose(ctx, s, actions.NewProposal{Kind: in.Kind, Params: in.Params, Origin: origin, OriginRef: ref,
		Summary: in.Summary, SessionID: sessionOf(ctx)})
	return p.ID, err
}

func (a toolProposals) Plan(ctx context.Context, s scope.Scope, in agenttools.Proposal) (agenttools.PlanResult, error) {
	p, err := a.p.get()
	if err != nil {
		return agenttools.PlanResult{}, err
	}
	origin, ref := originOf(ctx, in.Origin)
	pl, err := p.Plan(ctx, s, actions.NewProposal{Kind: in.Kind, Params: in.Params, Origin: origin, OriginRef: ref,
		Summary: in.Summary, SessionID: sessionOf(ctx)})
	if err != nil {
		return agenttools.PlanResult{}, err
	}
	out := agenttools.PlanResult{ID: pl.ID, Preview: actions.ForModel(pl.Preview)}
	if origin == actions.OriginMCP {
		out.ExpiresAt = pl.ExpiresAt
		if pl.Approval == actions.ApprovalApp {
			// The plan waits for the person in the app: the client gets the server's link to it.
			out.DecideURL = p.DecideURL(pl.ID)
		}
	}
	return out, nil
}

// jobPlans is finance.JobPlanner over the late-bound proposals: a plan a background job made from
// the owner's data, origin rule (no agent, no autonomy policy), approved by the person in the app.
// A plan from the owner's mail carries the mail mark itself (there is no agent session to carry
// it), so the spouse sees nothing of it until the owner approved it (§9.95).
type jobPlans struct{ p *lateProposer }

func (a jobPlans) PlanForJob(ctx context.Context, s scope.Scope, in finance.JobPlan) (uuid.UUID, error) {
	p, err := a.p.get()
	if err != nil {
		return uuid.Nil, err
	}
	np := actions.NewProposal{Kind: in.Kind, Params: in.Params, Origin: actions.OriginRule, Summary: in.Summary,
		PlanGroup: in.Group}
	if in.MailTaint {
		np.Marks = actions.Provenance{ReadUntrusted: true, MailTaint: true, Sources: []string{agenttools.SourceMail}}
	}
	pl, err := p.Plan(ctx, s, np)
	return pl.ID, err
}

var (
	_ finance.JobPlanner         = jobPlans{}
	_ agenttools.ProposalCreator = toolProposals{}
	_ agenttools.Planner         = toolProposals{}
)
