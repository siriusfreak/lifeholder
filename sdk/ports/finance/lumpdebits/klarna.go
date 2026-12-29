package lumpdebits

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	mailport "github.com/siriusfreak/lifeholder/sdk/ports/mail"
)

// LumpBooking is what one of the owner's negative bank bookings is to an intermediary.
type LumpBooking int

const (
	// LumpNone: not the intermediary's, or nothing a split is about.
	LumpNone LumpBooking = iota
	// LumpDebitBooking: a lump debit, several orders collected without a shop's name.
	LumpDebitBooking
	// LumpShopBooking: the intermediary's booking of one order, naming its shop («Purchase at
	// Beispielsoft»): the payment of that order is not a lump debit's.
	LumpShopBooking
)

// Why a lump debit was not split (the review's reason; the API's values).
const (
	LumpNoMails      = "no_mails"            // no bank-paid payment mails around it
	LumpNoExactSum   = "no_exact_sum"        // no set of them sums to the debit
	LumpAmbiguous    = "ambiguous"           // more than one set does
	LumpTooMany      = "too_many_candidates" // too many payments to try every set
	LumpSingleOrder  = "single_order"        // one order paid it: a receipt match, not a split
	LumpTooManyParts = "too_many_parts"      // more orders than a split holds
)

// LumpDebit is one of the owner's bookings that may be a lump debit.
type LumpDebit struct {
	ID        uuid.UUID
	AccountID uuid.UUID
	Date      time.Time
	Amount    decimal.Decimal // negative
	IBAN      string          // of the account it was booked on; "" without one
	Category  string
	Shared    bool
}

// LumpShop is one of the intermediary's bookings that names its shop.
type LumpShop struct {
	Date   time.Time
	Amount decimal.Decimal // positive
}

// LumpOrder is one order's payment from the bank, as the intermediary's mails tell it.
type LumpOrder struct {
	Key          string          // the order's identity across its mails
	Shop         string          // the shop's name, as the mail writes it (the owner's mail, §9.11)
	Amount       decimal.Decimal // positive, what the bank paid
	Day          time.Time       // the first mail day about this payment
	ExtractionID uuid.UUID       // the receipt (or invoice) to link; Nil when the mail gave none
	EmailID      uuid.UUID
	OrderRef     string
	OrderedOn    *time.Time
	Method       string
	Digits       string // the bank account's last digits the mail names; "" when none
}

// LumpMatch is what the matching says about one lump debit.
type LumpMatch struct {
	Debit      LumpDebit
	Reason     string      // "" when Parts paid it, else one of the Lump* reasons
	Parts      []LumpOrder // the orders that sum to the debit, by day and shop
	Candidates []LumpOrder // the payments around it, for the review
}

// LumpDebitSplitter is the extension point of a payment intermediary that collects several orders
// with one debit (ADR 0001 §4: a plugin contributes it to finance; plugins/klarna does). Every
// method is pure: finance hands it the owner's own bookings and mails and does the reading, the
// planning and the writing.
type LumpDebitSplitter interface {
	// Name is the intermediary's name in a plan's summary («Klarna»).
	Name() string
	// CounterpartyLike preselects the bookings Booking is asked about: an SQL ILIKE pattern of
	// their counterparty («%klarna%»).
	CounterpartyLike() string
	// Booking says what one of the owner's bank bookings (amount negative) is.
	Booking(counterparty, purpose string, amount decimal.Decimal) LumpBooking
	// MailWindow is how many days before the first debit and after the last the intermediary's
	// mails are read.
	MailWindow() (before, after int)
	// Orders turns the owner's mails from the intermediary into the orders' bank payments.
	Orders(mails []mailport.KlarnaMail) []LumpOrder
	// Match matches each debit to the orders it paid. shops are the intermediary's bookings that
	// name their shop; decided names receipts already bound elsewhere (matched or paid otherwise),
	// whose orders are out; a debit more than maxParts orders paid is not split (LumpTooManyParts).
	Match(debits []LumpDebit, orders []LumpOrder, shops []LumpShop, decided map[uuid.UUID]bool, maxParts int) []LumpMatch
	// OrderBooking is the booking an order would have been on its own, for its category
	// («Klarna Bank AB», «Purchase at <shop>»).
	OrderBooking(shop string) (counterparty, purpose string)
}
