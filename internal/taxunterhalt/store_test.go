package taxunterhalt

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/taxunterhalt/port"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func dec(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func day(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

func readRow(table string) dbtest.ReadFunc {
	return func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
		var n int
		err := tx.QueryRow(ctx, "SELECT count(*) FROM "+table+" WHERE id = $1", id).Scan(&n)
		return n == 1, err
	}
}

func TestUnterhaltRegisterIsolation(t *testing.T) {
	d := dbtest.New(t)
	var st Store
	newRecipient := func(ctx context.Context, tx pgx.Tx, s scope.Scope) (uuid.UUID, error) {
		return st.UpsertRecipientCandidate(ctx, tx, s, port.UnterhaltRecipient{MatchKey: "iban:" + uuid.NewString(), Label: "Ivan Petrov",
			IBANCountry: "RU", IBANTail: "1234"})
	}
	tests := []struct {
		table  string
		insert dbtest.InsertFunc
		opts   []dbtest.IsolationOption
	}{
		{"tax_unterhalt_recipients", func(ctx context.Context, tx pgx.Tx, s scope.Scope, _ scope.Visibility) (uuid.UUID, error) {
			return newRecipient(ctx, tx, s)
		}, []dbtest.IsolationOption{dbtest.PrivateOnly()}},
		{"tax_unterhalt_years", func(ctx context.Context, tx pgx.Tx, s scope.Scope, _ scope.Visibility) (uuid.UUID, error) {
			r, err := newRecipient(ctx, tx, s)
			if err != nil {
				return uuid.Nil, err
			}
			if err := st.PutYear(ctx, tx, s, port.UnterhaltYear{RecipientID: r, Year: 2025, IncomeEUR: dec("100")}); err != nil {
				return uuid.Nil, err
			}
			var id uuid.UUID
			return id, tx.QueryRow(ctx, `SELECT id FROM tax_unterhalt_years WHERE recipient_id = $1`, r).Scan(&id)
		}, []dbtest.IsolationOption{dbtest.PrivateOnly()}},
		{"tax_unterhalt_payments", func(ctx context.Context, tx pgx.Tx, s scope.Scope, _ scope.Visibility) (uuid.UUID, error) {
			r, err := newRecipient(ctx, tx, s)
			if err != nil {
				return uuid.Nil, err
			}
			return st.InsertManualPayment(ctx, tx, s, port.UnterhaltPayment{RecipientID: r, BookingDate: day(2025, 3, 1),
				AmountEUR: dec("300"), Channel: port.ChannelBank})
		}, []dbtest.IsolationOption{dbtest.PrivateOnly()}},
		{"tax_unterhalt_settings", func(ctx context.Context, tx pgx.Tx, s scope.Scope, _ scope.Visibility) (uuid.UUID, error) {
			if err := st.PutSettings(ctx, tx, s, port.UnterhaltSettings{Year: 2025, Children: 1}); err != nil {
				return uuid.Nil, err
			}
			var id uuid.UUID
			return id, tx.QueryRow(ctx, `SELECT id FROM tax_unterhalt_settings WHERE owner_id = lh_user_id() AND year = 2025`).Scan(&id)
		}, []dbtest.IsolationOption{dbtest.PrivateOnly()}},
		{"tax_donations", func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			txID := uuid.New()
			if err := st.UpsertDonation(ctx, tx, s, port.Donation{Visibility: v, TransactionID: txID, BookingDate: day(2025, 3, 1),
				AmountEUR: dec("50"), Payee: "UNICEF", Reason: "name"}, ""); err != nil {
				return uuid.Nil, err
			}
			var id uuid.UUID
			return id, tx.QueryRow(ctx, `SELECT id FROM tax_donations WHERE transaction_id = $1`, txID).Scan(&id)
		}, nil},
	}
	for _, tc := range tests {
		t.Run(tc.table, func(t *testing.T) {
			insert := tc.insert
			if len(tc.opts) > 0 {
				// Private-only: a household row is refused by the table's CHECK.
				insert = func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
					id, err := tc.insert(ctx, tx, s, v)
					if err != nil || v == scope.Private {
						return id, err
					}
					_, err = tx.Exec(ctx, `UPDATE `+tc.table+` SET visibility = 'household' WHERE id = $1`, id)
					return id, err
				}
			}
			dbtest.AssertIsolation(t, d, insert, readRow(tc.table), tc.opts...)
		})
	}
	// The register tables refuse a household row outright (strictly private).
	h := d.SeedHousehold(t)
	err := d.InScope(context.Background(), h.A, func(tx pgx.Tx) error {
		_, err := tx.Exec(context.Background(), `INSERT INTO tax_unterhalt_recipients (owner_id, household_id, visibility,
			match_key, label) VALUES (lh_user_id(), lh_household_id(), 'household', 'manual:x', 'x')`)
		return err
	})
	if err == nil {
		t.Fatal("a household Unterhalt recipient must be refused")
	}
}
