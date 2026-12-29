package networth

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Every query runs in the caller's scope: RLS decides which rows exist for them.

func visibilityOf(shared bool) scope.Visibility {
	if shared {
		return scope.Household
	}
	return scope.Private
}

// ---- members ----

func listMembers(ctx context.Context, tx pgx.Tx, me uuid.UUID) ([]Member, error) {
	rows, err := tx.Query(ctx, `SELECT id, COALESCE(NULLIF(display_name, ''), email) FROM users WHERE household_id = lh_household_id() ORDER BY id`)
	if err != nil {
		return nil, err
	}
	ms, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Member, error) {
		var m Member
		err := r.Scan(&m.ID, &m.Name)
		m.Me = m.ID == me
		return m, err
	})
	return ms, err
}

func userLocale(ctx context.Context, tx pgx.Tx) (string, error) {
	var l string
	err := tx.QueryRow(ctx, `SELECT locale FROM users WHERE id = lh_user_id()`).Scan(&l)
	return l, err
}

// ---- shares ----

type shareJSON struct {
	UserID uuid.UUID `json:"user_id"`
	Pct    string    `json:"pct"`
}

func listShares(ctx context.Context, tx pgx.Tx) (map[ItemKey][]Share, error) {
	rows, err := tx.Query(ctx, `SELECT item_kind, item_id, shares FROM networth_shares WHERE household_id = lh_household_id()`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[ItemKey][]Share{}
	for rows.Next() {
		var k string
		var id uuid.UUID
		var raw []byte
		if err := rows.Scan(&k, &id, &raw); err != nil {
			return nil, err
		}
		var js []shareJSON
		if err := json.Unmarshal(raw, &js); err != nil {
			return nil, err
		}
		shares := make([]Share, 0, len(js))
		for _, s := range js {
			pct, err := decimal.NewFromString(s.Pct)
			if err != nil {
				return nil, err
			}
			shares = append(shares, Share{UserID: s.UserID, Pct: pct})
		}
		out[ItemKey{ItemKind(k), id}] = shares
	}
	return out, rows.Err()
}

func saveShares(ctx context.Context, tx pgx.Tx, sc scope.Scope, key ItemKey, shares []Share) error {
	js := make([]shareJSON, 0, len(shares))
	for _, s := range shares {
		js = append(js, shareJSON{UserID: s.UserID, Pct: s.Pct.StringFixed(2)})
	}
	raw, err := json.Marshal(js)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO networth_shares (owner_id, household_id, item_kind, item_id, shares)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (household_id, item_kind, item_id) DO UPDATE SET shares = EXCLUDED.shares`,
		sc.UserID, sc.HouseholdID, string(key.Kind), key.ID, raw)
	return err
}

func deleteShares(ctx context.Context, tx pgx.Tx, key ItemKey) error {
	_, err := tx.Exec(ctx, `DELETE FROM networth_shares WHERE household_id = lh_household_id() AND item_kind = $1 AND item_id = $2`,
		string(key.Kind), key.ID)
	return err
}

// ---- prefs ----

func listOptIn(ctx context.Context, tx pgx.Tx) (map[ItemKey]bool, error) {
	rows, err := tx.Query(ctx, `SELECT item_kind, item_id FROM networth_prefs WHERE owner_id = lh_user_id() AND include_household`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[ItemKey]bool{}
	for rows.Next() {
		var k string
		var id uuid.UUID
		if err := rows.Scan(&k, &id); err != nil {
			return nil, err
		}
		out[ItemKey{ItemKind(k), id}] = true
	}
	return out, rows.Err()
}

func saveOptIn(ctx context.Context, tx pgx.Tx, sc scope.Scope, key ItemKey, include bool) error {
	_, err := tx.Exec(ctx, `INSERT INTO networth_prefs (owner_id, household_id, item_kind, item_id, include_household)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (owner_id, item_kind, item_id) DO UPDATE SET include_household = EXCLUDED.include_household`,
		sc.UserID, sc.HouseholdID, string(key.Kind), key.ID, include)
	return err
}

// ---- assets ----

const assetColumns = `id, owner_id, visibility, kind, name, value, acquired_on, disposed_on, depreciation, purchase_price,
	depreciation_years, residual_value, include_household, note, updated_at`

func scanAsset(r pgx.Row) (Asset, error) {
	var a Asset
	var vis, kind, dep string
	var years *int16
	err := r.Scan(&a.ID, &a.OwnerID, &vis, &kind, &a.Name, &a.Value, &a.AcquiredOn, &a.DisposedOn, &dep, &a.PurchasePrice,
		&years, &a.ResidualValue, &a.IncludeHousehold, &a.Note, &a.UpdatedAt)
	a.Shared, a.Kind, a.Linear = vis == string(scope.Household), AssetKind(kind), dep == "linear"
	if years != nil {
		a.DepreciationYrs = int(*years)
	}
	a.AcquiredOn, a.DisposedOn = civilPtr(a.AcquiredOn), civilPtr(a.DisposedOn)
	return a, err
}

func listAssets(ctx context.Context, tx pgx.Tx) ([]Asset, error) {
	rows, err := tx.Query(ctx, `SELECT `+assetColumns+` FROM networth_assets ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Asset, error) { return scanAsset(r) })
}

