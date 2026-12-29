package rent

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// memberDocument is documents' subject kind.
const memberDocument = "document"

// DocumentDerived keeps a statement read from a document in step with it (documents.Derived): a
// share or unshare moves the statement at once; deleting the document removes it (also by FK).
// Mietvertrag references (rent_leases.document_id) hold an id only and are cleared by the FK.
type DocumentDerived struct{}

// SetSubjectVisibility implements documents.Derived.
func (DocumentDerived) SetSubjectVisibility(ctx context.Context, tx pgx.Tx, subjectKind string, id uuid.UUID, v scope.Visibility) error {
	if subjectKind != memberDocument {
		return nil
	}
	_, err := tx.Exec(ctx, `UPDATE rent_statements SET visibility = $2 WHERE owner_id = lh_user_id() AND document_id = $1`,
		id, string(v))
	return err
}

// DeleteSubject implements documents.Derived.
func (DocumentDerived) DeleteSubject(ctx context.Context, tx pgx.Tx, subjectKind string, id uuid.UUID) error {
	if subjectKind != memberDocument {
		return nil
	}
	_, err := tx.Exec(ctx, `DELETE FROM rent_statements WHERE owner_id = lh_user_id() AND document_id = $1`, id)
	return err
}
