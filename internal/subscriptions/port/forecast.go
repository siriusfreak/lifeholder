package port

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Cadences of a planned subscription (PlannedSubscription.Cadence).
const (
	CadenceWeekly     = "weekly"
	CadenceMonthly    = "monthly"
	CadenceQuarterly  = "quarterly"
	CadenceHalfYearly = "halfyearly"
	CadenceYearly     = "yearly"
)

// PlannedSubscription is a confirmed (active) subscription the caller sees, with what the
// forecast needs to place its next charges. Suggestions, ignored and cancelled ones are left out.
type PlannedSubscription struct {
	ID       uuid.UUID
	OwnerID  uuid.UUID
	Name     string
	Category string
	Cadence  string
	// Amount is one charge (positive); Variable marks an amount that varies from charge to charge.
	Amount   decimal.Decimal
	Currency string
	Variable bool
	// AccountID is the account the charges are booked on (nil: not known).
	AccountID  *uuid.UUID
	LastCharge *time.Time
	NextCharge *time.Time
	// TermEnd is the end of the contract when it was cancelled with an end date still ahead.
	TermEnd    *time.Time
	Visibility scope.Visibility
}

// Planner is the read API for the forecast module, in the caller's scope.
type Planner interface {
	PlannedSubscriptions(ctx context.Context, s scope.Scope) ([]PlannedSubscription, error)
}
