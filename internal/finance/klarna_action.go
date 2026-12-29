package finance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
)

// ActionKlarnaSplit splits a Klarna lump debit into the orders it paid (klarna.go): a part per order
// with its category and the order's receipt linked to the debit. The receipt matching job plans it
// (origin rule, from the owner's mail); the person approves it in the app, it is never applied by
// itself. Item names (the shops) stay the owner's private split labels (§9.47), the receipts' links
// follow the usual rule (private unless receipt and booking are both shared, §9.18).
const ActionKlarnaSplit = "finance.klarna_split"

// klarnaEntity is a diff row's record for a part whose order gave no receipt: the owner's mail
// only, never household-visible.
const klarnaEntity = "klarna_payment"

// KlarnaSplitPart is one order of the plan.
type KlarnaSplitPart struct {
	Shop      string     `json:"shop"`
	Amount    string     `json:"amount"` // what the order cost, positive
	Category  string     `json:"category"`
	ReceiptID *uuid.UUID `json:"receipt_id,omitempty"`
	MailDay   string     `json:"mail_day,omitempty"`
	OrderRef  string     `json:"order_ref,omitempty"`
}

// KlarnaSplitParams are the action's parameters: the debit as it was planned and its orders.
type KlarnaSplitParams struct {
	TxID   uuid.UUID         `json:"tx_id"`
	Amount string            `json:"amount"`
	Parts  []KlarnaSplitPart `json:"parts"`
}

// KlarnaSplitResult is what the split did; Revert reads it.
type KlarnaSplitResult struct {
	TxID     uuid.UUID              `json:"tx_id"`
	Before   string                 `json:"before"`
	Parts    []KlarnaSplitPart      `json:"parts"`
	Receipts []ReceiptResolveChange `json:"receipts"`
}

// KlarnaSplitAction runs the split in the proposal owner's scope and transaction.
type KlarnaSplitAction struct {
	splits *SplitService
	rcpt   *ReceiptService
}

var (
	_ actions.Action      = KlarnaSplitAction{}
	_ actions.DryRunner   = KlarnaSplitAction{}
	_ actions.Differ      = KlarnaSplitAction{}
	_ actions.DiffSpecser = KlarnaSplitAction{}
)

// Kind implements actions.Action.
func (KlarnaSplitAction) Kind() string { return ActionKlarnaSplit }

// DryRunSafe implements actions.DryRunner: database rows, events and a matcher job only.
func (KlarnaSplitAction) DryRunSafe() {}

// DiffSpecs implements actions.DiffSpecser: the debit, the orders' receipts (mail) and the orders
// without one (private by nature).
func (KlarnaSplitAction) DiffSpecs() []actions.DiffSpec {
	return []actions.DiffSpec{{Entity: SubjectTransaction}, {Entity: klarnaEntity, Private: true}}
}

