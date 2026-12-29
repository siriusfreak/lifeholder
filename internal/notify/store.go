package notify

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// All statements run in the caller's (or the job's recipient's) scope: every table is the
// member's own and private, so RLS alone limits them to the caller's rows.

const channelColumns = `id, owner_id, kind, label, target_hint, enabled, detail, quiet_start, quiet_end,
	last_sent_at, COALESCE(last_error, ''), created_at, target_sealed`

func scanChannel(r pgx.Row) (Channel, error) {
	var c Channel
	var qs, qe *int16
	err := r.Scan(&c.ID, &c.OwnerID, &c.Kind, &c.Label, &c.TargetHint, &c.Enabled, &c.Detail, &qs, &qe,
		&c.LastSentAt, &c.LastError, &c.CreatedAt, &c.sealed)
	if qs != nil && qe != nil {
		c.Quiet = &Quiet{Start: int(*qs), End: int(*qe)}
	}
	return c, err
}

func quietCols(q *Quiet) (any, any) {
	if q == nil {
		return nil, nil
	}
	return int16(q.Start), int16(q.End)
}

func listChannels(ctx context.Context, tx pgx.Tx, enabledOnly bool) ([]Channel, error) {
	rows, err := tx.Query(ctx, `SELECT `+channelColumns+` FROM notify_channels
		WHERE owner_id = lh_user_id() AND (enabled OR NOT $1) ORDER BY created_at, id`, enabledOnly)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Channel, error) { return scanChannel(r) })
}

