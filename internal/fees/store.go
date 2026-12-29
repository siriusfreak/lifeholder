package fees

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

const itemCols = `id, owner_id, visibility, kind, source_kind, source_id, account_key, account_label, counterparty, booked_on,
	amount::text, estimated, claimed, detail, fx_currency, fx_amount::text, fx_bank_rate::text, fx_ecb_rate::text, fx_ecb_day,
	dismissed, seen_at`

func scanItem(r pgx.Row) (Item, error) {
	var it Item
	var vis, amount string
	var fxCcy, fxAmount, fxBank, fxECB *string
	var fxDay *time.Time
	if err := r.Scan(&it.ID, &it.OwnerID, &vis, &it.Kind, &it.SourceKind, &it.SourceID, &it.AccountKey, &it.AccountLabel,
		&it.Counterparty, &it.BookedOn, &amount, &it.Estimated, &it.Claimed, &it.Detail, &fxCcy, &fxAmount, &fxBank, &fxECB, &fxDay,
		&it.Dismissed, &it.SeenAt); err != nil {
		return it, err
	}
	it.Visibility = scope.Visibility(vis)
	it.BookedOn = civil(it.BookedOn)
	var err error
	if it.Amount, err = decimal.NewFromString(amount); err != nil {
		return it, err
	}
	if fxCcy != nil && fxAmount != nil {
		c := &FXCheck{Currency: *fxCcy}
		c.Amount, _ = decimal.NewFromString(*fxAmount)
		if fxBank != nil {
			c.BankRate, _ = decimal.NewFromString(*fxBank)
		}
		if fxECB != nil {
			c.ECBRate, _ = decimal.NewFromString(*fxECB)
		}
		if fxDay != nil {
			c.ECBDay = civil(*fxDay)
		}
		it.FX = c
	}
	return it, nil
}

// listItems reads the items the caller sees (own ones only with own) booked on or after from.
func listItems(ctx context.Context, tx pgx.Tx, from time.Time, own bool) ([]Item, error) {
	q := `SELECT ` + itemCols + ` FROM fee_items WHERE booked_on >= $1 AND (NOT $2 OR owner_id = lh_user_id())
		ORDER BY booked_on DESC, amount DESC, id`
	if from.IsZero() {
		from = time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	rows, err := tx.Query(ctx, q, from, own)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Item, error) { return scanItem(r) })
}

type itemKey struct {
	sourceKind string
	sourceID   uuid.UUID
	kind       string
}

func (it Item) key() itemKey { return itemKey{it.SourceKind, it.SourceID, it.Kind} }

// fingerprint is what a run may change on a row.
func (it Item) fingerprint() string {
	fx := ""
	if it.FX != nil {
		fx = fmt.Sprintf("%s|%s|%s|%s|%s", it.FX.Currency, it.FX.Amount.StringFixed(2), it.FX.BankRate.String(),
			it.FX.ECBRate.String(), it.FX.ECBDay.Format(time.DateOnly))
	}
	return fmt.Sprintf("%s|%s|%s|%s|%s|%s|%t|%t|%s|%s", it.Visibility, it.AccountKey, it.AccountLabel, it.Counterparty,
		it.BookedOn.Format(time.DateOnly), it.Amount.StringFixed(2), it.Estimated, it.Claimed, it.Detail, fx)
}

func fxArgs(c *FXCheck) (ccy, amount, bank, ecb, day any) {
	if c == nil {
		return nil, nil, nil, nil, nil
	}
	ccy, amount = c.Currency, c.Amount.StringFixed(2)
	if !c.BankRate.IsZero() {
		bank = c.BankRate.String()
	}
	if !c.ECBRate.IsZero() {
		ecb = c.ECBRate.String()
	}
	if !c.ECBDay.IsZero() {
		day = c.ECBDay
	}
	return
}

