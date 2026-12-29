package documents

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// DeadlineDocument is an extracted document that may call for a to-do: it has a deadline or a
// requested action, or it reads like an official notice (the pack's deadlines.sql_title on the
// title, deadlines.sql_text on the transcription: in Germany a Bescheid, a Rechtsbehelfsbelehrung,
// a Vorauszahlung).
type DeadlineDocument struct {
	ID         uuid.UUID
	OwnerID    uuid.UUID
	Visibility scope.Visibility
	Source     Source
	// Title is the extraction's title (issuer and subject), else the document's.
	Title          string
	DocType        string
	Issuer         string
	Date           *time.Time
	Deadline       *time.Time
	ActionRequired string
	// Text is the head of the transcription (maxDeadlineText characters).
	Text      string
	CreatedAt time.Time
}

// maxDeadlineText bounds the transcription handed out: the markers looked for (a Bescheid's,
// years) sit on the first pages.
const maxDeadlineText = 30000

// DeadlineDocuments lists the extracted documents visible in sc that may call for a to-do; own
// limits it to the caller's own documents. Copies of one document (same dup_key) come once, the
// oldest. Dates come from model output and are used only when they parse.
func (s *Service) DeadlineDocuments(ctx context.Context, sc scope.Scope, own bool) ([]DeadlineDocument, error) {
	l := docLex()
	var out []DeadlineDocument
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT DISTINCT ON (owner_id, COALESCE(dup_key, id::text))
				id, owner_id, visibility, source, COALESCE(NULLIF(btrim(extracted->>'title'), ''), title), COALESCE(doc_type, extracted->>'doc_type', ''), COALESCE(extracted->'issuer'->>'name', ''),
				doc_date, CASE WHEN extracted->>'deadline' ~ '^[0-9]{4}-[0-9]{2}-[0-9]{2}$'
				               THEN documents_parse_date(extracted->>'deadline') END,
				COALESCE(extracted->>'action_required', ''), left(COALESCE(extracted->>'full_text', ''), $2), created_at
			FROM documents
			WHERE status = 'extracted' AND (NOT $1 OR owner_id = lh_user_id())
			  AND (extracted->>'deadline' IS NOT NULL
			       OR btrim(COALESCE(extracted->>'action_required', '')) <> ''
			       OR COALESCE(doc_type, extracted->>'doc_type') = 'tax_notice'
			       OR ($3::text IS NOT NULL AND (title ~* $3 OR extracted->>'title' ~* $3))
			       OR ($4::text IS NOT NULL AND extracted->>'full_text' ~* $4))
			ORDER BY owner_id, COALESCE(dup_key, id::text), created_at, id`, own, maxDeadlineText,
			sqlOrNil(l.sql[sqlDeadlineTitle]), sqlOrNil(l.sql[sqlDeadlineText]))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d DeadlineDocument
			var vis, src string
			if err := rows.Scan(&d.ID, &d.OwnerID, &vis, &src, &d.Title, &d.DocType, &d.Issuer, &d.Date, &d.Deadline,
				&d.ActionRequired, &d.Text, &d.CreatedAt); err != nil {
				return err
			}
			d.Visibility, d.Source = scope.Visibility(vis), Source(src)
			out = append(out, d)
		}
		return rows.Err()
	})
	return out, err
}

// sqlOrNil is a preselection pattern as a query argument: NULL when the pack gives none.
func sqlOrNil(pattern string) any {
	if pattern == "" {
		return nil
	}
	return pattern
}
