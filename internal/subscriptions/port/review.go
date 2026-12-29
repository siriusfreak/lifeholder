package port

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// ReviewSubscription is a subscription as the month and year review (internal/reports, §9.31)
// sees it: every visible one except ignored ones and merged duplicates, with its price changes in
// the requested window. Amounts are positive, per Cadence.
type ReviewSubscription struct {
	ID       uuid.UUID
	OwnerID  uuid.UUID
	Name     string
	Category string
	Cadence  string
	// Status is suggested, active or cancelled.
	Status      string
	Amount      decimal.Decimal
	Currency    string
	Variable    bool
	FirstCharge *time.Time
	CancelledOn *time.Time
	// PriceChanges are the detector's price_changed findings dated in the window (dismissed ones
	// included: the price changed all the same).
	PriceChanges []PriceChange
	Visibility   scope.Visibility
}

// PriceChange is one detected change of a subscription's charge.
type PriceChange struct {
	On  time.Time
	Old decimal.Decimal
	New decimal.Decimal
}

// Reviewer is the read API for the review, in the caller's scope; from and to bound the price
// changes (both inclusive).
type Reviewer interface {
	ReviewSubscriptions(ctx context.Context, s scope.Scope, from, to time.Time) ([]ReviewSubscription, error)
}
