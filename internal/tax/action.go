package tax

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/events"
)

// AttachEvidenceKind is the action that links a record (document, transaction, payslip, broker
// event, receipt) to a tax item as evidence. Rules and the agent propose it; it runs after the user
// approves (§9.3). It only touches lifeholder's own rows.
const AttachEvidenceKind = "tax.attach_evidence"

// AttachEvidenceParams are the action's params.
type AttachEvidenceParams struct {
	ItemID      uuid.UUID `json:"item_id"`
	SubjectKind string    `json:"subject_kind"`
	SubjectID   uuid.UUID `json:"subject_id"`
	Role        string    `json:"role"`
}

type attachResult struct {
	LinkID  uuid.UUID `json:"link_id"`
	Created bool      `json:"created"`
}

// AttachEvidence implements actions.Action.
type AttachEvidence struct {
	publisher events.Publisher
}

var _ actions.Action = (*AttachEvidence)(nil)

// NewAttachEvidence builds the action.
func NewAttachEvidence(pub events.Publisher) *AttachEvidence { return &AttachEvidence{publisher: pub} }

// Kind implements actions.Action.
func (*AttachEvidence) Kind() string { return AttachEvidenceKind }

// ParamsSchema implements actions.Action.
func (*AttachEvidence) ParamsSchema() json.RawMessage {
	return json.RawMessage(`{
  "type": "object",
  "additionalProperties": false,
  "required": ["item_id", "subject_kind", "subject_id", "role"],
  "properties": {
    "item_id": {"type": "string", "format": "uuid", "description": "the tax item (tax_item id)"},
    "subject_kind": {"type": "string", "enum": ["document", "transaction", "payslip", "broker_event", "receipt"]},
    "subject_id": {"type": "string", "format": "uuid"},
    "role": {"type": "string", "enum": ["invoice", "payment", "certificate", "receipt", "contract", "other"]}
  }
}`)
}

// Execute implements actions.Action: idempotent by the link's unique key (a retried job finds the
// existing link and reports created=false, so Revert leaves it alone).
func (a *AttachEvidence) Execute(ctx context.Context, run actions.Run) (json.RawMessage, error) {
	var p AttachEvidenceParams
	if err := json.Unmarshal(run.Params, &p); err != nil {
		return nil, fmt.Errorf("%w: params", ErrInvalid)
	}
	it, err := getItem(ctx, run.Tx, p.ItemID, true)
	if errors.Is(err, ErrNotFound) {
		return nil, fmt.Errorf("%w: tax item", ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	id, created, err := insertEvidence(ctx, run.Tx, run.Scope, it.Visibility, it.ID, EvidenceKey{Kind: p.SubjectKind, ID: p.SubjectID}, p.Role)
	if err != nil {
		return nil, err
	}
	if !created {
		for _, l := range it.Evidence {
			if l.Kind == p.SubjectKind && l.ToID == p.SubjectID && l.Role == p.Role {
				id = l.ID
			}
		}
	}
	if created {
		if err := a.publisher.Publish(ctx, run.Tx, events.Event{Kind: KindItemChanged, SubjectKind: SubjectItem, SubjectID: it.ID,
			OwnerID: run.Scope.UserID, HouseholdID: run.Scope.HouseholdID, Visibility: it.Visibility,
			Origin: "action:" + run.ProposalID.String()}); err != nil {
			return nil, err
		}
	}
	return json.Marshal(attachResult{LinkID: id, Created: created})
}

// Revert implements actions.Action: removes the link only if this action created it.
func (a *AttachEvidence) Revert(ctx context.Context, run actions.Run, result json.RawMessage) error {
	var r attachResult
	if err := json.Unmarshal(result, &r); err != nil {
		return fmt.Errorf("tax: revert: %w", err)
	}
	if !r.Created || r.LinkID == uuid.Nil {
		return nil
	}
	return deleteEvidence(ctx, run.Tx, r.LinkID)
}
