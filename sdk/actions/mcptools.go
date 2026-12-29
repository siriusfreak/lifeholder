package actions

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Operator tool names (§9.67).
const (
	ToolApplyChanges = "apply_changes"
	ToolRevertChange = "revert_change"
	ToolListChanges  = "list_changes"
	ToolDiscardPlans = "discard_plans"
)

// DiscardIn is discard_plans' input.
type DiscardIn struct {
	ProposalIDs []string `json:"proposal_ids" jsonschema:"ids of plans this token made that the person declined (1..20)"`
}

// DiscardOut is discard_plans' result.
type DiscardOut struct {
	Results []DiscardResult `json:"results"`
}

// ApplyIn is apply_changes' input.
type ApplyIn struct {
	ProposalIDs []string `json:"proposal_ids" jsonschema:"ids of plans this token made with a plan_* tool (1..20), after the person agreed to their summaries"`
}

// ApplyOut is apply_changes' result.
type ApplyOut struct {
	Results []ApplyResult `json:"results"`
	Note    string        `json:"note"`
}

// RevertIn is revert_change's input.
type RevertIn struct {
	ProposalID string `json:"proposal_id" jsonschema:"id of a change applied over MCP (from apply_changes or list_changes)"`
}

// RevertOut is revert_change's result.
type RevertOut struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

// ListChangesIn is list_changes' input.
type ListChangesIn struct {
	Status string `json:"status,omitempty" jsonschema:"proposed, executed, reverted, failed or rejected (withdrawn: expired, stale_plan, discarded, or declined in the app); empty for all"`
	Since  string `json:"since,omitempty" jsonschema:"only changes planned on or after this date (YYYY-MM-DD)"`
}

