package mail

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Return signal kinds: what a shop's mail says about sending goods back (roadmap #14, G5).
const (
	// ReturnStarted: a return was registered, a label sent or the parcel dropped off
	// («Ihre Rücksendung», «Rücksendeetikett», «Your return of …», «Your return drop-off»).
	ReturnStarted = "return_started"
	// ReturnReceived: the shop says the returned goods arrived («Rücksendung eingegangen»).
	ReturnReceived = "return_received"
	// RefundIssued: the shop or PayPal says the money was refunded («Your refund for …»,
	// «Rückerstattung», «Refund confirmation for …»).
	RefundIssued = "refund"
)

// MailOrder is one order extraction of the caller's own mailbox (order confirmation, shipping or
// delivery mail with an order number), with what the warranty list needs. Mail is strictly
// private (§9.11): only the mailbox owner's orders are ever returned.
type MailOrder struct {
	ExtractionID uuid.UUID
	EmailID      uuid.UUID
	Merchant     string
	OrderRef     string
	Total        *decimal.Decimal
	Currency     string
	// OrderedOn is the date the mail states, else the day it arrived (household zone).
	OrderedOn time.Time
	Items     []PayableItem
	// DocumentID is the first PDF made from an attachment of the mail (an invoice), if any.
	DocumentID *uuid.UUID
	// GuaranteeMonths is a manufacturer's Garantie the mail text states for the goods
	// («2 Jahre Herstellergarantie», «3-year warranty»); 0 when it states none.
	GuaranteeMonths int
}

// ReturnSignal is one email of the caller's mailbox about a return or a refund. Only extracted
// facts cross the boundary, never the text.
type ReturnSignal struct {
	EmailID uuid.UUID
	Kind    string
	// Merchant is the mail extraction's merchant, else the shop the subject names
	// («Refund confirmation for Decathlon»), else the sender's display name or domain.
	Merchant     string
	SenderDomain string
	// OrderRef is an order number the mail names (Amazon «302-…», «Bestellnummer: …»); "" if none.
	OrderRef string
	// Item is the article the subject names («Your return of …»); "" if none.
	Item string
	// Amount is the refund amount the text states near the refund words; nil if none.
	Amount     *decimal.Decimal
	Currency   string
	ReceivedAt time.Time
}

// ReturnFilter narrows the scan.
type ReturnFilter struct {
	// Since is the first day of mail to scan; zero = all.
	Since time.Time
}

// PurchaseMail is what mail offers the shipments module for orders, returns and warranties: the
// caller's own order extractions and a deterministic scan (no LLM) of the caller's own mailbox for
// return and refund mails.
type PurchaseMail interface {
	Orders(ctx context.Context, s scope.Scope, since time.Time) ([]MailOrder, error)
	ReturnSignals(ctx context.Context, s scope.Scope, f ReturnFilter) ([]ReturnSignal, error)
}
