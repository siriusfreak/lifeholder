// Package port is what other modules may import from health (§9.7). The tax module (Vorsorgeaufwand:
// a Krankenkasse bonus may reduce the deductible contributions; the treatment — Leistung or
// Beitragserstattung — must be checked against the current BMF letter before tax uses it) reads the
// caller's own bonus payouts; health data is private, so it is always the caller's own.
package port

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// BonusPayout is the payout of one bonus programme year.
type BonusPayout struct {
	ProgrammeYear  int
	Amount         decimal.Decimal
	PaidOn         time.Time
	TransactionIDs []uuid.UUID // empty when entered by hand
	Manual         bool
}

// BonusPayouts lists the caller's payouts paid in a calendar year.
type BonusPayouts interface {
	BonusPayouts(ctx context.Context, s scope.Scope, paidYear int) ([]BonusPayout, error)
}
