package documents

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// TaxDocument is a visible document whose extraction marks it as relevant for a tax year
// (extraction tax_relevance.category other than "none").
type TaxDocument struct {
	ID          uuid.UUID
	OwnerID     uuid.UUID
	Visibility  scope.Visibility
	Title       string
	DocType     string // extraction doc_type
	TaxCategory string // extraction tax_relevance.category, e.g. "Sonderausgaben"
	Issuer      string
	Date        *time.Time
	Total       *decimal.Decimal
}

// TaxDocuments lists the documents visible in sc that the extraction tied to year: its
// tax_relevance.year, or the document date's year when the extraction gave none. The year comes
// from model output over untrusted content: anything but a four-digit year is ignored rather than
// cast, so one crafted document cannot make the query fail for everyone who sees it.
func (s *Service) TaxDocuments(ctx context.Context, sc scope.Scope, year int) ([]TaxDocument, error) {
	var out []TaxDocument
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, owner_id, visibility, title, COALESCE(doc_type, ''),
				extracted->'tax_relevance'->>'category', COALESCE(extracted->'issuer'->>'name', ''),
				extracted->>'date', extracted->'amounts'->>'total'
			FROM documents
			WHERE status = 'extracted'
			  AND COALESCE(extracted->'tax_relevance'->>'category', 'none') <> 'none'
			  AND COALESCE(CASE WHEN extracted->'tax_relevance'->>'year' ~ '^[0-9]{4}(\.0+)?$'
			                    THEN (extracted->'tax_relevance'->>'year')::numeric::int END,
			               CASE WHEN extracted->>'date' ~ '^[0-9]{4}-' THEN left(extracted->>'date', 4)::int END) = $1
			ORDER BY created_at, id`, year)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d TaxDocument
			var vis string
			var date, total *string
			if err := rows.Scan(&d.ID, &d.OwnerID, &vis, &d.Title, &d.DocType, &d.TaxCategory, &d.Issuer, &date, &total); err != nil {
				return err
			}
			d.Visibility = scope.Visibility(vis)
			if date != nil {
				if t, err := time.Parse(time.DateOnly, *date); err == nil {
					d.Date = &t
				}
			}
			if total != nil {
				if v, err := decimal.NewFromString(*total); err == nil {
					d.Total = &v
				}
			}
			out = append(out, d)
		}
		return rows.Err()
	})
	return out, err
}

// PurchaseDocument is one of the caller's own extracted documents as the tax purchase and
// insurance registers read it: issuer, amounts, VAT, line items and the extraction's tax hints.
type PurchaseDocument struct {
	ID          uuid.UUID
	OwnerID     uuid.UUID
	Visibility  scope.Visibility
	DocType     string
	Title       string
	IssuerName  string
	IssuerVATID string
	Currency    string
	// IssuedOn is the document date; nil when the extraction has none (or not a valid day).
	IssuedOn *time.Time
	Total    *decimal.Decimal
	VAT      []VATPart
	Items    []LineItem
	// TaxCategory and TaxPerson are the extraction's tax_relevance (category "none" when it saw no
	// relevance; person self|other_member|joint|unknown, NormalizeTaxPerson, so v1's owner and spouse
	// read as self and other_member); TaxYear its year, if it named one.
	TaxCategory string
	TaxPerson   string
	TaxYear     *int
}

// VATPart is one VAT rate on a document and the VAT amount at that rate.
type VATPart struct {
	Rate   decimal.Decimal
	Amount decimal.Decimal
}

// LineItem is one line of a document; Qty and Amount are nil when not printed. Labour is the
// e-invoice's work-time flag of the line (§35a Arbeitskosten; nil when the document does not say,
// i.e. any extraction but a ZUGFeRD/XRechnung one). Net marks an e-invoice line: its Amount is the
// net line total (EN 16931 BT-131) and VATRate (percent, nil when not stated) the line's rate,
// while the document's Total is gross.
type LineItem struct {
	Desc    string
	Qty     *float64
	Amount  *decimal.Decimal
	Labour  *bool
	Net     bool
	VATRate *decimal.Decimal
}

// purchaseDocTypes are the document types that may stand for a purchase or an insurance; any other
// type is listed only when its extraction marks it tax relevant.
var purchaseDocTypes = []string{"receipt", "invoice", "insurance", "contract"}

// PurchaseDocuments lists the caller's own extracted documents that may be purchases or insurance
// papers (receipt, invoice, insurance, contract, or anything the extraction marked tax relevant)
// dated in [from, to] (inclusive days; zero = open; a document without a valid date counts by its
// upload day). ids narrows to those documents and then lists them whatever their type (nil = no
// narrowing). Only extraction fields cross: never the transcription.
func (s *Service) PurchaseDocuments(ctx context.Context, sc scope.Scope, from, to time.Time, ids []uuid.UUID) ([]PurchaseDocument, error) {
	var fromS, toS, idArg any
	if !from.IsZero() {
		fromS = from.Format(time.DateOnly)
	}
	if !to.IsZero() {
		toS = to.Format(time.DateOnly)
	}
	if ids != nil {
		idArg = ids
	}
	var out []PurchaseDocument
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, owner_id, visibility, title, COALESCE(doc_type, ''), extracted->>'date',
				COALESCE(extracted->'issuer', '{}'), COALESCE(extracted->'amounts', '{}'), COALESCE(extracted->'line_items', '[]'),
				COALESCE(extracted->'tax_relevance', '{}'), COALESCE(extracted->>'source', '')
			FROM (SELECT d.*, COALESCE(substring(d.extracted->>'date' from '^[0-9]{4}-[0-9]{2}-[0-9]{2}$'),
					to_char(d.created_at, 'YYYY-MM-DD')) AS day
				FROM documents d WHERE d.owner_id = lh_user_id() AND d.status = 'extracted') x
			WHERE ($1::text IS NULL OR day >= $1) AND ($2::text IS NULL OR day <= $2)
			  AND CASE WHEN $3::uuid[] IS NULL
			           THEN doc_type = ANY($4) OR COALESCE(extracted->'tax_relevance'->>'category', 'none') <> 'none'
			           ELSE id = ANY($3) END
			ORDER BY day, created_at, id`, fromS, toS, idArg, purchaseDocTypes)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d PurchaseDocument
			var vis string
			var date *string
			var issuer, amounts, items, rel []byte
			var source string
			if err := rows.Scan(&d.ID, &d.OwnerID, &vis, &d.Title, &d.DocType, &date, &issuer, &amounts, &items, &rel, &source); err != nil {
				return err
			}
			d.Visibility = scope.Visibility(vis)
			if date != nil {
				if t, err := time.Parse(time.DateOnly, *date); err == nil {
					d.IssuedOn = &t
				}
			}
			fillPurchaseFields(&d, issuer, amounts, items, rel, source == EInvoiceProvider)
			out = append(out, d)
		}
		return rows.Err()
	})
	return out, err
}

