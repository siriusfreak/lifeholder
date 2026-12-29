package receivables

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

const cols = `id, owner_id, visibility, kind, status, title, counterparty, counterparty_iban, reference, amount, currency,
	received, origin_on, event_on, event_estimated, expected_by, claim_deadline, dates_manual, claimed_on, paid_on,
	settle_manual, contract_id, source, COALESCE(source_key, ''), note, story_attached, overdue_seq, overdue_for,
	created_at, updated_at`

func scanReceivable(row pgx.Row) (Receivable, error) {
	var r Receivable
	var vis string
	var amount *decimal.Decimal
	err := row.Scan(&r.ID, &r.OwnerID, &vis, &r.Kind, &r.Status, &r.Title, &r.Counterparty, &r.CounterpartyIBAN, &r.Reference,
		&amount, &r.Currency, &r.Received, &r.OriginOn, &r.EventOn, &r.EventEstimated, &r.ExpectedBy, &r.ClaimDeadline,
		&r.DatesManual, &r.ClaimedOn, &r.PaidOn, &r.SettleManual, &r.ContractID, &r.Source, &r.SourceKey, &r.Note,
		&r.StoryAttached, &r.OverdueSeq, &r.OverdueFor, &r.CreatedAt, &r.UpdatedAt)
	r.Visibility = scope.Visibility(vis)
	r.Amount = amount
	for _, p := range []**time.Time{&r.OriginOn, &r.EventOn, &r.ExpectedBy, &r.ClaimDeadline, &r.ClaimedOn, &r.PaidOn, &r.OverdueFor} {
		*p = civilPtr(*p)
	}
	return r, err
}

// listReceivables reads the receivables the caller sees (own only when own), with their links.
func listReceivables(ctx context.Context, tx pgx.Tx, own, forUpdate bool) ([]Receivable, error) {
	q := `SELECT ` + cols + ` FROM receivables`
	if own {
		q += ` WHERE owner_id = lh_user_id()`
	}
	q += ` ORDER BY created_at, id`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	rows, err := tx.Query(ctx, q)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Receivable, error) { return scanReceivable(r) })
	if err != nil || len(out) == 0 {
		return out, err
	}
	ids := make([]uuid.UUID, len(out))
	for i, r := range out {
		ids[i] = r.ID
	}
	links, err := linksOf(ctx, tx, ids)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Links = links[out[i].ID]
	}
	return out, nil
}

func getReceivable(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (Receivable, error) {
	q := `SELECT ` + cols + ` FROM receivables WHERE id = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	r, err := scanReceivable(tx.QueryRow(ctx, q, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrNotFound
	}
	if err != nil {
		return r, err
	}
	links, err := linksOf(ctx, tx, []uuid.UUID{id})
	r.Links = links[id]
	return r, err
}

// ownReceivable reads a receivable the caller may change (ErrForbidden: visible, the spouse's).
func ownReceivable(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID) (Receivable, error) {
	// Read first: FOR UPDATE sees only rows the caller may update (RLS), so the spouse's shared row
	// would look missing instead of forbidden.
	r, err := getReceivable(ctx, tx, id, false)
	if err != nil {
		return r, err
	}
	if r.OwnerID != sc.UserID {
		return r, ErrForbidden
	}
	return getReceivable(ctx, tx, id, true)
}

// linksOf reads the visible links of the receivables (any owner's link the caller sees).
func linksOf(ctx context.Context, tx pgx.Tx, ids []uuid.UUID) (map[uuid.UUID][]Link, error) {
	out := map[uuid.UUID][]Link{}
	rows, err := tx.Query(ctx, `SELECT from_id, to_id, role, manual, owner_id FROM evidence_links
		WHERE from_kind = 'receivable' AND to_kind = 'transaction' AND from_id = ANY($1) AND role IN ('settles', 'origin')
		ORDER BY created_at, id`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var from uuid.UUID
		var l Link
		if err := rows.Scan(&from, &l.TransactionID, &l.Role, &l.Manual, &l.OwnerID); err != nil {
			return nil, err
		}
		out[from] = append(out[from], l)
	}
	return out, rows.Err()
}

// takenCredits are the credits settling receivables the run does not decide: every visible settles
// link except the caller's automatic ones on receivables in decide, and the credits a shared
// subscription's participant paid their share with (subscriptions' pool payments, from_kind
// subscription_pool: the friend's Spotify share is not the loan they owe).
func takenCredits(ctx context.Context, tx pgx.Tx, sc scope.Scope, decide map[uuid.UUID]bool) (map[uuid.UUID]bool, error) {
	rows, err := tx.Query(ctx, `SELECT from_kind, from_id, to_id, owner_id, manual FROM evidence_links
		WHERE from_kind IN ('receivable', 'subscription_pool') AND to_kind = 'transaction' AND role = 'settles'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID]bool{}
	for rows.Next() {
		var kind string
		var from, to, owner uuid.UUID
		var manual bool
		if err := rows.Scan(&kind, &from, &to, &owner, &manual); err != nil {
			return nil, err
		}
		if kind == SubjectReceivable && owner == sc.UserID && !manual && decide[from] {
			continue
		}
		out[to] = true
	}
	return out, rows.Err()
}

