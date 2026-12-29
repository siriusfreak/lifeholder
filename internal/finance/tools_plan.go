package finance

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Read-write MCP (§9.67): the bulk edit of bookings as a plan the person applies. The plan resolves
// a filter to explicit ids (at most maxBulk), its preview is the run's per-booking outcome, and the
// run's id is the proposal's, so the revert is the bulk undo of that run (§9.57). A set_category is the
// correction scope «only this booking» (§9.66) per booking: nothing is learned and the «never guess»
// list is left alone, so the plan never widens a correction the person did not choose.

// ActionBulkEdit is the kind of the bulk edit action.
const ActionBulkEdit = "finance.bulk_edit"

// ToolPlanTransactionsEdit plans it.
const ToolPlanTransactionsEdit = "plan_transactions_edit"

// BulkEditParams are the action's parameters.
type BulkEditParams struct {
	IDs []uuid.UUID `json:"ids"`
	Op  BulkOp      `json:"op"`
}

// BulkEditActionResult is what the run did; Revert reads the run id.
type BulkEditActionResult struct {
	RunID     uuid.UUID     `json:"run_id"`
	Matched   int           `json:"matched"`
	Changed   int           `json:"changed"`
	Unchanged int           `json:"unchanged"`
	Locked    int           `json:"locked"`
	Split     int           `json:"split"`
	Forbidden int           `json:"forbidden"`
	Changes   []BulkOutcome `json:"changes"`
}

// BulkEditAction runs a bulk edit in the proposal owner's scope and transaction: the same checks as
// the page (locked, split and the other member's private bookings are counted and skipped).
type BulkEditAction struct{ svc *Service }

var (
	_ actions.Action        = BulkEditAction{}
	_ actions.DryRunner     = BulkEditAction{}
	_ actions.MCPApplicable = BulkEditAction{}
	_ actions.EmptyRefuser  = BulkEditAction{}
)

// Kind implements actions.Action.
func (BulkEditAction) Kind() string { return ActionBulkEdit }

// Diff implements actions.Differ: one row per changed booking, named after the op's field.
func (BulkEditAction) Diff(params, preview json.RawMessage) ([]actions.DiffRow, error) {
	var p BulkEditParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	field := "category"
	if p.Op.Kind != BulkSetCategory {
		field = "tax_tag"
	}
	rows := actions.GenericDiff(actions.DiffSpec{Entity: SubjectTransaction, Field: field}, preview)
	for i := range rows {
		rows[i].Reason = string(p.Op.Kind)
	}
	return rows, nil
}

// DryRunSafe implements actions.DryRunner: database rows and events only.
func (BulkEditAction) DryRunSafe() {}

// MCPApplicable implements actions.MCPApplicable.
func (BulkEditAction) MCPApplicable() {}

// RefuseEmpty implements actions.EmptyRefuser: a plan whose bookings all have the value already
// is refused instead of becoming an empty card.
func (BulkEditAction) RefuseEmpty() {}

// ParamsSchema implements actions.Action.
func (BulkEditAction) ParamsSchema() json.RawMessage {
	keys := make([]string, len(Categories))
	for i, cat := range Categories {
		keys[i] = cat.Key
	}
	tags := make([]string, len(AllTaxTags))
	for i, t := range AllTaxTags {
		tags[i] = string(t)
	}
	k, _ := json.Marshal(keys)
	t, _ := json.Marshal(tags)
	return json.RawMessage(fmt.Sprintf(`{"type":"object","required":["ids","op"],"additionalProperties":false,
		"properties":{"ids":{"type":"array","minItems":1,"maxItems":%d,"items":{"type":"string","format":"uuid"}},
		"op":{"type":"object","required":["kind"],"additionalProperties":false,"properties":{
			"kind":{"type":"string","enum":["set_category","set_tax_tag","remove_tax_tag"]},
			"category":{"type":"string","enum":%s},"tax_tag":{"type":"string","enum":%s}}}}}`, maxBulk, k, t))
}

