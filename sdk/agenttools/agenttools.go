package agenttools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"google.golang.org/adk/agent"
	"google.golang.org/adk/tool"
	"google.golang.org/adk/tool/functiontool"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Tool is what a module contributes to the chat agent (§9.7). Build binds the tool to one
// user's scope for one conversation turn, so the model can never act for another user: the
// scope is not a tool argument, it is closed over.
type Tool interface {
	Name() string
	Build(s scope.Scope) tool.Tool
	// Mutating tools change state. They may only create proposals (see NewProposing); the
	// Registry refuses any other mutating tool.
	Mutating() bool
}

// Handler is a read-only tool's body. ctx is the ADK tool context (a context.Context).
type Handler[In, Out any] func(ctx context.Context, s scope.Scope, in In) (Out, error)

type funcTool[In, Out any] struct {
	name, description string
	fn                Handler[In, Out]
}

// NewFunc makes a read-only tool from a typed handler; ADK infers the JSON schema from In and Out
// (use `json` and `jsonschema` struct tags for names and descriptions). The schema is built once
// here so a bad In type fails at wiring time, not mid-conversation.
func NewFunc[In, Out any](name, description string, fn Handler[In, Out]) (Tool, error) {
	t := &funcTool[In, Out]{name: name, description: description, fn: fn}
	if _, err := t.build(scope.Scope{}); err != nil {
		return nil, fmt.Errorf("agenttools: %s: %w", name, err)
	}
	return t, nil
}

func (t *funcTool[In, Out]) Name() string   { return t.name }
func (t *funcTool[In, Out]) Mutating() bool { return false }

func (t *funcTool[In, Out]) Build(s scope.Scope) tool.Tool {
	built, err := t.build(s)
	if err != nil {
		// NewFunc built the same types successfully, so this cannot happen at runtime.
		panic(fmt.Sprintf("agenttools: %s: %v", t.name, err))
	}
	return built
}

func (t *funcTool[In, Out]) build(s scope.Scope) (tool.Tool, error) {
	return functiontool.New(functiontool.Config{Name: t.name, Description: t.description},
		func(ctx agent.ToolContext, in In) (Out, error) {
			if err := s.Validate(); err != nil {
				var zero Out
				return zero, err
			}
			return t.fn(ctx, s, in)
		})
}

// Proposal is what a mutating tool asks for: an action of Kind with Params, shown to the user as
// Summary until approved in the UI (§9.3).
type Proposal struct {
	Kind    string          // actions.Action kind, e.g. "gmail.label"
	Params  json.RawMessage // validated against the action's ParamsSchema by the creator
	Summary string          // what the user sees on the approval card, in their locale
	Origin  string          // "agent" for tools; the adapter turns it into "mcp" for an MCP Caller
}

// ProposalCreator records a proposal and returns its id. It is the narrow slice of
// actions.Proposals the agent needs; the composition root adapts it (opening the scoped
// transaction), so this package does not depend on platform/actions or the database.
type ProposalCreator interface {
	Propose(ctx context.Context, s scope.Scope, p Proposal) (uuid.UUID, error)
}

// ProposalResult is what the model sees after a mutating tool ran: nothing has changed yet.
type ProposalResult struct {
	ProposalID string `json:"proposal_id"`
	Status     string `json:"status"`
	Note       string `json:"note"`
}

// proposalNote tells the model not to claim the change happened.
const proposalNote = "Nothing has been changed yet. The user must approve this proposal in the app; tell them it is waiting for approval."

// Describe turns a tool call's arguments into the approval card's text.
type Describe[In any] func(ctx context.Context, s scope.Scope, in In) (string, error)

type proposingTool[In any] struct {
	name, description, kind string
	creator                 ProposalCreator
	describe                Describe[In]
}

