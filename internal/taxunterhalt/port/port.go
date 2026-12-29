// Package port is what other modules may import from taxunterhalt (§9.7, ARCH §4.3): the Unterhalt
// register (roadmap #6 / T14, ARCHITECTURE.md §9.35) — persons the owner supports, the transfers
// detected on the owner's own accounts, the per-year facts the owner states — and the donation
// candidates, with the Store the tax core reads and writes them through. Every row is private to
// its owner (a CHECK in the migration): the spouse never sees, counts or infers them.
package port

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Store is the SQL of the register. Every statement runs in the caller's scope: RLS shows the owner
// their own private rows and nothing of the spouse's. A missing row is taxport.ErrNotFound.
type Store interface {
	// Facts reads the caller's register for a snapshot of year.
	Facts(ctx context.Context, tx pgx.Tx, year int) (UnterhaltFacts, error)
	ListRecipients(ctx context.Context, tx pgx.Tx) ([]UnterhaltRecipient, error)
	// GetRecipient reads one of the caller's recipients FOR UPDATE.
	GetRecipient(ctx context.Context, tx pgx.Tx, id uuid.UUID) (UnterhaltRecipient, error)
	// UpsertRecipientCandidate records a detected recipient once per match key; a known one keeps
	// what the owner decided (the label follows the latest booking only while it is a candidate).
	UpsertRecipientCandidate(ctx context.Context, tx pgx.Tx, sc scope.Scope, r UnterhaltRecipient) (uuid.UUID, error)
	// InsertManualRecipient adds a person by hand (confirmed).
	InsertManualRecipient(ctx context.Context, tx pgx.Tx, sc scope.Scope, label string) (uuid.UUID, error)
	UpdateRecipient(ctx context.Context, tx pgx.Tx, r UnterhaltRecipient) error
	DeleteRecipient(ctx context.Context, tx pgx.Tx, id uuid.UUID) error
	// ListYears returns the caller's year rows of year by recipient.
	ListYears(ctx context.Context, tx pgx.Tx, year int) ([]UnterhaltYear, error)
	// GetYear reads a recipient's year row (an empty one when none is stored).
	GetYear(ctx context.Context, tx pgx.Tx, recipient uuid.UUID, year int) (UnterhaltYear, error)
	// PutYear stores the whole year row (insert or replace).
	PutYear(ctx context.Context, tx pgx.Tx, sc scope.Scope, y UnterhaltYear) error
	// ListPayments returns the caller's payments booked in [from, to].
	ListPayments(ctx context.Context, tx pgx.Tx, from, to time.Time) ([]UnterhaltPayment, error)
	// GetPayment reads one of the caller's payments FOR UPDATE.
	GetPayment(ctx context.Context, tx pgx.Tx, id uuid.UUID) (UnterhaltPayment, error)
	// UpsertDetectedPayment records a detected transfer; the owner's exclusion and channel stay.
	UpsertDetectedPayment(ctx context.Context, tx pgx.Tx, sc scope.Scope, p UnterhaltPayment) error
	// PruneDetectedPayments drops detected payments in [from, to] whose booking is no longer a hit.
	PruneDetectedPayments(ctx context.Context, tx pgx.Tx, from, to time.Time, keep []uuid.UUID) (int64, error)
	InsertManualPayment(ctx context.Context, tx pgx.Tx, sc scope.Scope, p UnterhaltPayment) (uuid.UUID, error)
	UpdatePayment(ctx context.Context, tx pgx.Tx, p UnterhaltPayment) error
	DeleteManualPayment(ctx context.Context, tx pgx.Tx, id uuid.UUID) error
	GetSettings(ctx context.Context, tx pgx.Tx, year int) (UnterhaltSettings, error)
	PutSettings(ctx context.Context, tx pgx.Tx, sc scope.Scope, st UnterhaltSettings) error
	// ListDonations returns the donation candidates booked in [from, to] the caller sees (own, and
	// the spouse's on a shared account).
	ListDonations(ctx context.Context, tx pgx.Tx, from, to time.Time) ([]Donation, error)
	// UpsertDonation records a detected donation; a dismissal stays.
	UpsertDonation(ctx context.Context, tx pgx.Tx, sc scope.Scope, d Donation, ibanHash string) error
	PruneDonations(ctx context.Context, tx pgx.Tx, from, to time.Time, keep []uuid.UUID) error
	SetDonationStatus(ctx context.Context, tx pgx.Tx, id uuid.UUID, status string) (Donation, error)
	// PrivatiseDonations makes the caller's donations of these bookings private.
	PrivatiseDonations(ctx context.Context, tx pgx.Tx, transactionIDs []uuid.UUID) error
	// DeleteDonations removes the caller's donations of these bookings.
	DeleteDonations(ctx context.Context, tx pgx.Tx, transactionIDs []uuid.UUID) error
	// LockRefresh serialises the owner's refreshes for the rest of the transaction.
	LockRefresh(ctx context.Context, tx pgx.Tx, owner uuid.UUID) error
	// AcceptedItems are the accepted items a recipient's year rows point at (all years).
	AcceptedItems(ctx context.Context, tx pgx.Tx, recipient uuid.UUID) ([]AcceptedItem, error)
	// ClearAccepted unlinks every year row of the caller from an accepted item.
	ClearAccepted(ctx context.Context, tx pgx.Tx, item uuid.UUID) error
	// DocumentVisible reports whether the caller can open a document (RLS), for the Unterhaltserklärung.
	DocumentVisible(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error)
}

