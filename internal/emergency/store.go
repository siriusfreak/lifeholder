package emergency

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Every query runs in the caller's scope: RLS returns the caller's own items and the household ones
// of the other member; writes add owner_id = lh_user_id() so intent stays visible.

const settingsColumns = `deadman_days, last_seen_at, released_at, warn_key, review_key, reviewed_on`

func getSettings(ctx context.Context, tx pgx.Tx, lock bool) (Settings, bool, error) {
	q := `SELECT ` + settingsColumns + ` FROM emergency_settings WHERE owner_id = lh_user_id()`
	if lock {
		q += ` FOR UPDATE`
	}
	var s Settings
	err := tx.QueryRow(ctx, q).Scan(&s.DeadmanDays, &s.LastSeenAt, &s.ReleasedAt, &s.WarnKey, &s.ReviewKey, &s.ReviewedOn)
	if errors.Is(err, pgx.ErrNoRows) {
		return Settings{}, false, nil
	}
	if s.ReviewedOn != nil {
		d := civil(*s.ReviewedOn)
		s.ReviewedOn = &d
	}
	return s, err == nil, err
}

// ensureSettings creates the caller's row (switch off) and returns it locked.
func ensureSettings(ctx context.Context, tx pgx.Tx, sc scope.Scope) (Settings, error) {
	if _, err := tx.Exec(ctx, `INSERT INTO emergency_settings (owner_id, household_id) VALUES ($1, $2)
		ON CONFLICT (owner_id) DO NOTHING`, sc.UserID, sc.HouseholdID); err != nil {
		return Settings{}, err
	}
	s, _, err := getSettings(ctx, tx, true)
	return s, err
}

func saveSettings(ctx context.Context, tx pgx.Tx, s Settings) error {
	_, err := tx.Exec(ctx, `UPDATE emergency_settings SET deadman_days = $1, last_seen_at = $2, released_at = $3,
			warn_key = $4, review_key = $5, reviewed_on = $6 WHERE owner_id = lh_user_id()`,
		s.DeadmanDays, s.LastSeenAt, s.ReleasedAt, s.WarnKey, s.ReviewKey, s.ReviewedOn)
	return err
}

const itemColumns = `i.id, i.owner_id, i.visibility, i.source_key, i.section, i.title, i.fields, i.note, i.location,
	i.manual, i.foreign_source, i.gone, i.as_of, i.created_at, i.updated_at, COALESCE(NULLIF(u.display_name, ''), u.email)`

func scanItem(r pgx.Row, me uuid.UUID) (Item, error) {
	var it Item
	var vis, sec string
	var raw []byte
	err := r.Scan(&it.ID, &it.OwnerID, &vis, &it.SourceKey, &sec, &it.Title, &raw, &it.Note, &it.Location, &it.Manual,
		&it.Foreign, &it.Gone, &it.AsOf, &it.CreatedAt, &it.UpdatedAt, &it.OwnerName)
	if err != nil {
		return Item{}, err
	}
	it.Visibility, it.Section, it.Mine = scope.Visibility(vis), Section(sec), it.OwnerID == me
	if err := json.Unmarshal(raw, &it.Fields); err != nil {
		return Item{}, err
	}
	it.Fields = cleanFields(it.Fields)
	return it, nil
}

// listItems returns the items the caller sees: their own (any visibility) and the other member's
// household ones; mine narrows to the caller's own.
func listItems(ctx context.Context, tx pgx.Tx, me uuid.UUID, mineOnly bool) ([]Item, error) {
	q := `SELECT ` + itemColumns + ` FROM emergency_items i JOIN users u ON u.id = i.owner_id`
	if mineOnly {
		q += ` WHERE i.owner_id = lh_user_id()`
	}
	q += ` ORDER BY i.section, lower(i.title), i.id`
	rows, err := tx.Query(ctx, q)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Item, error) { return scanItem(r, me) })
}

func getItem(ctx context.Context, tx pgx.Tx, me, id uuid.UUID, lock bool) (Item, error) {
	q := `SELECT ` + itemColumns + ` FROM emergency_items i JOIN users u ON u.id = i.owner_id WHERE i.id = $1`
	it, err := scanItem(tx.QueryRow(ctx, q, id), me)
	if errors.Is(err, pgx.ErrNoRows) {
		return Item{}, ErrNotFound
	}
	if err != nil || !lock || !it.Mine {
		// FOR UPDATE needs the UPDATE policy (owner only): the other member's item is read, not locked.
		return it, err
	}
	it, err = scanItem(tx.QueryRow(ctx, q+` FOR UPDATE OF i`, id), me)
	if errors.Is(err, pgx.ErrNoRows) {
		return Item{}, ErrNotFound
	}
	return it, err
}

func fieldsJSON(fs []Field) ([]byte, error) {
	if fs == nil {
		fs = []Field{}
	}
	return json.Marshal(fs)
}

