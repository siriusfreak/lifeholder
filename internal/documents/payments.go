package documents

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/documents/girocode"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// PaymentDocument is an extracted receipt or invoice (a Drive scan, an upload, a mail attachment)
// with a positive total, as finance's receipt matcher sees it: who issued it, how much, when, and
// the payment facts its text states. Everything is read in the caller's scope, so a document the
// caller may not see never appears; finance stores its verdict with the document's visibility.
type PaymentDocument struct {
	ID         uuid.UUID
	OwnerID    uuid.UUID
	Visibility scope.Visibility
	Source     Source
	// Kind is the extraction's doc_type: receipt or invoice.
	Kind     string
	Title    string
	Filename string
	Issuer   string
	Date     *time.Time
	Total    decimal.Decimal
	Currency string
	Items    []PaymentItem
	// Deadline is the extraction's deadline (an invoice's «zahlbar bis»).
	Deadline *time.Time
	// Refs are the invoice and order numbers the text names (one purchase); AccountRefs customer and
	// contract numbers (the issuer's customer: every bill repeats them); IBANs the accounts it asks
	// to pay to.
	Refs        []string
	AccountRefs []string
	IBANs       []string
	// CardLast4: the last digits of the card the text says was charged; PaymentHint how it was paid
	// (paypal, klarna, card, cash, direct_debit, transfer, "" = not said); PaidStated: the text says
	// it is paid already.
	CardLast4   string
	PaymentHint string
	PaidStated  bool
	CreatedAt   time.Time
	// PaymentSource is "epc" when a GiroCode on the document gave the payee, IBAN, amount and
	// reference (§9.51; Confidence 1), else "text" (read from the transcription).
	PaymentSource string
	Confidence    float64
	// EPC is the decoded GiroCode, nil without one.
	EPC *girocode.Found
}

// PaymentItem is one line of the document. Net marks an e-invoice line: Amount is the net line
// total (EN 16931 BT-131) and VATRate (percent, nil when not stated) the line's rate.
type PaymentItem struct {
	Desc    string
	Qty     *float64
	Amount  *decimal.Decimal
	Net     bool
	VATRate *decimal.Decimal
}

// PaymentFilter narrows PaymentDocuments.
type PaymentFilter struct {
	// OwnOnly: only the caller's own documents (the matcher works on those).
	OwnOnly bool
	// IDs narrows to these documents (nil = no narrowing).
	IDs []uuid.UUID
	// Facts: scan the whole transcription head for the payment facts (matching); a listing scans
	// only the first part (the reference shown).
	Facts bool
}

// maxPaymentText bounds the transcription scanned for payment facts (they sit on the first page);
// listPaymentText what a listing reads (a few hundred documents per page load).
const (
	maxPaymentText  = 20000
	listPaymentText = 3000
)

