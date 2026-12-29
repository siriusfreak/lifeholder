package documents

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// PensionDocument is one of the caller's own extracted documents that may be a DRV statement
// (Renteninformation, Rentenauskunft, Versicherungsverlauf; ARCHITECTURE.md §9.43): the pension module
// reads its transcription deterministically.
type PensionDocument struct {
	ID        uuid.UUID
	Title     string
	IssuedOn  *time.Time
	CreatedAt time.Time
	Text      string
}

// maxPensionText bounds the transcription handed over (a Rentenauskunft with its Versicherungsverlauf
// runs to a dozen pages).
const maxPensionText = 120000

// PensionDocuments lists the caller's own extracted candidate statements (owner only: pension data is
// private per person, a shared letter still belongs to its owner's run): the pack's pension.sql_words
// on the title or the head of the transcription; none without a pack.
func (s *Service) PensionDocuments(ctx context.Context, sc scope.Scope) ([]PensionDocument, error) {
	pensionPattern := docLex().sql[sqlPensionWords]
	if pensionPattern == "" {
		return nil, nil // no pack words to preselect with
	}
	var out []PensionDocument
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, COALESCE(NULLIF(extracted->>'title', ''), title), extracted->>'date', created_at,
				left(COALESCE(extracted->>'full_text', ''), $2)
			FROM documents
			WHERE owner_id = lh_user_id() AND status = 'extracted'
			  AND (title ~* $1 OR COALESCE(extracted->>'title', '') ~* $1
			       OR left(COALESCE(extracted->>'full_text', ''), 1500) ~* $1)
			ORDER BY created_at, id`, pensionPattern, maxPensionText)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d PensionDocument
			var date *string
			if err := rows.Scan(&d.ID, &d.Title, &date, &d.CreatedAt, &d.Text); err != nil {
				return err
			}
			if date != nil {
				if t, err := time.Parse(time.DateOnly, *date); err == nil {
					d.IssuedOn = &t
				}
			}
			out = append(out, d)
		}
		return rows.Err()
	})
	return out, err
}
