package documents

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// StatementDocument is one of the caller's own extracted Neben-, Betriebs- or Heizkostenabrechnungen
// as the tax module's §35a pass reads it (roadmap #4, ARCHITECTURE.md §9.34): the transcription (the
// cost table and the §35a Bescheinigung live there), the extraction's line items with an e-invoice's
// labour flags, the issue date and when it reached lifeholder (the upload or the mail it came with).
type StatementDocument struct {
	ID         uuid.UUID
	OwnerID    uuid.UUID
	Visibility scope.Visibility
	Title      string
	Issuer     string
	IssuedOn   *time.Time
	CreatedAt  time.Time
	Total      *decimal.Decimal
	Text       string
	Items      []LineItem
}

// maxStatementText bounds the transcription handed over (a statement with its Bescheinigung is a
// few pages).
const maxStatementText = 60000

// StatementDocuments lists the caller's own extracted statements (owner only: the spouse's
// statements are the spouse's run; a shared one still belongs to its owner's run). The pack's
// statements.sql_words find a statement by its title, issuer or the head of its transcription (the
// head only: a lease mentions «Betriebskostenabrechnung» in its body); none without a pack.
func (s *Service) StatementDocuments(ctx context.Context, sc scope.Scope) ([]StatementDocument, error) {
	statementPattern := docLex().sql[sqlStatementWords]
	if statementPattern == "" {
		return nil, nil // no pack words to preselect with
	}
	var out []StatementDocument
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, owner_id, visibility, COALESCE(NULLIF(extracted->>'title', ''), title), COALESCE(extracted->'issuer'->>'name', ''),
				extracted->>'date', created_at, extracted->'amounts'->>'total',
				left(COALESCE(extracted->>'full_text', ''), $2), COALESCE(extracted->'line_items', '[]'),
				COALESCE(extracted->>'source', '') = $3
			FROM documents
			WHERE owner_id = lh_user_id() AND status = 'extracted'
			  AND COALESCE(doc_type, '') NOT IN ('contract', 'payslip', 'receipt')
			  AND COALESCE(extracted->>'doc_type', '') NOT IN ('contract', 'payslip', 'receipt')
			  AND (title ~* $1 OR COALESCE(extracted->>'title', '') ~* $1
			       OR left(COALESCE(extracted->>'full_text', ''), 600) ~* $1)
			ORDER BY created_at, id`, statementPattern, maxStatementText, EInvoiceProvider)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d StatementDocument
			var vis string
			var date, total *string
			var items []byte
			var einvoice bool
			if err := rows.Scan(&d.ID, &d.OwnerID, &vis, &d.Title, &d.Issuer, &date, &d.CreatedAt, &total, &d.Text,
				&items, &einvoice); err != nil {
				return err
			}
			d.Visibility = scope.Visibility(vis)
			if date != nil {
				if t, err := time.Parse(time.DateOnly, *date); err == nil {
					d.IssuedOn = &t
				}
			}
			d.Total = decPtr(total)
			var pd PurchaseDocument
			fillPurchaseFields(&pd, nil, nil, items, nil, einvoice)
			d.Items = pd.Items
			out = append(out, d)
		}
		return rows.Err()
	})
	return out, err
}
