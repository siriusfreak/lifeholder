package agenttools

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"google.golang.org/adk/agent"
	"google.golang.org/adk/tool"
	"google.golang.org/adk/tool/functiontool"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Caller says which surface runs a tool call: the in-app chat agent (ChatCaller, which the
// assistant's turn puts into its context) or an MCP client (Surface "mcp", Ref the token id, put
// into every call's context by the MCP endpoint). Tool arguments never carry it, so a model cannot
// claim another surface. Generated tools refuse a call without one (agentCaller); the hand-written
// helpers below still read a missing caller as the chat agent.
type Caller struct {
	Surface string
	Ref     string
	// Mail: the token may reach the owner's own mail (allow_mail, §9.11).
	Mail bool
	// Write: the token may plan and apply corrections (allow_write, §9.67).
	Write bool
	// Session is the agent session the call belongs to (agent_sessions, AGENT-FIRST §2.1): its
	// plans carry it, and with it what the server knows the session read. uuid.Nil when untracked.
	Session uuid.UUID
	// Scopes are an MCP token's scopes (mcp_tokens.scopes); nil derives them from Write and Mail
	// (the assistant, and callers from before scopes).
	Scopes []string
	// Mode is an MCP token's mode: ModeInteractive (or "") or ModeAutonomous.
	Mode string
}

// Token modes (mcp_tokens.mode, AGENT-FIRST §3.5).
const (
	// ModeInteractive: a person sits in the client; a plan the policy lets agents apply may be
	// applied after their "yes" in the conversation.
	ModeInteractive = "interactive"
	// ModeAutonomous: headless (a cron, another agent); it plans, the person approves in the app.
	ModeAutonomous = "autonomous"
)

// ScopesOf is c's scopes: Scopes when set, otherwise what Write and Mail stand for.
func (c Caller) ScopesOf() []string {
	if c.Scopes != nil {
		return c.Scopes
	}
	out := []string{ScopeRecordsRead}
	if c.Write {
		out = append(out, ScopeRecordsPlan, ScopeRecordsApply, ScopeJobsRun)
	}
	if c.Mail {
		out = append(out, ScopeMailReadSelf)
	}
	return out
}

// SurfaceMCP is the MCP endpoint's surface (§9.26, §9.67).
const SurfaceMCP = "mcp"

// SurfaceChat is the in-app assistant's surface.
const SurfaceChat = "chat"

// SurfaceSchedule is a scheduled run of the assistant (agent_schedules): no person is present, it
// reads and plans only; Ref is the schedule's id, Mail whether the schedule may read the owner's
// mail.
const SurfaceSchedule = "schedule"

// ChatCaller is the in-app assistant's caller: the person's own session, so their own mail and the
// correction tools (whose plans are approval cards in the app).
var ChatCaller = Caller{Surface: SurfaceChat, Mail: true, Write: true}

// IsMCP reports whether ctx carries an MCP client's caller.
func IsMCP(ctx context.Context) bool {
	c, ok := CallerFrom(ctx)
	return ok && c.Surface == SurfaceMCP
}

type callerKey struct{}

// WithCaller returns ctx carrying c.
func WithCaller(ctx context.Context, c Caller) context.Context {
	return context.WithValue(ctx, callerKey{}, c)
}

// CallerFrom returns the caller in ctx; ok is false when there is none.
func CallerFrom(ctx context.Context) (Caller, bool) {
	c, ok := ctx.Value(callerKey{}).(Caller)
	return c, ok && c.Surface != ""
}

// MailAllowed reports whether the call may see the owner's own mail-derived job kinds and records:
// always for the chat agent (the person's own session), only with allow_mail for an MCP token.
func MailAllowed(ctx context.Context) bool {
	c, ok := CallerFrom(ctx)
	return !ok || c.Mail
}

// WriteAllowed reports whether the caller has the correction and operator tools a fix hint may
// name: always for the chat agent (its corrections are approval cards), only with allow_write for an
// MCP token.
func WriteAllowed(ctx context.Context) bool {
	c, ok := CallerFrom(ctx)
	return !ok || c.Write
}

// PlanResult is what Planner.Plan recorded: the proposal, its dry-run preview (nil for an action
// that cannot be previewed) and when an MCP client can no longer apply it.
type PlanResult struct {
	ID        uuid.UUID
	Preview   json.RawMessage
	ExpiresAt time.Time
	// DecideURL is where the person approves an MCP plan only the app may approve (/decide/<id>).
	DecideURL string
}

// Planner records a proposal after previewing it: the action runs in a transaction that is rolled
// back, and the result is stored with the proposal (§9.67). The composition root adapts
// actions.Proposals; the origin follows the Caller in ctx.
type Planner interface {
	Plan(ctx context.Context, s scope.Scope, p Proposal) (PlanResult, error)
}

// PlanFunc turns a correction tool's arguments into the action's params and the summary the person
// reads. It validates and normalises in the caller's scope (a filter becomes explicit ids), so the
// plan holds exactly what will change.
type PlanFunc[In any] func(ctx context.Context, s scope.Scope, in In) (params any, summary string, err error)

// PlanOutput is what the model sees after a correction tool ran: nothing has changed yet.
type PlanOutput struct {
	ProposalID string          `json:"proposal_id"`
	Status     string          `json:"status"`
	Summary    string          `json:"summary"`
	Preview    json.RawMessage `json:"preview,omitempty"`
	ExpiresAt  string          `json:"expires_at,omitempty"`
	Next       string          `json:"next"`
	// DecideURL: the plan waits for the person in the app, at this page (AGENT-FIRST §3.5).
	DecideURL string `json:"decide_url,omitempty"`
}

// Next steps per surface: the chat agent's person approves in the app; an MCP client with write
// access applies its own plan (the endpoint serves plan tools only to such tokens).
const (
	planNoteChat = "Nothing has been changed yet. The user must approve this proposal in the app; tell them it is waiting for approval."
	planNoteMCP  = "Nothing has been changed yet. Show the summary and preview to the person; when they agree, call apply_changes with this proposal_id (within 30 minutes). Otherwise it stays as a proposal the person can approve in the app."
)

type planningTool[In any] struct {
	name, description, kind string
	planner                 Planner
	plan                    PlanFunc[In]
}

// NewPlanning makes a correction tool: it validates its arguments with plan, records a proposal of
// actionKind with a dry-run preview and returns it. Like NewProposing it changes nothing by
// itself, so the Registry admits it; the MCP endpoint serves it only to tokens with allow_write.
func NewPlanning[In any](name, description, actionKind string, planner Planner, plan PlanFunc[In]) (Tool, error) {
	if planner == nil || plan == nil || actionKind == "" {
		return nil, fmt.Errorf("agenttools: %s: planning tool needs an action kind, a planner and a plan func", name)
	}
	t := &planningTool[In]{name: name, description: description, kind: actionKind, planner: planner, plan: plan}
	if _, err := t.build(scope.Scope{}); err != nil {
		return nil, fmt.Errorf("agenttools: %s: %w", name, err)
	}
	return t, nil
}

func (t *planningTool[In]) Name() string     { return t.name }
func (t *planningTool[In]) Mutating() bool   { return true }
func (t *planningTool[In]) proposesOnly()    {}
func (t *planningTool[In]) Correction() bool { return true }

func (t *planningTool[In]) Build(s scope.Scope) tool.Tool {
	built, err := t.build(s)
	if err != nil {
		panic(fmt.Sprintf("agenttools: %s: %v", t.name, err)) // see funcTool.Build
	}
	return built
}

func (t *planningTool[In]) build(s scope.Scope) (tool.Tool, error) {
	return functiontool.New(functiontool.Config{Name: t.name, Description: t.description},
		func(ctx agent.ToolContext, in In) (PlanOutput, error) {
			if err := s.Validate(); err != nil {
				return PlanOutput{}, err
			}
			params, summary, err := t.plan(ctx, s, in)
			if err != nil {
				return PlanOutput{}, err
			}
			return RecordPlan(ctx, s, t.planner, t.kind, params, summary)
		})
}

// RecordPlan records a plan of action kind with params and summary through planner and returns
// what the model sees: the proposal, its preview and the next step for the calling surface (an
// MCP client applies within the expiry, the assistant's person approves in the app). The planning
// tools and the generated plan methods (*AgentService) answer with it.
func RecordPlan(ctx context.Context, s scope.Scope, planner Planner, kind string, params any, summary string) (PlanOutput, error) {
	raw, err := json.Marshal(params)
	if err != nil {
		return PlanOutput{}, fmt.Errorf("encode params: %w", err)
	}
	res, err := planner.Plan(ctx, s, Proposal{Kind: kind, Params: raw, Summary: summary, Origin: "agent"})
	if err != nil {
		return PlanOutput{}, err
	}
	out := PlanOutput{ProposalID: res.ID.String(), Status: "proposed", Summary: summary, Preview: res.Preview, Next: planNoteChat}
	if IsMCP(ctx) {
		out.Next = planNoteMCP
		if !res.ExpiresAt.IsZero() {
			out.ExpiresAt = res.ExpiresAt.UTC().Format(time.RFC3339)
		}
		out.DecideURL = res.DecideURL
	}
	return out, nil
}

// corrector marks correction tools (NewPlanning).
type corrector interface{ Correction() bool }

// IsCorrection reports whether t is a correction (plan_*) tool.
func IsCorrection(t Tool) bool {
	c, ok := t.(corrector)
	return ok && c.Correction()
}

// OpSpec describes an operator tool for the MCP client's permission prompt.
type OpSpec struct {
	// ReadOnly: it changes nothing (list_changes), though it is served with the write tools only.
	ReadOnly bool
	// Destructive: it applies or reverts changes to the person's records (apply_changes,
	// revert_change); the client should keep asking before each call.
	Destructive bool
	// Scope is the token scope the tool needs on MCP (AGENT-FIRST §3.5); empty: records:plan for a
	// read-only tool, records:apply for any other (fail closed).
	Scope string
}

type opTool[In, Out any] struct {
	name, description string
	spec              OpSpec
	fn                Handler[In, Out]
}

// NewOp makes an operator tool (§9.67): a direct tool for the MCP endpoint only (apply a plan,
// revert it, retry or run jobs). Only NewOpsRegistry admits it; the chat agent's Registry refuses
// it, so in-app chat still only proposes.
func NewOp[In, Out any](name, description string, spec OpSpec, fn Handler[In, Out]) (Tool, error) {
	if fn == nil {
		return nil, fmt.Errorf("agenttools: %s: operator tool needs a handler", name)
	}
	t := &opTool[In, Out]{name: name, description: description, spec: spec, fn: fn}
	if _, err := t.build(scope.Scope{}); err != nil {
		return nil, fmt.Errorf("agenttools: %s: %w", name, err)
	}
	return t, nil
}

func (t *opTool[In, Out]) Name() string     { return t.name }
func (t *opTool[In, Out]) Mutating() bool   { return !t.spec.ReadOnly }
func (t *opTool[In, Out]) operator() OpSpec { return t.spec }
func (t *opTool[In, Out]) Build(s scope.Scope) tool.Tool {
	built, err := t.build(s)
	if err != nil {
		panic(fmt.Sprintf("agenttools: %s: %v", t.name, err)) // see funcTool.Build
	}
	return built
}

func (t *opTool[In, Out]) build(s scope.Scope) (tool.Tool, error) {
	return functiontool.New(functiontool.Config{Name: t.name, Description: t.description},
		func(ctx agent.ToolContext, in In) (Out, error) {
			if err := s.Validate(); err != nil {
				var zero Out
				return zero, err
			}
			return t.fn(ctx, s, in)
		})
}

type operator interface{ operator() OpSpec }

// Op returns the spec of an operator tool; ok is false for every other tool.
func Op(t Tool) (OpSpec, bool) {
	o, ok := t.(operator)
	if !ok {
		return OpSpec{}, false
	}
	return o.operator(), true
}

// NewOpsRegistry collects the MCP endpoint's operator tools. Every tool must be built with NewOp,
// so a chat tool cannot be smuggled in, and an operator tool can never reach the chat agent (whose
// NewRegistry refuses it).
func NewOpsRegistry(tools ...Tool) (*Registry, error) {
	r := &Registry{}
	seen := map[string]bool{}
	for _, t := range tools {
		if t == nil {
			continue
		}
		name := t.Name()
		if name == "" || seen[name] {
			return nil, fmt.Errorf("agenttools: tool name %q is empty or taken", name)
		}
		if _, ok := t.(operator); !ok {
			return nil, fmt.Errorf("agenttools: %s: the ops registry takes operator tools (NewOp) only", name)
		}
		seen[name] = true
		r.tools = append(r.tools, t)
	}
	slices.SortFunc(r.tools, func(a, b Tool) int { return strings.Compare(a.Name(), b.Name()) })
	return r, nil
}

// NamesWhere lists the names of the tools keep accepts (all when keep is nil), sorted.
func (r *Registry) NamesWhere(keep func(Tool) bool) []string {
	out := []string{}
	for _, t := range r.tools {
		if keep == nil || keep(t) {
			out = append(out, t.Name())
		}
	}
	return out
}
