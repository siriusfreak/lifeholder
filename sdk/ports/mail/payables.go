package mail

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Payable kinds: the extracted entities that stand for money paid or to pay.
const (
	PayableReceipt = "receipt"
	PayableInvoice = "invoice"
	PayableOrder   = "order"
)

// Payment hints: how the mail says it was (or will be) paid. "" = it does not say.
const (
	HintPayPal    = "paypal"
	HintKlarna    = "klarna"
	HintAmazonPay = "amazon_pay"
	HintApplePay  = "apple_pay"
	HintGooglePay = "google_pay"
	HintCard      = "card"
	HintCash      = "cash"
	HintDebit     = "direct_debit"
	HintTransfer  = "transfer"
)

// Payable is a receipt, invoice or order extracted from mail with a total, as the finance matcher
// and the Money UI see it. Everything about the source email (EmailID, Subject, Documents, MailDate,
// PaymentHint, DueOn) is filled only for the mailbox owner: the spouse never learns anything about
// the email of a shared receipt (§9.11).
type Payable struct {
	ID         uuid.UUID
	OwnerID    uuid.UUID
	OwnerName  string
	Visibility scope.Visibility
	Kind       string
	Merchant   string
	// Total is the absolute total; zero with NoTotal set when the extraction has none (only
	// returned with PayableFilter.IncludeNoTotal: orders often state no total).
	Total   decimal.Decimal
	NoTotal bool
	// Credit: the extracted total is negative (a refund or return mail read as a purchase); Total
	// is still its absolute value.
	Credit   bool
	Currency string
	// OccurredOn is the purchase, order or invoice date the mail states.
	OccurredOn *time.Time
	OrderRef   string
	Items      []PayableItem
	CreatedAt  time.Time

	// Owner only.
	EmailID      *uuid.UUID
	EmailSubject string
	// MailDate is the day the email arrived (in the household's zone): the date when the mail
	// states none.
	MailDate  *time.Time
	Documents []PayableDocument
	// DueOn is an invoice's payment deadline found in the mail text ("zahlbar bis 15.12.2026").
	DueOn *time.Time
	// PaymentHint is one of the Hint* values, only when Filter.WithHints was set.
	PaymentHint string
	// CardLast4 are the last four digits of the card the mail says was charged («Karte endet auf
	// 1234», «Visa •••• 1234»), only with Filter.WithHints.
	CardLast4 string
	// PaidStated: the mail says the amount is paid already («bereits bezahlt», «payment received»),
	// only with Filter.WithHints.
	PaidStated bool
	// DeliveredOn is the day (household zone) the last delivered parcel of the owner's order with
	// this OrderRef arrived (shipments, §9.9): the date of acquisition for tax. Owner only, nil
	// when unknown.
	DeliveredOn *time.Time
}

// Date is the payable's effective date: what the mail states, else the day it arrived.
func (p Payable) Date() *time.Time {
	if p.OccurredOn != nil {
		return p.OccurredOn
	}
	return p.MailDate
}

// PayableItem is one line of a receipt or order. Net and VATRate are set only for a document's
// e-invoice line (finance reads documents through this type too): Amount is then the net line
// total and VATRate its rate in percent (nil when not stated). Mail lines are gross.
type PayableItem struct {
	Desc    string
	Qty     *float64
	Amount  *decimal.Decimal
	Net     bool
	VATRate *decimal.Decimal
}

// PayableDocument is a PDF made from an attachment of the source email.
type PayableDocument struct {
	ID       uuid.UUID
	Filename string
}

// PayableFilter selects payables visible in the caller's scope (own and shared with the household).
type PayableFilter struct {
	// OwnOnly: only the caller's own (the matcher works on those).
	OwnOnly bool
	// IDs narrows to these extractions (nil = no narrowing).
	IDs []uuid.UUID
	// Kinds narrows to receipt/invoice/order; nil = all three.
	Kinds []string
	// WithHints reads the payment method from the mail text (owner only; costs a body scan).
	WithHints bool
	// IncludeNoTotal also returns extractions without a total (Payable.NoTotal).
	IncludeNoTotal bool
	// From and To bound the payable's Date (inclusive days); a zero value leaves that side open.
	// A payable without any date is never in a bounded range.
	From, To time.Time
}

// Payables is what mail offers the finance module: receipts, invoices and orders with a total,
// always read in the caller's scope (RLS decides what is visible).
type Payables interface {
	Payables(ctx context.Context, s scope.Scope, f PayableFilter) ([]Payable, error)
}

// ExtractionSharer lets the owner of a receipt, invoice or order share it with the household (or
// take it back), as the mail UI does: the source email never becomes visible. Only the owner may;
// anyone else gets an error.
type ExtractionSharer interface {
	ShareExtraction(ctx context.Context, s scope.Scope, id uuid.UUID, v scope.Visibility) error
}
