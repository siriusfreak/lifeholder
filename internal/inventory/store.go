package inventory

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SQL of the module's tables; every statement runs in a scoped transaction (RLS decides).

const itemColumns = `id, owner_id, visibility, name, room, category, valuable, quantity, merchant, brand, model, serial_no,
	purchased_on, purchase_price, replacement_value, warranty_until, garantie_until, COALESCE(warranty_source, ''), notes,
	source_kind, source_id, COALESCE(source_key, ''), order_id, order_mail_id, order_returned, disposed_on, created_at`

func scanItem(row pgx.Row) (Item, error) {
	var it Item
	var vis, cat string
	err := row.Scan(&it.ID, &it.OwnerID, &vis, &it.Name, &it.Room, &cat, &it.Valuable, &it.Quantity, &it.Merchant, &it.Brand,
		&it.Model, &it.SerialNo, &it.PurchasedOn, &it.PurchasePrice, &it.ReplacementValue, &it.WarrantyUntil, &it.GarantieUntil,
		&it.WarrantySource, &it.Notes, &it.SourceKind, &it.SourceID, &it.SourceKey, &it.OrderID, &it.OrderMailID, &it.OrderReturned, &it.DisposedOn, &it.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return it, ErrNotFound
	}
	it.Visibility, it.Category = scope.Visibility(vis), Category(cat)
	return it, err
}