// fillPurchaseFields reads the extraction's sub-objects. They are model output: anything that does
// not parse is left empty rather than failing the list. einvoice marks an e-invoice extraction,
// whose line amounts are net.
func fillPurchaseFields(d *PurchaseDocument, issuer, amounts, items, rel []byte, einvoice bool) {
	var is struct {
		Name  *string `json:"name"`
		VATID *string `json:"vat_id"`
	}
	if json.Unmarshal(issuer, &is) == nil {
		d.IssuerName, d.IssuerVATID = deref(is.Name), deref(is.VATID)
	}
	var am struct {
		Total    *string `json:"total"`
		Currency *string `json:"currency"`
		VAT      []struct {
			Rate   json.Number `json:"rate"`
			Amount string      `json:"amount"`
		} `json:"vat"`
	}
	if json.Unmarshal(amounts, &am) == nil {
		d.Total = decPtr(am.Total)
		d.Currency = deref(am.Currency)
		for _, v := range am.VAT {
			rate, err1 := decimal.NewFromString(v.Rate.String())
			amt, err2 := decimal.NewFromString(v.Amount)
			if err1 == nil && err2 == nil {
				d.VAT = append(d.VAT, VATPart{Rate: rate, Amount: amt})
			}
		}
	}
	var its []struct {
		Desc    string       `json:"desc"`
		Qty     *float64     `json:"qty"`
		Amount  *string      `json:"amount"`
		Labour  *bool        `json:"labour"`
		VATRate *json.Number `json:"vat_rate"`
	}
	if json.Unmarshal(items, &its) == nil {
		for _, it := range its {
			li := LineItem{Desc: it.Desc, Qty: it.Qty, Amount: decPtr(it.Amount), Labour: it.Labour, Net: einvoice}
			if it.VATRate != nil {
				if r, err := decimal.NewFromString(it.VATRate.String()); err == nil {
					li.VATRate = &r
				}
			}
			d.Items = append(d.Items, li)
		}
	}
	var tr struct {
		Category string      `json:"category"`
		Person   string      `json:"person"`
		Year     json.Number `json:"year"`
	}
	if json.Unmarshal(rel, &tr) == nil {
		d.TaxCategory, d.TaxPerson = tr.Category, NormalizeTaxPerson(tr.Person)
		if d.TaxCategory == "" {
			d.TaxCategory = "none"
		}
		if y, err := tr.Year.Int64(); err == nil && y >= 2000 && y <= 2100 {
			v := int(y)
			d.TaxYear = &v
		}
	}
}