func getAsset(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Asset, error) {
	a, err := scanAsset(tx.QueryRow(ctx, `SELECT `+assetColumns+` FROM networth_assets WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Asset{}, ErrNotFound
	}
	return a, err
}

func assetArgs(a Asset) []any {
	dep := "none"
	var years *int16
	if a.Linear {
		dep = "linear"
		y := int16(a.DepreciationYrs)
		years = &y
	}
	return []any{string(visibilityOf(a.Shared)), string(a.Kind), a.Name, a.Value, a.AcquiredOn, a.DisposedOn, dep, a.PurchasePrice,
		years, a.ResidualValue, a.IncludeHousehold && !a.Shared, a.Note}
}

func insertAsset(ctx context.Context, tx pgx.Tx, sc scope.Scope, a Asset) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO networth_assets (owner_id, household_id, visibility, kind, name, value, acquired_on,
			disposed_on, depreciation, purchase_price, depreciation_years, residual_value, include_household, note)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14) RETURNING id`,
		append([]any{sc.UserID, sc.HouseholdID}, assetArgs(a)...)...).Scan(&id)
	return id, err
}

func updateAsset(ctx context.Context, tx pgx.Tx, id uuid.UUID, a Asset) error {
	tag, err := tx.Exec(ctx, `UPDATE networth_assets SET visibility = $2, kind = $3, name = $4, value = $5, acquired_on = $6,
			disposed_on = $7, depreciation = $8, purchase_price = $9, depreciation_years = $10, residual_value = $11,
			include_household = $12, note = $13
		WHERE id = $1`, append([]any{id}, assetArgs(a)...)...)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

func deleteRow(ctx context.Context, tx pgx.Tx, table string, id uuid.UUID) error {
	// table is one of this module's constants, never input.
	tag, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE id = $1 AND owner_id = lh_user_id()`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// ---- liabilities ----

const liabilityColumns = `id, owner_id, visibility, kind, name, creditor, match_text, principal, annual_rate, installments,
	installment_amount, first_due, opened_on, closed_on, account_id, include_household, note, created_at`

func scanLiability(r pgx.Row) (Liability, error) {
	var l Liability
	var vis, kind string
	var n int16
	err := r.Scan(&l.ID, &l.OwnerID, &vis, &kind, &l.Name, &l.Creditor, &l.MatchText, &l.Principal, &l.AnnualRate, &n,
		&l.InstallmentAmount, &l.FirstDue, &l.OpenedOn, &l.ClosedOn, &l.AccountID, &l.IncludeHousehold, &l.Note, &l.CreatedAt)
	l.Shared, l.Kind, l.Installments = vis == string(scope.Household), LiabilityKind(kind), int(n)
	l.FirstDue = day(l.FirstDue)
	l.OpenedOn, l.ClosedOn = civilPtr(l.OpenedOn), civilPtr(l.ClosedOn)
	return l, err
}

func listLiabilities(ctx context.Context, tx pgx.Tx) ([]Liability, error) {
	rows, err := tx.Query(ctx, `SELECT `+liabilityColumns+` FROM networth_liabilities ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Liability, error) { return scanLiability(r) })
}

