package drive

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SQL over a scoped transaction; both tables are private, so every row read here is the caller's.

type watchRow struct {
	ID                uuid.UUID
	OwnerID           uuid.UUID
	HouseholdID       uuid.UUID
	Enabled           bool
	FolderName        string
	FolderID          *string
	DefaultVisibility scope.Visibility
	PageToken         *string
	ModifiedCursor    *time.Time
	Status            Status
	LastSyncAt        *time.Time
	LastError         *string
}

const watchColumns = `id, owner_id, household_id, enabled, folder_name, folder_id, default_visibility, page_token,
	modified_cursor, status, last_sync_at, last_error`

func scanWatch(row pgx.Row) (watchRow, error) {
	var w watchRow
	var vis, status string
	err := row.Scan(&w.ID, &w.OwnerID, &w.HouseholdID, &w.Enabled, &w.FolderName, &w.FolderID, &vis, &w.PageToken,
		&w.ModifiedCursor, &status, &w.LastSyncAt, &w.LastError)
	if errors.Is(err, pgx.ErrNoRows) {
		return watchRow{}, ErrNotConfigured
	}
	w.DefaultVisibility, w.Status = scope.Visibility(vis), Status(status)
	return w, err
}

// getWatch returns the caller's watch; lock takes the row for a sync, so two syncs of one person
// never interleave their page tokens.
func getWatch(ctx context.Context, tx pgx.Tx, lock bool) (watchRow, error) {
	q := `SELECT ` + watchColumns + ` FROM drive_watches WHERE owner_id = lh_user_id()`
	if lock {
		q += ` FOR UPDATE`
	}
	return scanWatch(tx.QueryRow(ctx, q))
}

// upsertWatch stores the settings; a new folder name forgets the folder id and the feed position.
func upsertWatch(ctx context.Context, tx pgx.Tx, sc scope.Scope, in SettingsInput) (watchRow, error) {
	return scanWatch(tx.QueryRow(ctx, `INSERT INTO drive_watches (owner_id, household_id, enabled, folder_name, default_visibility)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (owner_id) DO UPDATE SET enabled = EXCLUDED.enabled, default_visibility = EXCLUDED.default_visibility,
			folder_name = EXCLUDED.folder_name,
			folder_id = CASE WHEN drive_watches.folder_name = EXCLUDED.folder_name THEN drive_watches.folder_id END,
			page_token = CASE WHEN drive_watches.folder_name = EXCLUDED.folder_name THEN drive_watches.page_token END,
			modified_cursor = CASE WHEN drive_watches.folder_name = EXCLUDED.folder_name THEN drive_watches.modified_cursor END,
			status = CASE WHEN drive_watches.folder_name = EXCLUDED.folder_name THEN drive_watches.status ELSE 'pending' END
		RETURNING `+watchColumns,
		sc.UserID, sc.HouseholdID, in.Enabled, in.FolderName, string(in.DefaultVisibility)))
}

func countImported(ctx context.Context, tx pgx.Tx) (int, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT count(*) FROM drive_files WHERE owner_id = lh_user_id() AND status = 'imported'`).Scan(&n)
	return n, err
}

// syncState is what one sync writes back to the watch.
type syncState struct {
	folderID       *string
	pageToken      *string
	modifiedCursor *time.Time
	status         Status
	lastError      *string
	syncedAt       time.Time
}

func storeSyncState(ctx context.Context, tx pgx.Tx, id uuid.UUID, s syncState) error {
	_, err := tx.Exec(ctx, `UPDATE drive_watches SET folder_id = $2, page_token = $3, modified_cursor = $4, status = $5,
		last_error = $6, last_sync_at = $7 WHERE id = $1`,
		id, s.folderID, s.pageToken, s.modifiedCursor, string(s.status), s.lastError, s.syncedAt)
	return err
}

func setStatus(ctx context.Context, tx pgx.Tx, id uuid.UUID, st Status, lastError *string, at time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE drive_watches SET status = $2, last_error = $3, last_sync_at = $4 WHERE id = $1`,
		id, string(st), lastError, at)
	return err
}

// seen reports whether this revision of the file was handled before.
func seen(ctx context.Context, tx pgx.Tx, fileID, md5 string) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM drive_files WHERE owner_id = lh_user_id()
		AND drive_file_id = $1 AND md5 = $2)`, fileID, md5).Scan(&ok)
	return ok, err
}

type fileRow struct {
	watch      watchRow
	file       File
	status     string
	skipReason string
	documentID *uuid.UUID
}

// insertFile records a handled file; ok is false when a concurrent sync recorded it first.
func insertFile(ctx context.Context, tx pgx.Tx, r fileRow) (uuid.UUID, bool, error) {
	var size *int64
	if r.file.Size > 0 {
		size = &r.file.Size
	}
	var mod *time.Time
	if !r.file.ModifiedTime.IsZero() {
		mod = &r.file.ModifiedTime
	}
	var reason *string
	if r.skipReason != "" {
		reason = &r.skipReason
	}
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO drive_files (owner_id, household_id, watch_id, drive_file_id, md5, name, mime_type,
			size_bytes, modified_time, status, skip_reason, document_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		ON CONFLICT (owner_id, drive_file_id, md5) DO NOTHING RETURNING id`,
		r.watch.OwnerID, r.watch.HouseholdID, r.watch.ID, r.file.ID, r.file.MD5, truncate(r.file.Name, 300),
		truncate(r.file.MIMEType, 200), size, mod, r.status, reason, r.documentID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, false, nil
	}
	return id, err == nil, err
}

func listImports(ctx context.Context, tx pgx.Tx, limit int) ([]Import, error) {
	rows, err := tx.Query(ctx, `SELECT id, name, mime_type, size_bytes, status, COALESCE(skip_reason, ''), document_id,
			created_at, drive_file_id
		FROM drive_files WHERE owner_id = lh_user_id() ORDER BY created_at DESC, id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Import, error) {
		var i Import
		err := r.Scan(&i.ID, &i.Name, &i.MIMEType, &i.SizeBytes, &i.Status, &i.SkipReason, &i.DocumentID, &i.ImportedAt, &i.DriveFileID)
		return i, err
	})
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
