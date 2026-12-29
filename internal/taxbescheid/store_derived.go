package taxbescheid

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/taxbescheid/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Subject kinds of the documents and bookings the notices follow.
const (
	memberDocument    = "document"
	memberTransaction = "transaction"
)

// NoticePaymentDerived implements finance.Derived: when the owner makes an account private or
// deletes it, their payment rows matched to its bookings turn private (and lose the booking on
// delete) in the same transaction, with their evidence links (§9.1). main adds it to finance's
// Derived.
type NoticePaymentDerived struct{}

// SetSubjectsVisibility implements finance.Derived (subjectKind "transaction").
func (NoticePaymentDerived) SetSubjectsVisibility(ctx context.Context, tx pgx.Tx, subjectKind string, ids []uuid.UUID, v scope.Visibility) error {
	if subjectKind != memberTransaction || v != scope.Private || len(ids) == 0 {
		return nil // a newly shared booking is shared by the next rematch
	}
	if _, err := tx.Exec(ctx, `UPDATE tax_notice_payments SET visibility = 'private'
		WHERE owner_id = lh_user_id() AND transaction_id = ANY($1) AND visibility <> 'private'`, ids); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE evidence_links SET visibility = 'private' WHERE owner_id = lh_user_id()
		AND to_kind = 'transaction' AND to_id = ANY($1) AND role IN ($2, $3) AND visibility <> 'private'`,
		ids, port.RoleSettlement, port.RolePrepayment)
	return err
}

// DeleteSubjects implements finance.Derived: the rows go back to pending until the next rematch.
func (NoticePaymentDerived) DeleteSubjects(ctx context.Context, tx pgx.Tx, subjectKind string, ids []uuid.UUID) error {
	if subjectKind != memberTransaction || len(ids) == 0 {
		return nil
	}
	if _, err := tx.Exec(ctx, `UPDATE tax_notice_payments SET visibility = 'private', status = 'pending',
			transaction_id = NULL, paid = NULL, paid_on = NULL
		WHERE owner_id = lh_user_id() AND transaction_id = ANY($1)`, ids); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `DELETE FROM evidence_links WHERE owner_id = lh_user_id()
		AND to_kind = 'transaction' AND to_id = ANY($1) AND role IN ($2, $3)`, ids, port.RoleSettlement, port.RolePrepayment)
	return err
}

// --- document visibility ---

// NoticeDerived implements documents.Derived: a notice follows its document's visibility in the
// same transaction; deleting the document drops its notices (FK cascade) and their links.
type NoticeDerived struct{}

// SetSubjectVisibility implements documents.Derived.
func (NoticeDerived) SetSubjectVisibility(ctx context.Context, tx pgx.Tx, subjectKind string, id uuid.UUID, v scope.Visibility) error {
	if subjectKind != memberDocument {
		return nil
	}
	return setNoticeVisibility(ctx, tx, id, v)
}

// DeleteSubject implements documents.Derived.
func (NoticeDerived) DeleteSubject(ctx context.Context, tx pgx.Tx, subjectKind string, id uuid.UUID) error {
	if subjectKind != memberDocument {
		return nil
	}
	if _, err := tx.Exec(ctx, `DELETE FROM evidence_links WHERE owner_id = lh_user_id() AND from_kind = 'document'
		AND from_id = $1 AND role IN ($2, $3)`, id, port.RoleSettlement, port.RolePrepayment); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `DELETE FROM tax_notices WHERE owner_id = lh_user_id() AND document_id = $1`, id)
	return err
}
