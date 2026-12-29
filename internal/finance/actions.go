package finance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/actions"
)

// ActionSetCategory is the kind of the set-category action rules and the agent propose (§9.3).
const ActionSetCategory = "finance.set_category"

// SetCategoryAction categorises one transaction once its proposal is approved. It runs in the
// proposal owner's scope and transaction, so the same visibility rules as a correction by hand
// apply (owner, or either member for a shared transaction).
type SetCategoryAction struct{ svc *Service }

var _ actions.Action = SetCategoryAction{}

// SetCategoryParams are the action's parameters.
type SetCategoryParams struct {
	TransactionID uuid.UUID `json:"transaction_id"`
	Category      string    `json:"category"`
	TaxTag        string    `json:"tax_tag,omitempty"`
}

// Kind implements actions.Action.
func (SetCategoryAction) Kind() string { return ActionSetCategory }

// DiffSpec implements actions.DiffSpecer: a proposal of one booking's category.
func (SetCategoryAction) DiffSpec() actions.DiffSpec {
	return actions.DiffSpec{Entity: SubjectTransaction}
}

// ParamsSchema implements actions.Action.
func (SetCategoryAction) ParamsSchema() json.RawMessage {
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
	return json.RawMessage(`{"type":"object","required":["transaction_id","category"],"additionalProperties":false,` +
		`"properties":{"transaction_id":{"type":"string","format":"uuid"},"category":{"type":"string","enum":` + string(k) +
		`},"tax_tag":{"type":"string","enum":` + string(t) + `}}}`)
}

type setCategoryResult struct {
	TransactionID uuid.UUID        `json:"transaction_id"`
	Previous      previousCategory `json:"previous"`
}

// Execute implements actions.Action; idempotent by proposal id (one change row per proposal).
func (a SetCategoryAction) Execute(ctx context.Context, run actions.Run) (json.RawMessage, error) {
	var p SetCategoryParams
	if err := json.Unmarshal(run.Params, &p); err != nil {
		return nil, fmt.Errorf("%w: params", ErrInvalid)
	}
	ch := CategoryChange{Category: p.Category, ProposalID: run.ProposalID, Origin: "action:" + run.ProposalID.String()}
	if p.TaxTag != "" {
		tag := TaxTag(p.TaxTag)
		ch.TaxTag = &tag
	}
	if err := validateChange(ch); err != nil {
		return nil, err
	}
	res, err := a.svc.setCategory(ctx, run.Tx, run.Scope, p.TransactionID, ch)
	if err != nil {
		return nil, err
	}
	if !res.Changed {
		// Executed before (a retried job): return the stored previous state.
		var prev previousCategory
		err := run.Tx.QueryRow(ctx, `SELECT COALESCE(previous_category, ''), COALESCE(previous_source, ''),
			COALESCE(previous_tax_tag, ''), previous_review FROM finance_category_changes WHERE proposal_id = $1`, run.ProposalID).
			Scan(&prev.Category, &prev.Source, &prev.TaxTag, &prev.Review)
		if err != nil {
			return nil, err
		}
		res.Previous = prev
	}
	return json.Marshal(setCategoryResult{TransactionID: p.TransactionID, Previous: res.Previous})
}

// Revert implements actions.Action: the transaction gets its previous category state back.
func (a SetCategoryAction) Revert(ctx context.Context, run actions.Run, result json.RawMessage) error {
	var r setCategoryResult
	if err := json.Unmarshal(result, &r); err != nil {
		return fmt.Errorf("%w: result", ErrInvalid)
	}
	// Undoing is a person's change: a booking locked by a reconciliation since stays (§9.56).
	if err := ensureUnlocked(ctx, run.Tx, r.TransactionID); err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	tag := r.Previous.TaxTag
	if r.Previous.Source == string(SourceSplit) {
		// The correction replaced the split (its parts are gone): the category stays one set by hand.
		r.Previous.Source = string(SourceUser)
	}
	// The state before the action had no split made after it: a split since then goes, so its parts
	// never outlive the category they explain (§9.47).
	if err := dropSplitOnCategory(ctx, run.Tx, r.TransactionID); err != nil {
		return err
	}
	_, err := run.Tx.Exec(ctx, `UPDATE transactions SET category_key = $2, category_source = $3,
		category_confidence = CASE WHEN $2::text IS NULL THEN NULL ELSE category_confidence END,
		needs_review = $4, tax_tag = $5, tax_tag_manual = false WHERE id = $1`,
		r.TransactionID, nullable(r.Previous.Category), nullable(r.Previous.Source), r.Previous.Review, nullable(tag))
	return err
}
