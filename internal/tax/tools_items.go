package tax

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Suggested tax items over MCP (ARCHITECTURE.md §9.82, the §9.67 plan/apply pattern): a rule's
// suggestion — the work share of a Rechtsschutz policy (R036), the Kontoführungspauschale (R062), a
// subscription marked for Werbungskosten (R014), a trips or medical register item — counts only
// once a person confirms it. tax_summary lists the pending ones per person (with the Werbungskosten
// they would add); plan_tax_items plans accepting or declining them by id. The action runs in the
// proposal owner's scope with the page's use case (UpdateItem: the item's purchase line follows),
// so RLS shows their own and the household's items, never the spouse's private ones.

// ActionItemDecide is the kind of the item decision action.
const ActionItemDecide = "tax.item_decide"

// ToolPlanItems plans it.
const ToolPlanItems = "plan_tax_items"

// maxItemIDs bounds one plan.
const maxItemIDs = 100

// itemDecisions maps the tool's verbs to item statuses.
var itemDecisions = map[string]ItemStatus{"accept": ItemConfirmed, "decline": ItemRejected, "undecided": ItemSuggested}

// ItemDecision is one item's decision in the action's params.
type ItemDecision struct {
	ID       uuid.UUID `json:"id"`
	Decision string    `json:"decision"`
}

// ItemDecideParams are the action's parameters.
type ItemDecideParams struct {
	Year  int            `json:"year"`
	Items []ItemDecision `json:"items"`
}

// ItemDecideChange is one item's outcome.
type ItemDecideChange struct {
	ID          uuid.UUID `json:"id"`
	Rule        string    `json:"rule,omitempty"`
	Description string    `json:"description_text,omitempty"`
	Kz          string    `json:"kz,omitempty"`
	AmountEUR   string    `json:"deductible_eur,omitempty"`
	From        string    `json:"from,omitempty"`
	To          string    `json:"to,omitempty"`
	Outcome     string    `json:"outcome"` // changed, unchanged, skipped, not_found
	Reason      string    `json:"reason,omitempty"`
}

// ItemDecideResult is what the action did; Revert reads it.
type ItemDecideResult struct {
	Year    int                `json:"year"`
	Changes []ItemDecideChange `json:"changes"`
	Changed int                `json:"changed"`
}

// ItemDecideAction confirms, rejects or re-opens tax items.
type ItemDecideAction struct{ s *Service }

// NewItemDecideAction builds the action.
func NewItemDecideAction(s *Service) ItemDecideAction { return ItemDecideAction{s: s} }

var (
	_ actions.Action        = ItemDecideAction{}
	_ actions.DryRunner     = ItemDecideAction{}
	_ actions.MCPApplicable = ItemDecideAction{}
)

// Kind implements actions.Action.
func (ItemDecideAction) Kind() string { return ActionItemDecide }

// DiffSpec implements actions.DiffSpecer.
func (ItemDecideAction) DiffSpec() actions.DiffSpec {
	return actions.DiffSpec{Entity: SubjectItem, Field: "status"}
}

// DryRunSafe implements actions.DryRunner: database rows and outbox events in the transaction.
func (ItemDecideAction) DryRunSafe() {}

// MCPApplicable implements actions.MCPApplicable.
func (ItemDecideAction) MCPApplicable() {}

