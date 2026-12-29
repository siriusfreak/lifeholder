package export

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

const runColumns = `id, preset, tax_year, lang, include_household, include_files, include_mail, status,
	coalesce(error_class, ''), size_bytes, table_count, row_count, file_count, skipped_count, downloads, created_at,
	started_at, finished_at, expires_at, last_download_at, part_keys`

func scanRun(row pgx.Row) (Run, []uuid.UUID, error) {
	var r Run
	var keys []uuid.UUID
	err := row.Scan(&r.ID, &r.Preset, &r.TaxYear, &r.Lang, &r.IncludeHousehold, &r.IncludeFiles, &r.IncludeMail,
		&r.Status, &r.ErrorClass, &r.SizeBytes, &r.TableCount, &r.RowCount, &r.FileCount, &r.SkippedCount,
		&r.Downloads, &r.CreatedAt, &r.StartedAt, &r.FinishedAt, &r.ExpiresAt, &r.LastDownloadAt, &keys)
	if errors.Is(err, pgx.ErrNoRows) {
		return Run{}, nil, ErrNotFound
	}
	return r, keys, err
}

func insertRun(ctx context.Context, tx pgx.Tx, sc scope.Scope, in Input, now time.Time) (Run, error) {
	var confirmed *time.Time
	if in.IncludeMail {
		confirmed = &now
	}
	r, _, err := scanRun(tx.QueryRow(ctx, `INSERT INTO export_runs (owner_id, household_id, preset, tax_year, lang,
			include_household, include_files, include_mail, mail_confirmed_at, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) RETURNING `+runColumns,
		sc.UserID, sc.HouseholdID, in.Preset, in.TaxYear, in.Lang, in.IncludeHousehold, in.IncludeFiles, in.IncludeMail,
		confirmed, now))
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return Run{}, ErrRunning
	}
	return r, err
}

