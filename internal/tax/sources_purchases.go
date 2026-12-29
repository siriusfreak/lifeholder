package tax

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Consumer ports of the purchase register (spec §4). The register is refreshed by jobs from these
// providers in the owner's scope; Evaluate reads only tax's own tables. Every source is optional:
// a nil source contributes nothing.

// MailPurchaseSource reads the caller's own receipts, orders and invoices (mail/port.Payables,
// OwnOnly, orders without a total included, with the payment hints).
type MailPurchaseSource interface {
	MailPurchases(ctx context.Context, s scope.Scope, f MailPurchaseFilter) ([]MailPurchase, error)
}

// MailPurchaseFilter bounds the payable date (inclusive days, zero = open); IDs narrows to these
// extractions (with IDs set and From/To zero, only the IDs are returned).
type MailPurchaseFilter struct {
	From, To time.Time
	IDs      []uuid.UUID
}

// MailPurchase is one receipt, order or invoice extracted from the caller's mail.
type MailPurchase struct {
	ID         uuid.UUID
	OwnerID    uuid.UUID
	Visibility scope.Visibility
	Kind       string // receipt | order | invoice
	Merchant   string
	OrderRef   string
	Currency   string
	Total      *decimal.Decimal // nil: the mail states none (orders often)
	Date       *time.Time       // what the mail states, else the day it arrived
	// DeliveredOn is the delivery day of the order (shipments): the acquisition date (G3).
	DeliveredOn *time.Time
	Items       []PurchaseItem
	DocumentIDs []uuid.UUID // PDFs made from the email's attachments
	PaymentHint string      // mail/port Hint* ("" = the mail does not say)
}

// PurchaseItem is one line of a receipt, order or document; nil fields are not stated.
type PurchaseItem struct {
	Desc    string
	Qty     *float64
	Amount  *decimal.Decimal // the line total
	VATRate *decimal.Decimal
	// Labour is an e-invoice's work-time flag (documents, §35a): true — the line is Arbeitskosten,
	// false — material or other costs; nil — the source does not say.
	Labour *bool
	// Net marks an e-invoice line whose Amount is net of VATRate (the document total is gross);
	// the register grosses it up before use (grossItems).
	Net bool
}

// DocumentPurchaseSource reads the caller's own receipt, invoice and insurance documents with
// their extracted fields (documents service), never the transcription.
type DocumentPurchaseSource interface {
	DocumentPurchases(ctx context.Context, s scope.Scope, from, to time.Time, ids []uuid.UUID) ([]DocumentPurchase, error)
	// InsuranceText is the document's transcription for the insurance-document pass, owner only.
	InsuranceText(ctx context.Context, s scope.Scope, id uuid.UUID) (string, error)
}

// DocumentPurchase is one of the caller's own extracted documents.
type DocumentPurchase struct {
	ID          uuid.UUID
	OwnerID     uuid.UUID
	Visibility  scope.Visibility
	DocType     string
	Title       string
	IssuerName  string
	IssuerVATID string
	Currency    string
	IssuedOn    *time.Time
	Total       *decimal.Decimal
	VAT         []VATPart
	Items       []PurchaseItem
	TaxCategory string // extraction tax_relevance.category ("none" when it saw none)
	TaxPerson   string // owner | spouse | joint | unknown
}

// VATPart is one VAT rate of a document with the VAT amount at that rate.
type VATPart struct {
	Rate   decimal.Decimal
	Amount decimal.Decimal
}

// BankOutflowSource reads bookings that may be purchases or insurance premiums (finance/port).
type BankOutflowSource interface {
	Outflows(ctx context.Context, s scope.Scope, f OutflowFilter) ([]Outflow, error)
}

// OutflowFilter: the range scan (From/To inclusive, OwnOnly), refunds with WithInflows, plus any
// visible booking by id (IDs; with From and To zero only those).
type OutflowFilter struct {
	From, To    time.Time
	OwnOnly     bool
	WithInflows bool
	IDs         []uuid.UUID
}

// Account kinds of an Outflow.
const (
	AccountBank   = "bank"
	AccountKlarna = "klarna"
	AccountCard   = "card"
	// AccountCash: a cash wallet's entry (§9.48), paid in cash.
	AccountCash = "cash"
)