func collectItems(rows pgx.Rows) ([]Item, error) {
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

// listItems returns the visible items (room, then name).
func listItems(ctx context.Context, tx pgx.Tx, withGone bool, ids []uuid.UUID) ([]Item, error) {
	var idArg any
	if ids != nil {
		idArg = ids
	}
	rows, err := tx.Query(ctx, `SELECT `+itemColumns+` FROM inventory_items
		WHERE ($1 OR disposed_on IS NULL) AND ($2::uuid[] IS NULL OR id = ANY($2))
		ORDER BY lower(room), lower(name), created_at, id LIMIT 5000`, withGone, idArg)
	if err != nil {
		return nil, err
	}
	return collectItems(rows)
}

func getItem(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (Item, error) {
	q := `SELECT ` + itemColumns + ` FROM inventory_items WHERE id = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	return scanItem(tx.QueryRow(ctx, q, id))
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// insertItem adds an item; inserted is false when the household already has one from that source.
func insertItem(ctx context.Context, tx pgx.Tx, sc scope.Scope, it Item) (uuid.UUID, bool, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO inventory_items (owner_id, household_id, visibility, name, room, category, valuable,
			quantity, merchant, brand, model, serial_no, purchased_on, purchase_price, replacement_value, warranty_until,
			garantie_until, warranty_source, notes, source_kind, source_id, source_key, order_id, disposed_on, order_mail_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24, $25)
		ON CONFLICT (household_id, source_key) WHERE source_key IS NOT NULL DO NOTHING
		RETURNING id`,
		sc.UserID, sc.HouseholdID, string(it.Visibility), it.Name, it.Room, string(it.Category), it.Valuable, it.Quantity,
		it.Merchant, it.Brand, it.Model, it.SerialNo, it.PurchasedOn, it.PurchasePrice, it.ReplacementValue, it.WarrantyUntil,
		it.GarantieUntil, nullStr(it.WarrantySource), it.Notes, it.SourceKind, it.SourceID, nullStr(it.SourceKey), it.OrderID,
		it.DisposedOn, it.OrderMailID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, false, nil
	}
	return id, err == nil, err
}

// updateItem writes the editable fields (RLS: the owner, or either member on a household item).
func updateItem(ctx context.Context, tx pgx.Tx, it Item) error {
	tag, err := tx.Exec(ctx, `UPDATE inventory_items SET name = $2, room = $3, category = $4, valuable = $5, quantity = $6,
			merchant = $7, brand = $8, model = $9, serial_no = $10, purchased_on = $11, purchase_price = $12,
			replacement_value = $13, warranty_until = $14, garantie_until = $15, warranty_source = $16, notes = $17,
			disposed_on = $18
		WHERE id = $1`,
		it.ID, it.Name, it.Room, string(it.Category), it.Valuable, it.Quantity, it.Merchant, it.Brand, it.Model, it.SerialNo,
		it.PurchasedOn, it.PurchasePrice, it.ReplacementValue, it.WarrantyUntil, it.GarantieUntil, nullStr(it.WarrantySource),
		it.Notes, it.DisposedOn)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// setOrderWarranty refreshes the dates the order gives (only while they still come from it).
func setOrderWarranty(ctx context.Context, tx pgx.Tx, id uuid.UUID, w, g *time.Time) (bool, error) {
	tag, err := tx.Exec(ctx, `UPDATE inventory_items SET warranty_until = $2, garantie_until = $3,
			warranty_source = CASE WHEN $2::date IS NULL AND $3::date IS NULL THEN NULL ELSE 'order' END
		WHERE id = $1 AND (warranty_source = 'order' OR warranty_source IS NULL)
		  AND (warranty_until IS DISTINCT FROM $2 OR garantie_until IS DISTINCT FROM $3)`, id, w, g)
	return tag.RowsAffected() > 0, err
}

// setOrderFacts records, as the order's owner sees them, whether the item's order went back (in
// part) and the order's mail (kept once known). changed: the returned flag moved.
func setOrderFacts(ctx context.Context, tx pgx.Tx, id uuid.UUID, returned bool, mail *uuid.UUID) (bool, error) {
	var was bool
	err := tx.QueryRow(ctx, `UPDATE inventory_items i SET order_returned = $2, order_mail_id = COALESCE($3, i.order_mail_id)
		FROM (SELECT order_returned FROM inventory_items WHERE id = $1) old
		WHERE i.id = $1 AND (i.order_returned <> $2 OR ($3::uuid IS NOT NULL AND i.order_mail_id IS DISTINCT FROM $3))
		RETURNING old.order_returned`, id, returned, mail).Scan(&was)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil && was != returned, err
}

// sourceKeys lists the sources of the visible items: their source keys, as via:order:<id> /
// via:document:<id> the orders they carry and the receipts the import linked to them (so an order
// or a receipt already in under another source is not offered again), and as order_mail:<id> the
// mails of the orders taken over whole (a register purchase built around one is not offered).
func sourceKeys(ctx context.Context, tx pgx.Tx) (map[string]bool, error) {
	rows, err := tx.Query(ctx, `SELECT source_key FROM inventory_items WHERE source_key IS NOT NULL
		UNION SELECT 'via:order:' || order_id FROM inventory_items WHERE order_id IS NOT NULL
		UNION SELECT 'order_mail:' || order_mail_id FROM inventory_items WHERE source_kind = 'order' AND order_mail_id IS NOT NULL
		UNION SELECT 'via:document:' || a.document_id FROM inventory_attachments a JOIN inventory_items i ON i.id = a.item_id
			WHERE a.auto AND a.role = 'receipt' AND i.source_key IS NOT NULL`)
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

// ---- attachments ----

// listAttachments returns the visible links of items whose document the caller can see.
func listAttachments(ctx context.Context, tx pgx.Tx, itemIDs []uuid.UUID) (map[uuid.UUID][]Attachment, error) {
	out := map[uuid.UUID][]Attachment{}
	if len(itemIDs) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `SELECT a.id, a.owner_id, a.item_id, a.document_id, a.role, a.auto, d.title, d.mime_type, d.filename
		FROM inventory_attachments a JOIN documents d ON d.id = a.document_id
		WHERE a.item_id = ANY($1) ORDER BY a.item_id, a.role, a.created_at, a.id`, itemIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var a Attachment
		if err := rows.Scan(&a.ID, &a.OwnerID, &a.ItemID, &a.DocumentID, &a.Role, &a.Auto, &a.Title, &a.MIMEType, &a.Filename); err != nil {
			return nil, err
		}
		out[a.ItemID] = append(out[a.ItemID], a)
	}
	return out, rows.Err()
}

// insertAttachment links a visible document to a visible item; the link is household only while
// both are. Linking the same document again is a no-op.
func insertAttachment(ctx context.Context, tx pgx.Tx, sc scope.Scope, itemID, docID uuid.UUID, role string, auto bool) error {
	tag, err := tx.Exec(ctx, `INSERT INTO inventory_attachments (owner_id, household_id, visibility, item_id, document_id, role, auto)
		SELECT $1, $2, CASE WHEN i.visibility = 'household' AND d.visibility = 'household' THEN 'household' ELSE 'private' END,
			i.id, d.id, $5, $6
		FROM inventory_items i, documents d WHERE i.id = $3 AND d.id = $4
		ON CONFLICT (owner_id, item_id, document_id) DO NOTHING`, sc.UserID, sc.HouseholdID, itemID, docID, role, auto)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		var n int
		if err := tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM inventory_items WHERE id = $1) *
				(SELECT count(*) FROM documents WHERE id = $2)`, itemID, docID).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
	}
	return nil
}

// syncAttachmentVisibility recomputes the caller's links of an item (after the item's visibility
// changed) or of a document (after the document's).
func syncAttachmentVisibility(ctx context.Context, tx pgx.Tx, itemID, docID *uuid.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE inventory_attachments a SET visibility =
			CASE WHEN i.visibility = 'household' AND d.visibility = 'household' THEN 'household' ELSE 'private' END
		FROM inventory_items i, documents d
		WHERE i.id = a.item_id AND d.id = a.document_id AND a.owner_id = lh_user_id()
		  AND ($1::uuid IS NULL OR a.item_id = $1) AND ($2::uuid IS NULL OR a.document_id = $2)
		  AND a.visibility <> CASE WHEN i.visibility = 'household' AND d.visibility = 'household' THEN 'household' ELSE 'private' END`,
		itemID, docID)
	return err
}