// AcceptedItem is a household tax item a recipient's year was moved into.
type AcceptedItem struct {
	Item uuid.UUID
	Year int
}

// YearBounds are the first and the last day of year (UTC dates).
func YearBounds(year int) (time.Time, time.Time) {
	return time.Date(year, time.January, 1, 0, 0, 0, 0, time.UTC), time.Date(year, time.December, 31, 0, 0, 0, 0, time.UTC)
}

// Relation of a recipient to the owner. Only relatives in the direct line of the owner or the
// spouse are gesetzlich unterhaltsberechtigt (§1601 BGB; BMF Allgemein Rn. 1); siblings are not.
type Relation string

const (
	RelUnknown          Relation = ""
	RelParent           Relation = "parent"
	RelGrandparent      Relation = "grandparent"
	RelChild            Relation = "child"
	RelGrandchild       Relation = "grandchild"
	RelParentInLaw      Relation = "parent_in_law"
	RelGrandparentInLaw Relation = "grandparent_in_law"
	RelSibling          Relation = "sibling"
	RelOther            Relation = "other"
)

// Relations in display order.
var Relations = []Relation{RelParent, RelGrandparent, RelChild, RelGrandchild, RelParentInLaw, RelGrandparentInLaw,
	RelSibling, RelOther}

// Valid reports whether r is known ("" = not classified yet).
func (r Relation) Valid() bool {
	if r == RelUnknown {
		return true
	}
	for _, k := range Relations {
		if k == r {
			return true
		}
	}
	return false
}

// Eligible reports whether the relation is gesetzlich unterhaltsberechtigt (direct line).
func (r Relation) Eligible() bool {
	switch r {
	case RelParent, RelGrandparent, RelChild, RelGrandchild, RelParentInLaw, RelGrandparentInLaw:
		return true
	}
	return false
}

// Exemption is why a recipient below the Regelaltersgrenze need not work (BMF Ausland Rn. 11–12).
type Exemption string

const (
	ExemptNone       Exemption = ""
	ExemptDisability Exemption = "disability"
	ExemptIllness    Exemption = "illness"
	ExemptChildcare  Exemption = "childcare" // children under 6
	ExemptStudy      Exemption = "study"
	ExemptCare       Exemption = "care" // care of a disabled relative (not "on call")
)

// Valid reports whether e is known.
func (e Exemption) Valid() bool {
	switch e {
	case ExemptNone, ExemptDisability, ExemptIllness, ExemptChildcare, ExemptStudy, ExemptCare:
		return true
	}
	return false
}

// IncomeKind is how the recipient's own income is turned into Einkünfte und Bezüge.
type IncomeKind string

const (
	IncomeNone     IncomeKind = ""
	IncomePension  IncomeKind = "pension"  // − 102 € WK-Pauschbetrag − 180 € Kostenpauschale
	IncomeWages    IncomeKind = "wages"    // − Arbeitnehmer-Pauschbetrag
	IncomeBusiness IncomeKind = "business" // Einkünfte as stated
	IncomeOther    IncomeKind = "other"    // Bezüge − 180 € Kostenpauschale
)

// Valid reports whether k is known.
func (k IncomeKind) Valid() bool {
	switch k {
	case IncomeNone, IncomePension, IncomeWages, IncomeBusiness, IncomeOther:
		return true
	}
	return false
}

