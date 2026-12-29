package retention

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// DocumentDerived keeps a shred record in step with its document (documents.Derived): it belongs to
// the document's owner, so the owner's share or unshare moves it in the same transaction; deleting the
// document removes it (also by the FK).
type DocumentDerived struct{}

const subjectDocument = "document"

// SetSubjectVisibility implements documents.Derived.
func (DocumentDerived) SetSubjectVisibility(ctx context.Context, tx pgx.Tx, subjectKind string, id uuid.UUID, v scope.Visibility) error {
	if subjectKind != subjectDocument {
		return nil
	}
	_, err := tx.Exec(ctx, `UPDATE retention_shreds SET visibility = $2 WHERE owner_id = lh_user_id() AND document_id = $1`,
		id, string(v))
	return err
}

// DeleteSubject implements documents.Derived.
func (DocumentDerived) DeleteSubject(ctx context.Context, tx pgx.Tx, subjectKind string, id uuid.UUID) error {
	if subjectKind != subjectDocument {
		return nil
	}
	_, err := tx.Exec(ctx, `DELETE FROM retention_shreds WHERE owner_id = lh_user_id() AND document_id = $1`, id)
	return err
}