// ParamsSchema implements actions.Action.
func (ItemDecideAction) ParamsSchema() json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"type":"object","required":["year","items"],"additionalProperties":false,
		"properties":{"year":{"type":"integer","minimum":2000,"maximum":2100},
		"items":{"type":"array","minItems":1,"maxItems":%d,"items":{"type":"object","required":["id","decision"],
		"additionalProperties":false,"properties":{"id":{"type":"string","format":"uuid"},
		"decision":{"type":"string","enum":["accept","decline","undecided"]}}}}}}`, maxItemIDs))
}

// itemSkipReason names why UpdateItem refused an item; ok is false for an error that must abort.
func itemSkipReason(err error) (string, bool) {
	switch {
	case errors.Is(err, ErrLineConfirmWorkUse):
		return skipConfirmWorkUse, true // a register line at 100 %: plan_tax_purchases with work_share
	case errors.Is(err, ErrForbidden):
		return skipForbidden, true
	case errors.Is(err, ErrInvalid):
		return skipInvalid, true
	}
	return "", false
}

// Execute implements actions.Action; idempotent (a second run finds every item at its target).
func (a ItemDecideAction) Execute(ctx context.Context, run actions.Run) (json.RawMessage, error) {
	var p ItemDecideParams
	if err := json.Unmarshal(run.Params, &p); err != nil {
		return nil, fmt.Errorf("%w: params", ErrInvalid)
	}
	y, err := findYear(ctx, run.Tx, p.Year, false)
	if err != nil && !isNotFound(err) {
		return nil, err
	}
	res := ItemDecideResult{Year: p.Year, Changes: []ItemDecideChange{}}
	seen := map[uuid.UUID]bool{}
	for _, d := range p.Items {
		to, ok := itemDecisions[d.Decision]
		if !ok {
			return nil, fmt.Errorf("%w: decision", ErrInvalid)
		}
		if seen[d.ID] {
			continue
		}
		seen[d.ID] = true
		ch := ItemDecideChange{ID: d.ID, Outcome: "not_found", To: string(to)}
		it, err := getItem(ctx, run.Tx, d.ID, false)
		switch {
		case isNotFound(err):
			res.Changes = append(res.Changes, ch)
			continue
		case err != nil:
			return nil, err
		case it.YearID != y.ID: // another year's item (or no such year): not this plan's
			res.Changes = append(res.Changes, ch)
			continue
		}
		ch.Rule, ch.Description, ch.Kz = itemRule(it), truncate(it.Description, 80), it.Kz
		ch.AmountEUR, ch.From = money(it.Deductible()), string(it.Status)
		ch.Outcome = "unchanged"
		if it.Status != to {
			if err := a.setStatus(ctx, run, d.ID, to); err != nil {
				reason, ok := itemSkipReason(err)
				if !ok {
					return nil, err
				}
				ch.Outcome, ch.Reason = "skipped", reason
			} else {
				ch.Outcome = "changed"
				res.Changed++
			}
		}
		res.Changes = append(res.Changes, ch)
	}
	if res.Changed > 0 { // the year's findings follow at once (§9.88)
		if err := queueEvaluation(ctx, a.s.jobs, run.Tx, run.Scope, y, 0, a.s.clock.Now(), true); err != nil {
			return nil, err
		}
	}
	return json.Marshal(res)
}

// setStatus is UpdateItem's status change in a savepoint: a refused item leaves the others going.
func (a ItemDecideAction) setStatus(ctx context.Context, run actions.Run, id uuid.UUID, to ItemStatus) error {
	sp, err := run.Tx.Begin(ctx)
	if err != nil {
		return err
	}
	if _, err := a.s.updateItemTx(ctx, sp, run.Scope, id, ItemPatch{Status: &to}); err != nil {
		_ = sp.Rollback(ctx)
		return err
	}
	return sp.Commit(ctx)
}

// Revert implements actions.Action: a changed item still at its target gets its status back (its
// purchase line follows); one decided again since is left alone.
func (a ItemDecideAction) Revert(ctx context.Context, run actions.Run, result json.RawMessage) error {
	var r ItemDecideResult
	if err := json.Unmarshal(result, &r); err != nil {
		return fmt.Errorf("%w: result", ErrInvalid)
	}
	var yearID uuid.UUID // the year of the restored items, evaluated at the end (§9.88)
	for _, ch := range r.Changes {
		if ch.Outcome != "changed" {
			continue
		}
		it, err := getItem(ctx, run.Tx, ch.ID, false)
		if isNotFound(err) {
			run.Skip(SubjectItem+":"+ch.ID.String(), actions.SkipDeleted)
			continue
		}
		if err != nil {
			return err
		}
		if string(it.Status) != ch.To {
			run.Skip(SubjectItem+":"+ch.ID.String(), actions.SkipChangedSince)
			continue
		}
		from := ItemStatus(ch.From)
		if !from.Valid() {
			return fmt.Errorf("%w: result", ErrInvalid)
		}
		if _, err := a.s.updateItemTx(ctx, run.Tx, run.Scope, ch.ID, ItemPatch{Status: &from}); err != nil {
			return err
		}
		yearID = it.YearID
	}
	if yearID == uuid.Nil {
		return nil
	}
	return a.s.queueEvaluateYearID(ctx, run.Tx, run.Scope, yearID)
}

// itemRule is the rule an item came from, qualified as everywhere outside the engine ("de:R036"),
// "manual" otherwise.
func itemRule(it Item) string {
	if r, ok := strings.CutPrefix(PublicOrigin(it.Origin), "rule:"); ok {
		return r
	}
	return it.Origin
}

// PlanItem is one item's decision in plan_tax_items.
type PlanItem struct {
	ID       string `json:"id" jsonschema:"item id from tax_summary (pending_items) or the tax page"`
	Decision string `json:"decision" jsonschema:"accept (counts in the return), decline (does not count) or undecided (back to suggested)"`
}

// PlanItemsInput is plan_tax_items' input.
type PlanItemsInput struct {
	Year  int        `json:"year" jsonschema:"tax year, e.g. 2025"`
	Items []PlanItem `json:"items" jsonschema:"decisions on single items (1..100)"`
}

// newPlanItems builds plan_tax_items.
func newPlanItems(s *Service, planner agenttools.Planner) (agenttools.Tool, error) {
	return agenttools.NewPlanning(ToolPlanItems,
		"Plans accepting or declining suggested tax items: a rule's suggestion counts only once accepted — e.g. the "+
			"work share of a Rechtsschutz policy (R036), the Kontoführungspauschale (R062) or a subscription marked "+
			"for Werbungskosten (R014), all in Anlage N Kz 380. tax_summary lists each person's pending items with "+
			"their ids and what they would add; purchase register lines are decided with plan_tax_purchases. Returns "+
			"a plan with a preview; nothing changes until it is applied.",
		ActionItemDecide, planner,
		func(ctx context.Context, sc scope.Scope, in PlanItemsInput) (any, string, error) {
			return planItems(ctx, s, sc, in)
		})
}

func planItems(ctx context.Context, s *Service, sc scope.Scope, in PlanItemsInput) (any, string, error) {
	if in.Year < 2000 || in.Year > 2100 {
		return nil, "", fmt.Errorf("%w: year", ErrInvalid)
	}
	if len(in.Items) == 0 || len(in.Items) > maxItemIDs {
		return nil, "", fmt.Errorf("%w: 1..%d items", ErrInvalid, maxItemIDs)
	}
	params := ItemDecideParams{Year: in.Year}
	ids := make([]uuid.UUID, 0, len(in.Items))
	verbs := map[string]int{}
	seen := map[uuid.UUID]bool{}
	for _, x := range in.Items {
		id, err := uuid.Parse(x.ID)
		if err != nil {
			return nil, "", fmt.Errorf("%w: item id", ErrInvalid)
		}
		if seen[id] { // the action would keep the first decision only: say so instead
			return nil, "", fmt.Errorf("%w: item %s listed twice", ErrInvalid, id)
		}
		seen[id] = true
		if _, ok := itemDecisions[x.Decision]; !ok {
			return nil, "", fmt.Errorf("%w: decision must be accept, decline or undecided", ErrInvalid)
		}
		params.Items = append(params.Items, ItemDecision{ID: id, Decision: x.Decision})
		ids = append(ids, id)
		verbs[x.Decision]++
	}
	rules := map[string]int{}
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		origins, err := countItemOrigins(ctx, tx, ids, in.Year)
		if err != nil {
			return err
		}
		for o, n := range origins {
			rules[itemRule(Item{Origin: o})] += n
		}
		return nil
	}); err != nil {
		return nil, "", err
	}
	if len(rules) == 0 {
		return nil, "", fmt.Errorf("%w: none of the items is visible in %d", ErrNotFound, in.Year)
	}
	var parts, names []string
	for _, v := range []string{"accept", "decline", "undecided"} {
		if verbs[v] > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", v, verbs[v]))
		}
	}
	for r, n := range rules {
		names = append(names, fmt.Sprintf("%s ×%d", r, n))
	}
	slices.Sort(names)
	return params, fmt.Sprintf("Tax items %d: %s (%s)", in.Year, strings.Join(parts, ", "), strings.Join(names, ", ")), nil
}
