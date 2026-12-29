package finance

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// FeeBooking is one payment as the fee audit (internal/fees, §9.46) sees it: the account it was
// booked on (with its kind and bank), the texts a fee is recognised by and, when the bank's own
// record shows a currency conversion, the foreign amount. Amount is signed (payments < 0).
type FeeBooking struct {
	ID        uuid.UUID
	OwnerID   uuid.UUID
	AccountID uuid.UUID
	// AccountName and BankName name the account; AccountKind is accounts.kind (checking, savings,
	// card, wallet, bnpl, other).
	AccountName string
	BankName    string
	AccountKind string
	// Shared marks a booking on a household account.
	Shared      bool
	BookingDate time.Time
	ValueDate   *time.Time
	Amount      decimal.Decimal
	Currency    string
	Name        string // display name (counterparty or the derived name)
	Purpose     string
	BankTxCode  string
	MCC         string
	CategoryKey string
	// Foreign is the conversion the bank recorded (nil: none, or the booking is in EUR at both ends).
	Foreign *ForeignAmount
}

// ForeignAmount is the original side of a converted card payment.
type ForeignAmount struct {
	// Amount (positive) in Currency (ISO 4217, not EUR).
	Amount   decimal.Decimal
	Currency string
	// Rate is the bank's rate in units of Currency per 1 EUR when it printed one (zero: unknown).
	Rate decimal.Decimal
	// Fee is a conversion fee the bank put into the same booking (Amex «Provision», a purpose's
	// «Auslandseinsatzentgelt 0,44»), in EUR; zero when none was printed.
	Fee decimal.Decimal
}

// FeeBookingFilter selects the caller's payments for the fee audit.
type FeeBookingFilter struct {
	// From and To bound the booking day (both inclusive).
	From, To time.Time
	// OwnOnly keeps the caller's own bookings (a member's run audits its own accounts; the spouse's
	// shared ones are audited by the spouse's run).
	OwnOnly bool
}

// FeeBookings is what finance offers the fee audit, in the caller's scope (RLS decides): payments
// (amount < 0) that are not transfers between own accounts, oldest first.
type FeeBookings interface {
	FeeBookings(ctx context.Context, s scope.Scope, f FeeBookingFilter) ([]FeeBooking, error)
}