// NewProposing makes a mutating tool whose only effect is a proposal of actionKind with the call's
// arguments as params. describe renders the approval text; it may also validate the arguments
// (returning an error the model sees).
func NewProposing[In any](name, description, actionKind string, creator ProposalCreator, describe Describe[In]) (Tool, error) {
	if creator == nil || describe == nil || actionKind == "" {
		return nil, fmt.Errorf("agenttools: %s: proposing tool needs an action kind, a creator and a describe func", name)
	}
	t := &proposingTool[In]{name: name, description: description, kind: actionKind, creator: creator, describe: describe}
	if _, err := t.build(scope.Scope{}); err != nil {
		return nil, fmt.Errorf("agenttools: %s: %w", name, err)
	}
	return t, nil
}

func (t *proposingTool[In]) Name() string   { return t.name }
func (t *proposingTool[In]) Mutating() bool { return true }
func (t *proposingTool[In]) proposesOnly()  {}

func (t *proposingTool[In]) Build(s scope.Scope) tool.Tool {
	built, err := t.build(s)
	if err != nil {
		panic(fmt.Sprintf("agenttools: %s: %v", t.name, err)) // see funcTool.Build
	}
	return built
}

func (t *proposingTool[In]) build(s scope.Scope) (tool.Tool, error) {
	return functiontool.New(functiontool.Config{Name: t.name, Description: t.description},
		func(ctx agent.ToolContext, in In) (ProposalResult, error) {
			if err := s.Validate(); err != nil {
				return ProposalResult{}, err
			}
			summary, err := t.describe(ctx, s, in)
			if err != nil {
				return ProposalResult{}, err
			}
			params, err := json.Marshal(in)
			if err != nil {
				return ProposalResult{}, fmt.Errorf("encode params: %w", err)
			}
			id, err := t.creator.Propose(ctx, s, Proposal{Kind: t.kind, Params: params, Summary: summary, Origin: "agent"})
			if err != nil {
				return ProposalResult{}, err
			}
			return ProposalResult{ProposalID: id.String(), Status: "proposed", Note: proposalNote}, nil
		})
}

// proposer marks tools built by NewProposing.
type proposer interface{ proposesOnly() }

// ErrDirectMutation is returned for a mutating tool that does not go through proposals.
var ErrDirectMutation = errors.New("agenttools: mutating tools must be built with NewProposing")

// Registry collects every module's tools and builds them for a scope.
type Registry struct {
	tools []Tool
}

// NewRegistry checks that names are unique and that every mutating tool only proposes.
func NewRegistry(tools ...Tool) (*Registry, error) {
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
		if _, ok := t.(proposer); t.Mutating() && !ok {
			return nil, fmt.Errorf("%w: %s", ErrDirectMutation, name)
		}
		if _, ok := t.(operator); ok {
			// Operator tools (even read-only ones) belong to the MCP endpoint's ops registry only.
			return nil, fmt.Errorf("%w: %s is an operator tool", ErrDirectMutation, name)
		}
		seen[name] = true
		r.tools = append(r.tools, t)
	}
	slices.SortFunc(r.tools, func(a, b Tool) int { return strings.Compare(a.Name(), b.Name()) })
	return r, nil
}

// Names lists the tool names, sorted.
func (r *Registry) Names() []string {
	out := make([]string, len(r.tools))
	for i, t := range r.tools {
		out[i] = t.Name()
	}
	return out
}

// Build binds every tool to s, sorted by name so the tool list (a prompt-cache prefix) is
// identical across turns.
func (r *Registry) Build(s scope.Scope) []tool.Tool {
	return r.BuildWhere(s, nil)
}

// ReadOnly selects tools that do not mutate, e.g. for a turn that must not propose anything.
func ReadOnly(t Tool) bool { return !t.Mutating() }

// BuildWhere binds the tools keep accepts (all when keep is nil) to s.
func (r *Registry) BuildWhere(s scope.Scope, keep func(Tool) bool) []tool.Tool {
	var out []tool.Tool
	for _, t := range r.tools {
		if keep == nil || keep(t) {
			out = append(out, t.Build(s))
		}
	}
	return out
}