// The explicit owner predicate is next to RLS on every statement (the table is private, so RLS alone
// would do; the predicate keeps a future policy change from widening it).
func listRuns(ctx context.Context, tx pgx.Tx, sc scope.Scope) ([]Run, error) {
	rows, err := tx.Query(ctx, `SELECT `+runColumns+` FROM export_runs WHERE owner_id = $1
		ORDER BY created_at DESC, id LIMIT $2`, sc.UserID, maxRuns)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Run{}
	for rows.Next() {
		r, _, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func getRun(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID, lock bool) (Run, []uuid.UUID, error) {
	q := `SELECT ` + runColumns + ` FROM export_runs WHERE id = $1 AND owner_id = $2`
	if lock {
		q += ` FOR UPDATE`
	}
	return scanRun(tx.QueryRow(ctx, q, id, sc.UserID))
}

func partSizes(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID) ([]int64, error) {
	var sizes []int64
	err := tx.QueryRow(ctx, `SELECT part_sizes FROM export_runs WHERE id = $1 AND owner_id = $2`, id, sc.UserID).Scan(&sizes)
	return sizes, err
}

func setRunning(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE export_runs SET status = 'running', started_at = $3, error_class = NULL,
		part_keys = '{}', part_sizes = '{}', size_bytes = 0 WHERE id = $1 AND owner_id = $2`, id, sc.UserID, now)
	return err
}

// appendPart records a stored part; false when the run is gone or no longer running (deleted, failed by
// the stale check): the caller then deletes the blob itself.
func appendPart(ctx context.Context, tx pgx.Tx, sc scope.Scope, id, key uuid.UUID, size int64) (bool, error) {
	tag, err := tx.Exec(ctx, `UPDATE export_runs SET part_keys = part_keys || $3::uuid, part_sizes = part_sizes || $4::bigint,
		size_bytes = size_bytes + $4 WHERE id = $1 AND owner_id = $2 AND status = 'running'`, id, sc.UserID, key, size)
	return tag.RowsAffected() == 1, err
}

type finished struct {
	tables, rows, files, skipped int
	expires                      time.Time
}

func finishRun(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID, now time.Time, f finished) (bool, error) {
	tag, err := tx.Exec(ctx, `UPDATE export_runs SET status = 'done', finished_at = $3, expires_at = $4, table_count = $5,
		row_count = $6, file_count = $7, skipped_count = $8 WHERE id = $1 AND owner_id = $2 AND status = 'running'`,
		id, sc.UserID, now, f.expires, f.tables, f.rows, f.files, f.skipped)
	return tag.RowsAffected() == 1, err
}

// failRun ends a run without an archive; it returns the part keys to delete.
func failRun(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID, status, class string, now time.Time) ([]uuid.UUID, error) {
	var keys []uuid.UUID
	err := tx.QueryRow(ctx, `UPDATE export_runs r SET status = $3, error_class = NULLIF($4, ''), part_keys = '{}',
			part_sizes = '{}', finished_at = coalesce(r.finished_at, $5)
		FROM (SELECT id, part_keys FROM export_runs WHERE id = $1 AND owner_id = $2 FOR UPDATE) old
		WHERE r.id = old.id RETURNING old.part_keys`, id, sc.UserID, status, class, now).Scan(&keys)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return keys, err
}

func countDownload(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE export_runs SET downloads = downloads + 1, last_download_at = $3
		WHERE id = $1 AND owner_id = $2`, id, sc.UserID, now)
	return err
}

func deleteRun(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM export_runs WHERE id = $1 AND owner_id = $2`, id, sc.UserID)
	return err
}

// due lists the member's runs the hourly job ends: expired archives, runs whose job was lost, and
// ended runs past the 30 days they stay listed.
type dueRun struct {
	id     uuid.UUID
	status string
	action string // expire | stale | purge
}

func dueRuns(ctx context.Context, tx pgx.Tx, sc scope.Scope, now time.Time) ([]dueRun, error) {
	rows, err := tx.Query(ctx, `SELECT id, status, CASE
			WHEN status = 'done' AND expires_at <= $2 THEN 'expire'
			WHEN status = 'running' AND started_at < $2 - interval '1 hour' THEN 'stale'
			WHEN status = 'queued' AND created_at < $2 - interval '1 day' THEN 'stale'
			ELSE 'purge' END
		FROM export_runs WHERE owner_id = $1 AND (
			(status = 'done' AND expires_at <= $2)
			OR (status = 'running' AND started_at < $2 - interval '1 hour')
			OR (status = 'queued' AND created_at < $2 - interval '1 day')
			OR (status IN ('failed', 'expired') AND coalesce(finished_at, created_at) < $2 - interval '30 days'))
		ORDER BY created_at`, sc.UserID, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []dueRun
	for rows.Next() {
		var d dueRun
		if err := rows.Scan(&d.id, &d.status, &d.action); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// members reads the household's members for the archive in member order (the order they joined,
// users.created_at then id): users is a foundation table, and the household's members see each other's
// display names.
func members(ctx context.Context, tx pgx.Tx, sc scope.Scope) (people, error) {
	rows, err := tx.Query(ctx, `SELECT id, display_name, email FROM users WHERE household_id = $1 ORDER BY created_at, id`, sc.HouseholdID)
	if err != nil {
		return people{me: sc.UserID}, err
	}
	defer rows.Close()
	var ms []member
	for rows.Next() {
		var m member
		var email string
		if err := rows.Scan(&m.id, &m.name, &email); err != nil {
			return people{me: sc.UserID}, err
		}
		if m.name = strings.TrimSpace(m.name); m.name == "" {
			// A seeded member before their first login has no display name yet (the web shows the
			// address); the archive names them by the part before the @.
			m.name, _, _ = strings.Cut(strings.TrimSpace(email), "@")
		}
		ms = append(ms, m)
	}
	if err := rows.Err(); err != nil {
		return people{me: sc.UserID}, err
	}
	return newPeople(sc.UserID, ms), nil
}
