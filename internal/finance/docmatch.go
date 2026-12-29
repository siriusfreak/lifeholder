package finance

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Documents as a source of the receipt matcher. A receipt or invoice that is a document (a Drive
// scan, an upload, or a mail attachment whose email gave no receipt with a total) is matched like
// a mail receipt: its verdict lives in finance_receipt_matches (source 'document', extraction_id =
// the document id) and its links are evidence_links document → transaction (role payment/refund),
// both in the DOCUMENT OWNER's scope with the document's visibility (a link is household only when
// the booking is shared too). A mail attachment whose email has a receipt is that receipt's PDF:
// it is not matched twice. Documents' visibility changes reach the verdict and the links in the
// same transaction (DocumentDerived), as mail's share hook does for extractions.

// Receipt sources.
const (
	SourceMail     = "mail"
	SourceDocument = "document"
)

// SubjectDocument is the documents module's subject kind (verdicts and links of documents).
const SubjectDocument = "document"

// KindDocumentMatched is the event of a document's payment status (subject: the document).
const KindDocumentMatched = "finance.document_matched"

// DocumentPayables is the documents port of the receipt matcher (consumer-owned, §9.7): main wires
// it over documents.Service.PaymentDocuments. Always read in the caller's scope.
type DocumentPayables interface {
	PaymentDocuments(ctx context.Context, sc scope.Scope, f DocumentFilter) ([]PayDocument, error)
}

// DocumentFilter narrows PaymentDocuments.
type DocumentFilter struct {
	// OwnOnly: only the caller's own documents.
	OwnOnly bool
	// Facts: read the payment facts from the text (refs, IBANs, card, hint, «paid»); a listing
	// leaves them out (the transcription is large).
	Facts bool
	// IDs narrows to these documents (nil = no narrowing).
	IDs []uuid.UUID
}

// PayDocument is an extracted receipt or invoice document with a positive total.
type PayDocument struct {
	ID         uuid.UUID
	OwnerID    uuid.UUID
	Visibility scope.Visibility
	// Source is where the document came from: drive, upload, gmail.
	Source   string
	Kind     string // receipt or invoice
	Title    string
	Filename string
	Issuer   string
	Date     *time.Time
	Total    decimal.Decimal
	Currency string
	Items    []mailport.PayableItem
	Deadline *time.Time
	// Refs (invoice and order numbers: one purchase), AccountRefs (customer and contract numbers:
	// the merchant's customer) and IBANs the text names; CardLast4, PaymentHint and PaidStated as
	// the text states them.
	Refs        []string
	AccountRefs []string
	IBANs       []string
	CardLast4   string
	PaymentHint string
	PaidStated  bool
	CreatedAt   time.Time
}

// rcItem is one receipt, invoice or order of either source as the service handles it.
type rcItem struct {
	mailport.Payable
	Source string
	// DocSource is the document's origin (drive, upload, gmail) for Source document.
	DocSource   string
	Refs        []string
	AccountRefs []string
	IBANs       []string
	CardLast4   string
	// PaidStated: the text says it is paid already.
	PaidStated bool
}

// fromKind is the evidence_links kind of the payable's side.
func fromKind(source string) string {
	if source == SourceDocument {
		return SubjectDocument
	}
	return SubjectExtraction
}

// fromMail wraps mail payables.
func fromMail(ps []mailport.Payable) []rcItem {
	out := make([]rcItem, len(ps))
	for i, p := range ps {
		out[i] = rcItem{Payable: p, Source: SourceMail}
		if p.OrderRef != "" {
			out[i].Refs = []string{p.OrderRef}
		}
		out[i].CardLast4, out[i].PaidStated = p.CardLast4, p.PaidStated
	}
	return out
}

// fromDocument turns a document into a payable: the issuer is the merchant, the extraction's
// deadline an invoice's due date, the document itself its file.
func fromDocument(d PayDocument, ownerName string) rcItem {
	kind := mailport.PayableReceipt
	if d.Kind == mailport.PayableInvoice {
		kind = mailport.PayableInvoice
	}
	merchant := strings.TrimSpace(d.Issuer)
	if merchant == "" {
		merchant = d.Title
	}
	cur := d.Currency
	if cur == "" {
		cur = "EUR"
	}
	p := mailport.Payable{ID: d.ID, OwnerID: d.OwnerID, OwnerName: ownerName, Visibility: d.Visibility, Kind: kind,
		Merchant: merchant, Total: d.Total.Abs(), Currency: cur, OccurredOn: d.Date, Items: d.Items, CreatedAt: d.CreatedAt,
		Documents: []mailport.PayableDocument{{ID: d.ID, Filename: docFilename(d)}}, PaymentHint: d.PaymentHint}
	if kind == mailport.PayableInvoice && d.Deadline != nil && d.Date != nil && !d.Deadline.Before(*d.Date) &&
		!d.Deadline.After(d.Date.AddDate(0, 4, 0)) {
		p.DueOn = d.Deadline
	}
	if len(d.Refs) > 0 {
		p.OrderRef = d.Refs[0]
	} else if len(d.AccountRefs) > 0 {
		p.OrderRef = d.AccountRefs[0]
	}
	return rcItem{Payable: p, Source: SourceDocument, DocSource: d.Source, Refs: d.Refs, AccountRefs: d.AccountRefs, IBANs: d.IBANs,
		CardLast4: d.CardLast4, PaidStated: d.PaidStated}
}

func docFilename(d PayDocument) string {
	if d.Filename != "" {
		return d.Filename
	}
	return d.Title
}

// WithDocuments makes documents a source of the matcher (nil leaves them out).
func (r *ReceiptService) WithDocuments(docs DocumentPayables) *ReceiptService {
	r.docs = docs
	return r
}

// memberNames maps the household's members to their display names (documents carry no name).
func memberNames(ctx context.Context, tx pgx.Tx) (map[uuid.UUID]string, error) {
	rows, err := tx.Query(ctx, `SELECT id, display_name FROM users`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID]string{}
	for rows.Next() {
		var id uuid.UUID
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[id] = name
	}
	return out, rows.Err()
}

// documentPayables reads documents through the port as payables.
func (r *ReceiptService) documentPayables(ctx context.Context, sc scope.Scope, f DocumentFilter) ([]rcItem, error) {
	if r.docs == nil || (f.IDs != nil && len(f.IDs) == 0) {
		return nil, nil
	}
	ds, err := r.docs.PaymentDocuments(ctx, sc, f)
	if err != nil || len(ds) == 0 {
		return nil, err
	}
	var names map[uuid.UUID]string
	if err := r.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		names, err = memberNames(ctx, tx)
		return err
	}); err != nil {
		return nil, err
	}
	out := make([]rcItem, len(ds))
	for i, d := range ds {
		out[i] = fromDocument(d, names[d.OwnerID])
	}
	return out, nil
}

