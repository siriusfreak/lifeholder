// Package finance is finance's published port: balances, statements, the cash book, merchant
// catalogues.
//
// What other modules may import from finance (§9.7). The tax module reads yearly
// totals per category and the transactions tagged as tax relevant, always in the caller's scope
// (RLS decides what is visible: the caller's own and the household's shared transactions).
//
// Its declarations moved here from internal/finance/port (roadmap F10b), which aliases them for the
// module and the core.
//
// Stability: experimental
package finance

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Tax tags a transaction may carry (finance.TaxTag values).
const (
	TagWerbungskosten   = "werbungskosten"
	TagVorsorge         = "vorsorge"
	TagSpende           = "spende"
	TagKirchensteuer    = "kirchensteuer"
	TagKinderbetreuung  = "kinderbetreuung"
	TagHaushaltsnah35a  = "haushaltsnah_35a"
	TagHandwerker35a    = "handwerker_35a"
	TagKrankheitskosten = "krankheitskosten"
	TagKapital          = "kapital"
)

// CategoryTotal is the sum of one category for one payer. Amounts are signed (expenses are
// negative), EUR only, transfers between own accounts excluded.
type CategoryTotal struct {
	// CategoryKey as requested (a parent key sums its children), or the transaction's own key
	// when Totals was called without keys.
	CategoryKey string
	// OwnerID is whose account paid; Shared marks a joint (household) account.
	OwnerID uuid.UUID
	Shared  bool
	Amount  decimal.Decimal
	Count   int
}

// TaxRelevantTx is one transaction with a tax tag, with what a tax rule needs to judge it.
type TaxRelevantTx struct {
	ID               uuid.UUID
	OwnerID          uuid.UUID
	AccountID        uuid.UUID
	Shared           bool
	BookingDate      time.Time
	Amount           decimal.Decimal
	Currency         string
	Counterparty     string
	CounterpartyIBAN string
	Purpose          string
	CategoryKey      string
	TaxTag           string
	// CategorySource is how the category was found (rule, merchant, user_rule, knn, llm, user);
	// Confirmed is true when a person set it or a rule they wrote did.
	CategorySource string
	Confirmed      bool
	Confidence     float64
}

// TaxReader is what finance offers the tax module.
type TaxReader interface {
	Totals(ctx context.Context, s scope.Scope, year int, categoryKeys []string) ([]CategoryTotal, error)
	ListTaxRelevant(ctx context.Context, s scope.Scope, year int) ([]TaxRelevantTx, error)
}

// Booking is one transaction as the subscriptions detector sees it: the fields that identify who
// was paid (SEPA creditor id and mandate, IBAN, names) and the mail receipts the matcher linked to
// it, always in the caller's scope.
type Booking struct {
	ID          uuid.UUID
	OwnerID     uuid.UUID
	AccountID   uuid.UUID
	AccountName string
	// Shared marks a booking on a household account (visible to both members).
	Shared      bool
	BookingDate time.Time
	// Amount is signed: payments are negative.
	Amount           decimal.Decimal
	Currency         string
	Name             string // display name (counterparty or the derived name)
	CounterpartyIBAN string
	CreditorID       string
	MandateRef       string
	Purpose          string
	MerchantKey      string
	MerchantName     string
	CategoryKey      string
	IsTransfer       bool
	// Payables are the mail extractions linked to the booking as its payment (evidence_links
	// mail_extraction → transaction, role payment) that the caller can see.
	Payables []LinkedPayable
}

// LinkedPayable is a receipt, invoice or order the matcher linked to a booking.
type LinkedPayable struct {
	ExtractionID uuid.UUID
	OwnerID      uuid.UUID
	Shared       bool
}

// BookingFilter selects bookings visible in the caller's scope.
type BookingFilter struct {
	// Since is the first booking day; zero = everything.
	Since time.Time
	// OwnOnly keeps the caller's own bookings.
	OwnOnly bool
}

// AccountRef names an account visible to the caller.
type AccountRef struct {
	ID       uuid.UUID
	OwnerID  uuid.UUID
	Name     string
	BankName string
	IBANTail string
	Shared   bool
}