// privateDocumentLinks makes the caller's links of a document private (the item may be invisible
// to the caller's scope join, e.g. the spouse's private item never is, so no join).
func privateDocumentLinks(ctx context.Context, tx pgx.Tx, docID uuid.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE inventory_attachments SET visibility = 'private'
		WHERE document_id = $1 AND owner_id = lh_user_id() AND visibility = 'household'`, docID)
	return err
}

// ---- Hausrat ----

func getHausrat(ctx context.Context, tx pgx.Tx, forUpdate bool) (HausratSettings, error) {
	s := defaultSettings()
	q := `SELECT id, owner_id, insured_sum, sum_document_id, living_area_m2, area_document_id, per_m2, verzicht,
			valuables_cap_pct, contract_id, insurance_id, COALESCE(task_key, '')
		FROM inventory_hausrat WHERE household_id = lh_household_id()`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	err := tx.QueryRow(ctx, q).Scan(&s.ID, &s.OwnerID, &s.InsuredSum, &s.SumDocumentID, &s.LivingArea,
		&s.AreaDocumentID, &s.PerM2, &s.Verzicht, &s.ValuablesCapPct, &s.ContractID, &s.InsuranceID, &s.TaskKey)
	if errors.Is(err, pgx.ErrNoRows) {
		return defaultSettings(), nil
	}
	s.Configured = err == nil
	return s, err
}

// upsertHausrat saves the household's policy data (the first member to save owns the row).
func upsertHausrat(ctx context.Context, tx pgx.Tx, sc scope.Scope, s HausratSettings) error {
	_, err := tx.Exec(ctx, `INSERT INTO inventory_hausrat (owner_id, household_id, visibility, insured_sum, sum_document_id,
			living_area_m2, area_document_id, per_m2, verzicht, valuables_cap_pct, contract_id, insurance_id)
		VALUES ($1, $2, 'household', $3, $4, $5, $6, $7, $8, $9, $10, $11)
		ON CONFLICT (household_id) DO UPDATE SET insured_sum = EXCLUDED.insured_sum, sum_document_id = EXCLUDED.sum_document_id,
			living_area_m2 = EXCLUDED.living_area_m2, area_document_id = EXCLUDED.area_document_id, per_m2 = EXCLUDED.per_m2,
			verzicht = EXCLUDED.verzicht, valuables_cap_pct = EXCLUDED.valuables_cap_pct, contract_id = EXCLUDED.contract_id,
			insurance_id = EXCLUDED.insurance_id`,
		sc.UserID, sc.HouseholdID, s.InsuredSum, s.SumDocumentID, s.LivingArea, s.AreaDocumentID, s.PerM2, s.Verzicht,
		s.ValuablesCapPct, s.ContractID, s.InsuranceID)
	return err
}

func setTaskKey(ctx context.Context, tx pgx.Tx, id uuid.UUID, key string) error {
	_, err := tx.Exec(ctx, `UPDATE inventory_hausrat SET task_key = $2 WHERE id = $1`, id, nullStr(key))
	return err
}

// ---- totals ----

const valueExpr = `quantity * COALESCE(replacement_value, purchase_price, 0)`

// householdTotals sums the household items (not gone).
func householdTotals(ctx context.Context, tx pgx.Tx) (int, decimal.Decimal, decimal.Decimal, error) {
	var n int
	var total, val decimal.Decimal
	err := tx.QueryRow(ctx, `SELECT count(*), COALESCE(sum(`+valueExpr+`), 0),
			COALESCE(sum(`+valueExpr+`) FILTER (WHERE valuable), 0)
		FROM inventory_items WHERE visibility = 'household' AND disposed_on IS NULL`).Scan(&n, &total, &val)
	return n, total, val, err
}

// ownPrivateTotals sums the caller's own private items (not gone).
func ownPrivateTotals(ctx context.Context, tx pgx.Tx) (int, decimal.Decimal, decimal.Decimal, error) {
	var n int
	var total, val decimal.Decimal
	err := tx.QueryRow(ctx, `SELECT count(*), COALESCE(sum(`+valueExpr+`), 0),
			COALESCE(sum(`+valueExpr+`) FILTER (WHERE valuable), 0)
		FROM inventory_items WHERE owner_id = lh_user_id() AND visibility = 'private' AND disposed_on IS NULL`).Scan(&n, &total, &val)
	return n, total, val, err
}

// sharedPrivate sums the members' opted-in private amounts; own says whether the caller opted in.
func sharedPrivate(ctx context.Context, tx pgx.Tx) (members int, total, val decimal.Decimal, own bool, err error) {
	err = tx.QueryRow(ctx, `SELECT count(*), COALESCE(sum(replacement_total), 0), COALESCE(sum(valuables_total), 0),
			COALESCE(bool_or(owner_id = lh_user_id()), false)
		FROM inventory_private_totals`).Scan(&members, &total, &val, &own)
	return
}

// refreshOwnShare rewrites the caller's opted-in amounts (no row: not opted in, nothing to do).
func refreshOwnShare(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `UPDATE inventory_private_totals t SET items = x.n, replacement_total = x.total, valuables_total = x.val
		FROM (SELECT count(*) AS n, COALESCE(sum(`+valueExpr+`), 0) AS total,
				COALESCE(sum(`+valueExpr+`) FILTER (WHERE valuable), 0) AS val
			FROM inventory_items WHERE owner_id = lh_user_id() AND visibility = 'private' AND disposed_on IS NULL) x
		WHERE t.owner_id = lh_user_id()
		  AND (t.items, t.replacement_total, t.valuables_total) IS DISTINCT FROM (x.n, x.total, x.val)`)
	return err
}

// setOwnShare opts the caller in (a row with the current amounts) or out (no row).
func setOwnShare(ctx context.Context, tx pgx.Tx, sc scope.Scope, share bool) error {
	if !share {
		_, err := tx.Exec(ctx, `DELETE FROM inventory_private_totals WHERE owner_id = lh_user_id()`)
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO inventory_private_totals (owner_id, household_id, visibility)
		VALUES ($1, $2, 'household') ON CONFLICT (owner_id) DO NOTHING`, sc.UserID, sc.HouseholdID); err != nil {
		return err
	}
	return refreshOwnShare(ctx, tx)
}

func userLocale(ctx context.Context, tx pgx.Tx) (string, error) {
	var l string
	err := tx.QueryRow(ctx, `SELECT locale FROM users WHERE id = lh_user_id()`).Scan(&l)
	return l, err
}
