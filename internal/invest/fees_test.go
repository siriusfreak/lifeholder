package invest

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// BrokerFees (invest/port for the fee audit) returns trade commissions and fee events of the
// accounts the caller sees, in EUR: the spouse sees a shared account's, never a private one's.
func TestBrokerFees(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	account := func(v scope.Visibility, ref string) uuid.UUID {
		var id uuid.UUID
		err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `INSERT INTO broker_accounts (owner_id, household_id, visibility, broker, account_ref, label,
				domestic) VALUES ($1, $2, $3, 'trade_republic', $4, 'TR', true) RETURNING id`, a.UserID, a.HouseholdID, string(v), ref).Scan(&id)
		})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	event := func(acc uuid.UUID, v scope.Visibility, kind, date, amount, fee, src string) {
		err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO broker_events (owner_id, household_id, visibility, account_id, kind, trade_date,
				currency, amount, amount_eur, fee, fee_eur, source, source_id) VALUES ($1, $2, $3, $4, $5, $6, 'EUR', $7, $7, $8, $8,
				'manual', $9)`, a.UserID, a.HouseholdID, string(v), acc, kind, date, amount, fee, src)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	priv := account(scope.Private, "")
	shared := account(scope.Household, "S1")
	event(priv, scope.Private, "fee", "2026-03-01", "-5.00", "0", "f1")
	event(priv, scope.Private, "deposit", "2026-03-02", "100.00", "0", "d1")
	event(shared, scope.Household, "fee", "2026-03-03", "-2.50", "0.50", "f2")
	event(priv, scope.Private, "fee", "2025-01-01", "-9.00", "0", "old")

	mine, err := f.svc.BrokerFees(ctx, a, day("2026-01-01"), day("2026-12-31"))
	if err != nil {
		t.Fatal(err)
	}
	if len(mine) != 2 || !mine[0].Amount.Equal(dec("5")) || mine[0].Kind != "fee" || !mine[1].Amount.Equal(dec("3")) ||
		!mine[1].Shared {
		t.Fatalf("owner = %+v", mine)
	}
	spouse, err := f.svc.BrokerFees(ctx, b, day("2026-01-01"), day("2026-12-31"))
	if err != nil {
		t.Fatal(err)
	}
	if len(spouse) != 1 || spouse[0].AccountID != shared {
		t.Fatalf("spouse = %+v", spouse)
	}
}
