package tax

import (
	"context"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// InsuranceContractSource reads the insurance contracts of the contracts register (§9.20) the
// caller sees, ignored ones aside (subscriptions/port.InsuranceReader). A contract is a
// subscription: ID is the subscription's id, so it adds facts to the policy that subscription made.
type InsuranceContractSource interface {
	InsuranceContracts(ctx context.Context, s scope.Scope) ([]InsuranceContract, error)
}

// InsuranceContract is what the insurance register takes from a contract: the insurer, the policy
// number (only its tail is kept) and the start of the contract (Altvertrag check, §10 EStG).
type InsuranceContract struct {
	ID             uuid.UUID
	OwnerID        uuid.UUID
	Insurer        string
	ContractNumber string
	Start          *time.Time
}

// contractTail is the last four letters or digits of a contract number ("" when it has none):
// the register keeps only the tail of a policy number.
func contractTail(number string) string {
	var b []rune
	for _, r := range number {
		if r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			b = append(b, r)
		}
	}
	if len(b) > 4 {
		b = b[len(b)-4:]
	}
	return strings.ToUpper(string(b))
}

// applyContract fills a policy's empty facts from its contract; it reports a change.
func applyContract(in *Insurance, c InsuranceContract) bool {
	changed := false
	if in.ContractStart == nil && c.Start != nil {
		t := *c.Start
		in.ContractStart, changed = &t, true
	}
	if t := contractTail(c.ContractNumber); in.PolicyRefTail == "" && t != "" && policyTail.MatchString(t) {
		in.PolicyRefTail, changed = t, true
	}
	return changed
}

// InsuranceSubscriptionSource reads every visible subscription that is an insurance (category
// insurance) or marked Vorsorge, marked for tax or not, except ignored ones (subscriptions/port).
type InsuranceSubscriptionSource interface {
	InsuranceSubscriptions(ctx context.Context, s scope.Scope, year int) ([]InsuranceSubscription, error)
}

// InsuranceSubscription is one such subscription with its charges around the year.
type InsuranceSubscription struct {
	ID         uuid.UUID
	OwnerID    uuid.UUID
	Visibility scope.Visibility
	Name       string
	Merchant   string
	CreditorID string
	MandateRef string
	Amount     decimal.Decimal // per Cadence, positive EUR
	Cadence    string          // weekly | monthly | quarterly | half_yearly | yearly | …
	Active     bool
	TaxKind    string // "" | vorsorge | werbungskosten: what the person marked
	// TransactionIDs are the charges booked in [year-1-12-20, year+1-01-10]; ExtractionIDs the
	// mail-only charges of the same window.
	TransactionIDs  []uuid.UUID
	ExtractionIDs   []uuid.UUID
	TermsDocumentID *uuid.UUID
}

// InsuranceView is a policy as the caller sees it for a year: the policy, its year row (nil when
// none) and the booking rows of the year.
type InsuranceView struct {
	Insurance
	Year     *InsuranceYear
	Bookings []InsuranceBooking
}