func getLiability(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Liability, error) {
	l, err := scanLiability(tx.QueryRow(ctx, `SELECT `+liabilityColumns+` FROM networth_liabilities WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Liability{}, ErrNotFound
	}
	return l, err
}

func liabilityArgs(l Liability) []any {
	return []any{string(visibilityOf(l.Shared)), string(l.Kind), l.Name, l.Creditor, l.MatchText, l.Principal, l.AnnualRate,
		int16(l.Installments), l.InstallmentAmount, l.FirstDue, l.OpenedOn, l.ClosedOn, l.AccountID, l.IncludeHousehold && !l.Shared, l.Note}
}

func insertLiability(ctx context.Context, tx pgx.Tx, sc scope.Scope, l Liability) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO networth_liabilities (owner_id, household_id, visibility, kind, name, creditor, match_text,
			principal, annual_rate, installments, installment_amount, first_due, opened_on, closed_on, account_id, include_household, note)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17) RETURNING id`,
		append([]any{sc.UserID, sc.HouseholdID}, liabilityArgs(l)...)...).Scan(&id)
	return id, err
}

func updateLiability(ctx context.Context, tx pgx.Tx, id uuid.UUID, l Liability) error {
	tag, err := tx.Exec(ctx, `UPDATE networth_liabilities SET visibility = $2, kind = $3, name = $4, creditor = $5, match_text = $6,
			principal = $7, annual_rate = $8, installments = $9, installment_amount = $10, first_due = $11, opened_on = $12,
			closed_on = $13, account_id = $14, include_household = $15, note = $16
		WHERE id = $1`, append([]any{id}, liabilityArgs(l)...)...)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// ---- savings terms ----

const termColumns = `id, owner_id, visibility, account_id, rate, promo_until, follow_rate, matures_on, note`

func scanTerm(r pgx.Row) (SavingsTerm, error) {
	var t SavingsTerm
	var vis string
	err := r.Scan(&t.ID, &t.OwnerID, &vis, &t.AccountID, &t.Rate, &t.PromoUntil, &t.FollowRate, &t.MaturesOn, &t.Note)
	t.Shared = vis == string(scope.Household)
	t.PromoUntil, t.MaturesOn = civilPtr(t.PromoUntil), civilPtr(t.MaturesOn)
	return t, err
}

func listTerms(ctx context.Context, tx pgx.Tx) ([]SavingsTerm, error) {
	rows, err := tx.Query(ctx, `SELECT `+termColumns+` FROM networth_savings_terms ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (SavingsTerm, error) { return scanTerm(r) })
}

func getOwnTerm(ctx context.Context, tx pgx.Tx, accountID uuid.UUID) (SavingsTerm, bool, error) {
	t, err := scanTerm(tx.QueryRow(ctx, `SELECT `+termColumns+` FROM networth_savings_terms
		WHERE owner_id = lh_user_id() AND account_id = $1 FOR UPDATE`, accountID))
	if errors.Is(err, pgx.ErrNoRows) {
		return SavingsTerm{}, false, nil
	}
	return t, err == nil, err
}

func upsertTerm(ctx context.Context, tx pgx.Tx, sc scope.Scope, t SavingsTerm) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO networth_savings_terms (owner_id, household_id, visibility, account_id, rate, promo_until,
			follow_rate, matures_on, note)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (owner_id, account_id) DO UPDATE SET visibility = EXCLUDED.visibility, rate = EXCLUDED.rate,
			promo_until = EXCLUDED.promo_until, follow_rate = EXCLUDED.follow_rate, matures_on = EXCLUDED.matures_on, note = EXCLUDED.note
		RETURNING id`,
		sc.UserID, sc.HouseholdID, string(visibilityOf(t.Shared)), t.AccountID, t.Rate, t.PromoUntil, t.FollowRate, t.MaturesOn, t.Note).Scan(&id)
	return id, err
}

// ---- snapshots ----

// upsertSnapshot stores a month's row; changed is false when an equal row was there already (it
// is then left alone, computed_at included).
func upsertSnapshot(ctx context.Context, tx pgx.Tx, sc scope.Scope, s Snapshot, now time.Time) (changed bool, err error) {
	vis := scope.Private
	if s.View == viewHousehold {
		vis = scope.Household
	}
	t, o := s.Totals, s.OptIn
	tag, err := tx.Exec(ctx, `INSERT INTO networth_snapshots (owner_id, household_id, visibility, view, month, as_of, cash, savings,
			broker, assets, receivables, liabilities, net, optin_assets, optin_liabilities, estimated, computed_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)
		ON CONFLICT (owner_id, view, month) DO UPDATE SET as_of = EXCLUDED.as_of, cash = EXCLUDED.cash, savings = EXCLUDED.savings,
			broker = EXCLUDED.broker, assets = EXCLUDED.assets, receivables = EXCLUDED.receivables,
			liabilities = EXCLUDED.liabilities, net = EXCLUDED.net, optin_assets = EXCLUDED.optin_assets,
			optin_liabilities = EXCLUDED.optin_liabilities, estimated = EXCLUDED.estimated, computed_at = EXCLUDED.computed_at
		WHERE (networth_snapshots.as_of, networth_snapshots.cash, networth_snapshots.savings, networth_snapshots.broker,
				networth_snapshots.assets, networth_snapshots.receivables, networth_snapshots.liabilities, networth_snapshots.net,
				networth_snapshots.optin_assets, networth_snapshots.optin_liabilities, networth_snapshots.estimated)
			IS DISTINCT FROM (EXCLUDED.as_of, EXCLUDED.cash, EXCLUDED.savings, EXCLUDED.broker, EXCLUDED.assets,
				EXCLUDED.receivables, EXCLUDED.liabilities, EXCLUDED.net, EXCLUDED.optin_assets, EXCLUDED.optin_liabilities,
				EXCLUDED.estimated)`,
		sc.UserID, sc.HouseholdID, string(vis), s.View, monthStart(s.Month), s.AsOf, t.Cash, t.Savings, t.Broker, t.Assets,
		t.Receivables, t.Liabilities, t.Net(), o.AssetsTotal(), o.Liabilities, s.Estimated, now)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// snapshotMonths lists the months the caller already has rows for (personal view).
func snapshotMonths(ctx context.Context, tx pgx.Tx) (map[time.Time]bool, error) {
	rows, err := tx.Query(ctx, `SELECT month FROM networth_snapshots WHERE owner_id = lh_user_id() AND view = 'personal'
		AND EXISTS (SELECT 1 FROM networth_snapshots h WHERE h.owner_id = lh_user_id() AND h.view = 'household'
			AND h.month = networth_snapshots.month)`)
	if err != nil {
		return nil, err
	}
	ms, err := pgx.CollectRows(rows, pgx.RowTo[time.Time])
	out := map[time.Time]bool{}
	for _, m := range ms {
		out[day(m)] = true
	}
	return out, err
}

// pruneSnapshots drops the caller's rows before the first month kept (the history start moved later).
func pruneSnapshots(ctx context.Context, tx pgx.Tx, from time.Time) (bool, error) {
	tag, err := tx.Exec(ctx, `DELETE FROM networth_snapshots WHERE owner_id = lh_user_id() AND month < $1`, monthStart(from))
	return err == nil && tag.RowsAffected() > 0, err
}

// setTermVisibility makes a term follow its account's visibility.
func setTermVisibility(ctx context.Context, tx pgx.Tx, id uuid.UUID, shared bool) error {
	_, err := tx.Exec(ctx, `UPDATE networth_savings_terms SET visibility = $2 WHERE id = $1 AND owner_id = lh_user_id()`,
		id, string(visibilityOf(shared)))
	return err
}

// listSnapshots returns the rows of one view the caller sees: their own personal rows, or every
// member's household row.
func listSnapshots(ctx context.Context, tx pgx.Tx, view string) ([]Snapshot, error) {
	q := `SELECT owner_id, view, month, as_of, cash, savings, broker, assets, receivables, liabilities, optin_assets,
			optin_liabilities, estimated, computed_at
		FROM networth_snapshots WHERE household_id = lh_household_id() AND view = $1`
	if view == viewPersonal {
		q += ` AND owner_id = lh_user_id()`
	}
	rows, err := tx.Query(ctx, q+` ORDER BY month, owner_id`, view)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Snapshot, error) {
		var s Snapshot
		var optAssets decimal.Decimal
		err := r.Scan(&s.OwnerID, &s.View, &s.Month, &s.AsOf, &s.Totals.Cash, &s.Totals.Savings, &s.Totals.Broker, &s.Totals.Assets,
			&s.Totals.Receivables, &s.Totals.Liabilities, &optAssets, &s.OptIn.Liabilities, &s.Estimated, &s.ComputedAt)
		s.OptIn.Assets = optAssets
		s.Month, s.AsOf = day(s.Month), day(s.AsOf)
		return s, err
	})
}

// Snapshot views as stored.
const (
	viewPersonal  = "personal"
	viewHousehold = "household"
)

func civilPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	c := day(*t)
	return &c
}
