package documents

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// DunningDocument is one of the caller's own extracted documents that may be a payment reminder,
// a Mahnung, an Inkasso or lawyer's letter or a court order (Mahnbescheid, Vollstreckungsbescheid),
// as the dunning module reads it (ARCHITECTURE.md §9.42). Only a keyword preselection happens
// here; the dunning module classifies.
type DunningDocument struct {
	ID       uuid.UUID
	Title    string
	Issuer   string
	Date     *time.Time
	Total    *decimal.Decimal
	Deadline *time.Time
	// Text is the head of the transcription (maxDunningText characters).
	Text      string
	CreatedAt time.Time
}

// maxDunningText bounds the transcription handed out: the claim's table sits on the first pages.
const maxDunningText = 20000

// DunningDocuments lists the caller's **own** extracted documents whose title or transcription head
// names a dunning word (the pack's dunning.sql_words; none without a pack). Copies of one document
// (same dup_key) come once, the oldest.
func (s *Service) DunningDocuments(ctx context.Context, sc scope.Scope) ([]DunningDocument, error) {
	dunningWords := docLex().sql[sqlDunningWords]
	if dunningWords == "" {
		return nil, nil // no pack words to preselect with
	}
	var out []DunningDocument
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT DISTINCT ON (COALESCE(dup_key, id::text))
				id, COALESCE(NULLIF(btrim(extracted->>'title'), ''), title), COALESCE(extracted->'issuer'->>'name', merchant, ''),
				doc_date, total, CASE WHEN extracted->>'deadline' ~ '^[0-9]{4}-[0-9]{2}-[0-9]{2}$'
				               THEN documents_parse_date(extracted->>'deadline') END,
				left(COALESCE(extracted->>'full_text', ''), $1), created_at
			FROM documents
			WHERE status = 'extracted' AND owner_id = lh_user_id()
			  AND (COALESCE(extracted->>'title', '') ~* $2 OR title ~* $2 OR left(COALESCE(extracted->>'full_text', ''), 3000) ~* $2)
			ORDER BY COALESCE(dup_key, id::text), created_at, id`, maxDunningText, dunningWords)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d DunningDocument
			if err := rows.Scan(&d.ID, &d.Title, &d.Issuer, &d.Date, &d.Total, &d.Deadline, &d.Text, &d.CreatedAt); err != nil {
				return err
			}
			out = append(out, d)
		}
		return rows.Err()
	})
	return out, err
}
