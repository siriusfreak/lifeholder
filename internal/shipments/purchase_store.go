package shipments

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SQL of the purchases (orders, returns, warranty) over a scoped transaction. Writes touch the
// caller's own rows only (owner_id = lh_user_id() on top of RLS).

// upsertMailOrder stores one order from mail: an order the caller already has (by extraction or
// by order number, e.g. created with its parcel) is completed, else a private one is created.
// The owner's own choices (Garantie entered by hand) are kept. An order the owner already shared
// takes only the owner-only references (extraction, mail, invoice — hidden from the spouse): no mail
// content reaches the spouse without a new action of the owner (§9.11).
func upsertMailOrder(ctx context.Context, tx pgx.Tx, sc scope.Scope, g *mailOrderGroup) (uuid.UUID, bool, error) {
	items := make([]string, 0, len(g.items))
	for _, it := range g.items {
		items = append(items, it.Desc)
	}
	rawItems, err := json.Marshal(items)
	if err != nil {
		return uuid.Nil, false, err
	}
	var total, currency, garantie, garantieSource, email any
	if g.total != nil {
		total = g.total.StringFixed(2)
		if len(g.currency) == 3 {
			currency = g.currency
		}
	}
	if g.garantie > 0 {
		garantie, garantieSource = g.garantie, "mail"
	}
	if len(g.emailIDs) > 0 {
		email = g.emailIDs[0]
	}
	first := g.extractionIDs[0]
	id, err := findMailOrder(ctx, tx, g)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		shop := normalizeShop(g.merchant)
		if shop == "" {
			shop = "shop"
		}
		err = tx.QueryRow(ctx, `INSERT INTO orders (owner_id, household_id, shop, order_ref, items, total, currency, ordered_at,
				source, source_email_id, extraction_id, merchant, document_id, garantie_months, garantie_source)
			VALUES ($1, $2, $3, $4, $5, $6::numeric, $7, $8, 'mail', $9, $10, $11, $12, $13, $14)
			ON CONFLICT (owner_id, shop, order_ref) DO UPDATE SET extraction_id = COALESCE(orders.extraction_id, EXCLUDED.extraction_id)
			RETURNING id`,
			sc.UserID, sc.HouseholdID, shop, g.ref, rawItems, total, currency, g.orderedOn, email, first,
			truncateRunes(g.merchant, 200), g.documentID, garantie, garantieSource).Scan(&id)
		return id, true, err
	case err != nil:
		return uuid.Nil, false, err
	}
	// p: the order is private, so mail content may fill it in.
	tag, err := tx.Exec(ctx, `WITH o AS (SELECT visibility = 'private' AS p FROM orders WHERE id = $1)
		UPDATE orders SET
			extraction_id = COALESCE(extraction_id, $2),
			merchant = CASE WHEN (SELECT p FROM o) AND merchant = '' THEN $3 ELSE merchant END,
			items = CASE WHEN (SELECT p FROM o) AND items = '[]'::jsonb THEN $4 ELSE items END,
			currency = CASE WHEN (SELECT p FROM o) AND total IS NULL AND $5::numeric IS NOT NULL THEN $6 ELSE currency END,
			total = CASE WHEN (SELECT p FROM o) THEN COALESCE(total, $5::numeric) ELSE total END,
			ordered_at = CASE WHEN (SELECT p FROM o) THEN LEAST(COALESCE(ordered_at, $7::date), $7::date) ELSE ordered_at END,
			source_email_id = COALESCE(source_email_id, $8),
			document_id = COALESCE(document_id, $9),
			garantie_months = CASE WHEN NOT (SELECT p FROM o) OR garantie_source = 'manual' OR $10::smallint IS NULL
				THEN garantie_months ELSE $10 END,
			garantie_source = CASE WHEN NOT (SELECT p FROM o) OR garantie_source = 'manual' OR $10::smallint IS NULL
				THEN garantie_source ELSE 'mail' END
		WHERE id = $1 AND owner_id = lh_user_id()
		  AND (extraction_id IS NULL OR (source_email_id IS NULL AND $8::uuid IS NOT NULL)
		       OR (document_id IS NULL AND $9::uuid IS NOT NULL)
		       OR ((SELECT p FROM o) AND ((merchant = '' AND $3 <> '') OR (items = '[]'::jsonb AND $4::jsonb <> '[]'::jsonb)
		         OR (total IS NULL AND $5::numeric IS NOT NULL)
		         OR ordered_at IS DISTINCT FROM LEAST(COALESCE(ordered_at, $7::date), $7::date)
		         OR (garantie_source IS DISTINCT FROM 'manual' AND $10::smallint IS NOT NULL
		             AND garantie_months IS DISTINCT FROM $10))))`,
		id, first, truncateRunes(g.merchant, 200), rawItems, total, currency, g.orderedOn, email, g.documentID, garantie)
	return id, err == nil && tag.RowsAffected() > 0, err
}

