package port

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// CashMovementReader is what finance needs from invest to pair bank transfers with the broker's
// own record of them (a Sparkasse debit to Interactive Brokers ↔ the IBKR deposit): the cash
// deposits and withdrawals of every broker account visible in s (the caller's own and the spouse's
// shared ones), RLS deciding. Neither side is income or spending.
type CashMovementReader interface {
	CashMovements(ctx context.Context, s scope.Scope, since time.Time) ([]CashMovement, error)
}

// CashMovement is one deposit (Amount > 0) or withdrawal (Amount < 0) on a broker account.
type CashMovement struct {
	// ID is the broker_event id (refs kind "broker_event").
	ID        uuid.UUID
	AccountID uuid.UUID
	OwnerID   uuid.UUID
	// Shared: the broker account is shared with the household.
	Shared       bool
	Broker       string // "ibkr", "trade_republic", "other"
	AccountLabel string
	// AccountRef is the broker's account number (IBKR U1234567; "" when the broker has none).
	AccountRef  string
	Date        time.Time
	Amount      decimal.Decimal
	Currency    string
	Description string
}