// Bookings is what finance offers the subscriptions module.
type Bookings interface {
	Bookings(ctx context.Context, s scope.Scope, f BookingFilter) ([]Booking, error)
	BookingAccounts(ctx context.Context, s scope.Scope) ([]AccountRef, error)
}

// UndisclosedDay is what the caller may know about the bookings of a shared account that its owner
// hid from the caller (finance hide.go): their sum on one day, in the account's currency, and
// nothing else. Readers that walk a shared account's balance back from the bank's figure add these,
// so their history agrees with the bank's balance without showing the hidden bookings.
type UndisclosedDay struct {
	AccountID uuid.UUID
	Day       time.Time
	Currency  string
	Amount    decimal.Decimal
}

// Undisclosed is what finance offers readers of shared accounts' balances (net worth).
type Undisclosed interface {
	// UndisclosedDays are the sums from since on (zero: all); empty for the owner of the accounts.
	UndisclosedDays(ctx context.Context, s scope.Scope, since time.Time) ([]UndisclosedDay, error)
}

// Feed health statuses (AccountHealth.Status), worst first.
const (
	HealthStale = "stale" // no successful sync for 72 hours while the consent is active
	HealthDrift = "drift" // the bank's balance and the stored bookings disagree on two syncs in a row
	HealthGap   = "gap"   // no booking for much longer than usual
	HealthOK    = "ok"
)

// AccountHealth is the bank feed state of one account visible to the caller (§9.24).
type AccountHealth struct {
	AccountID uuid.UUID
	OwnerID   uuid.UUID
	Shared    bool
	Status    string
	CheckedAt time.Time
	// Balance is the bank's last reported balance (at BalanceAt); Drift the difference to the stored
	// bookings while Status is drift.
	Balance      *decimal.Decimal
	BalanceAt    *time.Time
	Drift        *decimal.Decimal
	LastSyncedAt *time.Time
	StaleSince   *time.Time
	// Reliable is false while the balance must not be projected from (stale or drifting).
	Reliable bool
}

// FeedHealth is what finance offers modules that build on account balances (the forecast): an
// account without a row has not been checked yet and counts as unknown.
type FeedHealth interface {
	AccountHealth(ctx context.Context, s scope.Scope) ([]AccountHealth, error)
}

// Account kinds of an Outflow: what kind of account booked it.
const (
	AccountBank   = "bank"
	AccountKlarna = "klarna"
	AccountCard   = "card"
)

// Outflow is one booking as the tax purchase register sees it: who was paid, from which kind of
// account, and how finance categorised it. Amount is signed (payments are negative).
type Outflow struct {
	ID        uuid.UUID
	OwnerID   uuid.UUID
	AccountID uuid.UUID
	// Shared marks a booking on a household account.
	Shared bool
	// AccountKind is AccountBank, AccountKlarna or AccountCard (from the account's bank and name), or
	// AccountCash for a cash wallet's entry (§9.48).
	AccountKind      string
	BookingDate      time.Time
	Amount           decimal.Decimal
	Currency         string
	Name             string // display name (counterparty or the derived name)
	Purpose          string
	CounterpartyIBAN string
	CreditorID       string
	MandateRef       string
	MerchantKey      string
	MerchantName     string
	CategoryKey      string
	TaxTag           string
	IsTransfer       bool
	// StoryNet is how the booking counts in its «история» (finance stories, roadmap §9.17):
	// StoryNetPurchase — a refund, a reimbursement or the return of one, netted against the
	// purchase StoryAnchor; StoryNetNone — a loan to a person and its repayment, counted nowhere;
	// "" — no story, or the booking counts as it is (the anchor itself). Visible stories only
	// (a private story of the spouse says nothing).
	StoryNet    string
	StoryAnchor uuid.UUID
	// StoryShared says the story row is household-visible (a story with a private end is private):
	// a household-scope reader nets only by shared stories, so both spouses see the same figures.
	StoryShared bool
	// Hidden marks the caller's own booking of a shared account that the caller hid from the other
	// member (finance hide.go): Shared is false (it is private, and so is whatever a reader derives
	// from it), but the money is the shared account's. Never true for the other member, who does
	// not read it at all.
	Hidden bool
	// Parts is the booking's split by line items (§9.47), empty when it is not split. The parts sum
	// to Amount; CategoryKey is then the largest part's and TaxTag is empty (the parts carry theirs).
	// A reader that counts by category counts the parts instead of the booking (Portions).
	Parts []OutflowPart
}