// PaymentDocuments lists the extracted receipts and invoices with a positive total visible in sc.
// Copies of one document (same dup_key) come once, the oldest. Dates and amounts come from model
// output and are used only when they parse (generated columns).
func (s *Service) PaymentDocuments(ctx context.Context, sc scope.Scope, f PaymentFilter) ([]PaymentDocument, error) {
	var ids any
	if f.IDs != nil {
		ids = f.IDs
	}
	limit := listPaymentText
	if f.Facts {
		limit = maxPaymentText
	}
	var out []PaymentDocument
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT DISTINCT ON (owner_id, COALESCE(dup_key, id::text))
				id, owner_id, visibility, source, COALESCE(doc_type, extracted->>'doc_type'),
				COALESCE(NULLIF(btrim(extracted->>'title'), ''), title), filename, COALESCE(merchant, ''), doc_date,
				total::text, COALESCE(currency, 'EUR'), COALESCE(extracted->'line_items', '[]'),
				CASE WHEN extracted->>'deadline' ~ '^[0-9]{4}-[0-9]{2}-[0-9]{2}$' THEN documents_parse_date(extracted->>'deadline') END,
				left(COALESCE(extracted->>'full_text', ''), $3), created_at, COALESCE(extraction_provider, ''), epc
			FROM documents
			WHERE status = 'extracted'
			  AND ((COALESCE(doc_type, extracted->>'doc_type') IN ('receipt', 'invoice') AND total > 0)
			       OR (epc ? 'amount' AND COALESCE(doc_type, '') NOT IN ('payslip', 'broker_statement')))
			  AND (NOT $1 OR owner_id = lh_user_id()) AND ($2::uuid[] IS NULL OR id = ANY($2))
			ORDER BY owner_id, COALESCE(dup_key, id::text), created_at, id`, f.OwnOnly, ids, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var d PaymentDocument
			var vis, src, text, provider string
			var kind, total *string
			var items, epc []byte
			if err := rows.Scan(&d.ID, &d.OwnerID, &vis, &src, &kind, &d.Title, &d.Filename, &d.Issuer, &d.Date,
				&total, &d.Currency, &items, &d.Deadline, &text, &d.CreatedAt, &provider, &epc); err != nil {
				return err
			}
			d.Visibility, d.Source, d.Kind = scope.Visibility(vis), Source(src), deref(kind)
			if total != nil {
				if d.Total, err = decimal.NewFromString(*total); err != nil {
					return err
				}
			}
			d.Items = paymentItems(items, provider == EInvoiceProvider)
			scanPaymentText(&d, text)
			d.PaymentSource, d.Confidence = "text", 0.6
			applyEPC(&d, epc)
			if !d.Total.IsPositive() {
				continue
			}
			out = append(out, d)
		}
		return rows.Err()
	})
	return out, err
}

func paymentItems(raw []byte, einvoice bool) []PaymentItem {
	var items []struct {
		Desc    string       `json:"desc"`
		Qty     *float64     `json:"qty"`
		Amount  *string      `json:"amount"`
		VATRate *json.Number `json:"vat_rate"`
	}
	if json.Unmarshal(raw, &items) != nil {
		return nil
	}
	out := make([]PaymentItem, 0, len(items))
	for _, it := range items {
		pi := PaymentItem{Desc: it.Desc, Qty: it.Qty, Net: einvoice}
		if it.Amount != nil {
			if v, err := decimal.NewFromString(*it.Amount); err == nil {
				pi.Amount = &v
			}
		}
		if einvoice && it.VATRate != nil {
			if r, err := decimal.NewFromString(it.VATRate.String()); err == nil {
				pi.VATRate = &r
			}
		}
		out = append(out, pi)
	}
	return out
}

// ---- reading the transcription (deterministic) ----

// The payment wordings are the pack's (documents.patterns, references.go): payment.ref, the
// invoice and order numbers («Rechnungsnummer: RE-2026-0042», «Invoice #INV-889»: one purchase);
// payment.account_ref, customer and contract numbers («Kundennummer 123456», «Customer ID»: the
// issuer's customer, the same on every bill); payment.card_last4; payment.paid («bereits bezahlt»,
// «payment received»), which right after payment.not_paid_before is a request or a denial; and
// payment.hint.<hint> for the hints of paymentHints. The IBAN is a format, the same everywhere.
var (
	docRef        = patternRef(patPaymentRef)
	docAccountRef = patternRef(patPaymentAccountRef)
	docIBAN       = regexp.MustCompile(`\b([A-Z]{2}\d{2}(?:\s?[A-Z0-9]{4}){3,7}(?:\s?[A-Z0-9]{1,4})?)\b`)
	docLast4      = patternRef(patPaymentLast4)
	docPaid       = patternRef(patPaymentPaid)
	notPaidBefore = patternRef(patPaymentNotPaid)
)

// scanPaymentText fills the payment facts a transcription states.
func scanPaymentText(d *PaymentDocument, text string) {
	if text == "" {
		return
	}
	seen := map[string]bool{}
	for _, m := range docRef.FindAllStringSubmatch(text, 8) {
		ref := strings.ToUpper(strings.Trim(m[1], "-/"))
		if len(ref) >= 4 && strings.ContainsAny(ref, "0123456789") && !seen[ref] {
			seen[ref] = true
			d.Refs = append(d.Refs, ref)
		}
	}
	for _, m := range docAccountRef.FindAllStringSubmatch(text, 4) {
		ref := strings.ToUpper(strings.Trim(m[1], "-/"))
		if len(ref) >= 4 && strings.ContainsAny(ref, "0123456789") && !seen[ref] {
			seen[ref] = true
			d.AccountRefs = append(d.AccountRefs, ref)
		}
	}
	for _, m := range docIBAN.FindAllStringSubmatch(text, 4) {
		iban := strings.ReplaceAll(m[1], " ", "")
		if len(iban) >= 15 && len(iban) <= 34 && !seen[iban] {
			seen[iban] = true
			d.IBANs = append(d.IBANs, iban)
		}
	}
	if m := docLast4.FindStringSubmatch(text); m != nil {
		d.CardLast4 = m[1]
	}
	for _, h := range paymentHints {
		if docLex().pattern(patPaymentHint + h).MatchString(text) {
			d.PaymentHint = h
			break
		}
	}
	for _, m := range docPaid.FindAllStringIndex(text, 5) {
		if !notPaidBefore.MatchString(text[max(0, m[0]-20):m[0]]) {
			d.PaidStated = true
			break
		}
	}
}

// applyEPC lets a GiroCode overwrite what the text gave (§9.51): its IBAN, amount and reference
// are exact, so they come first and the amount replaces the extracted total. A letter that is no
// receipt or invoice (a Rundfunkbeitrag notice) becomes payable as an invoice.
func applyEPC(d *PaymentDocument, raw []byte) {
	if len(raw) == 0 {
		return
	}
	var f girocode.Found
	if json.Unmarshal(raw, &f) != nil || f.IBAN == "" {
		return
	}
	d.EPC = &f
	d.PaymentSource, d.Confidence = "epc", 1
	if d.Kind != "receipt" && d.Kind != "invoice" {
		d.Kind = "invoice"
	}
	if f.Amount != nil && f.Amount.IsPositive() {
		d.Total, d.Currency = *f.Amount, "EUR"
	}
	if d.Issuer == "" {
		d.Issuer = f.Name
	}
	d.IBANs = prepend(d.IBANs, f.IBAN)
	refs := f.Refs()
	for i := len(refs) - 1; i >= 0; i-- {
		d.Refs = prepend(d.Refs, refs[i])
	}
	if d.PaymentHint == "" {
		d.PaymentHint = "transfer"
	}
}

func prepend(list []string, v string) []string {
	out := []string{v}
	for _, x := range list {
		if x != v {
			out = append(out, x)
		}
	}
	return out
}
