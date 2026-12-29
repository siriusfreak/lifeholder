// Package port is what other modules may import from taxinsurance (§9.7, ARCH §4.3): the insurance
// register — the household's policies (tax_insurances), their amounts per year, the bookings and
// records counted for them and the cached reading of insurance documents — and the Store the tax
// core reads and writes them through. RLS decides what the caller sees; detection writes are
// limited to the caller's own rows. The core keeps the detection, the parts and Höchstbeträge
// (R036), the items of the return and the policies' item status.
package port

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	taxport "github.com/siriusfreak/lifeholder/internal/tax/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Store is the SQL of the register; every statement runs in the caller's scope. A missing row is
// taxport.ErrNotFound.
type Store interface {
	// Insert stores a new policy owned by the caller.
	Insert(ctx context.Context, tx pgx.Tx, s scope.Scope, in Insurance) (uuid.UUID, error)
	// Update writes the editable fields of a visible policy (the owner's, or a household one:
	// either spouse). The detection keys are left alone (owner-only, see updateInsuranceDetection).
	Update(ctx context.Context, tx pgx.Tx, in Insurance) error
	// UpdateDetection rewrites the detection keys and visibility of the caller's own policy.
	UpdateDetection(ctx context.Context, tx pgx.Tx, in Insurance) error
	// SetVisibility moves the caller's policy and its years to v (the "в общую декларацию"
	// toggle, §2.2). Booking rows keep the visibility of their own source.
	SetVisibility(ctx context.Context, tx pgx.Tx, id uuid.UUID, v scope.Visibility) error
	Get(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (Insurance, error)
	// List returns the policies visible to the caller (ownOnly: only the caller's).
	List(ctx context.Context, tx pgx.Tx, ownOnly bool) ([]Insurance, error)
	// FindBySubscription returns the caller's policy detected from a subscription.
	FindBySubscription(ctx context.Context, tx pgx.Tx, subscriptionID uuid.UUID) (Insurance, error)
	// FindByCreditor returns the caller's policy with this SEPA creditor id, mandate and
	// insurer (one insurer may hold several policies under one creditor id).
	FindByCreditor(ctx context.Context, tx pgx.Tx, creditorID, mandateRef, insurerNorm string) (Insurance, error)
	// VisibleByInsurer returns the policies visible in scope (own or household) of an
	// insurer: before a mail or document source creates a policy, the refresh attaches it to an
	// existing one instead (no twins across spouses, §2.2).
	VisibleByInsurer(ctx context.Context, tx pgx.Tx, insurerNorm string) ([]Insurance, error)
	Delete(ctx context.Context, tx pgx.Tx, id uuid.UUID) error
	// UpsertYear stores what the refresh derives for a year (bookings, estimate, refund,
	// certificate) and recomputes the amount used. A manual amount entered by a person stays.
	UpsertYear(ctx context.Context, tx pgx.Tx, s scope.Scope, y InsuranceYear) (InsuranceYear, error)
	// SetYearManual stores (or clears, nil) a person's amount for an existing year row and
	// recomputes the amount used.
	SetYearManual(ctx context.Context, tx pgx.Tx, id uuid.UUID, manual *decimal.Decimal) (InsuranceYear, error)
	// FindYear returns the visible year row of a policy.
	FindYear(ctx context.Context, tx pgx.Tx, insuranceID uuid.UUID, year int) (InsuranceYear, error)
	// SetYearCertificate stores (or clears, nil) a certified amount entered by a person with
	// its document, and recomputes the amount used.
	SetYearCertificate(ctx context.Context, tx pgx.Tx, id uuid.UUID, cert, basis *decimal.Decimal, doc *uuid.UUID) (InsuranceYear, error)
	// DeleteStaleBookings removes the caller's booking rows of a year that the refresh no
	// longer wants (keep pairs a record with its policy).
	DeleteStaleBookings(ctx context.Context, tx pgx.Tx, year int, keep []taxport.EvidenceKey, ins []uuid.UUID) error
	// ListYears returns the visible year rows of a year (0 = all) for these policies (nil =
	// all visible policies).
	ListYears(ctx context.Context, tx pgx.Tx, year int, insuranceIDs []uuid.UUID) ([]InsuranceYear, error)
	// UpsertBooking counts a record for a policy in the caller's scope. Counted (not
	// evidence-only) portions of one record across all visible policies never exceed 1: the record
	// is locked for the check, so two concurrent assignments cannot both pass (port.ErrPortionExceeded).
	UpsertBooking(ctx context.Context, tx pgx.Tx, s scope.Scope, b InsuranceBooking) (uuid.UUID, error)
	// DeleteBookingsExcept removes the caller's booking rows of a policy whose record is not
	// in keep (the refresh no longer assigns them).
	DeleteBookingsExcept(ctx context.Context, tx pgx.Tx, insuranceID uuid.UUID, keep []taxport.EvidenceKey) error
	// ListBookings returns the visible booking rows of a year (0 = all) for these policies
	// (nil = all visible).
	ListBookings(ctx context.Context, tx pgx.Tx, year int, insuranceIDs []uuid.UUID) ([]InsuranceBooking, error)
	// OwnCountedTransactions maps each of the caller's bank bookings already counted on one of the
	// caller's policies (any year) to that policy. The refresh keeps a booking with the policy it was
	// first counted on: finance may rename the counterparty later (merchant normalisation), and a new
	// name must not start a twin policy.
	OwnCountedTransactions(ctx context.Context, tx pgx.Tx) (map[uuid.UUID]uuid.UUID, error)
	// GetDoc returns the cached insurance-document result of the caller's document and the
	// version it was produced with; taxport.ErrNotFound when there is none.
	GetDoc(ctx context.Context, tx pgx.Tx, documentID uuid.UUID, into any) (int, error)
	// PutDoc caches the insurance-document result for the caller's document.
	PutDoc(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility, documentID uuid.UUID, version int, result any) error
	// LockRefresh serialises the owner's insurance refreshes for the rest of the transaction.
	LockRefresh(ctx context.Context, tx pgx.Tx, owner uuid.UUID) error
	// ConfirmDetected marks the caller's detected policy confirmed (its items were decided).
	ConfirmDetected(ctx context.Context, tx pgx.Tx, id uuid.UUID) error
	// DocumentVisible reports whether the caller can open a document (RLS), for a certificate.
	DocumentVisible(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error)
	// VisibleIDs are the policies among ids the caller sees.
	VisibleIDs(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) ([]uuid.UUID, error)
	// PoliciesOfType lists the policies of an ins_type the caller sees, dismissed and ended ones aside.
	PoliciesOfType(ctx context.Context, tx pgx.Tx, insType string) ([]HausratInsurance, error)
	// OwnPensionPolicies lists the caller's own policies of the three pension types (bav, riester,
	// ruerup: those whose Versicherungsnehmer is the caller, or without one that the caller owns;
	// dismissed ones aside) with the amount of their latest year up to currentYear.
	OwnPensionPolicies(ctx context.Context, tx pgx.Tx, currentYear int, bav, riester, ruerup string) ([]PensionPolicy, error)
	// DeleteDocumentBookings removes the caller's booking rows of a deleted document.
	DeleteDocumentBookings(ctx context.Context, tx pgx.Tx, doc uuid.UUID) error
	// SourceVisibility moves the caller's booking rows of a mail extraction or document to v. On
	// unshare, a household policy of the caller that was detected from that source (mail or document
	// origin) goes private with its years; the owner shares it again by hand.
	SourceVisibility(ctx context.Context, tx pgx.Tx, kind string, id uuid.UUID, v scope.Visibility) error
}

// SubjectInsurance is the subject kind of an insurance (evidence links, citations).
const SubjectInsurance = "tax_insurance"

// ErrPortionExceeded: a booking would count more than once in total across policies.
var ErrPortionExceeded = errors.New("tax: booking already fully assigned")

// InsuranceStatus is the review state of a detected policy.
type InsuranceStatus string

const (
	InsuranceDetected  InsuranceStatus = "detected"
	InsuranceConfirmed InsuranceStatus = "confirmed"
	InsuranceDismissed InsuranceStatus = "dismissed"
	InsuranceEnded     InsuranceStatus = "ended"
)

// Insurance is one policy (tax_insurances row).
type Insurance struct {
	ID                    uuid.UUID
	OwnerID               uuid.UUID
	HouseholdID           uuid.UUID
	Visibility            scope.Visibility
	Insurer               string
	InsurerNorm           string
	Name                  string
	Type                  string // ins_type
	TypeSource            string // rule | llm | document | user
	PolicyholderUserID    *uuid.UUID
	PolicyRefTail         string
	ContractStart         *time.Time
	KfzHaftpflichtShare   *decimal.Decimal
	RechtsschutzWorkShare *decimal.Decimal
	UnfallWorkShare       *decimal.Decimal
	PKVBasisShare         *decimal.Decimal
	SubscriptionID        *uuid.UUID
	CreditorID            string
	MandateRef            string
	CounterpartyIBANHash  string
	Status                InsuranceStatus
	Origin                string // subscription | transaction | mail | document | manual
	CreatedAt             time.Time
	UpdatedAt             time.Time
}

// InsuranceYear holds a policy's amounts for one year.
type InsuranceYear struct {
	ID                  uuid.UUID
	OwnerID             uuid.UUID
	Visibility          scope.Visibility
	InsuranceID         uuid.UUID
	Year                int
	PaidBookingsEUR     *decimal.Decimal
	BookingsCount       int
	RefundEUR           decimal.Decimal
	EstimatedEUR        *decimal.Decimal
	CertifiedEUR        *decimal.Decimal
	CertifiedBasisEUR   *decimal.Decimal
	CertifiedDocumentID *uuid.UUID
	ManualEUR           *decimal.Decimal
	AmountSource        string // manual | certificate | bookings | estimate | none
	AmountEUR           decimal.Decimal
	UpdatedAt           time.Time
}

// ResolveAmount sets AmountSource and AmountEUR by priority manual > certificate > bookings >
// estimate.
func (y *InsuranceYear) ResolveAmount() {
	switch {
	case y.ManualEUR != nil:
		y.AmountSource, y.AmountEUR = "manual", *y.ManualEUR
	case y.CertifiedEUR != nil:
		y.AmountSource, y.AmountEUR = "certificate", *y.CertifiedEUR
	case y.PaidBookingsEUR != nil:
		y.AmountSource, y.AmountEUR = "bookings", *y.PaidBookingsEUR
	case y.EstimatedEUR != nil:
		y.AmountSource, y.AmountEUR = "estimate", *y.EstimatedEUR
	default:
		y.AmountSource, y.AmountEUR = "none", decimal.Zero
	}
}

// InsuranceBooking is one outflow (or evidence record) counted for a policy.
type InsuranceBooking struct {
	ID           uuid.UUID
	OwnerID      uuid.UUID
	Visibility   scope.Visibility
	InsuranceID  uuid.UUID
	SubjectKind  string // transaction | mail_extraction | document
	SubjectID    uuid.UUID
	Year         int
	Portion      decimal.Decimal
	AmountEUR    decimal.Decimal // signed, already × portion
	EvidenceOnly bool
}

// HausratInsurance is a Hausrat policy of the register (the home inventory's view, §9.33).
type HausratInsurance struct {
	ID             uuid.UUID
	OwnerID        uuid.UUID
	Visibility     scope.Visibility
	Insurer        string
	Name           string
	PolicyRefTail  string
	SubscriptionID *uuid.UUID
}

// PensionPolicy is a bAV / Riester / Rürup policy of the register (the pension module's view, §9.43).
type PensionPolicy struct {
	ID      uuid.UUID
	Type    string // InsBAV | InsRiester | InsRuerup
	Insurer string
	Name    string
	// Yearly is the amount of the latest year with one (the year before the current one first).
	Yearly *decimal.Decimal
}