// Execute implements actions.Action. The run id is the proposal's, so a retried job finds the run
// recorded (finance_bulk_runs) only after a commit, when the proposal is executed already.
func (a BulkEditAction) Execute(ctx context.Context, run actions.Run) (json.RawMessage, error) {
	var p BulkEditParams
	if err := json.Unmarshal(run.Params, &p); err != nil {
		return nil, fmt.Errorf("%w: params", ErrInvalid)
	}
	if err := p.Op.validate(); err != nil {
		return nil, err
	}
	ids := slices.Compact(slices.SortedFunc(slices.Values(p.IDs), func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) }))
	if len(ids) == 0 || len(ids) > maxBulk {
		return nil, fmt.Errorf("%w: 1..%d bookings", ErrInvalid, maxBulk)
	}
	opJSON, err := json.Marshal(p.Op)
	if err != nil {
		return nil, err
	}
	runID := run.ProposalID
	res, err := a.svc.bulkEditTx(ctx, run.Tx, run.Scope, ids, BulkInput{IDs: ids, Op: p.Op, RunID: &runID}, opJSON)
	if err != nil {
		return nil, err
	}
	changes := res.Outcomes
	if changes == nil {
		changes = []BulkOutcome{}
	}
	return json.Marshal(BulkEditActionResult{RunID: res.RunID, Matched: res.Matched, Changed: res.Changed, Unchanged: res.Unchanged,
		Locked: res.Locked, Split: res.Split, Forbidden: res.Forbidden, Changes: changes})
}

// Revert implements actions.Action: the bulk undo of the run (a booking changed again since, or
// locked now, stays as it is).
func (a BulkEditAction) Revert(ctx context.Context, run actions.Run, result json.RawMessage) error {
	var r BulkEditActionResult
	if err := json.Unmarshal(result, &r); err != nil {
		return fmt.Errorf("%w: result", ErrInvalid)
	}
	res, err := a.svc.undoBulkTx(ctx, run.Tx, run.Scope, r.RunID, func(fn func() error) error { return run.AsAuthor(ctx, fn) })
	if err != nil {
		return err
	}
	for _, o := range res.Outcomes {
		ref := "transaction:" + o.ID.String()
		switch o.Outcome {
		case "locked":
			run.Skip(ref, actions.SkipLocked)
		case "forbidden":
			run.Skip(ref, actions.SkipChangedSince)
		case "missing":
			run.Skip(ref, actions.SkipDeleted)
		}
	}
	run.Reverted(res.Changed)
	return nil
}

// PlanFilter selects bookings for plan_transactions_edit instead of ids.
type PlanFilter struct {
	From         string `json:"from,omitempty" jsonschema:"booking date from (YYYY-MM-DD)"`
	To           string `json:"to,omitempty" jsonschema:"booking date to (YYYY-MM-DD)"`
	AccountID    string `json:"account_id,omitempty"`
	Category     string `json:"category,omitempty" jsonschema:"current category key (from list_categories)"`
	TaxTag       string `json:"tax_tag,omitempty" jsonschema:"current tax tag (from list_categories), or none"`
	Direction    string `json:"direction,omitempty" jsonschema:"out or in"`
	Counterparty string `json:"counterparty,omitempty" jsonschema:"counterparty name contains"`
	Query        string `json:"query,omitempty" jsonschema:"text search over the booking"`
	// Uncategorized narrows to the bookings waiting for a category.
	Uncategorized bool `json:"uncategorized,omitempty" jsonschema:"only the bookings waiting for a category (the app's «No category» («Без категории») queue, as query_transactions uncategorized lists them)"`
}

// PlanTransactionsEditInput is plan_transactions_edit's input.
type PlanTransactionsEditInput struct {
	IDs      []string    `json:"ids,omitempty" jsonschema:"booking ids (or transaction:<id> refs), at most 500; or give filter"`
	Filter   *PlanFilter `json:"filter,omitempty" jsonschema:"select the bookings by filter instead of ids (at most 500 may match)"`
	Op       string      `json:"op" jsonschema:"set_category, set_tax_tag or remove_tax_tag"`
	Category string      `json:"category,omitempty" jsonschema:"category key from list_categories (e.g. groceries, housing.rent), for set_category"`
	TaxTag   string      `json:"tax_tag,omitempty" jsonschema:"tax tag from list_categories, for set_tax_tag"`
}

