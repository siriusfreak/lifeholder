package tax

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Read-write MCP (§9.67): dismissing or re-opening findings in bulk, as a plan the person applies.

// ActionFindingStatus is the kind of the bulk finding status action.
const ActionFindingStatus = "tax.finding_status"

// ToolPlanFindings plans it.
const ToolPlanFindings = "plan_tax_findings"

// maxFindingIDs bounds one plan.
const maxFindingIDs = 200

// FindingStatusParams are the action's parameters.
type FindingStatusParams struct {
	IDs    []uuid.UUID `json:"ids"`
	Status string      `json:"status"`
}

// FindingStatusChange is one finding's change.
type FindingStatusChange struct {
	ID      uuid.UUID `json:"id"`
	RuleID  string    `json:"rule_id"`
	From    string    `json:"from"`
	To      string    `json:"to"`
	Outcome string    `json:"outcome"` // changed, unchanged, not_found
}

// FindingStatusResult is what the action did; Revert reads it.
type FindingStatusResult struct {
	Changes []FindingStatusChange `json:"changes"`
	Changed int                   `json:"changed"`
}

// FindingStatusAction dismisses or re-opens findings in the proposal owner's scope (RLS: their own
// and the household's findings, as the page's buttons).
type FindingStatusAction struct{}

var (
	_ actions.Action        = FindingStatusAction{}
	_ actions.DryRunner     = FindingStatusAction{}
	_ actions.MCPApplicable = FindingStatusAction{}
)

// Kind implements actions.Action.
func (FindingStatusAction) Kind() string { return ActionFindingStatus }

// DiffSpec implements actions.DiffSpecer.
func (FindingStatusAction) DiffSpec() actions.DiffSpec {
	return actions.DiffSpec{Entity: SubjectFinding, Field: "status"}
}

// DryRunSafe implements actions.DryRunner: database rows only.
func (FindingStatusAction) DryRunSafe() {}

// MCPApplicable implements actions.MCPApplicable.
func (FindingStatusAction) MCPApplicable() {}

// ParamsSchema implements actions.Action.
func (FindingStatusAction) ParamsSchema() json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"type":"object","required":["ids","status"],"additionalProperties":false,
		"properties":{"ids":{"type":"array","minItems":1,"maxItems":%d,"items":{"type":"string","format":"uuid"}},
		"status":{"type":"string","enum":["open","dismissed"]}}}`, maxFindingIDs))
}

// Execute implements actions.Action; idempotent (a second run finds every finding at its target).
func (FindingStatusAction) Execute(ctx context.Context, run actions.Run) (json.RawMessage, error) {
	var p FindingStatusParams
	if err := json.Unmarshal(run.Params, &p); err != nil {
		return nil, fmt.Errorf("%w: params", ErrInvalid)
	}
	to := FindingStatus(p.Status)
	if to != FindingOpen && to != FindingDismissed {
		return nil, fmt.Errorf("%w: status", ErrInvalid)
	}
	ids := slices.Clone(p.IDs)
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) })
	ids = slices.Compact(ids)
	res := FindingStatusResult{Changes: []FindingStatusChange{}}
	for _, id := range ids {
		f, err := getFinding(ctx, run.Tx, id)
		if errors.Is(err, ErrNotFound) {
			res.Changes = append(res.Changes, FindingStatusChange{ID: id, Outcome: "not_found"})
			continue
		}
		if err != nil {
			return nil, err
		}
		ch := FindingStatusChange{ID: id, RuleID: PublicRuleID(f.RuleID), From: string(f.Status), To: string(to), Outcome: "unchanged"}
		if f.Status != to && f.Status != FindingResolved {
			if err := setFindingStatus(ctx, run.Tx, id, to); err != nil {
				return nil, err
			}
			ch.Outcome = "changed"
			res.Changed++
		}
		res.Changes = append(res.Changes, ch)
	}
	return json.Marshal(res)
}

// Revert implements actions.Action: a changed finding still at the target gets its status back; one
// changed again since (or resolved by the rules) is left alone.
func (FindingStatusAction) Revert(ctx context.Context, run actions.Run, result json.RawMessage) error {
	var r FindingStatusResult
	if err := json.Unmarshal(result, &r); err != nil {
		return fmt.Errorf("%w: result", ErrInvalid)
	}
	for _, ch := range r.Changes {
		if ch.Outcome != "changed" {
			continue
		}
		if err := restoreFindingStatus(ctx, run.Tx, ch.ID, ch.From, ch.To); err != nil {
			return err
		}
	}
	return nil
}

// PlanFindingsInput is plan_tax_findings' input.
type PlanFindingsInput struct {
	IDs    []string `json:"ids" jsonschema:"finding ids from list_tax_findings (1..200)"`
	Status string   `json:"status" jsonschema:"dismissed or open"`
}

// newPlanFindings builds plan_tax_findings.
func newPlanFindings(s *Service, planner agenttools.Planner) (agenttools.Tool, error) {
	return agenttools.NewPlanning(ToolPlanFindings,
		"Plans dismissing (or re-opening) tax findings, e.g. every finding of a rule that does not apply to the "+
			"household (list_tax_findings with group_by_rule gives the ids). Returns a plan with a preview; nothing "+
			"changes until it is applied.",
		ActionFindingStatus, planner,
		func(ctx context.Context, sc scope.Scope, in PlanFindingsInput) (any, string, error) {
			if in.Status != string(FindingOpen) && in.Status != string(FindingDismissed) {
				return nil, "", fmt.Errorf("%w: status must be dismissed or open", ErrInvalid)
			}
			if len(in.IDs) == 0 || len(in.IDs) > maxFindingIDs {
				return nil, "", fmt.Errorf("%w: 1..%d finding ids", ErrInvalid, maxFindingIDs)
			}
			ids := make([]uuid.UUID, 0, len(in.IDs))
			for _, raw := range in.IDs {
				id, err := uuid.Parse(raw)
				if err != nil {
					return nil, "", fmt.Errorf("%w: finding id", ErrInvalid)
				}
				ids = append(ids, id)
			}
			rules := map[string]int{}
			if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
				var err error
				rules, err = countFindingRules(ctx, tx, ids)
				return err
			}); err != nil {
				return nil, "", err
			}
			if len(rules) == 0 {
				return nil, "", fmt.Errorf("%w: none of the findings is visible", ErrNotFound)
			}
			verb := "Dismiss"
			if in.Status == string(FindingOpen) {
				verb = "Re-open"
			}
			names := make([]string, 0, len(rules))
			for r, n := range rules {
				names = append(names, fmt.Sprintf("%s ×%d", r, n))
			}
			slices.Sort(names)
			return FindingStatusParams{IDs: ids, Status: in.Status},
				fmt.Sprintf("%s %d tax findings (%v)", verb, len(ids), names), nil
		})
}
