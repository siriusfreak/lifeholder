package port

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// ValuationReader is what the forecast module needs from invest for the net-worth timeline: the
// value of every broker account visible in s (the caller's own and the spouse's shared ones) on
// each of the given days, in the caller's scope.
type ValuationReader interface {
	Valuations(ctx context.Context, s scope.Scope, days []time.Time) ([]Valuation, error)
}

// Valuation is one broker account on one day, in EUR. An account has no entry for a day before its
// first event.
type Valuation struct {
	AccountID  uuid.UUID
	OwnerID    uuid.UUID
	Visibility scope.Visibility
	Broker     string
	Label      string
	Day        time.Time
	// Securities is quantity × the last known price on or before Day (a mark, else the last trade
	// price, else the cost).
	Securities decimal.Decimal
	// Cash is the cash the events add up to (deposits, trades, income, fees and taxes); an estimate,
	// since a statement's opening cash or currency conversions may be missing. Zero for a share plan
	// (no cash account) and for an account whose events carry no deposit or withdrawal.
	Cash decimal.Decimal
	// CashUnknown: the account's events move cash but carry none of its cash flows (deposits,
	// withdrawals), so the cash they add up to would be wrong; it is left out of Cash.
	CashUnknown bool
	// PriceMissing: some units had no price on or before Day and were valued at cost.
	PriceMissing bool
}

// Values on a date (ADR 0006 §5): what a broker account held at the end of a day, with where the
// value comes from. The tax systems read them strictly: a value is known only when every position
// has a price of the day or the days just before it, which is a broker's price feed (IBKR Flex) or a
// trade; a broker without a price feed reports unknown, and the system raises a finding instead of
// guessing. Net worth may keep reading Valuation's figures, which fall back to older prices and the
// cost (PriceMissing).

// Value origins.
const (
	// ValueBrokerMark: every position valued with a market price (instrument_prices) of the day or
	// the days just before it, and no cash.
	ValueBrokerMark = "broker_mark"
	// ValueComputed: some position valued with its own trade of the day or the days just before it,
	// or cash that the events add up to.
	ValueComputed = "computed"
	// ValueUnknown: see Reason.
	ValueUnknown = "unknown"
)

// Unknown reasons.
const (
	ReasonNoEvents     = "no_events"     // nothing was booked on the account by the day
	ReasonPriceMissing = "price_missing" // a position has no price of the day or the days just before it
	ReasonCashUnknown  = "cash_unknown"  // the events carry none of the account's cash flows (Valuation.CashUnknown)
)

// AccountValue is a broker account's value at the end of a day: Valuation's figures (the same as
// ValuationReader's for that day) with their origin.
type AccountValue struct {
	Valuation
	Origin string
	// Reason says why the value is unknown ("" when known).
	Reason string
}

// Value is the account's value in EUR: the securities and the cash.
func (v AccountValue) Value() decimal.Decimal { return v.Securities.Add(v.Cash) }

// Known reports whether the value is known.
func (v AccountValue) Known() bool { return v.Origin != ValueUnknown }

// ValuationAtReader is what invest offers readers of values on a date, in the caller's scope.
type ValuationAtReader interface {
	// ValuationAt is one account's value (an error when the caller cannot see it).
	ValuationAt(ctx context.Context, s scope.Scope, account uuid.UUID, on time.Time) (AccountValue, error)
	// ValuationsAt is every account visible in s, in account order.
	ValuationsAt(ctx context.Context, s scope.Scope, on time.Time) ([]AccountValue, error)
}
