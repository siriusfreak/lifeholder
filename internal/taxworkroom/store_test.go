package taxworkroom

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/taxworkroom/port"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func readRow(table string) dbtest.ReadFunc {
	return func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
		var n int
		err := tx.QueryRow(ctx, "SELECT count(*) FROM "+table+" WHERE id = $1", id).Scan(&n)
		return n == 1, err
	}
}

// The setup table is private only: the spouse and strangers never read a row.
func TestAZIsolation(t *testing.T) {
	d := dbtest.New(t)
	var year atomic.Int32
	year.Store(2030)
	insert := func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
		y := int(year.Add(1))
		if err := (Store{}).Put(ctx, tx, s, port.Setup{Year: y, Mittelpunkt: port.MittelpunktYes, SharedPct: 50}); err != nil {
			return uuid.Nil, err
		}
		var id uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT id FROM tax_arbeitszimmer WHERE owner_id = $1 AND year = $2`, s.UserID, y).Scan(&id); err != nil {
			return uuid.Nil, err
		}
		if v != scope.Private {
			_, err := tx.Exec(ctx, `UPDATE tax_arbeitszimmer SET visibility = 'household' WHERE id = $1`, id)
			return id, err
		}
		return id, nil
	}
	dbtest.AssertIsolation(t, d, insert, readRow("tax_arbeitszimmer"), dbtest.PrivateOnly())
}
