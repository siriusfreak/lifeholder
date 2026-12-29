package settle

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// ---- settings ----

const settingsCols = `mode, fixed_user_id, fixed_pct::text, start_month, created_month, threshold::text, configured,
	fixed_shares`

func scanSettings(r pgx.Row) (Settings, error) {
	var st Settings
	var fixed *uuid.UUID
	var pct, threshold string
	var shares []byte
	if err := r.Scan(&st.Mode, &fixed, &pct, &st.StartMonth, &st.createdMonth, &threshold, &st.Configured,
		&shares); err != nil {
		return st, err
	}
	st.FixedShares = decodeShares(shares)
	if fixed != nil {
		st.FixedUserID = *fixed
	}
	st.FixedPct, _ = decimal.NewFromString(pct)
	st.Threshold, _ = decimal.NewFromString(threshold)
	st.StartMonth = civil(st.StartMonth)
	st.createdMonth = civil(st.createdMonth)
	return st, nil
}

// ensureSettings reads the household's split, creating the default one (start: this month) when
// there is none yet.
func ensureSettings(ctx context.Context, tx pgx.Tx, sc scope.Scope, today time.Time) (Settings, error) {
	st, err := scanSettings(tx.QueryRow(ctx, `SELECT `+settingsCols+` FROM settle_settings LIMIT 1`))
	if err == nil {
		return st, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return st, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO settle_settings (owner_id, household_id, start_month, created_month)
		VALUES ($1, $2, $3, $3) ON CONFLICT (household_id) DO NOTHING`, sc.UserID, sc.HouseholdID, monthOf(today)); err != nil {
		return st, err
	}
	return scanSettings(tx.QueryRow(ctx, `SELECT `+settingsCols+` FROM settle_settings LIMIT 1`))
}

// decodeShares reads settle_settings.fixed_shares ({"<user id>": "<per cent>"}); a NULL column, or a
// key or value that does not parse, is no share (the split is then equal, see shares).
func decodeShares(raw []byte) map[uuid.UUID]decimal.Decimal {
	if len(raw) == 0 {
		return nil
	}
	var m map[string]string
	if json.Unmarshal(raw, &m) != nil || len(m) == 0 {
		return nil
	}
	out := make(map[uuid.UUID]decimal.Decimal, len(m))
	for k, v := range m {
		id, err1 := uuid.Parse(k)
		pct, err2 := decimal.NewFromString(v)
		if err1 != nil || err2 != nil {
			return nil
		}
		out[id] = pct
	}
	return out
}

// encodeShares is decodeShares' inverse; no shares is NULL.
func encodeShares(shares map[uuid.UUID]decimal.Decimal) ([]byte, error) {
	if len(shares) == 0 {
		return nil, nil
	}
	m := make(map[string]string, len(shares))
	for id, v := range shares {
		m[id.String()] = v.StringFixed(2)
	}
	return json.Marshal(m)
}

func updateSettings(ctx context.Context, tx pgx.Tx, st Settings) error {
	var fixed *uuid.UUID
	if st.Mode == ModeFixed {
		fixed = &st.FixedUserID
	}
	shares, err := encodeShares(st.FixedShares)
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE settle_settings SET mode = $1, fixed_user_id = $2, fixed_pct = $3,
		start_month = $4, threshold = $5, configured = true, fixed_shares = $6`, st.Mode, fixed, st.FixedPct, st.StartMonth,
		st.Threshold, shares)
	if err == nil && tag.RowsAffected() != 1 {
		return ErrNotFound
	}
	return err
}

// ---- members ----

type memberRow struct {
	ID           uuid.UUID
	Name         string
	Hashes       []string
	IncomeSealed string
	IncomeMonths int
	CheckedAt    *time.Time
	// The member's own choice; nil = never saved the split.
	Categories *[]string
	ShareFrom  *time.Time
}