// findMailOrder is the caller's order a mail group completes: one with any of its extractions,
// else one with its order number — of the same merchant when the number is short (it may repeat
// across shops). pgx.ErrNoRows when none.
func findMailOrder(ctx context.Context, tx pgx.Tx, g *mailOrderGroup) (uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT id, extraction_id = ANY($1), merchant, shop FROM orders WHERE owner_id = lh_user_id()
			AND (extraction_id = ANY($1) OR upper(regexp_replace(order_ref, '[^[:alnum:]]', '', 'g')) = $2)
		ORDER BY (extraction_id = ANY($1)) DESC NULLS LAST, (extraction_id IS NOT NULL) DESC, created_at, id`, g.extractionIDs, g.key)
	if err != nil {
		return uuid.Nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var own *bool
		var merchant, shop string
		if err := rows.Scan(&id, &own, &merchant, &shop); err != nil {
			return uuid.Nil, err
		}
		if (own != nil && *own) || len(g.key) >= shortRefLen || shop == "shop" ||
			sameMerchant(g.merchant, merchant+" "+ShopDisplayName(shop)) {
			return id, nil
		}
	}
	if err := rows.Err(); err != nil {
		return uuid.Nil, err
	}
	return uuid.Nil, pgx.ErrNoRows
}

// linkShipmentsByEmail attaches the caller's parcels found in an order's mails to the order.
func linkShipmentsByEmail(ctx context.Context, tx pgx.Tx, orderID uuid.UUID, emailIDs []uuid.UUID) error {
	if len(emailIDs) == 0 {
		return nil
	}
	_, err := tx.Exec(ctx, `UPDATE shipments SET order_id = $1 WHERE owner_id = lh_user_id() AND order_id IS NULL
		AND source_email_id = ANY($2)`, orderID, emailIDs)
	return err
}

// loadOrderInfos reads the caller's own orders for the return and refund matching.
func loadOrderInfos(ctx context.Context, tx pgx.Tx) ([]*orderInfo, error) {
	rows, err := tx.Query(ctx, `SELECT id, shop, merchant, order_ref, total::text, COALESCE(currency, 'EUR'),
			COALESCE(ordered_at, created_at::date), items, extraction_id
		FROM orders WHERE owner_id = lh_user_id() ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*orderInfo
	for rows.Next() {
		o := &orderInfo{}
		var total *string
		var day time.Time
		var items []byte
		var xid *uuid.UUID
		if err := rows.Scan(&o.ID, &o.Shop, &o.Merchant, &o.Ref, &total, &o.Currency, &day, &items, &xid); err != nil {
			return nil, err
		}
		o.OrderedOn = &day
		if total != nil {
			if d, err := decimal.NewFromString(*total); err == nil {
				o.Total = &d
			}
		}
		var descs []string
		if json.Unmarshal(items, &descs) == nil {
			for _, d := range descs {
				o.Items = append(o.Items, mailport.PayableItem{Desc: d})
			}
		}
		if xid != nil {
			o.ExtractionIDs = []uuid.UUID{*xid}
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

type returnedParcel struct {
	id      uuid.UUID
	orderID *uuid.UUID
	at      time.Time
}

// returnedShipments lists the caller's parcels the carrier sent back, since since.
func returnedShipments(ctx context.Context, tx pgx.Tx, since time.Time) ([]returnedParcel, error) {
	rows, err := tx.Query(ctx, `SELECT id, order_id, COALESCE(last_event_at, updated_at) FROM shipments
		WHERE owner_id = lh_user_id() AND status = 'returned' AND COALESCE(last_event_at, updated_at) >= $1
		ORDER BY COALESCE(last_event_at, updated_at), id`, since)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (returnedParcel, error) {
		var p returnedParcel
		err := r.Scan(&p.id, &p.orderID, &p.at)
		return p, err
	})
}

const returnColumns = `id, key, order_id, shipment_id, merchant, order_ref, item, expected_amount::text, currency, started_on,
	source, start_email_id, refund_email_id, refund_announced_on, refund_tx_id, refund_amount::text, refunded_on, status,
	manual, task_open, task_seq, created_at`

// storedReturn is a return with its key (the unique per-owner handle the run upserts by).
type storedReturn struct {
	Return
	key string
}

func scanReturn(row pgx.Row) (storedReturn, error) {
	var r storedReturn
	var expected, refund *string
	var status string
	err := row.Scan(&r.ID, &r.key, &r.OrderID, &r.ShipmentID, &r.Merchant, &r.OrderRef, &r.Item, &expected, &r.Currency,
		&r.StartedOn, &r.Source, &r.StartEmailID, &r.RefundEmailID, &r.RefundAnnouncedOn, &r.RefundTxID, &refund,
		&r.RefundedOn, &status, &r.Manual, &r.TaskOpen, &r.TaskSeq, &r.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return storedReturn{}, ErrNotFound
	}
	if err != nil {
		return storedReturn{}, err
	}
	r.Status = ReturnStatus(status)
	r.ExpectedAmount, r.RefundAmount = decPtr(expected), decPtr(refund)
	return r, nil
}

func decPtr(s *string) *decimal.Decimal {
	if s == nil {
		return nil
	}
	d, err := decimal.NewFromString(*s)
	if err != nil {
		return nil
	}
	return &d
}

func decArg(d *decimal.Decimal) any {
	if d == nil {
		return nil
	}
	return d.StringFixed(2)
}

// loadReturns reads the caller's returns (they are always the caller's own: private by CHECK).
// forUpdate locks them for the rest of tx (the sync).
func loadReturns(ctx context.Context, tx pgx.Tx, forUpdate bool) ([]storedReturn, error) {
	q := `SELECT ` + returnColumns + ` FROM purchase_returns WHERE owner_id = lh_user_id() ORDER BY started_on, created_at, id`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	rows, err := tx.Query(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []storedReturn
	for rows.Next() {
		r, err := scanReturn(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func getReturn(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (storedReturn, error) {
	q := `SELECT ` + returnColumns + ` FROM purchase_returns WHERE id = $1 AND owner_id = lh_user_id()`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	return scanReturn(tx.QueryRow(ctx, q, id))
}

// saveReturn inserts or rewrites a return by its key.
func saveReturn(ctx context.Context, tx pgx.Tx, sc scope.Scope, r *storedReturn) error {
	return tx.QueryRow(ctx, `INSERT INTO purchase_returns (owner_id, household_id, key, order_id, shipment_id, merchant, order_ref,
			item, expected_amount, currency, started_on, source, start_email_id, refund_email_id, refund_announced_on,
			refund_tx_id, refund_amount, refunded_on, status, manual, task_open, task_seq)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9::numeric, $10, $11, $12, $13, $14, $15, $16, $17::numeric, $18, $19, $20, $21, $22)
		ON CONFLICT (owner_id, key) DO UPDATE SET order_id = EXCLUDED.order_id, shipment_id = EXCLUDED.shipment_id,
			merchant = EXCLUDED.merchant, order_ref = EXCLUDED.order_ref, item = EXCLUDED.item,
			expected_amount = EXCLUDED.expected_amount, currency = EXCLUDED.currency, started_on = EXCLUDED.started_on,
			source = EXCLUDED.source, start_email_id = EXCLUDED.start_email_id, refund_email_id = EXCLUDED.refund_email_id,
			refund_announced_on = EXCLUDED.refund_announced_on, refund_tx_id = EXCLUDED.refund_tx_id,
			refund_amount = EXCLUDED.refund_amount, refunded_on = EXCLUDED.refunded_on, status = EXCLUDED.status,
			manual = EXCLUDED.manual, task_open = EXCLUDED.task_open, task_seq = EXCLUDED.task_seq
		RETURNING id, created_at`,
		sc.UserID, sc.HouseholdID, r.key, r.OrderID, r.ShipmentID, truncateRunes(r.Merchant, 200), truncateRunes(r.OrderRef, 64),
		truncateRunes(r.Item, 300), decArg(r.ExpectedAmount), r.Currency, r.StartedOn, r.Source, r.StartEmailID, r.RefundEmailID,
		r.RefundAnnouncedOn, r.RefundTxID, decArg(r.RefundAmount), r.RefundedOn, string(r.Status), r.Manual, r.TaskOpen,
		r.TaskSeq).Scan(&r.ID, &r.CreatedAt)
}

func setReturnTask(ctx context.Context, tx pgx.Tx, id uuid.UUID, seq int, open bool) error {
	_, err := tx.Exec(ctx, `UPDATE purchase_returns SET task_seq = $2, task_open = $3 WHERE id = $1 AND owner_id = lh_user_id()`,
		id, seq, open)
	return err
}

// financeRefundLinks are the refunds finance's receipt matcher linked to mail extractions
// (evidence_links mail_extraction → transaction, role refund) the caller can see.
func financeRefundLinks(ctx context.Context, tx pgx.Tx, extractionIDs []uuid.UUID) (map[uuid.UUID][]uuid.UUID, error) {
	out := map[uuid.UUID][]uuid.UUID{}
	if len(extractionIDs) == 0 {
		return out, nil
	}
	rows, err := tx.Query(ctx, `SELECT from_id, to_id FROM evidence_links WHERE from_kind = 'mail_extraction'
		AND to_kind = 'transaction' AND role = 'refund' AND from_id = ANY($1) ORDER BY created_at, id`, extractionIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var from, to uuid.UUID
		if err := rows.Scan(&from, &to); err != nil {
			return nil, err
		}
		out[from] = append(out[from], to)
	}
	return out, rows.Err()
}

type refundLink struct {
	returnID, txID uuid.UUID
	confidence     float64
	manual         bool
}

// syncRefundLinks makes the caller's refund links (evidence_links purchase_return → transaction,
// role refund, always private: the return is inferred from private mail) exactly links; the links
// of the returns in keep are left as they are.
func syncRefundLinks(ctx context.Context, tx pgx.Tx, sc scope.Scope, links []refundLink, keep []uuid.UUID) error {
	from, to := make([]uuid.UUID, len(links)), make([]uuid.UUID, len(links))
	for i, l := range links {
		from[i], to[i] = l.returnID, l.txID
	}
	if _, err := tx.Exec(ctx, `DELETE FROM evidence_links l WHERE l.owner_id = lh_user_id() AND l.from_kind = $1 AND l.role = $2
		AND NOT EXISTS (SELECT 1 FROM unnest($3::uuid[], $4::uuid[]) AS k(f, t) WHERE k.f = l.from_id AND k.t = l.to_id)
		AND NOT (l.from_id = ANY(COALESCE($5::uuid[], '{}')))`,
		SubjectReturn, linkRoleRefund, from, to, keep); err != nil {
		return err
	}
	for _, l := range links {
		if _, err := tx.Exec(ctx, `INSERT INTO evidence_links (owner_id, household_id, visibility, from_kind, from_id, to_kind, to_id,
				role, confidence, manual)
			VALUES ($1, $2, 'private', $3, $4, 'transaction', $5, $6, $7, $8)
			ON CONFLICT (owner_id, from_kind, from_id, to_kind, to_id, role) DO UPDATE
			  SET confidence = EXCLUDED.confidence, manual = EXCLUDED.manual
			  WHERE (evidence_links.confidence, evidence_links.manual) IS DISTINCT FROM (EXCLUDED.confidence, EXCLUDED.manual)`,
			sc.UserID, sc.HouseholdID, SubjectReturn, l.returnID, l.txID, linkRoleRefund, l.confidence, l.manual); err != nil {
			return err
		}
	}
	return nil
}

// purchaseRow is one order as listPurchases reads it.
type purchaseRow struct {
	Purchase
	manualDelivery *time.Time
	firstDelivery  *time.Time
	createdOn      time.Time // the day the order was recorded, in the household zone
}

// listPurchases reads the orders visible to the caller (own and shared) with their parcels'
// delivery and the caller's own return of each. zone (a Postgres zone name) is the household's:
// an order without an order day that was recorded at 00:30 in Berlin is on that day, not on the
// UTC day before.
func listPurchases(ctx context.Context, tx pgx.Tx, zone string) ([]purchaseRow, error) {
	rows, err := tx.Query(ctx, `SELECT o.id, o.owner_id, o.visibility, o.shop, o.merchant, o.order_ref, o.items, o.total::text,
			COALESCE(o.currency, 'EUR'), o.ordered_at, (o.created_at AT TIME ZONE $1)::date, o.delivered_on_manual, o.garantie_months,
			COALESCE(o.garantie_source, ''), o.warranty_hidden, o.extraction_id, o.document_id,
			(SELECT min(s.delivered_at) FROM shipments s WHERE s.order_id = o.id AND s.delivered_at IS NOT NULL),
			(SELECT count(*) FROM shipments s WHERE s.order_id = o.id),
			r.id, COALESCE(r.status, '')
		FROM orders o
		LEFT JOIN LATERAL (SELECT r.id, r.status FROM purchase_returns r WHERE r.order_id = o.id AND r.owner_id = lh_user_id()
			ORDER BY r.started_on DESC LIMIT 1) r ON true
		ORDER BY COALESCE(o.ordered_at, (o.created_at AT TIME ZONE $1)::date) DESC, o.id`, zone)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []purchaseRow
	for rows.Next() {
		var p purchaseRow
		var vis, retStatus string
		var items []byte
		var total *string
		var garantie *int
		if err := rows.Scan(&p.ID, &p.OwnerID, &vis, &p.Shop, &p.Merchant, &p.OrderRef, &items, &total, &p.Currency,
			&p.OrderedOn, &p.createdOn, &p.manualDelivery, &garantie, &p.GarantieSource, &p.Hidden, &p.ExtractionID,
			&p.DocumentID, &p.firstDelivery, &p.ShipmentCount, &p.ReturnID, &retStatus); err != nil {
			return nil, err
		}
		p.Visibility, p.ReturnStatus = scope.Visibility(vis), ReturnStatus(retStatus)
		p.Total = decPtr(total)
		if garantie != nil {
			p.GarantieMonths = *garantie
		}
		_ = json.Unmarshal(items, &p.Items)
		out = append(out, p)
	}
	return out, rows.Err()
}

// getOrderOwner reads who owns a visible order.
func getOrderOwner(ctx context.Context, tx pgx.Tx, id uuid.UUID) (uuid.UUID, error) {
	var owner uuid.UUID
	err := tx.QueryRow(ctx, `SELECT owner_id FROM orders WHERE id = $1`, id).Scan(&owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, ErrNotFound
	}
	return owner, err
}