// setLinks makes the caller's links of role on receivable id exactly txs (manual as given); a link
// is household only when the receivable and the booking are both shared.
func setLinks(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID, role string, txs []uuid.UUID, manual bool,
	shared func(uuid.UUID) bool, recShared bool) error {
	if _, err := tx.Exec(ctx, `DELETE FROM evidence_links WHERE owner_id = lh_user_id() AND from_kind = 'receivable'
		AND from_id = $1 AND to_kind = 'transaction' AND role = $2 AND NOT (to_id = ANY($3))`, id, role, txs); err != nil {
		return err
	}
	for _, t := range txs {
		vis := scope.Private
		if recShared && shared(t) {
			vis = scope.Household
		}
		if _, err := tx.Exec(ctx, `INSERT INTO evidence_links (owner_id, household_id, visibility, from_kind, from_id, to_kind,
				to_id, role, confidence, manual) VALUES ($1, $2, $3, 'receivable', $4, 'transaction', $5, $6, 1, $7)
			ON CONFLICT (owner_id, from_kind, from_id, to_kind, to_id, role)
			DO UPDATE SET visibility = EXCLUDED.visibility, manual = EXCLUDED.manual`,
			sc.UserID, sc.HouseholdID, string(vis), id, t, role, manual); err != nil {
			return err
		}
	}
	return nil
}

// relinkVisibility keeps the caller's links of a receivable household only while both ends are.
func relinkVisibility(ctx context.Context, tx pgx.Tx, id uuid.UUID, recShared bool, shared func(uuid.UUID) bool) error {
	rows, err := tx.Query(ctx, `SELECT id, to_id FROM evidence_links WHERE owner_id = lh_user_id() AND from_kind = 'receivable'
		AND from_id = $1 AND to_kind = 'transaction'`, id)
	if err != nil {
		return err
	}
	type l struct{ id, to uuid.UUID }
	ls, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (l, error) {
		var x l
		return x, r.Scan(&x.id, &x.to)
	})
	if err != nil {
		return err
	}
	for _, x := range ls {
		vis := scope.Private
		if recShared && shared(x.to) {
			vis = scope.Household
		}
		if _, err := tx.Exec(ctx, `UPDATE evidence_links SET visibility = $2 WHERE id = $1 AND visibility <> $2`, x.id, string(vis)); err != nil {
			return err
		}
	}
	return nil
}

func deleteLinks(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM evidence_links WHERE owner_id = lh_user_id() AND from_kind = 'receivable' AND from_id = $1`, id)
	return err
}

// insertReceivable stores r for the caller; with a source key an existing row (also a dismissed
// tombstone) wins and created is false.
// insertReceivable stores r; now (the service clock) is its created_at, which since() measures the
// credit lookback from, so the lookback follows the same clock as the rest of the module.
func insertReceivable(ctx context.Context, tx pgx.Tx, sc scope.Scope, r Receivable, now time.Time) (uuid.UUID, bool, error) {
	var key any
	if r.SourceKey != "" {
		key = r.SourceKey
	}
	var amount any
	if r.Amount != nil {
		amount = r.Amount.StringFixed(2)
	}
	if r.Currency == "" {
		r.Currency = "EUR"
	}
	if r.Visibility == "" {
		r.Visibility = scope.Private
	}
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO receivables (owner_id, household_id, visibility, kind, status, title, counterparty,
			counterparty_iban, reference, amount, currency, origin_on, event_on, event_estimated, expected_by, claim_deadline,
			dates_manual, claimed_on, contract_id, source, source_key, note, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23)
		ON CONFLICT (owner_id, source_key) WHERE source_key IS NOT NULL DO NOTHING
		RETURNING id`,
		sc.UserID, sc.HouseholdID, string(r.Visibility), r.Kind, r.Status, r.Title, r.Counterparty, r.CounterpartyIBAN,
		r.Reference, amount, r.Currency, r.OriginOn, r.EventOn, r.EventEstimated, r.ExpectedBy, r.ClaimDeadline, r.DatesManual,
		r.ClaimedOn, r.ContractID, r.Source, key, r.Note, now).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		err = tx.QueryRow(ctx, `SELECT id FROM receivables WHERE owner_id = lh_user_id() AND source_key = $1`, r.SourceKey).Scan(&id)
		return id, false, err
	}
	return id, err == nil, err
}

// saveReceivable writes every editable column of r (the caller's own row).
func saveReceivable(ctx context.Context, tx pgx.Tx, r Receivable) error {
	var amount any
	if r.Amount != nil {
		amount = r.Amount.StringFixed(2)
	}
	_, err := tx.Exec(ctx, `UPDATE receivables SET visibility = $2, kind = $3, status = $4, title = $5, counterparty = $6,
			counterparty_iban = $7, reference = $8, amount = $9, received = $10, origin_on = $11, event_on = $12,
			event_estimated = $13, expected_by = $14, claim_deadline = $15, dates_manual = $16, claimed_on = $17, paid_on = $18,
			settle_manual = $19, contract_id = $20, note = $21, story_attached = $22, overdue_seq = $23, overdue_for = $24
		WHERE id = $1 AND owner_id = lh_user_id()`,
		r.ID, string(r.Visibility), r.Kind, r.Status, r.Title, r.Counterparty, r.CounterpartyIBAN, r.Reference, amount,
		r.Received.StringFixed(2), r.OriginOn, r.EventOn, r.EventEstimated, r.ExpectedBy, r.ClaimDeadline, r.DatesManual,
		r.ClaimedOn, r.PaidOn, r.SettleManual, r.ContractID, r.Note, r.StoryAttached, r.OverdueSeq, r.OverdueFor)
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

func civil(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

func civilPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	c := civil(*t)
	return &c
}