// householdMembers lists the household's users (oldest first) with what their runs stored.
func householdMembers(ctx context.Context, tx pgx.Tx) ([]memberRow, error) {
	rows, err := tx.Query(ctx, `SELECT u.id, u.display_name, coalesce(m.iban_hashes, '{}'), coalesce(m.income_sealed, ''),
			coalesce(m.income_months, 0), m.checked_at, m.categories, m.share_from
		FROM users u LEFT JOIN settle_members m ON m.owner_id = u.id
		WHERE u.household_id = lh_household_id() ORDER BY u.created_at, u.id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (memberRow, error) {
		var m memberRow
		var months int16
		err := r.Scan(&m.ID, &m.Name, &m.Hashes, &m.IncomeSealed, &months, &m.CheckedAt, &m.Categories, &m.ShareFrom)
		m.IncomeMonths = int(months)
		if m.ShareFrom != nil {
			v := civil(*m.ShareFrom)
			m.ShareFrom = &v
		}
		return m, err
	})
}

// saveMember upserts the caller's row; changed says whether the IBAN hashes differ from before.
func saveMember(ctx context.Context, tx pgx.Tx, sc scope.Scope, hashes []string, sealed *string, months int,
	now time.Time) (bool, error) {
	if hashes == nil {
		hashes = []string{} // iban_hashes is NOT NULL: a member without an own account stores '{}'
	}
	var old []string
	err := tx.QueryRow(ctx, `SELECT iban_hashes FROM settle_members WHERE owner_id = $1`, sc.UserID).Scan(&old)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	changed := errors.Is(err, pgx.ErrNoRows) || !slices.Equal(old, hashes)
	_, err = tx.Exec(ctx, `INSERT INTO settle_members (owner_id, household_id, iban_hashes, income_sealed, income_months, checked_at)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (owner_id) DO UPDATE SET iban_hashes = EXCLUDED.iban_hashes, income_sealed = EXCLUDED.income_sealed,
			income_months = EXCLUDED.income_months, checked_at = EXCLUDED.checked_at`,
		sc.UserID, sc.HouseholdID, hashes, sealed, months, now)
	return changed, err
}

// saveConsent stores the caller's own counted categories and the earliest month their run may publish.
func saveConsent(ctx context.Context, tx pgx.Tx, sc scope.Scope, categories []string, from time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO settle_members (owner_id, household_id, categories, share_from) VALUES ($1, $2, $3, $4)
		ON CONFLICT (owner_id) DO UPDATE SET categories = EXCLUDED.categories, share_from = EXCLUDED.share_from`,
		sc.UserID, sc.HouseholdID, categories, from)
	return err
}

// ---- contributions ----

func listContributions(ctx context.Context, tx pgx.Tx, from time.Time) ([]Contribution, error) {
	rows, err := tx.Query(ctx, `SELECT owner_id, month, kind, category_key, amount::text, count FROM settle_contributions
		WHERE month >= $1 ORDER BY month, owner_id, kind, category_key`, from)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Contribution, error) {
		var c Contribution
		var amount string
		if err := r.Scan(&c.OwnerID, &c.Month, &c.Kind, &c.Category, &amount, &c.Count); err != nil {
			return c, err
		}
		c.Month = civil(c.Month)
		var err error
		c.Amount, err = decimal.NewFromString(amount)
		return c, err
	})
}

func contributionKey(c Contribution) string {
	return fmt.Sprintf("%s|%s|%s|%s|%d", c.Month.Format(time.DateOnly), c.Kind, c.Category, c.Amount.StringFixed(2), c.Count)
}

// replaceContributions rewrites the caller's rows; changed says whether anything differs.
func replaceContributions(ctx context.Context, tx pgx.Tx, sc scope.Scope, rows []Contribution) (bool, error) {
	q, err := tx.Query(ctx, `SELECT month, kind, category_key, amount::text, count
		FROM settle_contributions WHERE owner_id = $1`, sc.UserID)
	if err != nil {
		return false, err
	}
	old, err := pgx.CollectRows(q, func(r pgx.CollectableRow) (string, error) {
		var c Contribution
		var amount string
		if err := r.Scan(&c.Month, &c.Kind, &c.Category, &amount, &c.Count); err != nil {
			return "", err
		}
		c.Month = civil(c.Month)
		c.Amount, _ = decimal.NewFromString(amount)
		return contributionKey(c), nil
	})
	if err != nil {
		return false, err
	}
	next := make([]string, 0, len(rows))
	for _, c := range rows {
		next = append(next, contributionKey(c))
	}
	slices.Sort(old)
	slices.Sort(next)
	if slices.Equal(old, next) {
		return false, nil
	}
	if _, err := tx.Exec(ctx, `DELETE FROM settle_contributions WHERE owner_id = $1`, sc.UserID); err != nil {
		return false, err
	}
	for _, c := range rows {
		if _, err := tx.Exec(ctx, `INSERT INTO settle_contributions (owner_id, household_id, month, kind, category_key, amount, count)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`, sc.UserID, sc.HouseholdID, c.Month, c.Kind, c.Category, c.Amount, c.Count); err != nil {
			return false, err
		}
	}
	return true, nil
}

// ---- entries ----

const entryCols = `id, owner_id, kind, source, payer_id, payee_id, amount::text, day, note, tx_id, voided, created_at`

func scanEntry(r pgx.Row) (Entry, error) {
	var e Entry
	var amount string
	var tx *uuid.UUID
	if err := r.Scan(&e.ID, &e.OwnerID, &e.Kind, &e.Source, &e.PayerID, &e.PayeeID, &amount, &e.Day, &e.Note, &tx,
		&e.Voided, &e.Recorded); err != nil {
		return e, err
	}
	if tx != nil {
		e.TxID = *tx
	}
	e.Day = civil(e.Day)
	var err error
	e.Amount, err = decimal.NewFromString(amount)
	return e, err
}

