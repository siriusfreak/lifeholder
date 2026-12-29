package events

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ReplayOverlap is how far before the last seen event a replay looks again. Event ids are UUIDv7
// taken at Publish, not at commit: a transaction that published first but committed after a later
// one has a smaller id than an event the client already received, and "id > last" alone would
// skip it forever. Re-sending the overlap is harmless (notices only invalidate queries, and the
// client drops ids it has seen); the window only has to exceed the longest publishing transaction.
const ReplayOverlap = 2 * time.Minute

// Replay returns notices after the event id a reconnecting client last saw (SSE Last-Event-ID),
// oldest first, plus the ReplayOverlap window before it. tx is scoped, so RLS applies the
// visibility rule. ok is false when more than limit events are pending; the caller then sends a
// reset instead of a partial replay.
func Replay(ctx context.Context, tx pgx.Tx, after uuid.UUID, limit int) (notices []Notice, ok bool, err error) {
	rows, err := tx.Query(ctx, `SELECT id, kind, subject_kind, subject_id, owner_id, household_id, visibility
		FROM events
		WHERE household_id = lh_household_id() AND id <> $1
		  AND (id > $1 OR created_at >= (SELECT created_at FROM events WHERE id = $1) - $3::interval)
		ORDER BY id LIMIT $2`, after, limit+1, ReplayOverlap)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	for rows.Next() {
		var n Notice
		var vis string
		if err := rows.Scan(&n.ID, &n.Kind, &n.SubjectKind, &n.SubjectID, &n.OwnerID, &n.HouseholdID, &vis); err != nil {
			return nil, false, err
		}
		n.Visibility = visibility(vis)
		notices = append(notices, n)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if len(notices) > limit {
		return nil, false, nil
	}
	return notices, true, nil
}
