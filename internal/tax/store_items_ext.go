package tax

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// Item store helpers of the registers: items made from purchase lines and assets are kept in step
// with their source (one item per line, one per asset and year).

// itemsByLine returns the items made from purchase lines visible to the caller, any year, the
// live ones (not rejected) first.
func itemsByLine(ctx context.Context, tx pgx.Tx, lineID uuid.UUID) ([]Item, error) {
	rows, err := tx.Query(ctx, `SELECT `+itemColumns+` FROM tax_items WHERE purchase_line_id = $1
		ORDER BY (status = 'rejected'), (visibility = 'household') DESC, created_at, id`, lineID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Item
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// itemsByLines is itemsByLine for many lines in one query (line id → its items, same order).
func itemsByLines(ctx context.Context, tx pgx.Tx, lineIDs []uuid.UUID) (map[uuid.UUID][]Item, error) {
	out := map[uuid.UUID][]Item{}
	if len(lineIDs) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `SELECT `+itemColumns+` FROM tax_items WHERE purchase_line_id = ANY($1)
		ORDER BY purchase_line_id, (status = 'rejected'), (visibility = 'household') DESC, created_at, id`, lineIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		if it.PurchaseLineID != nil {
			out[*it.PurchaseLineID] = append(out[*it.PurchaseLineID], it)
		}
	}
	return out, rows.Err()
}

// itemByOrigin returns the item of a rule's source key in a year visible to the caller (the
// household one first).
func itemByOrigin(ctx context.Context, tx pgx.Tx, yearID uuid.UUID, origin, key string) (Item, error) {
	return scanItem(tx.QueryRow(ctx, `SELECT `+itemColumns+` FROM tax_items
		WHERE tax_year_id = $1 AND origin = ANY($2) AND origin_key = $3
		ORDER BY (visibility = 'household') DESC, created_at LIMIT 1`, yearID, storedOrigins(origin), key))
}

// rewriteItem stores what a register derives for an item: amounts, category, person, Kennzahl (kz
// and form_ref), payment key, status and visibility (the owner's rows, or a co-owned household row).
// The category and the Kennzahl are checked first (vocab.go).
func rewriteItem(ctx context.Context, tx pgx.Tx, it Item) error {
	if err := checkValues(fieldValue{taxsys.FieldItemCategory, string(it.Category), false},
		fieldValue{taxsys.FieldItemFormRef, it.Kz, true}); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE tax_items SET status = $2, description = $3, amount = $4, deductible_share = $5,
		labour_amount = $6, visibility = $7, person_user_id = $8, category = $9, kz = $10, form_ref = $10, dedupe_key = $11,
		paid_on = $12, adjustment = $13
		WHERE id = $1`,
		it.ID, string(it.Status), it.Description, it.Amount, it.DeductibleShare, it.LabourAmount, string(it.Visibility),
		it.PersonUserID, string(it.Category), nullStr(it.Kz), nullStr(it.DedupeKey), it.PaidOn, it.Adjustment)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// deleteOwnItem removes one of the caller's items with the caller's evidence links of it.
func deleteOwnItem(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	if _, err := tx.Exec(ctx, `DELETE FROM evidence_links WHERE from_kind = $1 AND from_id = $2 AND owner_id = lh_user_id()`,
		SubjectItem, id); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `DELETE FROM tax_items WHERE id = $1 AND owner_id = lh_user_id()`, id)
	return err
}

// pruneSuggestions deletes the caller's still-suggested items of the given rules (origins) in a
// year whose source the evaluation no longer drafted (a line was rejected
// elsewhere, reclassified, moved to another year or merged away). Decided items stay.
func pruneSuggestions(ctx context.Context, tx pgx.Tx, yearID uuid.UUID, origins, keep []string) (int, error) {
	if keep == nil {
		keep = []string{}
	}
	rows, err := tx.Query(ctx, `SELECT id FROM tax_items WHERE tax_year_id = $1 AND owner_id = lh_user_id()
		AND status = 'suggested' AND origin = ANY($2) AND NOT (coalesce(origin_key, '') = ANY($3))`, yearID,
		storedOrigins(origins...), keep)
	if err != nil {
		return 0, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return 0, err
	}
	for _, id := range ids {
		if err := deleteOwnItem(ctx, tx, id); err != nil {
			return 0, err
		}
	}
	return len(ids), nil
}

// newRegisterItem inserts an item a register derives; ok is false when an index refused it (the
// same payment is in the household return already).
func newRegisterItem(ctx context.Context, tx pgx.Tx, sc scope.Scope, yearID uuid.UUID, it Item) (uuid.UUID, bool, error) {
	return insertItem(ctx, tx, newItemRow{scope: sc, visibility: it.Visibility, yearID: yearID, person: it.PersonUserID,
		category: it.Category, desc: it.Description, amount: it.Amount, share: it.DeductibleShare, labour: it.LabourAmount,
		paidOn: it.PaidOn, status: it.Status, origin: it.Origin, originKey: it.OriginKey, purchaseLine: it.PurchaseLineID,
		asset: it.AssetID, insurance: it.InsuranceID, kz: it.Kz, adjustment: it.Adjustment, dedupeKey: it.DedupeKey})
}

// sameItem reports whether a stored item already holds what the register derived.
func sameItem(a, b Item) bool {
	eqDec := func(x, y *decimal.Decimal) bool {
		if x == nil || y == nil {
			return x == nil && y == nil
		}
		return x.Equal(*y)
	}
	eqID := func(x, y *uuid.UUID) bool {
		if x == nil || y == nil {
			return x == nil && y == nil
		}
		return *x == *y
	}
	eqDay := func(x, y *time.Time) bool {
		if x == nil || y == nil {
			return x == nil && y == nil
		}
		return x.Format(time.DateOnly) == y.Format(time.DateOnly)
	}
	return a.Status == b.Status && a.Description == b.Description && a.Amount.Equal(b.Amount) &&
		a.DeductibleShare.Equal(b.DeductibleShare) && eqDec(a.LabourAmount, b.LabourAmount) &&
		a.Visibility == b.Visibility && eqID(a.PersonUserID, b.PersonUserID) && a.Category == b.Category &&
		a.Kz == b.Kz && a.DedupeKey == b.DedupeKey && eqDay(a.PaidOn, b.PaidOn) && a.Adjustment == b.Adjustment
}

var errNoRows = pgx.ErrNoRows

func isNotFound(err error) bool { return errors.Is(err, ErrNotFound) || errors.Is(err, errNoRows) }