func listEntries(ctx context.Context, tx pgx.Tx) ([]Entry, error) {
	rows, err := tx.Query(ctx, `SELECT `+entryCols+` FROM settle_entries ORDER BY day DESC, created_at DESC, id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Entry, error) { return scanEntry(r) })
}

func bankEntryKey(e Entry) string {
	return fmt.Sprintf("%s|%s|%s|%s|%s|%t", e.TxID, e.PayerID, e.PayeeID, e.Amount.StringFixed(2), e.Day.Format(time.DateOnly),
		e.Voided)
}

// replaceBankEntries rewrites the caller's recognised transfers; changed says whether any differ.
func replaceBankEntries(ctx context.Context, tx pgx.Tx, sc scope.Scope, rows []Entry) (bool, error) {
	q, err := tx.Query(ctx, `SELECT `+entryCols+` FROM settle_entries
		WHERE owner_id = $1 AND source = 'bank'`, sc.UserID)
	if err != nil {
		return false, err
	}
	old, err := pgx.CollectRows(q, func(r pgx.CollectableRow) (string, error) {
		e, err := scanEntry(r)
		return bankEntryKey(e), err
	})
	if err != nil {
		return false, err
	}
	next := make([]string, 0, len(rows))
	for _, e := range rows {
		next = append(next, bankEntryKey(e))
	}
	slices.Sort(old)
	slices.Sort(next)
	if slices.Equal(old, next) {
		return false, nil
	}
	if _, err := tx.Exec(ctx, `DELETE FROM settle_entries WHERE owner_id = $1 AND source = 'bank'`, sc.UserID); err != nil {
		return false, err
	}
	for _, e := range rows {
		if _, err := tx.Exec(ctx, `INSERT INTO settle_entries (owner_id, household_id, kind, source, payer_id, payee_id,
				amount, day, tx_id, voided) VALUES ($1, $2, 'transfer', 'bank', $3, $4, $5, $6, $7, $8)`,
			sc.UserID, sc.HouseholdID, e.PayerID, e.PayeeID, e.Amount, e.Day, e.TxID, e.Voided); err != nil {
			return false, err
		}
	}
	return true, nil
}

func insertEntry(ctx context.Context, tx pgx.Tx, sc scope.Scope, e Entry) (Entry, error) {
	return scanEntry(tx.QueryRow(ctx, `INSERT INTO settle_entries (owner_id, household_id, kind, source, payer_id, payee_id,
			amount, day, note) VALUES ($1, $2, $3, 'manual', $4, $5, $6, $7, $8) RETURNING `+entryCols,
		sc.UserID, sc.HouseholdID, e.Kind, e.PayerID, e.PayeeID, e.Amount, e.Day, e.Note))
}

// ---- accounts ----

func accountModes(ctx context.Context, tx pgx.Tx) (map[uuid.UUID]string, error) {
	rows, err := tx.Query(ctx, `SELECT account_id, mode FROM settle_accounts`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID]string{}
	for rows.Next() {
		var id uuid.UUID
		var mode string
		if err := rows.Scan(&id, &mode); err != nil {
			return nil, err
		}
		out[id] = mode
	}
	return out, rows.Err()
}

// setAccountMode stores how the caller's shared account counts; a row of the other member for the
// same account (left from before the account changed hands) is not the caller's to change.
func setAccountMode(ctx context.Context, tx pgx.Tx, sc scope.Scope, account uuid.UUID, mode string) error {
	tag, err := tx.Exec(ctx, `INSERT INTO settle_accounts (owner_id, household_id, account_id, mode) VALUES ($1, $2, $3, $4)
		ON CONFLICT (household_id, account_id) DO UPDATE SET mode = EXCLUDED.mode WHERE settle_accounts.owner_id = $1`,
		sc.UserID, sc.HouseholdID, account, mode)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrForbidden
	}
	return err
}

// ---- overrides ----

func listOverrides(ctx context.Context, tx pgx.Tx, sc scope.Scope) (map[uuid.UUID]bool, error) {
	rows, err := tx.Query(ctx, `SELECT tx_id, include FROM settle_overrides WHERE owner_id = $1`, sc.UserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID]bool{}
	for rows.Next() {
		var id uuid.UUID
		var inc bool
		if err := rows.Scan(&id, &inc); err != nil {
			return nil, err
		}
		out[id] = inc
	}
	return out, rows.Err()
}

func setOverride(ctx context.Context, tx pgx.Tx, sc scope.Scope, txID uuid.UUID, mode string) error {
	if mode == OverrideAuto {
		_, err := tx.Exec(ctx, `DELETE FROM settle_overrides WHERE owner_id = $1 AND tx_id = $2`, sc.UserID, txID)
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO settle_overrides (owner_id, household_id, tx_id, include) VALUES ($1, $2, $3, $4)
		ON CONFLICT (owner_id, tx_id) DO UPDATE SET include = EXCLUDED.include`,
		sc.UserID, sc.HouseholdID, txID, mode == OverrideInclude)
	return err
}

func userLocale(ctx context.Context, tx pgx.Tx) (string, error) {
	var l string
	err := tx.QueryRow(ctx, `SELECT locale FROM users WHERE id = lh_user_id()`).Scan(&l)
	if l != "ru" {
		l = "en"
	}
	return l, err
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
