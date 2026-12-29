package finance

import (
	"context"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// BookingState is what the tax module's filed guard (§9.56) compares of a booking behind a tax item:
// Fields (date, amount, currency, account, category, tax tag, split) keyed by name, plus a short
// label for the finding. Read in the caller's scope; a booking the caller cannot see is left out.
type BookingState struct {
	ID      uuid.UUID
	OwnerID uuid.UUID
	// Shared marks a booking of a household account.
	Shared bool
	Label  string
	Fields map[string]string
}

// BookingStates reads booking states by id.
type BookingStates interface {
	BookingStates(ctx context.Context, s scope.Scope, ids []uuid.UUID) ([]BookingState, error)
}
