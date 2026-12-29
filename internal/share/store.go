package share

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Every query runs in the creator's scope; RLS (private only) keeps the spouse out.

const bundleColumns = `b.id, b.title, b.recipient, b.purpose, b.note, b.lang, b.expires_at, b.revoked_at,
	COALESCE(b.revoke_reason, ''), b.watermark, b.token_hint, b.views, b.downloads, b.last_access_at, b.created_at,
	b.pin_salt, b.pin_hash, b.pin_failures,
	(SELECT count(*) FROM share_items i WHERE i.bundle_id = b.id)`

func scanBundle(row pgx.Row) (Bundle, error) {
	var b Bundle
	err := row.Scan(&b.ID, &b.Title, &b.Recipient, &b.Purpose, &b.Note, &b.Lang, &b.ExpiresAt, &b.RevokedAt,
		&b.RevokeReason, &b.Watermark, &b.TokenHint, &b.Views, &b.Downloads, &b.LastAccessAt, &b.CreatedAt,
		&b.pinSalt, &b.pinHash, &b.pinFailures, &b.Items)
	if errors.Is(err, pgx.ErrNoRows) {
		return b, ErrNotFound
	}
	b.HasPIN = b.pinHash != nil
	return b, err
}

func listBundles(ctx context.Context, tx pgx.Tx) ([]Bundle, error) {
	rows, err := tx.Query(ctx, `SELECT `+bundleColumns+` FROM share_bundles b
		WHERE b.owner_id = lh_user_id() ORDER BY b.created_at DESC, b.id LIMIT 500`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Bundle{}
	for rows.Next() {
		b, err := scanBundle(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func getBundle(ctx context.Context, tx pgx.Tx, id uuid.UUID, forUpdate bool) (Bundle, error) {
	q := `SELECT ` + bundleColumns + ` FROM share_bundles b WHERE b.id = $1 AND b.owner_id = lh_user_id()`
	if forUpdate {
		q += ` FOR UPDATE OF b`
	}
	return scanBundle(tx.QueryRow(ctx, q, id))
}

type newBundle struct {
	Input
	TokenHash        []byte
	TokenHint        string
	PINSalt, PINHash []byte
	ExpiresAt        time.Time
}

func insertBundle(ctx context.Context, tx pgx.Tx, b newBundle) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO share_bundles (owner_id, household_id, title, recipient, purpose, note, lang,
			token_hash, token_hint, pin_salt, pin_hash, watermark, expires_at)
		VALUES (lh_user_id(), lh_household_id(), $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11) RETURNING id`,
		b.Title, b.Recipient, b.Purpose, b.Note, b.Lang, b.TokenHash, b.TokenHint, b.PINSalt, b.PINHash, b.Watermark,
		b.ExpiresAt).Scan(&id)
	return id, err
}

func insertItem(ctx context.Context, tx pgx.Tx, bundle uuid.UUID, it Item, mailConfirmed *time.Time) error {
	var sk, skey *string
	if it.Kind == KindSummary {
		sk, skey = &it.SummaryKind, &it.SummaryKey
	}
	_, err := tx.Exec(ctx, `INSERT INTO share_items (owner_id, household_id, bundle_id, position, kind, document_id,
			summary_kind, summary_key, title, filename, mime, size_bytes, from_mail, mail_confirmed_at, snapshot)
		VALUES (lh_user_id(), lh_household_id(), $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`,
		bundle, it.Position, it.Kind, it.DocumentID, sk, skey, it.Title, it.Filename, it.MIMEType, it.Size, it.FromMail,
		mailConfirmed, it.snapshot)
	return err
}

// listItems reads a bundle's items; withSnapshot loads the summary snapshots too.
func listItems(ctx context.Context, tx pgx.Tx, bundle uuid.UUID, withSnapshot bool) ([]Item, error) {
	snap := `NULL::bytea`
	if withSnapshot {
		snap = `snapshot`
	}
	rows, err := tx.Query(ctx, `SELECT id, position, kind, document_id, COALESCE(summary_kind, ''), COALESCE(summary_key, ''),
			title, filename, mime, size_bytes, from_mail, downloads, snapshot IS NOT NULL, `+snap+`
		FROM share_items WHERE bundle_id = $1 AND owner_id = lh_user_id() ORDER BY position`, bundle)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Item{}
	for rows.Next() {
		var it Item
		var hasSnap bool
		if err := rows.Scan(&it.ID, &it.Position, &it.Kind, &it.DocumentID, &it.SummaryKind, &it.SummaryKey, &it.Title,
			&it.Filename, &it.MIMEType, &it.Size, &it.FromMail, &it.Downloads, &hasSnap, &it.snapshot); err != nil {
			return nil, err
		}
		if it.Kind == KindSummary {
			it.Available = hasSnap
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func listLog(ctx context.Context, tx pgx.Tx, bundle uuid.UUID) ([]Access, error) {
	rows, err := tx.Query(ctx, `SELECT l.at, l.action, COALESCE(i.title, ''), l.ip_prefix, l.watermarked
		FROM share_access_log l LEFT JOIN share_items i ON i.id = l.item_id
		WHERE l.bundle_id = $1 AND l.owner_id = lh_user_id() ORDER BY l.at DESC, l.id LIMIT 300`, bundle)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Access{}
	for rows.Next() {
		var a Access
		if err := rows.Scan(&a.At, &a.Action, &a.ItemTitle, &a.IPPrefix, &a.Watermarked); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// logAccess appends a log row (unless the bundle's log is full) and bumps the counters.
func logAccess(ctx context.Context, tx pgx.Tx, bundle uuid.UUID, item *uuid.UUID, action, ip string,
	watermarked *bool, at time.Time, views, downloads int) error {
	if _, err := tx.Exec(ctx, `INSERT INTO share_access_log (owner_id, household_id, bundle_id, item_id, at, action, ip_prefix, watermarked)
		SELECT lh_user_id(), lh_household_id(), $1, $2, $3, $4, $5, $6
		WHERE (SELECT count(*) FROM share_access_log WHERE bundle_id = $1) < $7`,
		bundle, item, at, action, ip, watermarked, maxLogRows); err != nil {
		return err
	}
	if views == 0 && downloads == 0 {
		return nil
	}
	_, err := tx.Exec(ctx, `UPDATE share_bundles SET views = views + $2, downloads = downloads + $3, last_access_at = $4
		WHERE id = $1 AND owner_id = lh_user_id()`, bundle, views, downloads, at)
	return err
}

func countItemDownload(ctx context.Context, tx pgx.Tx, item uuid.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE share_items SET downloads = downloads + 1 WHERE id = $1 AND owner_id = lh_user_id()`, item)
	return err
}

// endBundle revokes an active bundle and drops its summary snapshots.
func endBundle(ctx context.Context, tx pgx.Tx, id uuid.UUID, reason string, at time.Time) (bool, error) {
	tag, err := tx.Exec(ctx, `UPDATE share_bundles SET revoked_at = $2, revoke_reason = $3, todo_pending = $3 <> 'manual'
		WHERE id = $1 AND owner_id = lh_user_id() AND revoked_at IS NULL`, id, at, reason)
	if err != nil || tag.RowsAffected() == 0 {
		return false, err
	}
	_, err = tx.Exec(ctx, `UPDATE share_items SET snapshot = NULL WHERE bundle_id = $1 AND owner_id = lh_user_id()`, id)
	return true, err
}

func setExpiry(ctx context.Context, tx pgx.Tx, id uuid.UUID, at time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE share_bundles SET expires_at = $2 WHERE id = $1 AND owner_id = lh_user_id()`, id, at)
	return err
}

func addPINFailure(ctx context.Context, tx pgx.Tx, id uuid.UUID) (int, error) {
	var n int
	err := tx.QueryRow(ctx, `UPDATE share_bundles SET pin_failures = pin_failures + 1 WHERE id = $1 AND owner_id = lh_user_id()
		RETURNING pin_failures`, id).Scan(&n)
	return n, err
}

func deleteBundle(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM share_bundles WHERE id = $1 AND owner_id = lh_user_id()`, id)
	return err
}

// dueBundles are the caller's bundles past their expiry that are not revoked yet.
func dueBundles(ctx context.Context, tx pgx.Tx, now time.Time) ([]Bundle, error) {
	rows, err := tx.Query(ctx, `SELECT `+bundleColumns+` FROM share_bundles b
		WHERE b.owner_id = lh_user_id() AND b.revoked_at IS NULL AND b.expires_at <= $1
		ORDER BY b.expires_at FOR UPDATE OF b`, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Bundle
	for rows.Next() {
		b, err := scanBundle(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// pendingTodos are the caller's bundles that ended by themselves and still owe the creator a to-do.
func pendingTodos(ctx context.Context, tx pgx.Tx) ([]Bundle, error) {
	rows, err := tx.Query(ctx, `SELECT `+bundleColumns+` FROM share_bundles b
		WHERE b.owner_id = lh_user_id() AND b.todo_pending ORDER BY b.revoked_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Bundle
	for rows.Next() {
		b, err := scanBundle(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func clearTodoPending(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE share_bundles SET todo_pending = false WHERE id = $1 AND owner_id = lh_user_id()`, id)
	return err
}

func purgeEnded(ctx context.Context, tx pgx.Tx, before time.Time) (int64, error) {
	tag, err := tx.Exec(ctx, `DELETE FROM share_bundles WHERE owner_id = lh_user_id() AND revoked_at < $1`, before)
	return tag.RowsAffected(), err
}

// self is the caller's locale.
func userLocale(ctx context.Context, tx pgx.Tx) (string, error) {
	var locale string
	err := tx.QueryRow(ctx, `SELECT COALESCE(locale, '') FROM users WHERE id = lh_user_id()`).Scan(&locale)
	return locale, err
}
