package tax

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// SQL of the core's items the trips sync owns (tax_items) and the payments the purchase register
// already holds; the register's own tables are taxtrips's.

// ownItemsOf lists the caller's own items of the given origins in a year.
func ownItemsOf(ctx context.Context, tx pgx.Tx, yearID uuid.UUID, origins []string) ([]Item, error) {
	rows, err := tx.Query(ctx, `SELECT `+itemColumns+` FROM tax_items WHERE tax_year_id = $1 AND owner_id = lh_user_id()
		AND origin = ANY($2)`, yearID, storedOrigins(origins...))
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Item, error) { return scanItem(r) })
}

// setTripItem updates what the sync owns on the caller's item; its Kennzahl goes to kz and form_ref.
func setTripItem(ctx context.Context, tx pgx.Tx, id uuid.UUID, w wantItem) error {
	if err := checkValues(fieldValue{taxsys.FieldItemFormRef, w.Kz, true}); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE tax_items SET description = $2, amount = $3, kz = $4, form_ref = $4, adjustment = $5,
		visibility = $6 WHERE id = $1 AND owner_id = lh_user_id()`, id, w.Desc, w.Amount, w.Kz, w.Adjustment, string(w.Visibility))
	return err
}

// wkDedupeKeys are the payments the purchase register already holds as Werbungskosten, as a §35a
// cost or as Krankheitskosten (§33), so the trips refresh does not count them a second time (a
// removal firm the register holds as haushaltsnah, a taxi it holds as Krankheitskosten: §35a Abs. 5
// S. 1 and §33 Abs. 2 S. 2 EStG rule out the same expense twice). It returns both key forms: the
// items' payment keys (dedupe_key "transaction:<id>#<line>" → "transaction:<id>", the part before
// '#' as itemsByPayment compares them) and every member ("mail_extraction:<id>", "document:<id>",
// "transaction:<id>") of a purchase with such a line that is not rejected or private: an item the
// owner accepted, a line R013/R040/R090 still suggests, or one reimbursed by the employer (§3c EStG,
// it is no cost either).
func wkDedupeKeys(ctx context.Context, tx pgx.Tx, year int) (map[string]bool, error) {
	rows, err := tx.Query(ctx, `SELECT split_part(i.dedupe_key, '#', 1) FROM tax_items i JOIN tax_years y ON y.id = i.tax_year_id
		WHERE y.year BETWEEN $1 - 1 AND $1 + 1 AND i.family IN ('wk', '35a', 'agb') AND i.dedupe_key IS NOT NULL
			AND i.status <> 'rejected'
		UNION
		SELECT m.subject_kind || ':' || m.subject_id::text FROM tax_purchase_members m
		WHERE m.owner_id = lh_user_id() AND EXISTS (SELECT 1 FROM tax_purchase_lines l WHERE l.purchase_id = m.purchase_id
			AND split_part(l.category, '.', 1) IN ('wk', '35a', 'agb') AND l.decision NOT IN ('rejected', 'private'))`, year)
	if err != nil {
		return nil, err
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
	out := make(map[string]bool, len(keys))
	for _, k := range keys {
		out[k] = true
	}
	return out, err
}
