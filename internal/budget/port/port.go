// Package port is what other modules may import from budget (§9.7): the forecast reads the planned
// spend of the budget envelopes, the allowance and the saving pots' contributions through Planner,
// always in the caller's scope. Budget owns envelopes and pots; the forecast only reads them.
package port

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Planned item kinds.
const (
	// KindEnvelope is spending a category envelope (or the caller's allowance) still allows.
	KindEnvelope = "envelope"
	// KindPot is a planned contribution to a saving pot linked to an own account: money moving
	// between own accounts (one item leaves the paying account, one arrives on the pot's account).
	KindPot = "pot"
)

// PlannedSpend is one expected money movement the budget plans.
type PlannedSpend struct {
	Date time.Time
	// AccountID is where it will be booked; nil: the owner's main account (the forecast decides).
	AccountID *uuid.UUID
	// Amount is signed: spending and the paying side of a pot contribution are negative.
	Amount decimal.Decimal
	Kind   string
	// Label names the envelope's category key, «allowance», or the pot's name.
	Label string
	// SourceKind/SourceID name the envelope, allowance or pot behind it.
	SourceKind string
	SourceID   uuid.UUID
	OwnerID    uuid.UUID
	// Shared: the envelope or pot is household-visible.
	Shared bool
}

// Planner is what budget offers the forecast: the planned spend in [from, until] (calendar days).
type Planner interface {
	PlannedSpend(ctx context.Context, s scope.Scope, from, until time.Time) ([]PlannedSpend, error)
}

// TaskKeyPrefix starts the dedupe key of the budget alert to-dos (budget.alert:<source>:<id>:<period>:<level>).
const TaskKeyPrefix = "budget.alert:"
