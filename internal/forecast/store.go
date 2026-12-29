package forecast

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// thresholds reads the caller's own thresholds per account.
func thresholds(ctx context.Context, tx pgx.Tx) (map[uuid.UUID]decimal.Decimal, error) {
	rows, err := tx.Query(ctx, `SELECT account_id, low_balance::text FROM forecast_accounts
		WHERE owner_id = lh_user_id() AND low_balance IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID]decimal.Decimal{}
	for rows.Next() {
		var id uuid.UUID
		var v string
		if err := rows.Scan(&id, &v); err != nil {
			return nil, err
		}
		d, err := decimal.NewFromString(v)
		if err != nil {
			return nil, err
		}
		out[id] = d
	}
	return out, rows.Err()
}

func setThreshold(ctx context.Context, tx pgx.Tx, sc scope.Scope, accountID uuid.UUID, low *decimal.Decimal) error {
	var v any
	if low != nil {
		v = low.Round(2).String()
	}
	_, err := tx.Exec(ctx, `INSERT INTO forecast_accounts (owner_id, household_id, account_id, low_balance)
		VALUES ($1, $2, $3, $4::numeric)
		ON CONFLICT (owner_id, account_id) DO UPDATE SET low_balance = EXCLUDED.low_balance`,
		sc.UserID, sc.HouseholdID, accountID, v)
	return err
}

// alertState is the «мало денег» to-do episode of one account.
type alertState struct {
	Seq  int
	Open bool
	On   *time.Time
}

func alertStates(ctx context.Context, tx pgx.Tx) (map[uuid.UUID]alertState, error) {
	rows, err := tx.Query(ctx, `SELECT account_id, alert_seq, alert_open, alert_on FROM forecast_accounts
		WHERE owner_id = lh_user_id()`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID]alertState{}
	for rows.Next() {
		var id uuid.UUID
		var st alertState
		if err := rows.Scan(&id, &st.Seq, &st.Open, &st.On); err != nil {
			return nil, err
		}
		out[id] = st
	}
	return out, rows.Err()
}

func saveAlert(ctx context.Context, tx pgx.Tx, sc scope.Scope, accountID uuid.UUID, st alertState) error {
	_, err := tx.Exec(ctx, `INSERT INTO forecast_accounts (owner_id, household_id, account_id, alert_seq, alert_open, alert_on)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (owner_id, account_id) DO UPDATE SET alert_seq = EXCLUDED.alert_seq,
			alert_open = EXCLUDED.alert_open, alert_on = EXCLUDED.alert_on`,
		sc.UserID, sc.HouseholdID, accountID, st.Seq, st.Open, st.On)
	return err
}

func userLocale(ctx context.Context, tx pgx.Tx) (string, error) {
	var l string
	err := tx.QueryRow(ctx, `SELECT locale FROM users WHERE id = lh_user_id()`).Scan(&l)
	return l, err
}
