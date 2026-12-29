package documents

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Read-only views for the retention schedule «Хранить до» (ARCHITECTURE.md §9.52) and the utilities
// bill check «Счётчики» (§9.60): server adapts them to those modules' consumer ports. Both read
// in the caller's scope (RLS decides what the caller sees); nothing is written here.

// maxRetentionText bounds the transcription head handed to the retention rules (title words, the
// Bescheid's year and Vorbehalt, the kind of Urkunde are on the first page).
const maxRetentionText = 6000

// RetentionDocument is a document the caller sees, with what the retention rules decide on.
type RetentionDocument struct {
	ID         uuid.UUID
	OwnerID    uuid.UUID
	Visibility scope.Visibility
	Title      string
	Issuer     string
	DocType    string // extraction doc_type; "" before the extraction
	Date       *time.Time
	CreatedAt  time.Time
	// TaxCategory / TaxYear are the extraction's tax_relevance ("" / nil when none).
	TaxCategory string
	TaxYear     *int
	// OriginalLocation is where the paper original is kept ("" = no paper recorded).
	OriginalLocation string
	// HasCopy: the stored file is non-empty (the digital copy exists).
	HasCopy bool
	// Text is the head of the transcription (maxRetentionText characters).
	Text string
	// Links are the document's evidence links the caller sees ("<to_kind>:<role>").
	Links []string
}

// RetentionDocuments lists every document the caller sees (own and shared), newest first. The source
// of a split or merge (§9.50) is left out: its parts stand for it, with its paper location.
func (s *Service) RetentionDocuments(ctx context.Context, sc scope.Scope) ([]RetentionDocument, error) {
	var out []RetentionDocument
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT d.id, d.owner_id, d.visibility,
				COALESCE(NULLIF(btrim(d.extracted->>'title'), ''), d.title), COALESCE(d.extracted->'issuer'->>'name', ''),
				COALESCE(d.doc_type, ''), d.doc_date, d.created_at,
				COALESCE(d.extracted->'tax_relevance'->>'category', ''),
				CASE WHEN jsonb_typeof(d.extracted->'tax_relevance'->'year') = 'number'
				     THEN (d.extracted->'tax_relevance'->>'year')::numeric::int END,
				COALESCE(d.original_location, ''), d.size_bytes > 0,
				left(COALESCE(d.extracted->>'full_text', ''), $1),
				COALESCE((SELECT array_agg(DISTINCT l.to_kind || ':' || l.role) FROM evidence_links l
				          WHERE l.from_kind = 'document' AND l.from_id = d.id), '{}')
			FROM documents d
			WHERE d.status NOT IN ('split', 'merged')
			ORDER BY d.created_at DESC, d.id`, maxRetentionText)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d RetentionDocument
			var vis string
			if err := rows.Scan(&d.ID, &d.OwnerID, &vis, &d.Title, &d.Issuer, &d.DocType, &d.Date, &d.CreatedAt,
				&d.TaxCategory, &d.TaxYear, &d.OriginalLocation, &d.HasCopy, &d.Text, &d.Links); err != nil {
				return err
			}
			d.Visibility = scope.Visibility(vis)
			out = append(out, d)
		}
		return rows.Err()
	})
	return out, err
}

// maxBillText bounds the transcription of a utility bill (the Jahresabrechnung's summary, readings and
// Abschläge fit in the first pages).
const maxBillText = 40000

// BillDocument is an extracted document the caller sees that names a meter or customer number.
type BillDocument struct {
	ID         uuid.UUID
	OwnerID    uuid.UUID
	Visibility scope.Visibility
	Title      string
	Date       *time.Time
	Text       string
	// Matched are the needles (lower-cased, without spaces) the transcription contains.
	Matched []string
}

// billNeedle is a needle worth searching: at least 6 characters, 4 of them digits (a meter or customer
// number, not a word or a short number that turns up in unrelated letters).
func billNeedle(n string) (string, bool) {
	n = strings.ToLower(strings.Join(strings.Fields(n), ""))
	digits := 0
	for _, r := range n {
		if r >= '0' && r <= '9' {
			digits++
		}
	}
	return n, len([]rune(n)) >= 6 && digits >= 4
}

// BillDocuments lists the caller's visible extracted invoices and letters of the last five years whose
// transcription contains one of the needles (meter or customer numbers, compared without spaces, see
// billNeedle), newest first, at most 100, each with the needles it contains. Copies of one document (same
// dup_key) come once. One call serves every contract of a page.
func (s *Service) BillDocuments(ctx context.Context, sc scope.Scope, needles []string) ([]BillDocument, error) {
	var keys, pats []string
	for _, n := range needles {
		if n, ok := billNeedle(n); ok && !slices.Contains(keys, n) {
			keys = append(keys, n)
			pats = append(pats, "%"+likeEscape(n)+"%")
		}
	}
	if len(pats) == 0 {
		return nil, nil
	}
	var out []BillDocument
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, owner_id, visibility, title, doc_date, text,
				ARRAY(SELECT k FROM unnest($1::text[], $3::text[]) AS n(p, k) WHERE flat LIKE p) FROM (
				SELECT DISTINCT ON (COALESCE(dup_key, id::text)) id, owner_id, visibility,
					COALESCE(NULLIF(btrim(extracted->>'title'), ''), title) AS title, doc_date, created_at,
					left(COALESCE(extracted->>'full_text', ''), $2) AS text, flat
				FROM (SELECT d.*, lower(regexp_replace(COALESCE(d.extracted->>'full_text', ''), '\s', '', 'g')) AS flat
					FROM documents d
					WHERE d.status = 'extracted' AND COALESCE(d.doc_type, '') IN ('invoice', 'bank_letter', 'contract', 'other')
					  AND COALESCE(d.doc_date, d.created_at::date) >= current_date - interval '5 years') d
				WHERE flat LIKE ANY ($1)
				ORDER BY COALESCE(dup_key, id::text), created_at, id) x
			ORDER BY COALESCE(doc_date, created_at::date) DESC, id
			LIMIT 100`, pats, maxBillText, keys)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d BillDocument
			var vis string
			if err := rows.Scan(&d.ID, &d.OwnerID, &vis, &d.Title, &d.Date, &d.Text, &d.Matched); err != nil {
				return err
			}
			d.Visibility = scope.Visibility(vis)
			out = append(out, d)
		}
		return rows.Err()
	})
	return out, err
}

func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}
