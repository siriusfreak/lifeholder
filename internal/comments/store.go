package comments

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Every query runs in the caller's scope: the standard policies plus the restrictive «the caller sees
// the record» policy decide what comes back (migration 20270112030000_comments.sql).

func householdMembers(ctx context.Context, tx pgx.Tx) ([]Member, error) {
	rows, err := tx.Query(ctx, `SELECT id, display_name FROM users ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Member, error) {
		var m Member
		return m, r.Scan(&m.ID, &m.Name)
	})
}

func userLocale(ctx context.Context, tx pgx.Tx) (string, error) {
	var l string
	err := tx.QueryRow(ctx, `SELECT locale FROM users WHERE id = lh_user_id()`).Scan(&l)
	if l != "ru" {
		l = "en"
	}
	return l, err
}

const threadColumns = `id, owner_id, subject_kind, subject_id, visibility, resolved_at, COALESCE(resolved_by, '00000000-0000-0000-0000-000000000000'), created_at`

func scanThread(r pgx.Row) (Thread, error) {
	var t Thread
	var vis string
	err := r.Scan(&t.ID, &t.OwnerID, &t.SubjectKind, &t.SubjectID, &vis, &t.ResolvedAt, &t.ResolvedBy, &t.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return t, ErrNotFound
	}
	t.Visibility = scope.Visibility(vis)
	return t, err
}

func collectThreads(rows pgx.Rows, err error) ([]Thread, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Thread
	for rows.Next() {
		t, err := scanThread(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func subjectThreads(ctx context.Context, tx pgx.Tx, kind string, id uuid.UUID) ([]Thread, error) {
	return collectThreads(tx.Query(ctx, `SELECT `+threadColumns+` FROM comment_threads
		WHERE subject_kind = $1 AND subject_id = $2 ORDER BY visibility = 'household' DESC, created_at`, kind, id))
}

func getThread(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (Thread, error) {
	q := `SELECT ` + threadColumns + ` FROM comment_threads WHERE id = $1`
	if lock {
		q += ` FOR UPDATE`
	}
	return scanThread(tx.QueryRow(ctx, q, id))
}

// ensureThread returns the record's thread for the audience, creating it (concurrent posts meet on
// the unique key).
func ensureThread(ctx context.Context, tx pgx.Tx, sc scope.Scope, kind string, id uuid.UUID, vis scope.Visibility) (Thread, bool, error) {
	t, err := scanThread(tx.QueryRow(ctx, `INSERT INTO comment_threads (owner_id, household_id, visibility, subject_kind, subject_id)
		VALUES ($1, $2, $3, $4, $5) ON CONFLICT (household_id, subject_kind, subject_id, visibility) DO NOTHING
		RETURNING `+threadColumns, sc.UserID, sc.HouseholdID, string(vis), kind, id))
	if err == nil {
		return t, true, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return t, false, err
	}
	t, err = scanThread(tx.QueryRow(ctx, `SELECT `+threadColumns+` FROM comment_threads
		WHERE subject_kind = $1 AND subject_id = $2 AND visibility = $3`, kind, id, string(vis)))
	return t, false, err
}

func setResolved(ctx context.Context, tx pgx.Tx, id uuid.UUID, by uuid.UUID, at *time.Time) (bool, error) {
	var tag interface{ RowsAffected() int64 }
	var err error
	if at == nil {
		tag, err = tx.Exec(ctx, `UPDATE comment_threads SET resolved_at = NULL, resolved_by = NULL WHERE id = $1 AND resolved_at IS NOT NULL`, id)
	} else {
		tag, err = tx.Exec(ctx, `UPDATE comment_threads SET resolved_at = $2, resolved_by = $3 WHERE id = $1 AND resolved_at IS NULL`, id, *at, by)
	}
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

const commentColumns = `id, thread_id, owner_id, body, mentions, edited_at, created_at`

func scanComment(r pgx.Row) (Comment, error) {
	var c Comment
	err := r.Scan(&c.ID, &c.ThreadID, &c.AuthorID, &c.Body, &c.Mentions, &c.EditedAt, &c.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, ErrNotFound
	}
	return c, err
}

func threadComments(ctx context.Context, tx pgx.Tx, threads []uuid.UUID) (map[uuid.UUID][]Comment, error) {
	rows, err := tx.Query(ctx, `SELECT `+commentColumns+` FROM comments WHERE thread_id = ANY($1) ORDER BY created_at, id`, threads)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID][]Comment{}
	for rows.Next() {
		c, err := scanComment(rows)
		if err != nil {
			return nil, err
		}
		out[c.ThreadID] = append(out[c.ThreadID], c)
	}
	return out, rows.Err()
}

func insertComment(ctx context.Context, tx pgx.Tx, sc scope.Scope, thread uuid.UUID, body string, mentions []uuid.UUID, at time.Time) (Comment, error) {
	if mentions == nil {
		mentions = []uuid.UUID{}
	}
	// visibility, household and record are copied from the thread by the trigger.
	return scanComment(tx.QueryRow(ctx, `INSERT INTO comments (owner_id, household_id, visibility, thread_id, subject_kind, subject_id, body, mentions, created_at)
		VALUES ($1, $2, 'private', $3, '', '00000000-0000-0000-0000-000000000000', $4, $5, $6) RETURNING `+commentColumns,
		sc.UserID, sc.HouseholdID, thread, body, mentions, at))
}

func getComment(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Comment, error) {
	return scanComment(tx.QueryRow(ctx, `SELECT `+commentColumns+` FROM comments WHERE id = $1`, id))
}

func updateComment(ctx context.Context, tx pgx.Tx, id uuid.UUID, body string, mentions []uuid.UUID, at time.Time) (Comment, error) {
	if mentions == nil {
		mentions = []uuid.UUID{}
	}
	return scanComment(tx.QueryRow(ctx, `UPDATE comments SET body = $2, mentions = $3, edited_at = $4
		WHERE id = $1 AND owner_id = lh_user_id() RETURNING `+commentColumns, id, body, mentions, at))
}

func deleteComment(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
	tag, err := tx.Exec(ctx, `DELETE FROM comments WHERE id = $1 AND owner_id = lh_user_id()`, id)
	return tag.RowsAffected() == 1, err
}

const requestColumns = `id, thread_id, kind, owner_id, assignee_id, COALESCE(comment_id, '00000000-0000-0000-0000-000000000000'),
	status, closed_at, COALESCE(closed_by, '00000000-0000-0000-0000-000000000000'), created_at`

func scanRequest(r pgx.Row) (Request, error) {
	var q Request
	err := r.Scan(&q.ID, &q.ThreadID, &q.Kind, &q.AskerID, &q.AssigneeID, &q.CommentID, &q.Status, &q.ClosedAt, &q.ClosedBy, &q.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return q, ErrNotFound
	}
	return q, err
}

func collectRequests(rows pgx.Rows, err error) ([]Request, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Request
	for rows.Next() {
		q, err := scanRequest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

func threadRequests(ctx context.Context, tx pgx.Tx, threads []uuid.UUID) (map[uuid.UUID][]Request, error) {
	qs, err := collectRequests(tx.Query(ctx, `SELECT `+requestColumns+` FROM comment_requests
		WHERE thread_id = ANY($1) ORDER BY created_at, id`, threads))
	if err != nil {
		return nil, err
	}
	out := map[uuid.UUID][]Request{}
	for _, q := range qs {
		out[q.ThreadID] = append(out[q.ThreadID], q)
	}
	return out, nil
}

// openRequest returns the open request of the kind for the assignee on the thread, if any.
func openRequest(ctx context.Context, tx pgx.Tx, thread, assignee uuid.UUID, kind string) (Request, error) {
	return scanRequest(tx.QueryRow(ctx, `SELECT `+requestColumns+` FROM comment_requests
		WHERE thread_id = $1 AND assignee_id = $2 AND kind = $3 AND status = 'open'`, thread, assignee, kind))
}

func insertRequest(ctx context.Context, tx pgx.Tx, sc scope.Scope, thread uuid.UUID, kind string, assignee, comment uuid.UUID, at time.Time) (Request, error) {
	var c *uuid.UUID
	if comment != uuid.Nil {
		c = &comment
	}
	return scanRequest(tx.QueryRow(ctx, `INSERT INTO comment_requests (owner_id, household_id, thread_id, subject_kind, subject_id, kind,
		assignee_id, comment_id, created_at) VALUES ($1, $2, $3, '', '00000000-0000-0000-0000-000000000000', $4, $5, $6, $7)
		RETURNING `+requestColumns, sc.UserID, sc.HouseholdID, thread, kind, assignee, c, at))
}

func getRequest(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Request, error) {
	return scanRequest(tx.QueryRow(ctx, `SELECT `+requestColumns+` FROM comment_requests WHERE id = $1 FOR UPDATE`, id))
}

// closeRequests closes the thread's open requests matching the filter (assignee uuid.Nil: all) and
// returns them.
func closeRequests(ctx context.Context, tx pgx.Tx, thread, assignee uuid.UUID, kind, status string, by uuid.UUID, at time.Time) ([]Request, error) {
	return collectRequests(tx.Query(ctx, `UPDATE comment_requests SET status = $4, closed_at = $5, closed_by = $6
		WHERE thread_id = $1 AND status = 'open' AND ($2::uuid = '00000000-0000-0000-0000-000000000000' OR assignee_id = $2)
		  AND ($3 = '' OR kind = $3)
		RETURNING `+requestColumns, thread, assignee, kind, status, at, by))
}

func closeRequest(ctx context.Context, tx pgx.Tx, id uuid.UUID, status string, by uuid.UUID, at time.Time) (Request, error) {
	return scanRequest(tx.QueryRow(ctx, `UPDATE comment_requests SET status = $2, closed_at = $3, closed_by = $4
		WHERE id = $1 AND status = 'open' RETURNING `+requestColumns, id, status, at, by))
}

func threadReads(ctx context.Context, tx pgx.Tx, threads []uuid.UUID) (map[uuid.UUID]time.Time, error) {
	rows, err := tx.Query(ctx, `SELECT thread_id, read_at FROM comment_reads WHERE owner_id = lh_user_id() AND thread_id = ANY($1)`, threads)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID]time.Time{}
	for rows.Next() {
		var id uuid.UUID
		var at time.Time
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		out[id] = at
	}
	return out, rows.Err()
}

func markRead(ctx context.Context, tx pgx.Tx, sc scope.Scope, thread uuid.UUID, at time.Time) error {
	_, err := tx.Exec(ctx, `INSERT INTO comment_reads (owner_id, household_id, thread_id, read_at) VALUES ($1, $2, $3, $4)
		ON CONFLICT (owner_id, thread_id) DO UPDATE SET read_at = GREATEST(comment_reads.read_at, EXCLUDED.read_at)`,
		sc.UserID, sc.HouseholdID, thread, at)
	return err
}

// threadStat is one visible thread with its counters for the caller.
type threadStat struct {
	Thread    Thread
	Count     int
	Unread    int
	Mentioned bool
	LastAt    *time.Time
}

// threadStats lists visible threads that have comments or open requests, newest activity first.
func threadStats(ctx context.Context, tx pgx.Tx, limit int) ([]threadStat, error) {
	rows, err := tx.Query(ctx, `
		WITH me AS (SELECT lh_user_id() AS id),
		c AS (
			SELECT c.thread_id, count(*) AS n, max(c.created_at) AS last_at,
			       count(*) FILTER (WHERE c.owner_id <> me.id AND (r.read_at IS NULL OR c.created_at > r.read_at)) AS unread,
			       bool_or(me.id = ANY(c.mentions) AND (r.read_at IS NULL OR c.created_at > r.read_at)) AS mentioned
			FROM comments c CROSS JOIN me
			LEFT JOIN comment_reads r ON r.thread_id = c.thread_id AND r.owner_id = me.id
			GROUP BY c.thread_id),
		q AS (SELECT thread_id, max(created_at) AS last_at FROM comment_requests WHERE status = 'open' GROUP BY thread_id)
		SELECT t.id, t.owner_id, t.subject_kind, t.subject_id, t.visibility, t.resolved_at,
		       COALESCE(t.resolved_by, '00000000-0000-0000-0000-000000000000'), t.created_at, COALESCE(c.n, 0), COALESCE(c.unread, 0), COALESCE(c.mentioned, false),
		       GREATEST(c.last_at, q.last_at)
		FROM comment_threads t LEFT JOIN c ON c.thread_id = t.id LEFT JOIN q ON q.thread_id = t.id
		WHERE c.thread_id IS NOT NULL OR q.thread_id IS NOT NULL
		ORDER BY COALESCE(c.unread, 0) > 0 DESC, GREATEST(c.last_at, q.last_at) DESC NULLS LAST, t.id
		LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []threadStat
	for rows.Next() {
		var s threadStat
		var vis string
		t := &s.Thread
		if err := rows.Scan(&t.ID, &t.OwnerID, &t.SubjectKind, &t.SubjectID, &vis, &t.ResolvedAt, &t.ResolvedBy, &t.CreatedAt,
			&s.Count, &s.Unread, &s.Mentioned, &s.LastAt); err != nil {
			return nil, err
		}
		t.Visibility = scope.Visibility(vis)
		out = append(out, s)
	}
	return out, rows.Err()
}

// summary counts, for the caller, the visible threads with unread comments or an open request for
// them, unread comments, open requests for them and threads with an unread mention.
func summary(ctx context.Context, tx pgx.Tx) (Summary, error) {
	var s Summary
	err := tx.QueryRow(ctx, `
		WITH me AS (SELECT lh_user_id() AS id),
		u AS (
			SELECT c.thread_id, count(*) AS n, bool_or(me.id = ANY(c.mentions)) AS mentioned
			FROM comments c CROSS JOIN me
			LEFT JOIN comment_reads r ON r.thread_id = c.thread_id AND r.owner_id = me.id
			WHERE c.owner_id <> me.id AND (r.read_at IS NULL OR c.created_at > r.read_at)
			GROUP BY c.thread_id),
		f AS (SELECT DISTINCT q.thread_id FROM comment_requests q, me WHERE q.status = 'open' AND q.assignee_id = me.id)
		SELECT (SELECT count(*) FROM (SELECT thread_id FROM u UNION SELECT thread_id FROM f) x),
		       COALESCE((SELECT sum(n) FROM u), 0),
		       (SELECT count(*) FROM comment_requests q, me WHERE q.status = 'open' AND q.assignee_id = me.id),
		       (SELECT count(*) FROM u WHERE mentioned)`).Scan(&s.Threads, &s.Unread, &s.ForMe, &s.Mentioned)
	return s, err
}

// staleRequests are the caller's visible open requests on records that are private now: only the
// owner of a private record still sees it, so the spouse asked can no longer answer.
func staleRequests(ctx context.Context, tx pgx.Tx) ([]Request, error) {
	return collectRequests(tx.Query(ctx, `SELECT `+requestColumns+` FROM comment_requests
		WHERE status = 'open' AND lh_comment_subject_vis(subject_kind, subject_id) = 'private'
		ORDER BY created_at LIMIT $1`, sweepBatch))
}

// trackTodo notes the to-do made for the caller about a request (comment_todos, private).
func trackTodo(ctx context.Context, tx pgx.Tx, sc scope.Scope, request uuid.UUID) error {
	_, err := tx.Exec(ctx, `INSERT INTO comment_todos (owner_id, household_id, request_id) VALUES ($1, $2, $3)
		ON CONFLICT (owner_id, request_id) DO NOTHING`, sc.UserID, sc.HouseholdID, request)
	return err
}

func untrackTodos(ctx context.Context, tx pgx.Tx, requests []uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM comment_todos WHERE owner_id = lh_user_id() AND request_id = ANY($1)`, requests)
	return err
}

// orphanTodos are the caller's to-dos whose request is no longer open in their sight: deleted with
// its record (the thread's foreign key cascades), or on a record now private to the other member.
func orphanTodos(ctx context.Context, tx pgx.Tx) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT d.request_id FROM comment_todos d
		WHERE d.owner_id = lh_user_id()
		  AND NOT EXISTS (SELECT 1 FROM comment_requests q WHERE q.id = d.request_id AND q.status = 'open')
		ORDER BY d.created_at LIMIT $1`, sweepBatch)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}