// insertItem stores a new item of the caller; created is false when the source was marked already
// (the existing id is returned).
func insertItem(ctx context.Context, tx pgx.Tx, sc scope.Scope, it Item) (uuid.UUID, bool, error) {
	raw, err := fieldsJSON(it.Fields)
	if err != nil {
		return uuid.Nil, false, err
	}
	var id uuid.UUID
	err = tx.QueryRow(ctx, `INSERT INTO emergency_items (owner_id, household_id, visibility, source_key, section, title,
			fields, note, location, manual, as_of, created_at, foreign_source)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $11, $12)
		ON CONFLICT (owner_id, source_key) DO NOTHING RETURNING id`,
		sc.UserID, sc.HouseholdID, string(it.Visibility), it.SourceKey, string(it.Section), it.Title, raw, it.Note,
		it.Location, it.Manual, it.AsOf, it.Foreign).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		err = tx.QueryRow(ctx, `SELECT id FROM emergency_items WHERE owner_id = lh_user_id() AND source_key = $1`,
			it.SourceKey).Scan(&id)
		return id, false, err
	}
	return id, err == nil, err
}

// updateItem writes an own item's content (snapshot and texts).
func updateItem(ctx context.Context, tx pgx.Tx, it Item) error {
	raw, err := fieldsJSON(it.Fields)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE emergency_items SET section = $2, title = $3, fields = $4, note = $5, location = $6,
			gone = $7, as_of = $8, foreign_source = $9 WHERE id = $1 AND owner_id = lh_user_id()`,
		it.ID, string(it.Section), it.Title, raw, it.Note, it.Location, it.Gone, it.AsOf, it.Foreign)
	return err
}

func deleteItem(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
	tag, err := tx.Exec(ctx, `DELETE FROM emergency_items WHERE id = $1 AND owner_id = lh_user_id()`, id)
	return tag.RowsAffected() > 0, err
}

// applyVisibility moves every own item to v; it reports how many changed.
func applyVisibility(ctx context.Context, tx pgx.Tx, v scope.Visibility) (int64, error) {
	tag, err := tx.Exec(ctx, `UPDATE emergency_items SET visibility = $1 WHERE owner_id = lh_user_id() AND visibility <> $1`,
		string(v))
	return tag.RowsAffected(), err
}

func countOwnItems(ctx context.Context, tx pgx.Tx) (int, *time.Time, error) {
	var n int
	var first *time.Time
	err := tx.QueryRow(ctx, `SELECT count(*), min(created_at) FROM emergency_items WHERE owner_id = lh_user_id()`).Scan(&n, &first)
	return n, first, err
}

func openRelease(ctx context.Context, tx pgx.Tx, sc scope.Scope, at, lastSeen time.Time, days int) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO emergency_releases (owner_id, household_id, released_at, last_seen_at, days)
		VALUES ($1, $2, $3, $4, $5) RETURNING id`, sc.UserID, sc.HouseholdID, at, lastSeen, days).Scan(&id)
	return id, err
}

// endRelease closes the caller's open release; it returns its id (uuid.Nil: none was open).
func endRelease(ctx context.Context, tx pgx.Tx, at time.Time) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `UPDATE emergency_releases SET ended_at = $1 WHERE owner_id = lh_user_id() AND ended_at IS NULL
		RETURNING id`, at).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, nil
	}
	return id, err
}

// openReleases lists the open releases the caller sees (the other member's, and their own).
func openReleases(ctx context.Context, tx pgx.Tx) ([]Release, error) {
	rows, err := tx.Query(ctx, `SELECT r.id, r.owner_id, COALESCE(NULLIF(u.display_name, ''), u.email), r.released_at,
			r.last_seen_at, r.days, r.ended_at
		FROM emergency_releases r JOIN users u ON u.id = r.owner_id WHERE r.ended_at IS NULL ORDER BY r.released_at`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Release, error) {
		var x Release
		err := r.Scan(&x.ID, &x.OwnerID, &x.OwnerName, &x.ReleasedAt, &x.LastSeenAt, &x.Days, &x.EndedAt)
		return x, err
	})
}

// Member is another member of the caller's household.
type Member struct {
	ID     uuid.UUID
	Name   string
	Locale string
}

func otherMembers(ctx context.Context, tx pgx.Tx) ([]Member, error) {
	rows, err := tx.Query(ctx, `SELECT id, COALESCE(NULLIF(display_name, ''), email), locale FROM users
		WHERE household_id = lh_household_id() AND id <> lh_user_id() ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Member, error) {
		var m Member
		err := r.Scan(&m.ID, &m.Name, &m.Locale)
		return m, err
	})
}

// self is the caller's name and locale: "ru", another locale the registry offers (de; the
// to-do texts are the keyed catalogue's), else "en".
func self(ctx context.Context, tx pgx.Tx) (name, locale string, err error) {
	err = tx.QueryRow(ctx, `SELECT COALESCE(NULLIF(display_name, ''), email), locale FROM users WHERE id = lh_user_id()`).
		Scan(&name, &locale)
	if locale != "ru" && (locale == "" || !i18n.Default().Supports(i18n.Locale(locale))) {
		locale = "en"
	}
	return name, locale, err
}

func userName(ctx context.Context, tx pgx.Tx, id uuid.UUID) (string, error) {
	var n string
	err := tx.QueryRow(ctx, `SELECT COALESCE(NULLIF(display_name, ''), email) FROM users WHERE id = $1`, id).Scan(&n)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return n, err
}
