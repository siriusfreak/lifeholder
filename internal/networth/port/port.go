// Package port is what other modules may import from networth (§9.7): the forecast reads the
// instalment schedules and savings dates the person entered here instead of detecting them again.
package port

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Instalment is one scheduled payment of a liability visible to the caller.
type Instalment struct {
	LiabilityID uuid.UUID
	OwnerID     uuid.UUID
	Shared      bool
	Name        string
	Creditor    string
	Due         time.Time
	// Amount is what is paid (positive).
	Amount decimal.Decimal
	// CoveredBy is the own account (Klarna, a card) that carries the debt, if any: its booking of
	// the instalment is an internal transfer, not spending.
	CoveredBy *uuid.UUID
	// Paid: a matching booking was found for this instalment.
	Paid bool
}

// SavingsDate is a promo-rate end or a Festgeld maturity of an own savings account.
type SavingsDate struct {
	AccountID uuid.UUID
	OwnerID   uuid.UUID
	Shared    bool
	// Kind is "promo_end" or "maturity".
	Kind string
	On   time.Time
	// Rate is the rate until On; FollowRate the one after a promo (nil: unknown).
	Rate       decimal.Decimal
	FollowRate *decimal.Decimal
}

// Plans is what networth offers, in the caller's scope.
type Plans interface {
	// Instalments lists the instalments due in [from, to].
	Instalments(ctx context.Context, s scope.Scope, from, to time.Time) ([]Instalment, error)
	// SavingsDates lists promo ends and maturities in [from, to].
	SavingsDates(ctx context.Context, s scope.Scope, from, to time.Time) ([]SavingsDate, error)
}