// Payment channels. From VZ 2025 only a transfer to the recipient's account counts (§33a Abs. 1
// S. 12): bank transfers and payment services paying into the account do (Rn. 18), cash and
// e-wallets (phone number or e-mail, Rn. 19) do not.
const (
	ChannelBank       = "bank"
	ChannelRemittance = "remittance"
	ChannelCash       = "cash"
	ChannelEWallet    = "ewallet"
)

// ValidChannel reports whether c is a known payment channel.
func ValidChannel(c string) bool {
	return c == ChannelBank || c == ChannelRemittance || c == ChannelCash || c == ChannelEWallet
}

// Recipient statuses: a detection is a candidate until the owner confirms or dismisses it.
const (
	RecipientCandidate = "candidate"
	RecipientConfirmed = "confirmed"
	RecipientDismissed = "dismissed"
)

// UnterhaltRecipient is one supported person (tax_unterhalt_recipients).
type UnterhaltRecipient struct {
	ID          uuid.UUID
	OwnerID     uuid.UUID
	HouseholdID uuid.UUID
	MatchKey    string // "iban:<hash>" | "remit:<service>[:<name>]" | "manual:<uuid>"
	Label       string // the counterparty name as booked, or what the owner typed
	IBANCountry string // "" for a payment service
	IBANTail    string // last four characters of the IBAN
	Service     string // payment service ("wise", ...) for remittance keys
	Status      string
	Relation    Relation
	Country     string // ISO 3166-1 alpha-2 of the residence
	// Laendergruppe overrides the table (0 = from the country).
	Laendergruppe int
	BirthYear     int // 0 = unknown
	Exemption     Exemption
	// Kindergeld: someone gets Kindergeld or a Kinderfreibetrag for the person (§33a Abs. 1 S. 4).
	Kindergeld bool
	// AssetsOK: own Vermögen ≤ 15,500 € (nil = not answered).
	AssetsOK *bool
	// HouseholdGroup joins recipients living in one household ("" = alone); HouseholdSize counts
	// every person of it, also those who are not entitled (Rn. 20), 0 = the group's recipients.
	HouseholdGroup string
	HouseholdSize  int
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// UnterhaltYear is what the owner states for one recipient and year (tax_unterhalt_years).
type UnterhaltYear struct {
	ID          uuid.UUID
	RecipientID uuid.UUID
	Year        int
	IncomeEUR   decimal.Decimal
	IncomeKind  IncomeKind
	KVPVEUR     decimal.Decimal // Basis-KV/PV of the recipient the owner paid (part of the transfers)
	CoPayersEUR decimal.Decimal // what other supporters taxable in Germany paid (§33a Abs. 1 S. 7)
	// Checklist (BMF Ausland Rn. 6–8, 12, 14): Unterhaltserklärung, bank proof, Bedürftigkeit
	// documents, Erwerbsobliegenheit proof.
	Erklaerung    bool
	ErklaerungDoc *uuid.UUID
	Proof         bool
	Beduerftig    bool
	ErwerbProof   bool
	// AcceptedItemID is the household tax item this group's amount was moved into.
	AcceptedItemID *uuid.UUID
}

// UnterhaltPayment is one transfer to a recipient (tax_unterhalt_payments).
type UnterhaltPayment struct {
	ID            uuid.UUID
	RecipientID   uuid.UUID
	TransactionID *uuid.UUID // nil for a payment typed by hand
	BookingDate   time.Time
	AmountEUR     decimal.Decimal // positive
	Channel       string
	Excluded      bool   // the owner says it was not Unterhalt
	Source        string // detected | manual
}

// UnterhaltSettings are the owner's year-level inputs (tax_unterhalt_settings): the net income
// for the Opfergrenze when the wage data is not the whole story, and the children it is cut for.
type UnterhaltSettings struct {
	Year         int
	NetIncomeEUR *decimal.Decimal
	Children     int
}

// Donation statuses.
const (
	DonationDetected  = "detected"
	DonationDismissed = "dismissed"
)

// Donation is a booking on the owner's account that looks like a donation (tax_donations).
type Donation struct {
	ID            uuid.UUID
	OwnerID       uuid.UUID
	Visibility    scope.Visibility // the booking's: a shared account's donation is household
	TransactionID uuid.UUID
	BookingDate   time.Time
	AmountEUR     decimal.Decimal
	Payee         string
	Reason        string // name | purpose | iban
	Status        string
}

// UnterhaltFacts is the register as the owner sees it in a snapshot (the spouse sees none of it).
type UnterhaltFacts struct {
	Recipients []UnterhaltRecipient
	Years      []UnterhaltYear
	Payments   []UnterhaltPayment
	Settings   UnterhaltSettings
	Donations  []Donation
}
