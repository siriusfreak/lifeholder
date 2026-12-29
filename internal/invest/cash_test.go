package invest

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// CashMovements (invest/port for finance's bank ↔ broker pairing) returns deposits and
// withdrawals of the accounts the caller sees: the spouse sees a shared account's, never a
// private one's.
func TestCashMovements(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	account := func(v scope.Visibility, ref string) uuid.UUID {
		var id uuid.UUID
		err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `INSERT INTO broker_accounts (owner_id, household_id, visibility, broker, account_ref, label,
				domestic) VALUES ($1, $2, $3, 'ibkr', $4, 'IBKR', false) RETURNING id`, a.UserID, a.HouseholdID, string(v), ref).Scan(&id)
		})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	event := func(acc uuid.UUID, v scope.Visibility, kind, date, amount, src string) {
		err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO broker_events (owner_id, household_id, visibility, account_id, kind, trade_date,
				currency, amount, amount_eur, source, source_id) VALUES ($1, $2, $3, $4, $5, $6, 'EUR', $7, $7, 'manual', $8)`,
				a.UserID, a.HouseholdID, string(v), acc, kind, date, amount, src)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	priv := account(scope.Private, "U1111111")
	shared := account(scope.Household, "U2222222")
	event(priv, scope.Private, "deposit", "2026-11-04", "1000.00", "d1")
	event(priv, scope.Private, "dividend", "2026-11-05", "3.10", "x1")
	event(shared, scope.Household, "withdrawal", "2026-11-06", "-250.00", "w1")

	mine, err := f.svc.CashMovements(ctx, a, day("2026-01-01"))
	if err != nil {
		t.Fatal(err)
	}
	if len(mine) != 2 || !mine[0].Amount.Equal(dec("1000")) || mine[0].AccountRef != "U1111111" || mine[0].Shared ||
		mine[0].OwnerID != a.UserID || !mine[1].Amount.Equal(dec("-250")) || !mine[1].Shared || mine[1].Broker != "ibkr" {
		t.Fatalf("owner = %+v", mine)
	}
	spouse, err := f.svc.CashMovements(ctx, b, day("2026-01-01"))
	if err != nil {
		t.Fatal(err)
	}
	if len(spouse) != 1 || spouse[0].AccountID != shared {
		t.Fatalf("spouse = %+v", spouse)
	}
	later, err := f.svc.CashMovements(ctx, a, day("2026-11-05"))
	if err != nil || len(later) != 1 {
		t.Fatalf("since = %+v %v", later, err)
	}
}
