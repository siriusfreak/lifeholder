package jobs

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// ScopedDB is the part of db.DB a worker needs to run in its job's scope.
type ScopedDB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
}

// InJobScope runs fn InScope of the scope the middleware put into ctx. Workers of per-owner jobs
// use this instead of reading args.UserID themselves, so there is one path from args to RLS.
func InJobScope(ctx context.Context, d ScopedDB, fn func(pgx.Tx) error) error {
	s, err := scope.Require(ctx)
	if err != nil {
		return Safe("job has no scope", err)
	}
	return d.InScope(ctx, s, fn)
}