// Outflow is one booking; Amount is signed (payments are negative).
type Outflow struct {
	ID          uuid.UUID
	OwnerID     uuid.UUID
	AccountID   uuid.UUID
	Shared      bool   // on a household account
	AccountKind string // AccountBank | AccountKlarna | AccountCard | AccountCash
	BookingDate time.Time
	Amount      decimal.Decimal
	Currency    string
	Name        string
	Purpose     string
	// CounterpartyIBAN is used only to group insurance premiums; never stored in clear.
	CounterpartyIBAN string
	CreditorID       string
	MandateRef       string
	MerchantKey      string
	MerchantName     string
	CategoryKey      string
	TaxTag           string
	IsTransfer       bool
	// Finance stories (how the booking nets in its «история»): StoryNone — a loan to a person or
	// its repayment, never a purchase; StoryOf — a refund, a reimbursement (employer, colleague) or
	// the return of one, netted against the purchase paid by the booking StoryOf (uuid.Nil: none).
	StoryNone bool
	StoryOf   uuid.UUID
	// Parts is the booking's split by line items (finance §9.47; empty when not split): each part's
	// category, tax tag and amount (signed like the booking), its item name when the caller may see
	// it (LabelShared: household-visible). A split booking's own TaxTag is empty.
	Parts []OutflowPart
}

// OutflowPart is one part of a split booking.
type OutflowPart struct {
	CategoryKey string
	Amount      decimal.Decimal
	TaxTag      string
	Label       string
	LabelShared bool
	Remainder   bool
	// SourceID and ItemIndex are the receipt line the part was taken from (uuid.Nil / -1: none):
	// the line gets the part's tax tag whatever its name became.
	SourceID  uuid.UUID
	ItemIndex int
}

// Receipt match statuses (the finance matcher's verdict per extraction).
const (
	MatchMatched   = "matched"
	MatchUnmatched = "unmatched"
	MatchPaidOther = "paid_other"
	MatchAwaiting  = "awaiting"
)

// OrderRefund is a return whose money came back (shipments, §9.21): the order mail's extraction
// and the refund credit found on a connected account.
type OrderRefund struct {
	OrderExtractionID uuid.UUID
	TransactionID     uuid.UUID
}

// OrderRefundSource reads the caller's refunded returns since a day (shipments/port.Refunds); only
// returns with both an order mail and a refund booking are given.
type OrderRefundSource interface {
	OrderRefunds(ctx context.Context, s scope.Scope, since time.Time) ([]OrderRefund, error)
}

// withOrderRefunds adds a refund link order extraction → refund booking for every refunded return
// of an order mail in the input. A booking that already has a link (a receipt's refund link, a
// payment link) keeps it, so a refund is never counted twice. A booking a finance story already
// nets against a purchase (StoryOf) stays with that purchase: the owner's story wins over the
// shipments heuristic, and the two never join two purchases into one.
func withOrderRefunds(links []paymentLink, mail []MailPurchase, outflows []Outflow, refunds []OrderRefund) []paymentLink {
	inMail := make(map[uuid.UUID]bool, len(mail))
	for _, m := range mail {
		inMail[m.ID] = true
	}
	linked := make(map[uuid.UUID]bool, len(links))
	for _, l := range links {
		linked[l.TxID] = true
	}
	for _, o := range outflows {
		if o.StoryOf != uuid.Nil {
			linked[o.ID] = true
		}
	}
	for _, r := range refunds {
		if r.TransactionID == uuid.Nil || !inMail[r.OrderExtractionID] || linked[r.TransactionID] {
			continue
		}
		linked[r.TransactionID] = true
		links = append(links, paymentLink{FromKind: memberExtraction, FromID: r.OrderExtractionID,
			TxID: r.TransactionID, Role: roleRefund, Visibility: scope.Private})
	}
	return links
}

// ReceiptMatchSource reads the matcher's verdicts for the caller's extractions (finance/port).
type ReceiptMatchSource interface {
	ReceiptMatches(ctx context.Context, s scope.Scope, extractionIDs []uuid.UUID) (map[uuid.UUID]ReceiptMatch, error)
}

// ReceiptMatch is one verdict: Status is a Match* value; PaidMethod (cash|card|other) only for
// MatchPaidOther.
type ReceiptMatch struct {
	Status     string
	PaidMethod string
}

// FXSource loads the ECB reference rates (fx/port, §9.53) a refresh converts foreign purchases
// with (§9.72), in the caller's scope.
type FXSource = fxport.Reader