func getChannel(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Channel, error) {
	c, err := scanChannel(tx.QueryRow(ctx, `SELECT `+channelColumns+` FROM notify_channels
		WHERE id = $1 AND owner_id = lh_user_id()`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Channel{}, ErrNotFound
	}
	return c, err
}

func countChannels(ctx context.Context, tx pgx.Tx) (int, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT count(*) FROM notify_channels WHERE owner_id = lh_user_id()`).Scan(&n)
	return n, err
}

func insertChannel(ctx context.Context, tx pgx.Tx, id uuid.UUID, n NewChannel, hint, sealed string) (Channel, error) {
	qs, qe := quietCols(n.Quiet)
	return scanChannel(tx.QueryRow(ctx, `INSERT INTO notify_channels
			(id, owner_id, household_id, kind, label, target_sealed, target_hint, detail, quiet_start, quiet_end)
		VALUES ($1, lh_user_id(), lh_household_id(), $2, $3, $4, $5, $6, $7, $8)
		RETURNING `+channelColumns, id, n.Kind, n.Label, sealed, hint, n.Detail, qs, qe))
}

func updateChannel(ctx context.Context, tx pgx.Tx, id uuid.UUID, p ChannelPatch) (Channel, error) {
	qs, qe := quietCols(p.Quiet)
	c, err := scanChannel(tx.QueryRow(ctx, `UPDATE notify_channels
		SET label = $2, enabled = $3, detail = $4, quiet_start = $5, quiet_end = $6,
		    last_error = CASE WHEN $3 AND NOT enabled THEN NULL ELSE last_error END
		WHERE id = $1 AND owner_id = lh_user_id() RETURNING `+channelColumns, id, p.Label, p.Enabled, p.Detail, qs, qe))
	if errors.Is(err, pgx.ErrNoRows) {
		return Channel{}, ErrNotFound
	}
	return c, err
}

func deleteChannel(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	tag, err := tx.Exec(ctx, `DELETE FROM notify_channels WHERE id = $1 AND owner_id = lh_user_id()`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

func markChannel(ctx context.Context, tx pgx.Tx, id uuid.UUID, sentAt *time.Time, code string) error {
	var errCode any
	if code != "" {
		errCode = code
	}
	_, err := tx.Exec(ctx, `UPDATE notify_channels SET last_sent_at = COALESCE($2, last_sent_at), last_error = $3
		WHERE id = $1 AND owner_id = lh_user_id()`, id, sentAt, errCode)
	return err
}

func getPrefs(ctx context.Context, tx pgx.Tx) (Prefs, error) {
	p := DefaultPrefs
	var lead int16
	err := tx.QueryRow(ctx, `SELECT events, due, lead_days, digest FROM notify_prefs WHERE owner_id = lh_user_id()`).
		Scan(&p.Events, &p.Due, &lead, &p.Digest)
	if errors.Is(err, pgx.ErrNoRows) {
		return DefaultPrefs, nil
	}
	p.LeadDays = int(lead)
	return p, err
}

func savePrefs(ctx context.Context, tx pgx.Tx, p Prefs) error {
	_, err := tx.Exec(ctx, `INSERT INTO notify_prefs (owner_id, household_id, events, due, lead_days, digest)
		VALUES (lh_user_id(), lh_household_id(), $1, $2, $3, $4)
		ON CONFLICT (owner_id) DO UPDATE SET events = EXCLUDED.events, due = EXCLUDED.due,
			lead_days = EXCLUDED.lead_days, digest = EXCLUDED.digest`, p.Events, p.Due, int16(p.LeadDays), p.Digest)
	return err
}

// userLocale is the caller's UI language (§9.8).
func userLocale(ctx context.Context, tx pgx.Tx) (string, error) {
	var l string
	err := tx.QueryRow(ctx, `SELECT locale FROM users WHERE id = lh_user_id()`).Scan(&l)
	if errors.Is(err, pgx.ErrNoRows) {
		return "en", nil
	}
	return l, err
}

// plannedDelivery is the input to insertDelivery.
type plannedDelivery struct {
	ChannelID uuid.UUID
	DedupeKey string
	Reason    Reason
	EventID   uuid.UUID
	EventKind string
	ItemKey   string
	DueOn     *time.Time
	SendAfter time.Time
	// Topic and CauseKeys (event pushes): what it is about, for muting and merging.
	Topic     string
	CauseKeys []string
	// MergedInto: stored as skipped/merged under this leader instead of being sent.
	MergedInto uuid.UUID
	// Hold: an event push with cause keys waits mergeHold for the rest of its chain. A push without
	// Hold (an escalated to-do) goes out at once and never merges into another one: it may lead a
	// group, but is never folded into one.
	Hold bool
}

// insertDelivery stores a planned push; id is uuid.Nil when the dedupe key already had one for
// this channel.
func insertDelivery(ctx context.Context, tx pgx.Tx, d plannedDelivery) (uuid.UUID, error) {
	var eventID any
	if d.EventID != uuid.Nil {
		eventID = d.EventID
	}
	var mergedInto any
	status, code := StatusPending, ""
	if d.MergedInto != uuid.Nil {
		mergedInto, status, code = d.MergedInto, StatusSkipped, "merged"
	}
	keys := d.CauseKeys
	if keys == nil {
		keys = []string{}
	}
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO notify_deliveries
			(owner_id, household_id, channel_id, dedupe_key, reason, event_id, event_kind, item_key, due_on, send_after,
			 topic, cause_keys, merged_into, status, status_code)
		VALUES (lh_user_id(), lh_household_id(), $1, $2, $3, $4, NULLIF($5, ''), NULLIF($6, ''), $7, $8,
			NULLIF($9, ''), $10, $11, $12, NULLIF($13, ''))
		ON CONFLICT (owner_id, channel_id, dedupe_key) DO NOTHING RETURNING id`,
		d.ChannelID, d.DedupeKey, d.Reason, eventID, d.EventKind, d.ItemKey, d.DueOn, d.SendAfter,
		d.Topic, keys, mergedInto, status, code).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, nil
	}
	return id, err
}

const deliveryColumns = `id, channel_id, dedupe_key, reason, event_id, COALESCE(event_kind, ''), COALESCE(item_key, ''),
	due_on, status, COALESCE(status_code, ''), send_after, sent_at, created_at, COALESCE(topic, ''), cause_keys, merged_into`

func scanDelivery(r pgx.Row) (Delivery, error) {
	var d Delivery
	var eventID, mergedInto *uuid.UUID
	err := r.Scan(&d.ID, &d.ChannelID, &d.DedupeKey, &d.Reason, &eventID, &d.EventKind, &d.ItemKey, &d.DueOn,
		&d.Status, &d.StatusCode, &d.SendAfter, &d.SentAt, &d.CreatedAt, &d.Topic, &d.CauseKeys, &mergedInto)
	if eventID != nil {
		d.EventID = *eventID
	}
	if mergedInto != nil {
		d.MergedInto = *mergedInto
	}
	return d, err
}

