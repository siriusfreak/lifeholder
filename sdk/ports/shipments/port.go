// Package shipments is shipments' published port: recording parcels and refunds, the kit of carrier
// adapters and the extension point carrier plugins contribute to (Adapter).
//
// What other modules may import from shipments (§9.7): the mail module hands over
// parcels and orders it found in its owner's mail, and other modules read refunded returns
// (Refunds), without depending on shipments' internals.
//
// Its declarations moved here from internal/shipments/port (roadmap F10b), which aliases them for
// the module and the core.
//
// Stability: experimental
package shipments

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// MailShipment is one parcel announced in a shop or carrier mail. Only ids and extracted facts
// cross the boundary, never the mail itself (§9.11).
type MailShipment struct {
	// TrackingNumber as printed; shipments normalises it.
	TrackingNumber string
	// Carrier id ("dhl", "hermes", ...) if the mail says so; "" lets shipments detect it.
	Carrier string
	// Status ("in_transit", "delivered", ...) if the mail reports one; "" = unknown.
	Status     string
	StatusText string
	At         *time.Time // when the mail says the status happened (else the mail's date)
	EmailID    uuid.UUID
	// The order, when the mail is a shop's order or shipping confirmation.
	Shop     string // "amazon", "zalando", "otto", "ebay", ...
	OrderRef string
	Items    []string
	Total    string // decimal string, e.g. "59.90"; "" if unknown
	Currency string
}

// Recorder records parcels from mail in the mailbox owner's scope (always private: the owner
// shares them explicitly). Calling it again for the same mail is a no-op.
type Recorder interface {
	RecordFromMail(ctx context.Context, s scope.Scope, m MailShipment) (uuid.UUID, error)
}

// Refund is a return whose money came back, as other modules (tax: the purchases register) see
// it. It is always the caller's own (returns are private).
type Refund struct {
	ReturnID uuid.UUID
	// OrderExtractionID is the order mail's extraction (mail_extraction id), if the order came from
	// mail; nil otherwise.
	OrderExtractionID *uuid.UUID
	Merchant          string
	OrderRef          string
	Item              string
	// TransactionID is the refund credit, if it was found on a connected account.
	TransactionID *uuid.UUID
	Amount        string // decimal string; "" when unknown
	RefundedOn    time.Time
}

// Refunds lets other modules read the caller's refunded returns since a day, in the caller's scope.
type Refunds interface {
	Refunds(ctx context.Context, s scope.Scope, since time.Time) ([]Refund, error)
}

// Deliveries tells when the caller's own orders arrived: the tax module dates a purchase by its
// delivery (the year of acquisition), read through mail's payables.
type Deliveries interface {
	// DeliveredAt returns, per order reference of one of the caller's own orders, when its last
	// delivered parcel arrived. References compare without case, spaces or punctuation; the map is
	// keyed by the reference as passed. An order with no delivered parcel is absent.
	DeliveredAt(ctx context.Context, s scope.Scope, orderRefs []string) (map[string]time.Time, error)
}
