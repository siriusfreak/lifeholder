// Package port is what other modules may import from the tax core (§9.7, ARCH §4.3): the errors
// the tax modules (taxworkroom, taxtrips, ...) share with the core, so a module's use case fails
// with the same sentinel the core's REST and MCP layers map to a problem code.
package port

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Errors returned by the tax use cases (the core's tax.ErrX are these values).
var (
	ErrNotFound    = errors.New("tax: not found")
	ErrInvalid     = errors.New("tax: invalid input")
	ErrUnsupported = errors.New("tax: no parameters for this year")
	ErrForbidden   = errors.New("tax: not allowed")
	ErrNotAMember  = errors.New("tax: not a household member")
)

// EvidenceKey names a record (an evidence kind and its id), as the refs registry does.
type EvidenceKey struct {
	Kind string
	ID   uuid.UUID
}

// Core is what the tax modules ask the tax core while they change their records (the core's
// Service implements it; main hands it to the modules).
type Core interface {
	// QueueEvaluate marks a year's inputs changed and queues the caller's evaluation of it in tx.
	QueueEvaluate(ctx context.Context, tx pgx.Tx, sc scope.Scope, year int) error
	// ArbeitszimmerYear reports whether the core has Arbeitszimmer parameters for a year.
	ArbeitszimmerYear(year int) bool
}
