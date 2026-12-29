package jobs

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SystemDB is the part of db.DB fan-out needs.
type SystemDB interface {
	AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error
}

// ManyInserter is satisfied by *river.Client[pgx.Tx].
type ManyInserter interface {
	InsertManyTx(ctx context.Context, tx pgx.Tx, params []river.InsertManyParams) ([]*rivertype.JobInsertResult, error)
}

// Target is one row a periodic job fans out to: the row id and its owner scope. Nothing else may
// be read on the system path (§9.1).
type Target struct {
	ID    uuid.UUID
	Scope scope.Scope
}

// FanOut runs query as the system role, which must select exactly (id, owner_id, household_id),
// and inserts one job per row built by build, in the same transaction. Typical use is a periodic
// worker that enumerates google_accounts or bank connections and enqueues per-owner sync jobs.
func FanOut(ctx context.Context, d SystemDB, ins ManyInserter, reason, query string, build func(Target) (river.JobArgs, *river.InsertOpts)) (int, error) {
	n := 0
	err := d.AsSystem(ctx, reason, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query)
		if err != nil {
			return err
		}
		if fds := rows.FieldDescriptions(); len(fds) != 3 {
			rows.Close()
			return fmt.Errorf("jobs: fan-out query must select (id, owner_id, household_id), got %d columns", len(fds))
		}
		var params []river.InsertManyParams
		for rows.Next() {
			var t Target
			if err := rows.Scan(&t.ID, &t.Scope.UserID, &t.Scope.HouseholdID); err != nil {
				rows.Close()
				return err
			}
			args, opts := build(t)
			params = append(params, river.InsertManyParams{Args: args, InsertOpts: opts})
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(params) == 0 {
			return nil
		}
		res, err := ins.InsertManyTx(ctx, tx, params)
		n = len(res)
		return err
	})
	return n, err
}
