package fees

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	invport "github.com/siriusfreak/lifeholder/internal/invest/port"
	subport "github.com/siriusfreak/lifeholder/internal/subscriptions/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Kinds of fee (fee_items.kind), in the order the page lists them.
const (
	KindAccount     = "account"      // Kontoführung, Kontopaket, Rechnungsabschluss, Buchungsposten
	KindCard        = "card"         // card yearly/monthly fees
	KindFX          = "fx"           // Auslandseinsatzentgelt / currency conversion fee the bank printed
	KindFXMarkup    = "fx_markup"    // the booking cost more than the foreign amount at the ECB rate
	KindATM         = "atm"          // cash withdrawal fees
	KindPayment     = "payment"      // PayPal / Klarna fees
	KindReturnDebit = "return_debit" // Rücklastschrift fees
	KindDunning     = "dunning"      // Mahngebühren, Inkassokosten
	KindBroker      = "broker"       // broker commissions and fees
	KindPriceRise   = "price_rise"   // what a subscription's price rise cost since it
	KindInstalment  = "instalment"   // Ratenzuschlag of an insurance paid in instalments (estimate)
	KindOther       = "other"        // booked as a fee (category fees.*) and none of the above
)

// Kinds lists every kind in page order.
var Kinds = []string{KindAccount, KindCard, KindFX, KindFXMarkup, KindATM, KindPayment, KindReturnDebit, KindDunning,
	KindBroker, KindPriceRise, KindInstalment, KindOther}

// Source kinds of an item.
const (
	SourceTransaction  = "transaction"
	SourceBrokerEvent  = "broker_event"
	SourceDunning      = "dunning_letter"
	SourceSubscription = "subscription"
)

// Hint codes («что сделать»).
const (
	HintFreeAccount = "free_account" // account fees: a free account / a cheaper Kontomodell
	HintCardFee     = "card_fee"     // a card's yearly fee: a free card or downgrade
	HintFXCard      = "fx_card"      // FX fees and markups: pay abroad with a card without them
	HintPayPalFX    = "paypal_fx"    // PayPal converted: let the card issuer convert
	HintATM         = "atm"          // ATM fees: own/partner ATMs or a card that withdraws for free
	HintPayment     = "payment"      // PayPal/Klarna fees: pay directly
	HintReturnDebit = "return_debit" // Rücklastschrift: cover direct debits / a balance alert
	HintDunning     = "dunning"      // Mahngebühren: pay on time, check the letters
	HintBroker      = "broker"       // broker fees: Sparplan / fewer small orders / a cheaper broker
	HintPriceRise   = "price_rise"   // a price rise: Sonderkündigungsrecht / compare
	HintPayYearly   = "pay_yearly"   // Ratenzuschlag: pay yearly
)

// SubjectHint is the tasks / refs kind of a hint; SubjectAudit the subject of the module's event.
const (
	SubjectHint  = "fee_hint"
	SubjectAudit = "fee_audit"
)

// KindUpdated is the module's event (ids only): a member's run changed their fees or hints.
const KindUpdated = "fees.updated"

// KindSpecs declares the module's events.
func KindSpecs() []events.KindSpec {
	return []events.KindSpec{{Kind: KindUpdated, SubjectKind: SubjectAudit,
		Description: "a member's fee audit changed their fees or hints (ids only; household when shared rows changed)"}}
}

// Errors the HTTP layer maps.
var (
	ErrNotFound = errors.New("fees: not found")
	ErrInvalid  = errors.New("fees: invalid input")
)

// Item is one fee.
type Item struct {
	ID           uuid.UUID
	OwnerID      uuid.UUID
	Visibility   scope.Visibility
	Kind         string
	SourceKind   string
	SourceID     uuid.UUID
	AccountKey   string
	AccountLabel string
	Counterparty string
	BookedOn     time.Time
	Amount       decimal.Decimal
	Estimated    bool
	Claimed      bool
	Detail       string
	FX           *FXCheck
	Dismissed    bool
	SeenAt       time.Time
}

// FXCheck is how an FX markup was computed.
type FXCheck struct {
	Currency string
	Amount   decimal.Decimal
	BankRate decimal.Decimal // zero: the bank printed none
	ECBRate  decimal.Decimal
	ECBDay   time.Time
}

// Hint is one «что сделать».
type Hint struct {
	ID           uuid.UUID
	OwnerID      uuid.UUID
	Visibility   scope.Visibility
	Code         string
	AccountKey   string
	AccountLabel string
	Paid         decimal.Decimal
	Saving       decimal.Decimal
	Count        int
	AltKey       string
	AltLabel     string
	Dismissed    bool
	TaskKey      string
}

// ---- ports ----

// DB runs fn in the caller's scope.
type DB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
}

// ModuleDB adds the system path for the daily fan-out.
type ModuleDB interface {
	DB
	AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error
}

// Inserter enqueues jobs inside a transaction.
type Inserter interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// JobClient is Inserter plus batch inserts (the fan-out).
type JobClient interface {
	Inserter
	InsertManyTx(ctx context.Context, tx pgx.Tx, params []river.InsertManyParams) ([]*rivertype.JobInsertResult, error)
}

// Tasks creates and closes to-dos (tasks/port).
type Tasks interface {
	tasksport.Creator
	tasksport.Closer
}

// Bookings are finance's payments (finance/port.FeeBookings).
type Bookings = finport.FeeBookings

// Brokers are invest's broker fees (invest/port.FeeReader).
type Brokers = invport.FeeReader

// Subscriptions are the subscriptions module's price changes (subscriptions/port.Reviewer) and
// confirmed subscriptions with their cadence (subscriptions/port.Planner).
type Subscriptions interface {
	subport.Reviewer
	subport.Planner
}

// DunningFee is the fees a dunning letter asks for: the newest letter of a case (earlier letters'
// fees are repeated in it). Letters are private to their owner (§9.42).
type DunningFee struct {
	LetterID uuid.UUID
	Creditor string
	Day      time.Time
	// Fees = Mahngebühren + Inkassokosten + other costs (interest is no fee).
	Fees decimal.Decimal
	// Paid: the letter is paid (by the owner's mark or a matched payment); PaymentTxID the booking.
	Paid        bool
	PaymentTxID *uuid.UUID
	// Contested: the owner disputed the letter or it was settled otherwise (withdrawn, agreed):
	// its fees are not owed and do not count, but its payment booking is still the claim's.
	Contested bool
}

// Dunning reads the caller's own dunning letters (cmd adapter over the dunning module).
type Dunning interface {
	DunningFees(ctx context.Context, s scope.Scope) ([]DunningFee, error)
}

// Rates gives ECB euro foreign exchange reference rates (units of currency per 1 EUR) by day
// ("2006-01-02") for [from, to]; days without a fixing are absent. Read in the caller's scope.
type Rates interface {
	Rates(ctx context.Context, sc scope.Scope, currency string, from, to time.Time) (map[string]decimal.Decimal, error)
}
