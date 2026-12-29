package shipments

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SQL over a scoped transaction. RLS decides visibility everywhere; owner predicates appear only
// where the intent is "mine". The order join is a LEFT JOIN under RLS too, so a parcel shared
// before its order would show without one rather than leak it.

const shipmentColumns = `s.id, s.owner_id, s.household_id, s.visibility, s.carrier, s.tracking_number, s.label,
	o.id, o.shop, o.order_ref, s.status, s.status_text, s.eta_from, s.eta_to, s.pickup_point, s.last_event_at,
	s.last_checked_at, s.next_check_at, s.delivered_at, s.mail_at, s.unknown_since, s.closed_reason, s.source, s.created_at,
	s.updated_at`

const shipmentFrom = ` FROM shipments s LEFT JOIN orders o ON o.id = s.order_id`

func scanShipment(row pgx.Row) (Shipment, error) {
	var sh Shipment
	var vis, carrier, status, source string
	var orderID *uuid.UUID
	var shop, ref, pickup, closed *string
	err := row.Scan(&sh.ID, &sh.OwnerID, &sh.HouseholdID, &vis, &carrier, &sh.TrackingNumber, &sh.Label,
		&orderID, &shop, &ref, &status, &sh.StatusText, &sh.ETAFrom, &sh.ETATo, &pickup, &sh.LastEventAt,
		&sh.LastCheckedAt, &sh.NextCheckAt, &sh.DeliveredAt, &sh.MailAt, &sh.UnknownSince, &closed, &source,
		&sh.CreatedAt, &sh.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Shipment{}, ErrNotFound
	}
	if err != nil {
		return Shipment{}, err
	}
	sh.Visibility, sh.Carrier, sh.Status, sh.Source = scope.Visibility(vis), CarrierID(carrier), StatusCode(status), Source(source)
	if orderID != nil && shop != nil && ref != nil {
		sh.Order = &Order{ID: *orderID, Shop: *shop, OrderRef: *ref}
	}
	if pickup != nil {
		sh.PickupPoint = *pickup
	}
	if closed != nil {
		sh.ClosedReason = ClosedReason(*closed)
	}
	return sh, nil
}

func getShipment(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (Shipment, error) {
	q := `SELECT ` + shipmentColumns + shipmentFrom + ` WHERE s.id = $1`
	if forUpdate {
		q += ` FOR UPDATE OF s`
	}
	return scanShipment(tx.QueryRow(ctx, q, id))
}

func getByNumber(ctx context.Context, tx pgx.Tx, owner uuid.UUID, c CarrierID, number string) (Shipment, error) {
	return scanShipment(tx.QueryRow(ctx, `SELECT `+shipmentColumns+shipmentFrom+`
		WHERE s.owner_id = $1 AND s.carrier = $2 AND s.tracking_number = $3`, owner, string(c), number))
}

// shipmentFilter is the WHERE clause listShipments and countShipments share ($1 scope, $2 active,
// $3 hide expired).
const shipmentFilter = `($1 = 'all' OR ($1 = 'mine' AND s.owner_id = lh_user_id()) OR ($1 = 'household' AND s.visibility = 'household'))
		  AND (NOT $2 OR s.status NOT IN ('delivered', 'returned', 'expired'))
		  AND (NOT $3 OR s.status <> 'expired')`

// countShipments counts what listShipments pages through, over all pages.
func countShipments(ctx context.Context, tx pgx.Tx, f ListFilter) (int, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT count(*) FROM shipments s WHERE `+shipmentFilter, string(f.Scope), f.ActiveOnly,
		f.HideExpired).Scan(&n)
	return n, err
}

func listShipments(ctx context.Context, tx pgx.Tx, f ListFilter, after *cursor) ([]Shipment, error) {
	var afterTS *time.Time
	var afterID *uuid.UUID
	if after != nil {
		afterTS, afterID = &after.CreatedAt, &after.ID
	}
	rows, err := tx.Query(ctx, `SELECT `+shipmentColumns+shipmentFrom+`
		WHERE `+shipmentFilter+`
		  AND ($4::timestamptz IS NULL OR (s.created_at, s.id) < ($4, $5::uuid))
		ORDER BY s.created_at DESC, s.id DESC
		LIMIT $6`, string(f.Scope), f.ActiveOnly, f.HideExpired, afterTS, afterID, f.Limit+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Shipment
	for rows.Next() {
		sh, err := scanShipment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sh)
	}
	return out, rows.Err()
}

func listEvents(ctx context.Context, tx pgx.Tx, id uuid.UUID) ([]Event, error) {
	rows, err := tx.Query(ctx, `SELECT occurred_at, status, description, location FROM shipment_events
		WHERE shipment_id = $1 ORDER BY occurred_at DESC, id DESC LIMIT 200`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var e Event
		var status string
		var loc *string
		if err := rows.Scan(&e.At, &status, &e.Description, &loc); err != nil {
			return nil, err
		}
		e.Code = StatusCode(status)
		if loc != nil {
			e.Location = *loc
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

type orderRow struct {
	shop, ref       string
	items           []string
	total, currency string
	source          Source
	emailID         uuid.UUID
}

// upsertOrder returns the owner's order (shop, ref), creating it if needed. A new order starts
// private; an existing one keeps its visibility.
func upsertOrder(ctx context.Context, tx pgx.Tx, sc scope.Scope, o orderRow) (uuid.UUID, error) {
	items, err := json.Marshal(nonNil(o.items))
	if err != nil {
		return uuid.Nil, err
	}
	var total, currency, email any
	if o.total != "" {
		total = o.total
	}
	if o.currency != "" {
		currency = o.currency
	}
	if o.emailID != uuid.Nil {
		email = o.emailID
	}
	var id uuid.UUID
	err = tx.QueryRow(ctx, `INSERT INTO orders (owner_id, household_id, shop, order_ref, items, total, currency, source, source_email_id)
		VALUES ($1, $2, $3, $4, $5, $6::numeric, $7, $8, $9)
		ON CONFLICT (owner_id, shop, order_ref) DO UPDATE
		  SET items = CASE WHEN orders.items = '[]'::jsonb THEN EXCLUDED.items ELSE orders.items END,
		      total = COALESCE(orders.total, EXCLUDED.total),
		      currency = COALESCE(orders.currency, EXCLUDED.currency)
		RETURNING id`,
		sc.UserID, sc.HouseholdID, o.shop, o.ref, items, total, currency, string(o.source), email).Scan(&id)
	return id, err
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

type newShipment struct {
	scope      scope.Scope
	visibility scope.Visibility
	carrier    CarrierID
	number     string
	label      string
	orderID    *uuid.UUID
	nextCheck  *time.Time
	source     Source
	emailID    uuid.UUID
	mailAt     *time.Time
	// status/closed start a parcel closed (a mail older than MailStaleAfter); "" = pending.
	status StatusCode
	closed ClosedReason
}

// insertShipment inserts unless the owner already tracks the number at that carrier; ok is false then.
func insertShipment(ctx context.Context, tx pgx.Tx, n newShipment) (uuid.UUID, bool, error) {
	var email any
	if n.emailID != uuid.Nil {
		email = n.emailID
	}
	status := n.status
	if status == "" {
		status = StatusPending
	}
	var closed any
	if n.closed != ClosedNone {
		closed = string(n.closed)
	}
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO shipments
		(owner_id, household_id, visibility, carrier, tracking_number, label, order_id, next_check_at, source, source_email_id,
		 mail_at, status, closed_reason)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
		ON CONFLICT (owner_id, carrier, tracking_number) DO NOTHING
		RETURNING id`,
		n.scope.UserID, n.scope.HouseholdID, string(n.visibility), string(n.carrier), n.number, n.label, n.orderID,
		n.nextCheck, string(n.source), email, n.mailAt, string(status), closed).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, false, nil
	}
	return id, err == nil, err
}

