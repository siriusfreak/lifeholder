package port

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// BrokerFee is one broker charge the fee audit (internal/fees, §9.46) counts: the commission of a
// trade or a separate fee event (custody, market data, Fremdspesen), in EUR.
type BrokerFee struct {
	// ID is the broker_event id (refs kind "broker_event").
	ID        uuid.UUID
	AccountID uuid.UUID
	OwnerID   uuid.UUID
	// Shared: the broker account is shared with the household.
	Shared       bool
	Broker       string // "ibkr", "trade_republic", "other"
	AccountLabel string
	Date         time.Time
	// Kind is the event's kind (buy, sell, fee, dividend, …); Amount the fee in EUR (positive).
	Kind        string
	Amount      decimal.Decimal
	Description string
}

// FeeReader is what invest offers the fee audit: the broker fees of every broker account visible
// in s booked in [from, to] (RLS deciding), oldest first.
type FeeReader interface {
	BrokerFees(ctx context.Context, s scope.Scope, from, to time.Time) ([]BrokerFee, error)
}