func getDelivery(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Delivery, error) {
	d, err := scanDelivery(tx.QueryRow(ctx, `SELECT `+deliveryColumns+` FROM notify_deliveries
		WHERE id = $1 AND owner_id = lh_user_id()`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Delivery{}, ErrNotFound
	}
	return d, err
}

func listDeliveries(ctx context.Context, tx pgx.Tx, limit int) ([]Delivery, error) {
	rows, err := tx.Query(ctx, `SELECT `+deliveryColumns+` FROM notify_deliveries
		WHERE owner_id = lh_user_id() ORDER BY created_at DESC, id LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Delivery, error) { return scanDelivery(r) })
}

func finishDelivery(ctx context.Context, tx pgx.Tx, id uuid.UUID, status, code string, sentAt *time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE notify_deliveries SET status = $2, status_code = NULLIF($3, ''), sent_at = $4
		WHERE id = $1 AND owner_id = lh_user_id()`, id, status, code, sentAt)
	return err
}

// deferDelivery moves a pending delivery's send_after (quiet hours at send time).
func deferDelivery(ctx context.Context, tx pgx.Tx, id uuid.UUID, until time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE notify_deliveries SET send_after = $2
		WHERE id = $1 AND owner_id = lh_user_id() AND status = 'pending'`, id, until)
	return err
}

// pruneDeliveries drops the caller's finished deliveries older than the retention; dedupe keys
// of a deadline are dated, so an old key coming back is a new reminder anyway.
func pruneDeliveries(ctx context.Context, tx pgx.Tx, before time.Time) error {
	_, err := tx.Exec(ctx, `DELETE FROM notify_deliveries WHERE owner_id = lh_user_id() AND status <> 'pending'
		AND created_at < $1`, before)
	return err
}

const feedColumns = `id, feed, token_hint, created_at, revoked_at, last_used_at`

func scanFeed(r pgx.Row) (Feed, error) {
	var f Feed
	err := r.Scan(&f.ID, &f.Feed, &f.TokenHint, &f.CreatedAt, &f.RevokedAt, &f.LastUsedAt)
	return f, err
}

func listFeeds(ctx context.Context, tx pgx.Tx) ([]Feed, error) {
	rows, err := tx.Query(ctx, `SELECT `+feedColumns+` FROM notify_ics_tokens
		WHERE owner_id = lh_user_id() AND revoked_at IS NULL ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Feed, error) { return scanFeed(r) })
}

func countFeeds(ctx context.Context, tx pgx.Tx) (int, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT count(*) FROM notify_ics_tokens WHERE owner_id = lh_user_id() AND revoked_at IS NULL`).Scan(&n)
	return n, err
}

func insertFeed(ctx context.Context, tx pgx.Tx, feed string, hash []byte, hint string) (Feed, error) {
	return scanFeed(tx.QueryRow(ctx, `INSERT INTO notify_ics_tokens (owner_id, household_id, feed, token_hash, token_hint)
		VALUES (lh_user_id(), lh_household_id(), $1, $2, $3) RETURNING `+feedColumns, feed, hash, hint))
}

func revokeFeed(ctx context.Context, tx pgx.Tx, id uuid.UUID, at time.Time) error {
	tag, err := tx.Exec(ctx, `UPDATE notify_ics_tokens SET revoked_at = $2
		WHERE id = $1 AND owner_id = lh_user_id() AND revoked_at IS NULL`, id, at)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// feedOf reads the caller's live feed id (its kind), touching last_used_at at most every few
// minutes so a polling calendar does not write on every request.
func feedOf(ctx context.Context, tx pgx.Tx, id uuid.UUID, now time.Time) (string, error) {
	var feed string
	err := tx.QueryRow(ctx, `SELECT feed FROM notify_ics_tokens
		WHERE id = $1 AND owner_id = lh_user_id() AND revoked_at IS NULL`, id).Scan(&feed)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	_, err = tx.Exec(ctx, `UPDATE notify_ics_tokens SET last_used_at = $2
		WHERE id = $1 AND (last_used_at IS NULL OR last_used_at < $2::timestamptz - interval '5 minutes')`, id, now)
	return feed, err
}
