package subscriptions

import (
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Subject kinds of this module's records.
const (
	SubjectSubscription = "subscription"
	SubjectSignal       = "subscription_signal"
)

// Status is what a person decided about a subscription.
type Status string

const (
	StatusSuggested Status = "suggested" // found by the detector, not confirmed yet
	StatusActive    Status = "active"
	StatusIgnored   Status = "ignored" // not a subscription (or not interesting)
	StatusCancelled Status = "cancelled"
)

// Valid reports whether s is known.
func (s Status) Valid() bool {
	return s == StatusSuggested || s == StatusActive || s == StatusIgnored || s == StatusCancelled
}

// Counts reports whether the subscription is running (or may be): detection, deadlines and mail
// news are kept up to date for it.
func (s Status) Counts() bool { return s == StatusSuggested || s == StatusActive }

// InTotals reports whether the subscription counts in the money totals, the upcoming charges and
// the tax return: only a confirmed one (a suggestion may be a false positive).
func (s Status) InTotals() bool { return s == StatusActive }

// Origin says where a subscription was found.
type Origin string

const (
	OriginBank   Origin = "bank"
	OriginMail   Origin = "mail"
	OriginManual Origin = "manual"
)

// Category groups subscriptions (rent, insurance, telecom, ...).
type Category string

// Categories in display order.
var Categories = []Category{"rent", "insurance", "telecom", "streaming", "software", "news", "fitness", "utilities",
	"broadcast", "loan", "mobility", "membership", "other"}

// Valid reports whether c is known.
func (c Category) Valid() bool {
	for _, k := range Categories {
		if k == c {
			return true
		}
	}
	return false
}

// TaxKind marks a subscription for the tax return.
type TaxKind string

const (
	TaxVorsorge       TaxKind = "vorsorge"       // Sonstige Vorsorgeaufwendungen (§10 Abs. 1 Nr. 3a EStG)
	TaxWerbungskosten TaxKind = "werbungskosten" // work-use share of phone and internet (§9 EStG)
)

// Valid reports whether k is known ("" = not marked).
func (k TaxKind) Valid() bool { return k == "" || k == TaxVorsorge || k == TaxWerbungskosten }

// NoticeUnit is the unit of a notice period.
type NoticeUnit string

const (
	NoticeDays   NoticeUnit = "days"
	NoticeWeeks  NoticeUnit = "weeks"
	NoticeMonths NoticeUnit = "months"
)

// Valid reports whether u is known.
func (u NoticeUnit) Valid() bool { return u == NoticeDays || u == NoticeWeeks || u == NoticeMonths }

// Terms are a contract's Kündigung terms. Zero values mean "not stated".
type Terms struct {
	Start         *time.Time
	End           *time.Time // end of the current (or initial) term, when the contract states one
	MinTermMonths int        // Mindestlaufzeit from Start; 0 = none
	NoticeValue   int
	NoticeUnit    NoticeUnit
	// NoticeMonthEnd: the notice runs to the end of a calendar month («zum Monatsende»).
	NoticeMonthEnd bool
	// RenewalMonths: after the term the contract renews by this many months; 0 = it continues
	// indefinitely and can be cancelled any time with the notice.
	RenewalMonths int
	// Consumer: §309 Nr. 9 BGB applies (a consumer contract for regular goods or services).
	Consumer bool
	Source   string // manual | document | mail
	// Telecom: a telecommunications contract (§56 Abs. 3 TKG, from 1 December 2021): after the
	// initial term it runs on indefinitely and can be cancelled any time with at most one month's
	// notice, whenever it was concluded. Not stored: set from the category (withCategory).
	Telecom bool
}

// withCategory sets what the category says about the rules that apply to the terms.
func withCategory(t Terms, c Category) Terms {
	t.Telecom = c == "telecom"
	return t
}

// Set reports whether any term is known.
func (t Terms) Set() bool {
	return t.Start != nil || t.End != nil || t.MinTermMonths > 0 || t.NoticeValue > 0
}

// Subscription is a stored subscription with the caller-facing extras.
type Subscription struct {
	ID               uuid.UUID
	OwnerID          uuid.UUID
	HouseholdID      uuid.UUID
	Visibility       scope.Visibility
	Status           Status
	Origin           Origin
	DetectKey        string
	Name             string
	NameManual       bool
	Merchant         string
	CreditorID       string
	MandateRef       string
	Category         Category
	CatManual        bool
	AccountID        *uuid.UUID
	Amount           decimal.Decimal
	Currency         string
	AmountMan        bool
	Cadence          Cadence
	CadenceMan       bool
	Variable         bool
	Confidence       float64
	FirstCharge      *time.Time
	LastCharge       *time.Time
	NextCharge       *time.Time
	Terms            Terms
	TermsDocID       *uuid.UUID
	CancelBy         *time.Time
	TermEnd          *time.Time
	AnyTime          bool
	ReminderDays     int
	CalendarReminder bool
	RemindedFor      *time.Time
	CalendarFor      *time.Time
	CalendarProposal *uuid.UUID // the pending proposal for CalendarFor
	TaxKind          TaxKind
	WorkShare        *decimal.Decimal
	Notes            string
	CancelledOn      *time.Time
	CreatedAt        time.Time
	UpdatedAt        time.Time
	// MergedInto: this one is a duplicate absorbed by that subscription (hidden from lists; the
	// detection keeps matching its series to it, see merge.go).
	MergedInto   *uuid.UUID
	MergedManual bool
	// KeptApart: subscriptions a person split this one from; never merged with them again.
	KeptApart []uuid.UUID
	// Contract register (contracts.go): the mark a person set, what a Kündigung letter needs, and
	// the Kündigung itself once sent (and confirmed).
	Contract          bool
	ContractNumber    string
	CustomerNumber    string
	ProviderAddress   string
	CancelSentOn      *time.Time
	CancelSentVia     string
	CancelEffective   *time.Time
	CancelConfirmedOn *time.Time
	// CancelChasedFor is the sent day whose «no confirmation» to-do the owner's run opened.
	CancelChasedFor *time.Time

	// Read-side extras.
	OwnerName   string
	AccountName string
	// ViaMerchant is the merchant a visible receipt names for a PayPal/Klarna booking.
	ViaMerchant string
	OpenEvents  int
	// MergedCount is how many visible duplicates this subscription absorbed.
	MergedCount int
	// Product is what the caller's own receipts name inside a platform subscription: the creator on
	// Patreon, the app on the App Store (never another member's mail).
	Product string
	// Display is the name to show the caller (names.go); "" outside lists and details.
	Display string
	// ContractDocs counts the visible contract documents linked to it; PendingTerms the caller's own
	// terms suggestions waiting for a person.
	ContractDocs int
	PendingTerms int
	// PoolMembers counts the visible participants of a shared subscription («в складчину», pool.go).
	PoolMembers int
}

// Monthly is the subscription's amount per month.
func (s Subscription) Monthly() decimal.Decimal { return s.Amount.Mul(s.Cadence.PerMonth()).Round(2) }

// Charge is one payment of a subscription.
type Charge struct {
	ID            uuid.UUID
	Source        string // bank | mail
	TransactionID *uuid.UUID
	ExtractionID  *uuid.UUID
	ChargedOn     time.Time
	Amount        decimal.Decimal
	Currency      string
	Visibility    scope.Visibility
}

// Signal is a stored mail signal.
type Signal struct {
	ID             uuid.UUID
	OwnerID        uuid.UUID
	Visibility     scope.Visibility
	SubscriptionID *uuid.UUID
	Source         string // email | extraction
	SourceID       uuid.UUID
	Kind           string
	Sender         string
	Subject        string
	ReceivedOn     time.Time
	Amount         *decimal.Decimal
	EffectiveOn    *time.Time
	Dismissed      bool
	Manual         bool
}

// Event is a stored anomaly or deadline.
type Event struct {
	ID             uuid.UUID
	OwnerID        uuid.UUID
	Visibility     scope.Visibility
	SubscriptionID uuid.UUID
	Kind           string
	On             time.Time
	OldAmount      *decimal.Decimal
	NewAmount      *decimal.Decimal
	Source         string
	Status         string
}

// Event kinds of subscription_events.
const (
	EvPriceChanged    = "price_changed"
	EvChargeMissing   = "charge_missing"
	EvChargedTwice    = "charged_twice"
	EvCancellationDue = "cancellation_due"
	// EvChargedAfterCancel: a charge after the end a sent Kündigung named (money to claim back).
	EvChargedAfterCancel = "charged_after_cancel"
)

// LinkedDocument is a document linked to a subscription.
type LinkedDocument struct {
	DocumentID uuid.UUID
	Title      string
	DocType    string
	Role       string
	Visibility scope.Visibility
	Mine       bool
	// Manual: a person linked it (else the detection run did, by a number or the issuer's name).
	Manual bool
}

// Detail is one subscription with its history.
type Detail struct {
	Subscription
	Charges   []Charge
	Events    []Event
	Signals   []Signal
	Documents []LinkedDocument
	// Suggestions are the terms the LLM read from linked contracts (pending first).
	Suggestions []TermsSuggestionRow
	// Merged are the visible duplicates this subscription absorbed (each can be split off again).
	Merged []Subscription
}

// ListScope narrows lists to own, shared or all visible rows.
type ListScope string

const (
	ListMine      ListScope = "mine"
	ListHousehold ListScope = "household"
	ListAll       ListScope = "all"
)

// Valid reports whether s is known.
func (s ListScope) Valid() bool { return s == ListMine || s == ListHousehold || s == ListAll }

// includes reports whether a row of owner/visibility is in the list scope for the caller.
func (s ListScope) includes(caller, owner uuid.UUID, v scope.Visibility) bool {
	switch s {
	case ListMine:
		return owner == caller
	case ListHousehold:
		return v == scope.Household
	}
	return true
}

// Errors.
var (
	ErrNotFound         = errors.New("subscriptions: not found")
	ErrInvalid          = errors.New("subscriptions: invalid input")
	ErrNotOwner         = errors.New("subscriptions: only the owner can do this")
	ErrDocumentNotFound = errors.New("subscriptions: document not found")
	ErrNoText           = errors.New("subscriptions: the source has no text to read")
	ErrNoExtractor      = errors.New("subscriptions: no LLM extractor configured")
	ErrConflict         = errors.New("subscriptions: conflicting state")
	// ErrShareConfirm: accepting would show a private document's content to the other member.
	ErrShareConfirm = errors.New("subscriptions: accepting shares a private document's content")
)