func setLabel(ctx context.Context, tx pgx.Tx, id uuid.UUID, label string) error {
	_, err := tx.Exec(ctx, `UPDATE shipments SET label = $2 WHERE id = $1`, id, label)
	return err
}

func setCarrier(ctx context.Context, tx pgx.Tx, id uuid.UUID, c CarrierID, nextCheck *time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE shipments SET carrier = $2, next_check_at = $3 WHERE id = $1`, id, string(c), nextCheck)
	return err
}

// setVisibility changes the parcel, its history (derived rows, §9.1) and its order together. An
// order shared through one parcel goes back to private only when no other shared parcel uses it.
func setVisibility(ctx context.Context, tx pgx.Tx, sh Shipment, v scope.Visibility) error {
	if _, err := tx.Exec(ctx, `UPDATE shipments SET visibility = $2 WHERE id = $1`, sh.ID, string(v)); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE shipment_events SET visibility = $2 WHERE shipment_id = $1`, sh.ID, string(v)); err != nil {
		return err
	}
	if sh.Order == nil {
		return nil
	}
	_, err := tx.Exec(ctx, `UPDATE orders o SET visibility = $2 WHERE o.id = $1 AND o.owner_id = lh_user_id()
		AND ($2 = 'household' OR NOT EXISTS (
			SELECT 1 FROM shipments s WHERE s.order_id = o.id AND s.visibility = 'household'))`, sh.Order.ID, string(v))
	return err
}

