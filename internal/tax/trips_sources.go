package tax

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Consumer ports of the trips register (§9.38), adapted in server. Both are optional.

// ApplicationSource scans the caller's own mailbox (mail/port.ApplicationMail).
type ApplicationSource interface {
	ApplicationSignals(ctx context.Context, s scope.Scope, from, to time.Time) ([]ApplicationSignal, error)
}

// MailReimbursement is an employer's settled travel expense statement in the caller's own mail
// (§9.85): the trip's days and the amount reimbursed tax-free (§3 Nr. 16 EStG). Only the email id,
// the days, the place and the amount cross the boundary (§9.11).
type MailReimbursement struct {
	EmailID  uuid.UUID
	From, To time.Time
	Place    string
	Amount   decimal.Decimal
	Currency string
}

// ReimbursementSource reads the caller's own expense statements whose trip overlaps [from, to)
// (mail/port.TripReimbursementMail).
type ReimbursementSource interface {
	TripReimbursements(ctx context.Context, s scope.Scope, from, to time.Time) ([]MailReimbursement, error)
}

// CandidateFromMailReimbursement turns an expense statement into a reimbursement of the trip it
// settles: dated on the trip's last day, so it matches that trip (the statement names it), sourced
// to the email (owner-only). Not EUR, or nothing reimbursed: no candidate.
func CandidateFromMailReimbursement(m MailReimbursement) (CostCandidate, bool) {
	if !m.Amount.IsPositive() || (m.Currency != "" && m.Currency != "EUR") {
		return CostCandidate{}, false
	}
	return CostCandidate{SourceKind: CostSourceEmail, SourceID: m.EmailID, Label: "Reisekostenabrechnung", On: m.To,
		Amount: m.Amount, Kind: CostReimbursement, Text: strings.ToLower("reisekostenabrechnung " + m.Place)}, true
}

// RentSource reads the rent contracts the caller sees (subscriptions contracts register).
type RentSource interface {
	RentContracts(ctx context.Context, s scope.Scope) ([]RentContract, error)
}
