// Package port is what other modules may import from taxbescheid (§9.7, ARCH §4.3): the stored
// Steuerbescheide (tax_notices) with their expected payments (tax_notice_payments) and the Store
// the tax core reads and writes them through, always in the caller's scope (RLS decides which
// notices and payments are visible). The core keeps reading the notices, the comparison with its
// calculation, the payment check and the simulator (ARCHITECTURE.md §9.37).
package port

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Store is the SQL of the notices and their payments.
type Store interface {
	// Upsert stores the caller's notice of a document; it returns the row id.
	Upsert(ctx context.Context, tx pgx.Tx, sc scope.Scope, n TaxNotice) (uuid.UUID, error)
	// DeleteExcept drops the caller's notices whose document is not in keep (no longer a notice, or gone).
	DeleteExcept(ctx context.Context, tx pgx.Tx, keep []uuid.UUID) (int64, error)
	// ReplacePayments rewrites the caller's payment rows of a notice and the evidence links of its
	// document to the matched bookings. A row (and link) is household-visible only when the notice
	// is and its booking is on a shared account (sharedTx).
	ReplacePayments(ctx context.Context, tx pgx.Tx, sc scope.Scope, n TaxNotice, ps []NoticePayment, sharedTx map[uuid.UUID]bool) error
	// List returns the notices the caller sees: of one tax year (an assessment of the year, or a
	// notice setting prepayments due in it), or all (year 0), with their visible payment rows.
	List(ctx context.Context, tx pgx.Tx, year int) ([]TaxNotice, error)
	// Get returns one visible notice with its payments (taxport.ErrNotFound when none).
	Get(ctx context.Context, tx pgx.Tx, id uuid.UUID) (TaxNotice, error)
	// HasOwn reports whether the caller has a notice of their own.
	HasOwn(ctx context.Context, tx pgx.Tx) (bool, error)
	// PaymentOwners are the owners of the payment rows matched to a booking that the caller sees.
	PaymentOwners(ctx context.Context, tx pgx.Tx) ([]uuid.UUID, error)
}

// Evidence link roles from a notice's document to the bank booking of a payment.
const (
	RoleSettlement = "tax_settlement"
	RolePrepayment = "tax_prepayment"
)

// NoticeKind is what a tax notice sets.
type NoticeKind string

const (
	// NoticeAssessment is an Einkommensteuerbescheid (Festsetzung), possibly with prepayments.
	NoticeAssessment NoticeKind = "assessment"
	// NoticePrepayment is a Vorauszahlungsbescheid: prepayments only.
	NoticePrepayment NoticeKind = "prepayment"
)

// Prepayment is one quarterly Vorauszahlung a notice sets (Einkommensteuer with Soli and KiSt).
type Prepayment struct {
	Due    time.Time       `json:"due"`
	Amount decimal.Decimal `json:"amount"`
}

// TaxNotice is a stored notice (tax_notices) with its payment rows as the caller sees them.
type TaxNotice struct {
	ID            uuid.UUID
	OwnerID       uuid.UUID
	Visibility    scope.Visibility
	DocumentID    uuid.UUID
	Title         string
	Kind          NoticeKind
	TaxYear       int
	IssuedOn      *time.Time
	Bekanntgabe   *time.Time
	AppealUntil   *time.Time
	Amended       bool
	Joint         *bool
	Figures       map[string][]decimal.Decimal
	Refund        *decimal.Decimal
	Provisional   bool
	Provisions    string
	ReviewReserve bool
	Deviation     bool
	DeviationText string
	Prepayments   []Prepayment
	Finanzamt     string
	Steuernummer  string
	ParserVersion int
	// FromMail: the notice's document came as a mail attachment (its texts are the owner's mail).
	FromMail  bool
	Payments  []NoticePayment
	UpdatedAt time.Time
	CreatedAt time.Time // when the PDF was first read (the ELSTER watcher, §9.64)
}

// Fig returns value i of a figure (ok false when not printed).
func (n TaxNotice) Fig(key string, i int) (decimal.Decimal, bool) {
	v := n.Figures[key]
	if i < len(v) {
		return v[i], true
	}
	return decimal.Zero, false
}

// PaymentStatus is the bank verdict of one expected payment.
type PaymentStatus string

const (
	PayMatched PaymentStatus = "matched"
	PayDiffers PaymentStatus = "differs"
	PayMissing PaymentStatus = "missing"
	PayPending PaymentStatus = "pending"
)

// Payment kinds.
const (
	PaySettlement = "settlement" // the Erstattung or Nachzahlung of an assessment
	PayPrepayment = "prepayment" // one quarterly Vorauszahlung
)

// NoticePayment is one expected payment of a notice with its bank verdict.
type NoticePayment struct {
	ID            uuid.UUID
	NoticeID      uuid.UUID
	OwnerID       uuid.UUID
	Visibility    scope.Visibility
	Kind          string
	Due           time.Time
	Expected      decimal.Decimal // signed like a booking: refund > 0, payment < 0
	Status        PaymentStatus
	TransactionID *uuid.UUID
	Paid          *decimal.Decimal
	PaidOn        *time.Time
}