// ownPayables are what a matching run of sc works on: sc's own mail receipts and documents,
// without the documents that are the attachment of one of those mails (the same purchase). facts:
// with the documents' payment facts (a run needs them, a check for new input does not).
func (r *ReceiptService) ownPayables(ctx context.Context, sc scope.Scope, facts bool) ([]rcItem, error) {
	mail, err := r.src.Payables(ctx, sc, mailport.PayableFilter{OwnOnly: true})
	if err != nil {
		return nil, err
	}
	out := slices.DeleteFunc(fromMail(mail), func(p rcItem) bool { return !matchable(p) })
	docs, err := r.documentPayables(ctx, sc, DocumentFilter{OwnOnly: true, Facts: facts})
	if err != nil {
		return nil, err
	}
	attached := attachedDocs(mail)
	for _, d := range docs {
		if !attached[d.ID] && matchable(d) {
			out = append(out, d)
		}
	}
	return out, nil
}

// matchable: a payable with something to pay. A zero total («Ordered:» mails, free app-store
// receipts, gift receipts) has no booking, and a negative one is a refund read as a purchase:
// its credit is found as the refund of the matched purchase (pass 5), not as a payment.
func matchable(p rcItem) bool { return p.Total.IsPositive() && !p.Credit }

// attachedDocs are the documents attached to mail payables: those mails' receipts, not matched twice.
func attachedDocs(mail []mailport.Payable) map[uuid.UUID]bool {
	out := map[uuid.UUID]bool{}
	for _, p := range mail {
		for _, d := range p.Documents {
			out[d.ID] = true
		}
	}
	return out
}