func decPtr(s *string) *decimal.Decimal {
	if s == nil {
		return nil
	}
	v, err := decimal.NewFromString(*s)
	if err != nil {
		return nil
	}
	return &v
}

// InsuranceText returns the transcription of one of the caller's own extracted documents for the
// tax insurance-document pass. Owner only: a document the spouse shared is ErrNotFound, as is one
// not extracted yet.
func (s *Service) InsuranceText(ctx context.Context, sc scope.Scope, id uuid.UUID) (string, error) {
	var text string
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT COALESCE(extracted->>'full_text', '') FROM documents
			WHERE id = $1 AND owner_id = lh_user_id() AND status = 'extracted'`, id).Scan(&text)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return err
	})
	return text, err
}

// ItemDocument is an extracted receipt or invoice with line items visible to the caller, as the
// price history reads it (§9.44): own documents and the ones the spouse shared. Only extraction
// fields cross, never the transcription.
type ItemDocument struct {
	ID         uuid.UUID
	OwnerID    uuid.UUID
	Visibility scope.Visibility
	Source     Source
	Issuer     string
	IssuedOn   *time.Time
	CreatedAt  time.Time
	Currency   string
	Items      []LineItem
}

// ItemDocuments lists the visible extracted receipts and invoices with at least one line item dated
// from since on (zero = all). Copies of one purchase (dup_key) come once, the oldest.
func (s *Service) ItemDocuments(ctx context.Context, sc scope.Scope, since time.Time) ([]ItemDocument, error) {
	var sinceArg any
	if !since.IsZero() {
		sinceArg = since.Format(time.DateOnly)
	}
	var out []ItemDocument
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT DISTINCT ON (owner_id, COALESCE(dup_key, id::text))
				id, owner_id, visibility, source, COALESCE(merchant, extracted->'issuer'->>'name', ''), doc_date, created_at,
				COALESCE(currency, 'EUR'), extracted->'line_items', COALESCE(extraction_provider, '')
			FROM documents
			WHERE status = 'extracted' AND COALESCE(doc_type, extracted->>'doc_type') IN ('receipt', 'invoice')
			  AND jsonb_typeof(extracted->'line_items') = 'array' AND jsonb_array_length(extracted->'line_items') > 0
			  AND ($1::date IS NULL OR COALESCE(doc_date, created_at::date) >= $1::date)
			ORDER BY owner_id, COALESCE(dup_key, id::text), created_at, id`, sinceArg)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d ItemDocument
			var vis, src, provider string
			var items []byte
			if err := rows.Scan(&d.ID, &d.OwnerID, &vis, &src, &d.Issuer, &d.IssuedOn, &d.CreatedAt, &d.Currency, &items,
				&provider); err != nil {
				return err
			}
			d.Visibility, d.Source = scope.Visibility(vis), Source(src)
			var pd PurchaseDocument
			fillPurchaseFields(&pd, nil, nil, items, nil, provider == EInvoiceProvider)
			d.Items = pd.Items
			out = append(out, d)
		}
		return rows.Err()
	})
	return out, err
}
