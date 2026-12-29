package finance

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// AccountBalance is a bank account visible to the caller with the balance the bank last reported
// (forecast starts from it and walks the bookings back for the net-worth timeline).
type AccountBalance struct {
	ID       uuid.UUID
	OwnerID  uuid.UUID
	Name     string
	BankName string
	IBANTail string
	// Kind is the account kind (checking, savings, card, wallet, bnpl, other).
	Kind     string
	Currency string
	// Shared marks a household account.
	Shared bool
	// Balance is nil when the bank reported none (a statement-only account without a balance).
	Balance   *decimal.Decimal
	BalanceAt *time.Time
}

// OpenInvoice is an invoice from the caller's own mail still awaiting payment. It always stays
// private to the caller (§9.11: merchant and amount come from a mail extraction).
type OpenInvoice struct {
	ExtractionID uuid.UUID
	Merchant     string
	// Amount is what is to pay (positive).
	Amount   decimal.Decimal
	Currency string
	// DueOn is the payment deadline the mail states; Date the invoice date (either may be nil).
	DueOn *time.Time
	Date  *time.Time
	// DirectDebit: the mail or document says it is collected by direct debit (SEPA-Lastschrift).
	DirectDebit bool
	// Document: ExtractionID is a document's id (a scanned or Drive invoice), not a mail extraction's.
	Document bool
	// PayByTask: the receipt matcher issued its «pay by» to-do (open, done, or deleted by the owner
	// since): the to-do stands for the invoice's deadline.
	PayByTask bool
}

// ForecastReader is what finance offers the forecast module, in the caller's scope.
type ForecastReader interface {
	AccountBalances(ctx context.Context, s scope.Scope) ([]AccountBalance, error)
	// OpenInvoices lists the caller's own invoices awaiting payment.
	OpenInvoices(ctx context.Context, s scope.Scope) ([]OpenInvoice, error)
}
