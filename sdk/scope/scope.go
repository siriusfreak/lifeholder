package scope

import (
	"context"
	"errors"

	"github.com/google/uuid"
)

// Scope is the identity a unit of work runs under. It is set on every request by the auth
// middleware and on every per-owner job by the jobs middleware; db.InScope turns it into the
// app.user_id / app.household_id settings that row-level security reads.
type Scope struct {
	UserID      uuid.UUID
	HouseholdID uuid.UUID
}

// ErrMissing is returned when code that needs a scope runs without one. Failing closed here is the
// point: an unscoped query under RLS returns nothing, which would look like "no data" instead of a bug.
var ErrMissing = errors.New("scope: no scope in context")

// ErrInvalid is returned for a scope with a zero user or household id.
var ErrInvalid = errors.New("scope: user and household ids must be set")

// Valid reports whether both ids are set.
func (s Scope) Valid() bool {
	return s.UserID != uuid.Nil && s.HouseholdID != uuid.Nil
}

// Validate returns ErrInvalid for a scope that is not Valid.
func (s Scope) Validate() error {
	if !s.Valid() {
		return ErrInvalid
	}
	return nil
}

// Visibility of a user-data row: private to its owner or shared with the household.
type Visibility string

const (
	Private   Visibility = "private"
	Household Visibility = "household"
)

// Valid reports whether v is one of the two known values.
func (v Visibility) Valid() bool { return v == Private || v == Household }

// CanSee is the visibility predicate shared by RLS (SQL policies) and code paths that filter
// without the database, such as the SSE hub. It must stay identical to the SELECT policy:
// same household AND (shared OR mine).
func (s Scope) CanSee(ownerID, householdID uuid.UUID, v Visibility) bool {
	if !s.Valid() || householdID != s.HouseholdID {
		return false
	}
	return v == Household || ownerID == s.UserID
}

type ctxKey struct{}

// With returns a context carrying s.
func With(ctx context.Context, s Scope) context.Context {
	return context.WithValue(ctx, ctxKey{}, s)
}

// From returns the scope stored in ctx, if any.
func From(ctx context.Context) (Scope, bool) {
	s, ok := ctx.Value(ctxKey{}).(Scope)
	return s, ok && s.Valid()
}

// Require returns the scope stored in ctx or ErrMissing.
func Require(ctx context.Context) (Scope, error) {
	s, ok := From(ctx)
	if !ok {
		return Scope{}, ErrMissing
	}
	return s, nil
}