func (f PlanFilter) view() (ViewFilter, error) {
	v := ViewFilter{Scope: ListAll, Category: f.Category, TaxTag: f.TaxTag, Direction: f.Direction,
		Counterparty: strings.TrimSpace(f.Counterparty), Query: strings.TrimSpace(f.Query), Uncategorized: f.Uncategorized}
	for _, d := range []struct {
		s   string
		dst **time.Time
	}{{f.From, &v.From}, {f.To, &v.To}} {
		if d.s == "" {
			continue
		}
		t, err := time.Parse(time.DateOnly, d.s)
		if err != nil {
			return ViewFilter{}, fmt.Errorf("%w: dates are YYYY-MM-DD", ErrInvalid)
		}
		*d.dst = &t
	}
	if f.AccountID != "" {
		id, err := uuid.Parse(f.AccountID)
		if err != nil {
			return ViewFilter{}, fmt.Errorf("%w: account_id", ErrInvalid)
		}
		v.AccountID = &id
	}
	return v, v.validate()
}

// NewPlanTransactionsEdit builds plan_transactions_edit.
func NewPlanTransactionsEdit(s *Service, planner agenttools.Planner) (agenttools.Tool, error) {
	return agenttools.NewPlanning(ToolPlanTransactionsEdit,
		"Plans setting a category, or setting or removing the tax tag, on bookings chosen by ids or by a filter (up to "+
			"500). Locked, split and the spouse's private bookings are skipped and counted. Returns a plan whose preview "+
			"lists each booking's outcome; nothing changes until it is applied. Undo with revert_change. Category keys "+
			"and tax tags: list_categories; filter uncategorized targets the bookings waiting for a category (narrow it with "+
			"counterparty, query, dates or account_id). A category set here is the person's for these bookings only: nothing is "+
			"learned for the merchant (no rule, no merchant knowledge, the «never guess» list unchanged) and the old "+
			"category's tax tag is not carried; categorising a merchant from now on is done in the app («Apply to…», «Применить к…»).",
		ActionBulkEdit, planner,
		func(ctx context.Context, sc scope.Scope, in PlanTransactionsEditInput) (any, string, error) {
			op := BulkOp{Kind: BulkOpKind(in.Op), Category: in.Category, TaxTag: TaxTag(in.TaxTag)}
			if err := op.validate(); err != nil {
				return nil, "", err
			}
			var ids []uuid.UUID
			for _, raw := range in.IDs {
				id, err := uuid.Parse(strings.TrimPrefix(strings.TrimSpace(raw), SubjectTransaction+":"))
				if err != nil {
					return nil, "", fmt.Errorf("%w: booking id", ErrInvalid)
				}
				ids = append(ids, id)
			}
			switch {
			case len(ids) > 0 && in.Filter != nil:
				return nil, "", fmt.Errorf("%w: give ids or a filter, not both", ErrInvalid)
			case len(ids) == 0 && in.Filter == nil:
				return nil, "", fmt.Errorf("%w: give ids or a filter", ErrInvalid)
			case len(ids) > maxBulk:
				return nil, "", fmt.Errorf("%w: at most %d bookings at once", ErrInvalid, maxBulk)
			case in.Filter != nil:
				v, err := in.Filter.view()
				if err != nil {
					return nil, "", err
				}
				if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
					ids, err = viewIDs(ctx, tx, v, maxBulk)
					return err
				}); err != nil {
					return nil, "", err
				}
				if len(ids) > maxBulk {
					return nil, "", fmt.Errorf("%w: more than %d bookings match: narrow the filter", ErrInvalid, maxBulk)
				}
				if len(ids) == 0 {
					return nil, "", fmt.Errorf("%w: no booking matches the filter", ErrNotFound)
				}
			}
			ids = slices.Compact(slices.SortedFunc(slices.Values(ids), func(a, b uuid.UUID) int { return slices.Compare(a[:], b[:]) }))
			var what string
			switch op.Kind {
			case BulkSetCategory:
				what = "set category " + op.Category
			case BulkSetTaxTag:
				what = "set tax tag " + string(op.TaxTag)
			default:
				what = "remove the tax tag"
			}
			return BulkEditParams{IDs: ids, Op: op}, fmt.Sprintf("Bookings (%d): %s", len(ids), what), nil
		})
}

// newWriteTools are the module's diagnostics (every token) and corrections (with a planner).
func (m *Module) newWriteTools(planner agenttools.Planner) ([]agenttools.Tool, error) {
	out, err := m.newDiagTools()
	if err != nil {
		return nil, err
	}
	if planner != nil {
		edit, err := NewPlanTransactionsEdit(m.svc, planner)
		if err != nil {
			return nil, err
		}
		receipts, err := NewPlanReceiptResolution(m.rcpt, planner)
		if err != nil {
			return nil, err
		}
		out = append(out, edit, receipts)
	}
	return out, nil
}