// ChangeItem is one MCP plan or change.
type ChangeItem struct {
	ID         string     `json:"id"`
	Kind       string     `json:"kind"`
	Status     string     `json:"status"`
	Summary    string     `json:"summary,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	ExecutedAt *time.Time `json:"applied_at,omitempty"`
	RevertedAt *time.Time `json:"reverted_at,omitempty"`
	ErrorClass string     `json:"error_class,omitempty"`
	ThisToken  bool       `json:"this_token"`
}

// ListChangesOut is list_changes' result.
type ListChangesOut struct {
	Items []ChangeItem `json:"items"`
}

var errNotMCP = errors.New("this tool runs only for an MCP client")

func tokenRef(ctx context.Context) (string, error) {
	c, ok := agenttools.CallerFrom(ctx)
	if !ok || c.Surface != agenttools.SurfaceMCP || c.Ref == "" {
		return "", errNotMCP
	}
	return MCPRef(c.Ref), nil
}

// OpTools are the MCP operator tools over proposals: apply this token's plans, revert the person's
// MCP changes, list them. The composition root puts them into agenttools.NewOpsRegistry, which only
// the MCP endpoint serves, to tokens with allow_write.
func OpTools(p *Proposals) ([]agenttools.Tool, error) {
	apply, err := agenttools.NewOp(ToolApplyChanges,
		"Applies plans this token made with plan_* tools, now, each in its own transaction. Call it only after "+
			"showing the person each plan's summary and preview and getting their agreement. Per id the result is "+
			"executed (with what changed; long lists are cut to the first 50 changes with changes_total), "+
			"already_applied, stale_plan (the data changed: the plan is withdrawn; show the new preview and plan "+
			"again), refused (with the reason: another token's or the app's proposal, expired after 30 minutes, or "+
			"a kind that must be approved in the app), failed (with the error class) or error (a transient "+
			"problem: nothing changed and the plan is still open; try again). Undo with revert_change.",
		agenttools.OpSpec{Destructive: true, Scope: agenttools.ScopeRecordsApply},
		func(ctx context.Context, s scope.Scope, in ApplyIn) (ApplyOut, error) {
			ref, err := tokenRef(ctx)
			if err != nil {
				return ApplyOut{}, err
			}
			ids, err := parseIDs(in.ProposalIDs)
			if err != nil {
				return ApplyOut{}, err
			}
			res, err := p.ApplyNow(ctx, s, ids, ref)
			if err != nil {
				return ApplyOut{}, safeErr(err)
			}
			for i := range res {
				res[i].Result, res[i].Preview = resultForModel(res[i].Result), ForModel(res[i].Preview)
			}
			return ApplyOut{Results: res, Note: "Tell the person what was applied; every executed change can be undone with revert_change."}, nil
		})
	if err != nil {
		return nil, err
	}
	revert, err := agenttools.NewOp(ToolRevertChange,
		"Undoes a change applied over MCP by this person (with any of their tokens), now. Records changed by "+
			"someone after the apply are left as they are. Only kinds apply_changes can apply are reverted here; "+
			"revert changes made in the app or by chat, and proposals approved in the app (calendar events), there.",
		agenttools.OpSpec{Destructive: true, Scope: agenttools.ScopeRecordsApply},
		func(ctx context.Context, s scope.Scope, in RevertIn) (RevertOut, error) {
			if _, err := tokenRef(ctx); err != nil {
				return RevertOut{}, err
			}
			id, err := uuid.Parse(in.ProposalID)
			if err != nil {
				return RevertOut{}, fmt.Errorf("%w: proposal_id", ErrInvalid)
			}
			pr, err := p.RevertNow(ctx, s, id)
			if err != nil {
				return RevertOut{}, safeErr(err)
			}
			return RevertOut{ID: pr.ID.String(), Status: string(pr.Status)}, nil
		})
	if err != nil {
		return nil, err
	}
	list, err := agenttools.NewOp(ToolListChanges,
		"Lists this person's plans and changes made over MCP, newest first: summary, status, kind, when planned, "+
			"applied and reverted, and the error class of a failed one; a withdrawn plan is rejected with the "+
			"reason (expired, stale_plan, discarded). Use it to find what was applied before (e.g. to revert it) "+
			"or plans still waiting.",
		agenttools.OpSpec{ReadOnly: true, Scope: agenttools.ScopeRecordsPlan},
		func(ctx context.Context, s scope.Scope, in ListChangesIn) (ListChangesOut, error) {
			ref, err := tokenRef(ctx)
			if err != nil {
				return ListChangesOut{}, err
			}
			f := OriginFilter{Origin: OriginMCP, Status: Status(in.Status), Limit: 100}
			switch f.Status {
			case "", StatusProposed, StatusApproved, StatusRejected, StatusExecuted, StatusReverted, StatusFailed:
			default:
				return ListChangesOut{}, fmt.Errorf("%w: unknown status", ErrInvalid)
			}
			if in.Since != "" {
				if f.Since, err = time.Parse(time.DateOnly, in.Since); err != nil {
					return ListChangesOut{}, fmt.Errorf("%w: since must be YYYY-MM-DD", ErrInvalid)
				}
			}
			items, err := p.ListByOrigin(ctx, s, f)
			if err != nil {
				return ListChangesOut{}, safeErr(err)
			}
			out := ListChangesOut{Items: make([]ChangeItem, len(items))}
			for i, pr := range items {
				out.Items[i] = ChangeItem{ID: pr.ID.String(), Kind: pr.Kind, Status: string(pr.Status), Summary: pr.Summary,
					CreatedAt: pr.CreatedAt, ExecutedAt: pr.ExecutedAt, RevertedAt: pr.RevertedAt, ErrorClass: pr.Error,
					ThisToken: pr.OriginRef == ref}
			}
			return out, nil
		})
	if err != nil {
		return nil, err
	}
	discard, err := agenttools.NewOp(ToolDiscardPlans,
		"Withdraws plans this token made that the person declined, so they are neither applied nor left in the "+
			"app's approval inbox. Per id: discarded, or not_found (another token's, already applied or decided).",
		agenttools.OpSpec{Scope: agenttools.ScopeRecordsPlan},
		func(ctx context.Context, s scope.Scope, in DiscardIn) (DiscardOut, error) {
			ref, err := tokenRef(ctx)
			if err != nil {
				return DiscardOut{}, err
			}
			ids, err := parseIDs(in.ProposalIDs)
			if err != nil {
				return DiscardOut{}, err
			}
			res, err := p.DiscardNow(ctx, s, ids, ref)
			if err != nil {
				return DiscardOut{}, safeErr(err)
			}
			return DiscardOut{Results: res}, nil
		})
	if err != nil {
		return nil, err
	}
	return []agenttools.Tool{apply, revert, list, discard}, nil
}

func parseIDs(raw []string) ([]uuid.UUID, error) {
	if len(raw) == 0 || len(raw) > MaxApply {
		return nil, fmt.Errorf("%w: 1..%d proposal ids", ErrInvalid, MaxApply)
	}
	out := make([]uuid.UUID, 0, len(raw))
	for _, r := range raw {
		id, err := uuid.Parse(r)
		if err != nil {
			return nil, fmt.Errorf("%w: proposal id %q", ErrInvalid, truncate(r, 40))
		}
		out = append(out, id)
	}
	return out, nil
}

// safeErr keeps the package's own errors (they carry no data) and reduces everything else to its
// redacted class.
func safeErr(err error) error {
	for _, known := range []error{ErrInvalid, ErrNotFound, ErrConflict, ErrUnknownKind} {
		if errors.Is(err, known) {
			return err
		}
	}
	return jobs.Redact(err)
}
