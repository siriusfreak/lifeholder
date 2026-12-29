// Package port is what other modules may import from subscriptions (§9.7): the tax module reads
// the subscriptions a person marked for the tax return (insurances as Vorsorgeaufwand, phone and
// internet as Werbungskosten with a work-use share), always in the caller's scope.
package port

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Tax kinds a subscription can be marked with.
const (
	TaxVorsorge       = "vorsorge"
	TaxWerbungskosten = "werbungskosten"
)

// TaxSubscription is one marked subscription's payments in a year.
type TaxSubscription struct {
	ID       uuid.UUID
	OwnerID  uuid.UUID
	Name     string
	Category string
	Kind     string // TaxVorsorge | TaxWerbungskosten
	// Share is the deductible share: the work-use share for Werbungskosten, 1 for Vorsorge.
	Share decimal.Decimal
	// Paid is what the year's charges add up to (positive EUR); Estimated is true when there are
	// no charges and Paid is the amount × the periods of the year the subscription ran.
	Paid      decimal.Decimal
	Estimated bool
	Charges   int
	// Deductible = Paid × Share, rounded to cents.
	Deductible decimal.Decimal
	// PeriodMonths is how many months one charge covers (0 for a weekly cadence); Monthly is the
	// amount per month; ChargeList is the year's charges (the per-month telecom cap needs them).
	PeriodMonths   int
	Monthly        decimal.Decimal
	ChargeList     []TaxCharge
	LastPaid       *time.Time
	TransactionIDs []uuid.UUID
	// ExtractionIDs are the year's mail-only charges (a receipt or invoice with no booking).
	ExtractionIDs []uuid.UUID
	Visibility    scope.Visibility
}

// TaxCharge is one charge of a TaxSubscription.
type TaxCharge struct {
	On     time.Time
	Amount decimal.Decimal
}

// TaxReader is the read API for tax.
type TaxReader interface {
	TaxSubscriptions(ctx context.Context, s scope.Scope, year int) ([]TaxSubscription, error)
}

// InsuranceContract is one insurance contract of the contracts register (category insurance):
// what tax's insurance register needs to take it over instead of keeping a second list. Amounts
// are the premium per cadence and per year (EUR); DocumentIDs are the visible contract documents
// (Versicherungsschein) linked to it.
type InsuranceContract struct {
	ID             uuid.UUID
	OwnerID        uuid.UUID
	Name           string
	Insurer        string
	ContractNumber string
	Status         string // suggested | active | cancelled
	Amount         decimal.Decimal
	Cadence        string
	Yearly         decimal.Decimal
	Start          *time.Time
	End            *time.Time
	CancelBy       *time.Time
	CancelledOn    *time.Time
	TaxKind        string // "" | TaxVorsorge | TaxWerbungskosten
	DocumentIDs    []uuid.UUID
	Visibility     scope.Visibility
}

// InsuranceSubscription is a visible subscription that is an insurance (category insurance) or
// marked as Vorsorgeaufwand, marked for tax or not, as the tax insurance register reads it.
type InsuranceSubscription struct {
	ID         uuid.UUID
	OwnerID    uuid.UUID
	Visibility scope.Visibility
	Name       string
	Merchant   string
	CreditorID string
	MandateRef string
	// Amount per Cadence (weekly|monthly|quarterly|half_yearly|yearly|...), positive EUR.
	Amount  decimal.Decimal
	Cadence string
	// Active: confirmed and not cancelled (a suggestion or a cancelled one is not).
	Active bool
	// TaxKind is what the person marked: "" | TaxVorsorge | TaxWerbungskosten.
	TaxKind string
	// TransactionIDs: the charges booked in [year-1-12-20, year+1-01-10] (a payment due for the
	// year can be booked a few days around New Year); ExtractionIDs: mail-only charges (no
	// booking) in the same window.
	TransactionIDs []uuid.UUID
	ExtractionIDs  []uuid.UUID
	// TermsDocumentID is the contract document the terms were read from, if any.
	TermsDocumentID *uuid.UUID
}

// InsuranceReader is the read API for the tax insurance register, in the caller's scope:
// InsuranceSubscriptions lists every visible insurance subscription except ignored ones (with the
// year's charges); InsuranceContracts lists the insurance contracts of the contracts register the
// caller sees (own and shared), ignored ones aside.
type InsuranceReader interface {
	InsuranceSubscriptions(ctx context.Context, s scope.Scope, year int) ([]InsuranceSubscription, error)
	InsuranceContracts(ctx context.Context, s scope.Scope) ([]InsuranceContract, error)
}

// BonusPromo is a promo with a bonus (Neukundenbonus) the caller sees; its receivable, when proposed, has
// the source key "subscriptions.promo_bonus:<PromoID>".
type BonusPromo struct {
	PromoID        uuid.UUID
	SubscriptionID uuid.UUID
	Amount         decimal.Decimal
	ExpectedOn     *time.Time
	PaidOn         *time.Time
}

// PromoReader lists the bonus promos the caller sees (not dismissed).
type PromoReader interface {
	BonusPromos(ctx context.Context, s scope.Scope) ([]BonusPromo, error)
}
