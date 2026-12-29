package finance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Read-write MCP (§9.67): the receipt decisions of the receipts page (match by hand, paid
// otherwise, unlink) as a plan the person applies. Only the person's own receipts qualify
// (ownPayable), as on the page; the revert restores the stored verdict and links from before and
// tells tax and subscriptions (finance.receipt_matched). The merchant aliases a manual match teaches
// stay (the matcher only gets better at that merchant); reverting the unlink of a manual match
// teaches the aliases the unlink forgot again. A match or «paid otherwise» queues a matcher run in
// the same transaction, which closes the invoice's «pay by» to-do as the page's decision does.

// ActionReceiptResolve is the kind of the receipt decision action.
const ActionReceiptResolve = "finance.receipt_resolve"

// ToolPlanReceiptResolution plans it.
const ToolPlanReceiptResolution = "plan_receipt_resolution"

const maxPlanReceipts = 20

// Receipt decisions.
const (
	ResolveMatch     = "match"
	ResolvePaidOther = "paid_other"
	ResolveUnlink    = "unlink"
)

// ReceiptResolveItem is one decision.
type ReceiptResolveItem struct {
	ReceiptID uuid.UUID   `json:"receipt_id"`
	Action    string      `json:"action"`
	TxIDs     []uuid.UUID `json:"tx_ids,omitempty"`
	Method    string      `json:"method,omitempty"`
}

// ReceiptResolveParams are the action's parameters.
type ReceiptResolveParams struct {
	Items []ReceiptResolveItem `json:"items"`
}

// receiptState is a receipt's verdict and links as stored (nil Row: no verdict yet).
type receiptState struct {
	Had        bool             `json:"had"`
	Status     string           `json:"status,omitempty"`
	Manual     bool             `json:"manual,omitempty"`
	PaidMethod string           `json:"paid_method,omitempty"`
	Reason     string           `json:"reason,omitempty"`
	Confidence *float64         `json:"confidence,omitempty"`
	Candidates []matchCandidate `json:"candidates,omitempty"`
	DueOn      string           `json:"due_on,omitempty"`
	Links      []receiptLink    `json:"links,omitempty"`
}

type receiptLink struct {
	TxID       uuid.UUID `json:"tx_id"`
	Role       string    `json:"role"`
	Confidence float64   `json:"confidence"`
	Visibility string    `json:"visibility"`
}

// ReceiptResolveChange is one receipt's change; Revert reads it.
type ReceiptResolveChange struct {
	ReceiptID uuid.UUID    `json:"receipt_id"`
	Action    string       `json:"action"`
	Before    receiptState `json:"before"`
	After     receiptState `json:"after"`
}

// ReceiptResolveResult is the action's result.
type ReceiptResolveResult struct {
	Changes []ReceiptResolveChange `json:"changes"`
}

func readReceiptState(ctx context.Context, tx pgx.Tx, id uuid.UUID) (receiptState, error) {
	rows, err := loadMatchRows(ctx, tx, true, []uuid.UUID{id})
	if err != nil {
		return receiptState{}, err
	}
	m, had := rows[id]
	st := receiptState{Had: had}
	if had {
		st.Status, st.Manual, st.PaidMethod, st.Reason, st.Confidence, st.Candidates =
			m.Status, m.Manual, string(m.PaidMethod), m.Reason, m.Confidence, m.Candidates
		if m.DueOn != nil {
			st.DueOn = m.DueOn.Format(time.DateOnly)
		}
	}
	links, err := loadLinks(ctx, tx, true, []uuid.UUID{id}, nil)
	if err != nil {
		return receiptState{}, err
	}
	for _, l := range links {
		st.Links = append(st.Links, receiptLink{TxID: l.To, Role: l.Role, Confidence: l.Confidence, Visibility: string(l.Visibility)})
	}
	slices.SortFunc(st.Links, func(a, b receiptLink) int {
		return strings.Compare(a.Role+a.TxID.String(), b.Role+b.TxID.String())
	})
	return st, nil
}

func (st receiptState) same(o receiptState) bool {
	if st.Had != o.Had || st.Status != o.Status || st.Manual != o.Manual || st.PaidMethod != o.PaidMethod || len(st.Links) != len(o.Links) {
		return false
	}
	for i := range st.Links {
		if st.Links[i].TxID != o.Links[i].TxID || st.Links[i].Role != o.Links[i].Role {
			return false
		}
	}
	return true
}

// ReceiptResolveAction runs receipt decisions in the proposal owner's scope and transaction.
type ReceiptResolveAction struct{ r *ReceiptService }

var (
	_ actions.Action        = ReceiptResolveAction{}
	_ actions.DryRunner     = ReceiptResolveAction{}
	_ actions.MCPApplicable = ReceiptResolveAction{}
)

// Kind implements actions.Action.
func (ReceiptResolveAction) Kind() string { return ActionReceiptResolve }

// DiffSpec implements actions.DiffSpecer.
func (ReceiptResolveAction) DiffSpec() actions.DiffSpec { return actions.DiffSpec{Entity: "receipt"} }

// DryRunSafe implements actions.DryRunner: database rows, events and a matcher job only (the
// receipt itself is read through the mail and documents readers, which only read).
func (ReceiptResolveAction) DryRunSafe() {}

// MCPApplicable implements actions.MCPApplicable.
func (ReceiptResolveAction) MCPApplicable() {}

// ParamsSchema implements actions.Action.
func (ReceiptResolveAction) ParamsSchema() json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"type":"object","required":["items"],"additionalProperties":false,
		"properties":{"items":{"type":"array","minItems":1,"maxItems":%d,"items":{"type":"object",
		"required":["receipt_id","action"],"additionalProperties":false,"properties":{
		"receipt_id":{"type":"string","format":"uuid"},"action":{"type":"string","enum":["match","paid_other","unlink"]},
		"tx_ids":{"type":"array","maxItems":5,"items":{"type":"string","format":"uuid"}},
		"method":{"type":"string","enum":["cash","card","other"]}}}}}}`, maxPlanReceipts))
}

func (it ReceiptResolveItem) check() error {
	switch it.Action {
	case ResolveMatch:
		if len(it.TxIDs) == 0 || len(it.TxIDs) > 5 {
			return fmt.Errorf("%w: match needs 1 to 5 tx_ids", ErrInvalid)
		}
	case ResolvePaidOther:
		if m := PaidMethod(it.Method); it.Method != "" && !m.Valid() {
			return fmt.Errorf("%w: method", ErrInvalid)
		}
	case ResolveUnlink:
	default:
		return fmt.Errorf("%w: action", ErrInvalid)
	}
	return nil
}

// Execute implements actions.Action; a second run finds each receipt at its target (match and paid
// otherwise replace the verdict; unlink of an unlinked receipt changes nothing).
func (a ReceiptResolveAction) Execute(ctx context.Context, run actions.Run) (json.RawMessage, error) {
	var p ReceiptResolveParams
	if err := json.Unmarshal(run.Params, &p); err != nil {
		return nil, fmt.Errorf("%w: params", ErrInvalid)
	}
	changes, err := a.r.resolveTx(ctx, run, p.Items)
	if err != nil {
		return nil, err
	}
	return json.Marshal(ReceiptResolveResult{Changes: changes})
}

// resolveTx makes receipt decisions in the plan's transaction (plan_receipt_resolution and
// finance_plan_links) and returns each receipt's change.
func (r *ReceiptService) resolveTx(ctx context.Context, run actions.Run, items []ReceiptResolveItem) ([]ReceiptResolveChange, error) {
	a := ReceiptResolveAction{r: r}
	res := ReceiptResolveResult{Changes: []ReceiptResolveChange{}}
	paid := false
	for _, it := range items {
		if err := it.check(); err != nil {
			return nil, err
		}
		paid = paid || it.Action == ResolveMatch || it.Action == ResolvePaidOther
		pay, err := a.r.ownPayable(ctx, run.Scope, it.ReceiptID)
		if err != nil {
			return nil, err
		}
		before, err := readReceiptState(ctx, run.Tx, it.ReceiptID)
		if err != nil {
			return nil, err
		}
		switch it.Action {
		case ResolveMatch:
			err = a.r.matchManuallyTx(ctx, run.Tx, run.Scope, pay, it.TxIDs)
		case ResolvePaidOther:
			method := PaidMethod(it.Method)
			if method == "" {
				method = PaidOther
			}
			err = a.r.markPaidOtherTx(ctx, run.Tx, run.Scope, pay, method)
		case ResolveUnlink:
			err = a.r.unlinkTx(ctx, run.Tx, run.Scope, pay)
		}
		if err != nil {
			return nil, err
		}
		after, err := readReceiptState(ctx, run.Tx, it.ReceiptID)
		if err != nil {
			return nil, err
		}
		res.Changes = append(res.Changes, ReceiptResolveChange{ReceiptID: it.ReceiptID, Action: it.Action, Before: before, After: after})
	}
	// The page closes a paid invoice's «pay by» to-do after its decision commits
	// (closeInvoiceTasks, through the tasks module's own transaction); here the matcher run queued
	// with the decision does it once the proposal's transaction commits.
	if paid {
		if _, err := a.r.jobs.InsertTx(ctx, run.Tx, MatchReceiptsArgs{ScopedArgs: jobs.Scoped(run.Scope)}, nil); err != nil {
			return nil, err
		}
	}
	return res.Changes, nil
}

// Revert implements actions.Action: a receipt whose verdict and links are still the action's gets
// the stored ones from before back (none: back to automatic matching); one decided again since is
// left alone.
func (a ReceiptResolveAction) Revert(ctx context.Context, run actions.Run, result json.RawMessage) error {
	var r ReceiptResolveResult
	if err := json.Unmarshal(result, &r); err != nil {
		return fmt.Errorf("%w: result", ErrInvalid)
	}
	return a.r.revertResolveTx(ctx, run, r.Changes)
}

// revertResolveTx gives each receipt of changes still as the decision left it its stored verdict
// and links from before.
func (r *ReceiptService) revertResolveTx(ctx context.Context, run actions.Run, changes []ReceiptResolveChange) error {
	a := ReceiptResolveAction{r: r}
	if err := lockMatching(ctx, run.Tx, run.Scope.UserID); err != nil {
		return err
	}
	for _, ch := range slices.Backward(changes) {
		now, err := readReceiptState(ctx, run.Tx, ch.ReceiptID)
		if err != nil {
			return err
		}
		if !now.same(ch.After) {
			run.Skip("receipt:"+ch.ReceiptID.String(), actions.SkipChangedSince)
			continue
		}
		pay, err := a.r.ownPayable(ctx, run.Scope, ch.ReceiptID)
		if errors.Is(err, ErrNotFound) || errors.Is(err, ErrForbidden) {
			run.Skip("receipt:"+ch.ReceiptID.String(), actions.SkipDeleted)
			continue
		}
		if err != nil {
			return err
		}
		if !ch.Before.Had {
			// Back to automatic matching, as an unlink of a «paid otherwise» does.
			if err := deleteMatch(ctx, run.Tx, ch.ReceiptID); err != nil {
				return err
			}
			if _, err := a.r.jobs.InsertTx(ctx, run.Tx, MatchReceiptsArgs{ScopedArgs: jobs.Scoped(run.Scope)}, nil); err != nil {
				return err
			}
			if err := a.r.publish(ctx, run.Tx, run.Scope, pay.Source, pay.ID, pay.Visibility, ReceiptUnmatched); err != nil {
				return err
			}
			continue
		}
		b := ch.Before
		row := matchRow{ExtractionID: pay.ID, Source: pay.Source, Kind: pay.Kind, Visibility: pay.Visibility, Status: b.Status,
			Manual: b.Manual, PaidMethod: PaidMethod(b.PaidMethod), Reason: b.Reason, Confidence: b.Confidence, Candidates: b.Candidates}
		if b.DueOn != "" {
			if d, err := time.Parse(time.DateOnly, b.DueOn); err == nil {
				row.DueOn = &d
			}
		}
		if err := upsertMatchRow(ctx, run.Tx, run.Scope, row, a.r.clock.Now()); err != nil {
			return err
		}
		links := make([]matchLink, len(b.Links))
		for i, l := range b.Links {
			links[i] = matchLink{TxID: l.TxID, Role: l.Role, Confidence: l.Confidence, Visibility: scope.Visibility(l.Visibility)}
		}
		if err := replaceLinks(ctx, run.Tx, run.Scope, fromKind(pay.Source), pay.ID, links); err != nil {
			return err
		}
		// Unlinking a manual match forgot the aliases it taught: the restored match teaches them again.
		if ch.Action == ResolveUnlink && b.Status == ReceiptMatched && b.Manual {
			ids := make([]uuid.UUID, len(b.Links))
			for i, l := range b.Links {
				ids[i] = l.TxID
			}
			refs, err := txRefs(ctx, run.Tx, ids)
			if err != nil {
				return err
			}
			var picked []matchTx
			for _, id := range ids {
				if ref, ok := refs[id]; ok {
					picked = append(picked, matchTx{ID: id, Name: ref.Name})
				}
			}
			if err := learnAliases(ctx, run.Tx, run.Scope, pay.Merchant, pay.Total, picked); err != nil {
				return err
			}
		}
		if err := a.r.publish(ctx, run.Tx, run.Scope, pay.Source, pay.ID, pay.Visibility, b.Status); err != nil {
			return err
		}
	}
	return nil
}

// PlanReceiptItem is one entry of plan_receipt_resolution.
type PlanReceiptItem struct {
	ReceiptID string   `json:"receipt_id" jsonschema:"receipt id from finance_review or explain_receipt"`
	Action    string   `json:"action" jsonschema:"match (with tx_ids), paid_other (paid outside the connected accounts) or unlink"`
	TxIDs     []string `json:"tx_ids,omitempty" jsonschema:"the 1..5 bookings that paid it, for match"`
	Method    string   `json:"method,omitempty" jsonschema:"cash, card or other, for paid_other"`
}

// PlanReceiptInput is plan_receipt_resolution's input.
type PlanReceiptInput struct {
	Items []PlanReceiptItem `json:"items" jsonschema:"1..20 receipts"`
}

// NewPlanReceiptResolution builds plan_receipt_resolution.
func NewPlanReceiptResolution(r *ReceiptService, planner agenttools.Planner) (agenttools.Tool, error) {
	return agenttools.NewPlanning(ToolPlanReceiptResolution,
		"Plans decisions on the person's own receipts and invoices: match one to the bookings that paid it, mark it paid "+
			"outside the connected accounts, or unlink a wrong match (finance_review lists the open ones with candidates). "+
			"Returns a plan with a preview; nothing changes until it is applied.",
		ActionReceiptResolve, planner,
		func(ctx context.Context, sc scope.Scope, in PlanReceiptInput) (any, string, error) {
			if len(in.Items) == 0 || len(in.Items) > maxPlanReceipts {
				return nil, "", fmt.Errorf("%w: 1..%d receipts", ErrInvalid, maxPlanReceipts)
			}
			var p ReceiptResolveParams
			counts := map[string]int{}
			for _, raw := range in.Items {
				id, err := uuid.Parse(strings.TrimSpace(raw.ReceiptID))
				if err != nil {
					return nil, "", fmt.Errorf("%w: receipt id", ErrInvalid)
				}
				it := ReceiptResolveItem{ReceiptID: id, Action: raw.Action, Method: raw.Method}
				for _, t := range raw.TxIDs {
					txID, err := uuid.Parse(strings.TrimPrefix(strings.TrimSpace(t), SubjectTransaction+":"))
					if err != nil {
						return nil, "", fmt.Errorf("%w: booking id", ErrInvalid)
					}
					it.TxIDs = append(it.TxIDs, txID)
				}
				if err := it.check(); err != nil {
					return nil, "", err
				}
				if _, err := r.ownPayable(ctx, sc, id); err != nil {
					return nil, "", err
				}
				p.Items = append(p.Items, it)
				counts[it.Action]++
			}
			var parts []string
			for _, a := range []string{ResolveMatch, ResolvePaidOther, ResolveUnlink} {
				if counts[a] > 0 {
					parts = append(parts, fmt.Sprintf("%s %d", a, counts[a]))
				}
			}
			return p, "Receipts: " + strings.Join(parts, ", "), nil
		})
}