// ParamsSchema implements actions.Action.
func (KlarnaSplitAction) ParamsSchema() json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"type":"object","required":["tx_id","amount","parts"],"additionalProperties":false,
		"properties":{"tx_id":{"type":"string","format":"uuid"},"amount":{"type":"string","pattern":"^-?[0-9]+(\\.[0-9]{1,2})?$"},
		"parts":{"type":"array","minItems":%d,"maxItems":%d,"items":{"type":"object","required":["shop","amount","category"],
		"additionalProperties":false,"properties":{"shop":{"type":"string","maxLength":200},
		"amount":{"type":"string","pattern":"^[0-9]+(\\.[0-9]{1,2})?$"},"category":{"type":"string","maxLength":60},
		"receipt_id":{"type":"string","format":"uuid"},"mail_day":{"type":"string","maxLength":10},
		"order_ref":{"type":"string","maxLength":64}}}}}}`, minSplitParts, maxSplitParts))
}

// Diff implements actions.Differ: the debit's row (its category becomes a split of n parts) and a
// row per order on the order's receipt, which only the owner sees (the shop is mail, §9.11).
func (KlarnaSplitAction) Diff(params, preview json.RawMessage) ([]actions.DiffRow, error) {
	var p KlarnaSplitParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	before := ""
	if len(preview) > 0 {
		var r KlarnaSplitResult
		if err := json.Unmarshal(preview, &r); err == nil {
			before = r.Before
		}
	}
	rows := []actions.DiffRow{{Entity: SubjectTransaction, ID: p.TxID.String(), Field: "split", Before: before,
		After: fmt.Sprintf("%d parts", len(p.Parts)), Reason: "klarna"}}
	for _, part := range p.Parts {
		r := actions.DiffRow{Entity: klarnaEntity, Label: part.Shop, Field: "part", After: part.Category + " " + part.Amount,
			Reason: "klarna", Date: part.MailDay, Amount: part.Amount, Currency: "EUR"}
		if part.ReceiptID != nil {
			r.Entity, r.ID = "mail_extraction", part.ReceiptID.String()
		}
		rows = append(rows, r)
	}
	return rows, nil
}

// Execute implements actions.Action: links each order's receipt to the debit (a manual match that
// teaches no aliases: the debit's text names Klarna, not the shop) and stores the split, a part per
// order with the shop as its private item name. A debit that changed since the plan is refused.
func (a KlarnaSplitAction) Execute(ctx context.Context, run actions.Run) (json.RawMessage, error) {
	var p KlarnaSplitParams
	if err := json.Unmarshal(run.Params, &p); err != nil {
		return nil, fmt.Errorf("%w: params", ErrInvalid)
	}
	want, err := decimal.NewFromString(p.Amount)
	if err != nil {
		return nil, fmt.Errorf("%w: amount", ErrInvalid)
	}
	t, err := getTransaction(ctx, run.Tx, p.TxID)
	if err != nil {
		return nil, err
	}
	if !t.Amount.Equal(want) {
		return nil, fmt.Errorf("%w: the booking is %s now, the plan was made for %s", ErrInvalid, t.Amount.StringFixed(2), want.StringFixed(2))
	}
	if t.CategorySource == SourceSplit {
		return nil, fmt.Errorf("%w: the booking is split already", ErrInvalid)
	}
	res := KlarnaSplitResult{TxID: p.TxID, Before: t.CategoryKey, Parts: p.Parts, Receipts: []ReceiptResolveChange{}}
	in := SplitInput{Source: SplitManual}
	linked := map[uuid.UUID]bool{}
	for _, part := range p.Parts {
		amt, err := decimal.NewFromString(part.Amount)
		if err != nil || !amt.IsPositive() {
			return nil, fmt.Errorf("%w: part amount", ErrInvalid)
		}
		sp := SplitPart{Category: part.Category, Amount: amt.Neg(), Label: part.Shop, ItemIndex: -1}
		if part.ReceiptID != nil {
			sp.Source, sp.SourceID = SplitMail, *part.ReceiptID
			if !linked[*part.ReceiptID] {
				ch, err := a.rcpt.linkToDebitTx(ctx, run, *part.ReceiptID, p.TxID)
				if err != nil {
					return nil, err
				}
				res.Receipts = append(res.Receipts, ch)
				linked[*part.ReceiptID] = true
			}
		}
		in.Parts = append(in.Parts, sp)
	}
	if len(res.Receipts) > 0 {
		if _, err := a.rcpt.jobs.InsertTx(ctx, run.Tx, MatchReceiptsArgs{ScopedArgs: jobs.Scoped(run.Scope)}, nil); err != nil {
			return nil, err
		}
	}
	if _, err := a.splits.setSplitTx(ctx, run.Tx, run.Scope, p.TxID, in, false, linked); err != nil {
		return nil, err
	}
	return json.Marshal(res)
}

// Revert implements actions.Action: the split goes (the booking gets its category from before
// back) when its parts are still the plan's, and each receipt gets its verdict and links from
// before when nobody decided it again since.
func (a KlarnaSplitAction) Revert(ctx context.Context, run actions.Run, result json.RawMessage) error {
	var r KlarnaSplitResult
	if err := json.Unmarshal(result, &r); err != nil {
		return fmt.Errorf("%w: result", ErrInvalid)
	}
	ref := SubjectTransaction + ":" + r.TxID.String()
	parts, _, err := loadSplitParts(ctx, run.Tx, []uuid.UUID{r.TxID})
	if err != nil {
		return err
	}
	same := len(parts[r.TxID]) == len(r.Parts)
	for i, p := range parts[r.TxID] {
		if !same {
			break
		}
		amt, err := decimal.NewFromString(r.Parts[i].Amount)
		same = err == nil && p.Category == r.Parts[i].Category && p.Amount.Equal(amt.Neg())
	}
	switch {
	case !same:
		run.Skip(ref, actions.SkipChangedSince)
	default:
		if _, err := a.splits.deleteSplitTx(ctx, run.Tx, run.Scope, r.TxID); err != nil {
			switch {
			case errors.Is(err, ErrNotFound):
				run.Skip(ref, actions.SkipDeleted)
			case errors.Is(err, ErrLocked):
				run.Skip(ref, actions.SkipLocked)
			default:
				return err
			}
		}
	}
	return a.rcpt.revertResolveTx(ctx, run, r.Receipts)
}

// linkToDebitTx matches one of the run owner's receipts to the debit txID by hand in the run's
// transaction, without teaching aliases, and returns the receipt's change for the revert.
func (r *ReceiptService) linkToDebitTx(ctx context.Context, run actions.Run, id, txID uuid.UUID) (ReceiptResolveChange, error) {
	pay, err := r.ownPayable(ctx, run.Scope, id)
	if err != nil {
		return ReceiptResolveChange{}, err
	}
	before, err := readReceiptState(ctx, run.Tx, id)
	if err != nil {
		return ReceiptResolveChange{}, err
	}
	if err := r.matchManuallyOpt(ctx, run.Tx, run.Scope, pay, []uuid.UUID{txID}, false); err != nil {
		return ReceiptResolveChange{}, err
	}
	after, err := readReceiptState(ctx, run.Tx, id)
	if err != nil {
		return ReceiptResolveChange{}, err
	}
	return ReceiptResolveChange{ReceiptID: id, Action: ResolveMatch, Before: before, After: after}, nil
}

// klarnaDate formats a day for the plan.
func klarnaDate(t time.Time) string { return t.Format(time.DateOnly) }