func deleteShipment(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	tag, err := tx.Exec(ctx, `DELETE FROM shipments WHERE id = $1`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// insertEvents stores history entries, skipping ones already known (carrier APIs return the whole
// history on every call). It returns how many were new.
func insertEvents(ctx context.Context, tx pgx.Tx, sh Shipment, evs []Event, source string) (int, error) {
	n := 0
	for _, e := range evs {
		var loc any
		if e.Location != "" {
			loc = e.Location
		}
		tag, err := tx.Exec(ctx, `INSERT INTO shipment_events
			(owner_id, household_id, visibility, shipment_id, occurred_at, status, description, location, source)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
			ON CONFLICT (shipment_id, occurred_at, status, description) DO NOTHING`,
			sh.OwnerID, sh.HouseholdID, string(sh.Visibility), sh.ID, e.At, string(e.Code),
			truncateRunes(e.Description, 500), loc, source)
		if err != nil {
			return n, err
		}
		n += int(tag.RowsAffected())
	}
	return n, nil
}

type trackingUpdate struct {
	status      Status
	lastEventAt *time.Time
	// checkedAt is the carrier API call this result came from; nil for a mail (last_checked_at
	// stays: it means «the carrier was asked», which a mail is not).
	checkedAt   *time.Time
	nextCheck   *time.Time
	deliveredAt *time.Time
	closed      ClosedReason
	// clearUnknown resets unknown_since (the carrier answered with the parcel).
	clearUnknown bool
}

func storeTracking(ctx context.Context, tx pgx.Tx, id uuid.UUID, u trackingUpdate) error {
	var pickup, closed any
	if u.status.PickupPoint != "" {
		pickup = u.status.PickupPoint
	}
	if u.closed != ClosedNone {
		closed = string(u.closed)
	}
	_, err := tx.Exec(ctx, `UPDATE shipments SET status = $2, status_text = $3, eta_from = $4, eta_to = $5,
		pickup_point = $6, last_event_at = $7, last_checked_at = COALESCE($8, last_checked_at), next_check_at = $9,
		delivered_at = $10, closed_reason = $11, unknown_since = CASE WHEN $12 THEN NULL ELSE unknown_since END
		WHERE id = $1`,
		id, string(u.status.Code), truncateRunes(u.status.Text, 500), u.status.ETAFrom, u.status.ETATo, pickup,
		u.lastEventAt, u.checkedAt, u.nextCheck, u.deliveredAt, closed, u.clearUnknown)
	return err
}

// markChecked records a carrier call that brought nothing to store (the number is unknown):
// last_checked_at, the next poll and unknown_since.
func markChecked(ctx context.Context, tx pgx.Tx, id uuid.UUID, at time.Time, next, unknownSince *time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE shipments SET last_checked_at = $2, next_check_at = $3, unknown_since = $4 WHERE id = $1`,
		id, at, next, unknownSince)
	return err
}

// reschedule moves the next poll without recording a call (the adapter is off for a while, or
// the carrier is no longer API-tracked).
func reschedule(ctx context.Context, tx pgx.Tx, id uuid.UUID, next *time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE shipments SET next_check_at = $2 WHERE id = $1`, id, next)
	return err
}

// noteMail records the date of a mail about the parcel (the newest one wins).
func noteMail(ctx context.Context, tx pgx.Tx, id uuid.UUID, at time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE shipments SET mail_at = GREATEST(mail_at, $2) WHERE id = $1`, id, at)
	return err
}

// armUnscheduled schedules the caller's parcels that are not polled although they should be: an
// API carrier (a key added later, a parcel created while the carrier was mail-only), not
// terminal, news since since, not given up as an unknown number (unknown_since older than
// unknownBefore), and not closed by the expire run (an exception with closed_reason pickup_expired
// stays unpolled; the carrier would only repeat the old ready_for_pickup). Cheap and idempotent;
// returns how many were armed.
func armUnscheduled(ctx context.Context, tx pgx.Tx, carriers []CarrierID, since, unknownBefore, now time.Time) (int64, error) {
	ids := make([]string, len(carriers))
	for i, c := range carriers {
		ids[i] = string(c)
	}
	tag, err := tx.Exec(ctx, `UPDATE shipments SET next_check_at = $5
		WHERE owner_id = lh_user_id() AND next_check_at IS NULL
		  AND carrier = ANY($1) AND NOT (status = ANY($2))
		  AND COALESCE(GREATEST(last_event_at, mail_at), created_at) > $3
		  AND (unknown_since IS NULL OR unknown_since > $4)
		  AND closed_reason IS NULL`,
		ids, terminalStatuses, since, unknownBefore, now)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// openShipments lists the caller's own parcels that are not terminal (the expire run).
func openShipments(ctx context.Context, tx pgx.Tx) ([]Shipment, error) {
	rows, err := tx.Query(ctx, `SELECT `+shipmentColumns+shipmentFrom+`
		WHERE s.owner_id = lh_user_id() AND NOT (s.status = ANY($1)) ORDER BY s.created_at, s.id`, terminalStatuses)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Shipment
	for rows.Next() {
		sh, err := scanShipment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sh)
	}
	return out, rows.Err()
}

// closeShipment sets a parcel's status from the expire run: no more polling.
func closeShipment(ctx context.Context, tx pgx.Tx, id uuid.UUID, st StatusCode, reason ClosedReason) error {
	// A pickup that turned into a problem keeps its pickup point: the parcel may still be there.
	_, err := tx.Exec(ctx, `UPDATE shipments SET status = $2, closed_reason = $3, next_check_at = NULL,
		pickup_point = CASE WHEN $2 = 'exception' THEN pickup_point END
		WHERE id = $1`, id, string(st), string(reason))
	return err
}

// dueShipments lists the caller's parcels whose next poll is due.
func dueShipments(ctx context.Context, tx pgx.Tx, now time.Time, limit int) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT id FROM shipments WHERE owner_id = lh_user_id() AND next_check_at <= $1
		ORDER BY next_check_at LIMIT $2`, now, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}
