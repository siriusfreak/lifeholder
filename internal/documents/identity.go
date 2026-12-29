package documents

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// IdentityDocument is one of the caller's own extracted documents that may hold an identity document,
// a residence title, a health insurance card or a driving licence (read by the permits module, §9.40).
type IdentityDocument struct {
	ID     uuid.UUID
	Title  string
	Issuer string
	Date   *time.Time
	// Text is the head of the transcription (maxDeadlineText characters).
	Text string
}

// IdentityDocuments lists the caller's own extracted documents whose transcription or title names an
// identity document (the pack's identity.sql_text and identity.sql_title; none without a pack).
// Copies of one document (same dup_key) come once, the oldest.
func (s *Service) IdentityDocuments(ctx context.Context, sc scope.Scope) ([]IdentityDocument, error) {
	l := docLex()
	if l.sql[sqlIdentityText] == "" && l.sql[sqlIdentityTitle] == "" {
		return nil, nil // no pack words to preselect with
	}
	var out []IdentityDocument
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT DISTINCT ON (COALESCE(dup_key, id::text))
				id, COALESCE(NULLIF(btrim(extracted->>'title'), ''), title), COALESCE(extracted->'issuer'->>'name', ''), doc_date,
				left(COALESCE(extracted->>'full_text', ''), $1)
			FROM documents
			WHERE status = 'extracted' AND owner_id = lh_user_id()
			  AND (($2::text IS NOT NULL AND extracted->>'full_text' ~* $2)
			       OR ($3::text IS NOT NULL AND extracted->>'title' ~* $3))
			ORDER BY COALESCE(dup_key, id::text), created_at, id`, maxDeadlineText,
			sqlOrNil(l.sql[sqlIdentityText]), sqlOrNil(l.sql[sqlIdentityTitle]))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d IdentityDocument
			if err := rows.Scan(&d.ID, &d.Title, &d.Issuer, &d.Date, &d.Text); err != nil {
				return err
			}
			out = append(out, d)
		}
		return rows.Err()
	})
	return out, err
}