func upsertItem(ctx context.Context, tx pgx.Tx, sc scope.Scope, it Item) error {
	ccy, amount, bank, ecb, day := fxArgs(it.FX)
	_, err := tx.Exec(ctx, `INSERT INTO fee_items (owner_id, household_id, visibility, kind, source_kind, source_id, account_key,
			account_label, counterparty, booked_on, amount, estimated, claimed, detail, fx_currency, fx_amount, fx_bank_rate,
			fx_ecb_rate, fx_ecb_day)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19)
		ON CONFLICT (owner_id, source_kind, source_id, kind) DO UPDATE SET visibility = EXCLUDED.visibility,
			account_key = EXCLUDED.account_key, account_label = EXCLUDED.account_label, counterparty = EXCLUDED.counterparty,
			booked_on = EXCLUDED.booked_on, amount = EXCLUDED.amount, estimated = EXCLUDED.estimated, claimed = EXCLUDED.claimed,
			detail = EXCLUDED.detail, fx_currency = EXCLUDED.fx_currency, fx_amount = EXCLUDED.fx_amount,
			fx_bank_rate = EXCLUDED.fx_bank_rate, fx_ecb_rate = EXCLUDED.fx_ecb_rate, fx_ecb_day = EXCLUDED.fx_ecb_day,
			seen_at = now()`,
		sc.UserID, sc.HouseholdID, string(it.Visibility), it.Kind, it.SourceKind, it.SourceID, it.AccountKey,
		truncate(it.AccountLabel, 200), truncate(it.Counterparty, 200), it.BookedOn, it.Amount.StringFixed(2), it.Estimated,
		it.Claimed, it.Detail, ccy, amount, bank, ecb, day)
	return err
}

const hintCols = `id, owner_id, visibility, code, account_key, account_label, paid::text, saving::text, count, alt_key, alt_label,
	dismissed, task_key`

func scanHint(r pgx.Row) (Hint, error) {
	var h Hint
	var vis, paid, saving string
	if err := r.Scan(&h.ID, &h.OwnerID, &vis, &h.Code, &h.AccountKey, &h.AccountLabel, &paid, &saving, &h.Count, &h.AltKey,
		&h.AltLabel, &h.Dismissed, &h.TaskKey); err != nil {
		return h, err
	}
	h.Visibility = scope.Visibility(vis)
	var err error
	if h.Paid, err = decimal.NewFromString(paid); err != nil {
		return h, err
	}
	h.Saving, err = decimal.NewFromString(saving)
	return h, err
}

func listHints(ctx context.Context, tx pgx.Tx, own bool) ([]Hint, error) {
	rows, err := tx.Query(ctx, `SELECT `+hintCols+` FROM fee_hints WHERE (NOT $1 OR owner_id = lh_user_id())
		ORDER BY saving DESC, code, account_key`, own)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Hint, error) { return scanHint(r) })
}

func (h Hint) fingerprint() string {
	return fmt.Sprintf("%s|%s|%s|%s|%d|%s|%s", h.Visibility, h.AccountLabel, h.Paid.StringFixed(2), h.Saving.StringFixed(2),
		h.Count, h.AltKey, h.AltLabel)
}

func upsertHint(ctx context.Context, tx pgx.Tx, sc scope.Scope, h Hint) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO fee_hints (owner_id, household_id, visibility, code, account_key, account_label, paid,
			saving, count, alt_key, alt_label)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		ON CONFLICT (owner_id, code, account_key) DO UPDATE SET visibility = EXCLUDED.visibility,
			account_label = EXCLUDED.account_label, paid = EXCLUDED.paid, saving = EXCLUDED.saving, count = EXCLUDED.count,
			alt_key = EXCLUDED.alt_key, alt_label = EXCLUDED.alt_label, seen_at = now()
		RETURNING id`,
		sc.UserID, sc.HouseholdID, string(h.Visibility), h.Code, h.AccountKey, truncate(h.AccountLabel, 200),
		h.Paid.StringFixed(2), h.Saving.StringFixed(2), h.Count, h.AltKey, truncate(h.AltLabel, 200)).Scan(&id)
	return id, err
}

func saveTaskKey(ctx context.Context, tx pgx.Tx, id uuid.UUID, key string) error {
	_, err := tx.Exec(ctx, `UPDATE fee_hints SET task_key = $2 WHERE id = $1 AND owner_id = lh_user_id()`, id, key)
	return err
}

// setDismissed marks an item or hint (the caller's own, or a shared one: co-owned UPDATE policy)
// and returns its owner and visibility.
func setDismissed(ctx context.Context, tx pgx.Tx, table string, id uuid.UUID, dismissed bool) (uuid.UUID, scope.Visibility, error) {
	if table != "fee_items" && table != "fee_hints" {
		return uuid.Nil, "", ErrInvalid
	}
	var owner uuid.UUID
	var vis string
	err := tx.QueryRow(ctx, `UPDATE `+table+` SET dismissed = $2 WHERE id = $1 RETURNING owner_id, visibility`, id, dismissed).
		Scan(&owner, &vis)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, "", ErrNotFound
	}
	return owner, scope.Visibility(vis), err
}

func userLocale(ctx context.Context, tx pgx.Tx) (string, error) {
	var l string
	err := tx.QueryRow(ctx, `SELECT locale FROM users WHERE id = lh_user_id()`).Scan(&l)
	if l != "ru" {
		l = "en"
	}
	return l, err
}

func civil(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
