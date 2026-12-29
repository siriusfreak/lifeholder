// Package port is what other modules may import from receivables (§9.7): money owed to the
// household or to one member — a Kaution, a loan to a person, train or flight compensation, an
// employer reimbursement, an insurance payout, a bonus — that has not arrived yet. The forecast
// reads the open ones as expected inflows, net worth as an asset; other modules (a Neukundenbonus
// from the contracts' promo watch) may propose one. Every call runs in the caller's scope: RLS
// decides what is visible, so the spouse never sees a private receivable or counts it.
package port

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Kinds of receivables.
const (
	KindDeposit         = "deposit"          // Mietkaution
	KindLoanToPerson    = "loan_to_person"   // money lent to a friend or relative
	KindRailComp        = "rail_comp"        // Fahrgastrechte (DB and other railways)
	KindFlightComp      = "flight_comp"      // Fluggastrechte, EU 261/2004
	KindReimbursement   = "reimbursement"    // employer expenses, a colleague's share, …
	KindInsurancePayout = "insurance_payout" // a claim the insurer accepted
	KindBonus           = "bonus"            // Neukundenbonus, cashback, Prämie
	KindRefund          = "refund"           // Guthaben/Erstattung, e.g. from an energy final bill
	KindOther           = "other"
)

// Kinds lists every kind in display order.
var Kinds = []string{KindDeposit, KindLoanToPerson, KindRailComp, KindFlightComp, KindReimbursement,
	KindInsurancePayout, KindBonus, KindRefund, KindOther}

// Statuses of a receivable that is still expected (OpenReceivables returns only these).
const (
	StatusOpen    = "open"    // expected, not claimed yet (or nothing to claim: a loan)
	StatusClaimed = "claimed" // the claim was filed; waiting for the money
)

// Receivable is money the caller expects, as other modules see it.
type Receivable struct {
	ID      uuid.UUID
	OwnerID uuid.UUID
	Kind    string
	Status  string
	Title   string
	// Counterparty is who owes it (landlord, friend, railway, airline, employer, insurer).
	Counterparty string
	// Amount is the whole claim (nil: not known yet, e.g. a Kaution before the settlement);
	// Received what already arrived (partial repayments); Outstanding = Amount − Received (nil with
	// Amount), never below zero.
	Amount      *decimal.Decimal
	Received    decimal.Decimal
	Outstanding *decimal.Decimal
	Currency    string
	// ExpectedBy is when the money should be there (nil: no date known); ClaimDeadline the last day
	// to claim it (Verjährung or the claim period), nil when none applies.
	ExpectedBy    *time.Time
	ClaimDeadline *time.Time
	// OriginOn is when the money went out or the claim arose (nil: not known); net worth counts the
	// claim from then on.
	OriginOn *time.Time
	// Shared: household-visible (the owner shared it, or its source is household).
	Shared bool
}

// Reader lists the receivables still expected (open or claimed) that the caller sees.
type Reader interface {
	OpenReceivables(ctx context.Context, s scope.Scope) ([]Receivable, error)
}

// NewReceivable is a receivable another module proposes for the caller.
type NewReceivable struct {
	Kind             string
	Title            string
	Counterparty     string
	CounterpartyIBAN string
	// Reference is a claim, booking or customer number the payment will carry (helps matching).
	Reference     string
	Amount        *decimal.Decimal
	ExpectedBy    *time.Time
	ClaimDeadline *time.Time
	// SourceKind/SourceID name the record behind it (e.g. "subscription"); SourceKey dedupes per
	// owner: proposing the same key again changes nothing, also after the owner dismissed it.
	SourceKind string
	SourceID   uuid.UUID
	SourceKey  string
	// Visibility: private by default; household only when the source is household.
	Visibility scope.Visibility
}

// Proposer lets another module propose a receivable; the owner confirms or dismisses it.
type Proposer interface {
	ProposeReceivable(ctx context.Context, s scope.Scope, r NewReceivable) (id uuid.UUID, created bool, err error)
}

// StatusReader reads the status of receivables a module proposed, by the SourceKeys it proposed them with:
// proposed, open, claimed, paid, written_off or dismissed (a key never proposed, or not visible, is absent).
type StatusReader interface {
	ReceivableStatuses(ctx context.Context, s scope.Scope, sourceKeys []string) (map[string]string, error)
}