// payablesByID reads the payables of either source among ids that sc sees. A document attached to
// a mail payable sc sees is that mail's receipt: it is no payable of its own (the matcher skips it,
// so a decision on it would be dropped by the next run).
func (r *ReceiptService) payablesByID(ctx context.Context, sc scope.Scope, ids []uuid.UUID) ([]rcItem, error) {
	mail, err := r.src.Payables(ctx, sc, mailport.PayableFilter{IDs: ids})
	if err != nil {
		return nil, err
	}
	out := fromMail(mail)
	var rest []uuid.UUID
	for _, id := range ids {
		if !slices.ContainsFunc(mail, func(p mailport.Payable) bool { return p.ID == id }) {
			rest = append(rest, id)
		}
	}
	if len(rest) == 0 {
		return out, nil
	}
	docs, err := r.documentPayables(ctx, sc, DocumentFilter{IDs: rest, Facts: true})
	if err != nil || len(docs) == 0 {
		return out, err
	}
	all, err := r.src.Payables(ctx, sc, mailport.PayableFilter{})
	if err != nil {
		return nil, err
	}
	attached := attachedDocs(all)
	for _, d := range docs {
		if !attached[d.ID] {
			out = append(out, d)
		}
	}
	return out, nil
}

// ---- derived rows of documents ----

// DocumentDerived keeps the verdicts and links of a document at its visibility: main adds it to
// documents.Deps.Derived, so sharing, unsharing or deleting a document carries them along in the
// same transaction (§9.1). The caller is the document's owner (documents checks), and only their
// rows move.
type DocumentDerived struct{}

// SetSubjectVisibility implements documents.Derived.
func (DocumentDerived) SetSubjectVisibility(ctx context.Context, tx pgx.Tx, subjectKind string, id uuid.UUID, v scope.Visibility) error {
	if subjectKind != SubjectDocument {
		return nil
	}
	if !v.Valid() {
		return fmt.Errorf("%w: visibility", ErrInvalid)
	}
	if err := lockMatchingTx(ctx, tx); err != nil {
		return err
	}
	return setDerivedVisibility(ctx, tx, SubjectDocument, id, v)
}

// DeleteSubject implements documents.Derived: the document's verdict and links go with it.
func (DocumentDerived) DeleteSubject(ctx context.Context, tx pgx.Tx, subjectKind string, id uuid.UUID) error {
	if subjectKind != SubjectDocument {
		return nil
	}
	if err := lockMatchingTx(ctx, tx); err != nil {
		return err
	}
	return deleteMatch(ctx, tx, id)
}

// ---- card numbers in bookings ----

// cardInText finds masked card numbers in a booking text: «Karte 1234», «XXXX1234», «**** 1234»,
// «Kartennr. …1234».
var cardInText = regexp.MustCompile(`(?i)(?:\bkarte(?:nnr|nnummer)?\.?|\bcard|x{4}|\*{2,}|…|\.{3})\s*[:#]?\s*(?:[x*]{0,12}\s?)(\d{4})\b`)

// lastDigits finds the trailing digits of an account name («Amex …1005», «Visa 4242»).
var lastDigits = regexp.MustCompile(`(\d{4})\s*$`)

// txCards are the card numbers a booking names: masked ones in its text, and a card account's
// last digits.
func txCards(text, accountKind, accountName string) []string {
	var out []string
	for _, m := range cardInText.FindAllStringSubmatch(text, 3) {
		if !slices.Contains(out, m[1]) {
			out = append(out, m[1])
		}
	}
	if AccountKind(accountKind) == KindCard {
		if m := lastDigits.FindStringSubmatch(accountName); m != nil && !slices.Contains(out, m[1]) {
			out = append(out, m[1])
		}
	}
	return out
}
