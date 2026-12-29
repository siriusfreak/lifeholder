package mail

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Klarna mail kinds: what a mail from Klarna says about one order.
const (
	// KlarnaFullPayment: «We got your full <shop> payment», «Full payment received for <shop>», «We
	// received your payment for <shop>»: the order is paid off.
	KlarnaFullPayment = "full_payment"
	// KlarnaInProgress: «Payment in progress for <shop>», «Zahlung in Bearbeitung für <shop>»: Klarna
	// is collecting the amount from the bank account.
	KlarnaInProgress = "in_progress"
	// KlarnaPaymentInfo: «Your payment information for <shop>», «Deine Zahlungsinformationen für
	// <shop>»: an order Klarna is to be paid for.
	KlarnaPaymentInfo = "payment_info"
)

// KlarnaMail is one of the owner's Klarna mails about an order, read from its text without a model
// (mail.ParseKlarna). Mail is private (§9.11): only the mailbox owner ever gets these.
type KlarnaMail struct {
	EmailID uuid.UUID
	// ExtractionID is the receipt, invoice or order extracted from the same mail (nil when the mail
	// gave none): the record a booking links to.
	ExtractionID   *uuid.UUID
	ExtractionKind string
	Kind           string // Klarna* above
	Shop           string
	// Amount is what this mail is about, in EUR: the payment just made («Your payment of €4.20 was
	// successful», else «Paid»), the amount being collected, or the amount to pay.
	Amount decimal.Decimal
	// Paid is the order's paid total («Paid €7.50»), Left what is left to pay; nil when not stated.
	Paid, Left *decimal.Decimal
	// Total is the order's total in EUR; OrigAmount/OrigCurrency the amount in the shop's currency
	// when it was another one («Order amount US$120.00»).
	Total        *decimal.Decimal
	OrigAmount   *decimal.Decimal
	OrigCurrency string
	OrderedOn    *time.Time
	OrderRef     string
	// PaymentOption is how the order is paid off («Pay in 30 days», «Später bezahlen»);
	// PaymentMethod what paid it («**** 1234», «Klarna balance»).
	PaymentOption string
	PaymentMethod string
	// BankDigits are the account digits the method or text names («**** 1234» → 1234); Balance:
	// paid from the Klarna balance (Klarna Guthaben / Klarna bank account), not a bank debit.
	BankDigits string
	Balance    bool
	// MailDay is the day the mail arrived (household zone): the payment's day for a full payment.
	MailDay time.Time
}

// KlarnaMails reads the caller's own Klarna mails about orders that arrived from..to (inclusive
// days in the household zone). Never anyone else's mail.
type KlarnaMails interface {
	KlarnaMails(ctx context.Context, s scope.Scope, from, to time.Time) ([]KlarnaMail, error)
}
