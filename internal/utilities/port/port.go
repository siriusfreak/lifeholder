// Package port is what other modules may import from utilities (§9.7, §9.71).
package port

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SupplyEnds reads, per «Договоры» subscription a utility contract is linked to, the contract's last supply
// day (supply_to) in the caller's scope: the subscriptions module then leaves a debit after the end to the
// utilities' own alert (utilities.debit_after_end) instead of raising charged_after_cancel as well.
//
// LinkedSubscriptions lists every subscription a visible utility contract (not withdrawn) is linked to: their price
// changes are the utilities' (price steps and the price_change alert), so subscriptions raises no price_changed
// to-do of its own for them (an Abschlag also moves after every bill and at a switch, which is no price change).
type SupplyEnds interface {
	SupplyEnds(ctx context.Context, s scope.Scope) (map[uuid.UUID]time.Time, error)
	LinkedSubscriptions(ctx context.Context, s scope.Scope) (map[uuid.UUID]bool, error)
}