// OutflowPart is one part of a split booking. Amount is signed like the booking.
type OutflowPart struct {
	CategoryKey string
	Amount      decimal.Decimal
	TaxTag      string
	// PersonID is the member whose spending the part is (uuid.Nil: the household's / the owner's).
	PersonID uuid.UUID
	// Remainder: what the receipt's lines did not explain (discounts, deposit, shipping).
	Remainder bool
	// Label is the item name, only when the caller may see it ("" otherwise); LabelShared says it
	// is household-visible (a private label must not reach a shared derived row).
	Label       string
	LabelShared bool
	// ItemIndex is the receipt line the part was taken from (-1: none); SourceID is that receipt
	// (the mail extraction or the document; uuid.Nil: none or a name the caller may not see).
	ItemIndex int
	SourceID  uuid.UUID
}

// Portions returns how the booking counts by category: its parts when it is split, else one part
// that is the booking itself. The amounts always sum to Amount, so nothing counts twice.
func (o Outflow) Portions() []OutflowPart {
	if len(o.Parts) > 0 {
		return o.Parts
	}
	return []OutflowPart{{CategoryKey: o.CategoryKey, Amount: o.Amount, TaxTag: o.TaxTag, ItemIndex: -1}}
}

// Outflow.StoryNet values.
const (
	StoryNetPurchase = "purchase"
	StoryNetNone     = "none"
)

// OutflowFilter selects bookings visible in the caller's scope.
type OutflowFilter struct {
	// From and To bound the booking day (both inclusive); a zero value leaves that side open.
	From, To time.Time
	// OwnOnly keeps the caller's own bookings in the range scan.
	OwnOnly bool
	// WithInflows also returns positive bookings (refunds); by default only payments (< 0).
	WithInflows bool
	// IDs adds these bookings whatever their date, owner or sign, when the caller can see them (a
	// spouse's shared-account booking that one of the caller's own receipts is linked to). With IDs
	// set and From and To both zero, only IDs are returned.
	IDs []uuid.UUID
}

// Receipt match statuses (the matcher's verdict per mail extraction).
const (
	MatchMatched   = "matched"
	MatchUnmatched = "unmatched"
	MatchPaidOther = "paid_other"
	MatchAwaiting  = "awaiting"
)

// ReceiptMatch is the matcher's verdict on one receipt, invoice or order: Status is one of the
// Match* values; PaidMethod (cash|card|other) is set only for MatchPaidOther; Reason is the
// matcher's reason code for an unmatched one ("" otherwise).
type ReceiptMatch struct {
	Status     string
	PaidMethod string
	Reason     string
	Manual     bool
}

// TaxPurchases is what finance offers the tax purchase and insurance registers, always in the
// caller's scope.
type TaxPurchases interface {
	Outflows(ctx context.Context, s scope.Scope, f OutflowFilter) ([]Outflow, error)
	// ReceiptMatches returns the verdicts the caller can see for these extractions; one without a
	// verdict (not checked yet) is absent from the map.
	ReceiptMatches(ctx context.Context, s scope.Scope, extractionIDs []uuid.UUID) (map[uuid.UUID]ReceiptMatch, error)
}

// PaymentCategories is what finance offers the price history (§9.44): the category of the booking
// a receipt (a mail extraction or a document) was linked to as its payment, in the caller's scope
// (a link the caller cannot see says nothing). Sources without a visible categorised payment are
// absent from the map.
type PaymentCategories interface {
	PaymentCategories(ctx context.Context, s scope.Scope, sourceIDs []uuid.UUID) (map[uuid.UUID]string, error)
}
