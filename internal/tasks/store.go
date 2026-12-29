package tasks

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SQL over a scoped transaction; RLS decides visibility, owner predicates appear only where the
// intent is "mine".

const taskColumns = `id, owner_id, household_id, visibility, title, notes, due_on, status, completed_at,
	COALESCE(source_kind, ''), source_id, origin, snoozed_until, priority, escalated_at, COALESCE(recurrence, ''),
	series_id, recur_anchor, edited_at, COALESCE(dedupe_key, ''), created_at, updated_at,
	COALESCE(recur_every, 0), COALESCE(recur_unit, ''), recur_from, assignee_id, rotation, completed_by, rotation_members`

func scanTask(row pgx.Row) (Task, error) {
	var t Task
	var vis, status, origin, priority, recurrence, unit, from, rotation string
	var source, series, assignee, completedBy *uuid.UUID
	var every int16
	err := row.Scan(&t.ID, &t.OwnerID, &t.HouseholdID, &vis, &t.Title, &t.Notes, &t.Due, &status, &t.CompletedAt,
		&t.SourceKind, &source, &origin, &t.SnoozedUntil, &priority, &t.EscalatedAt, &recurrence, &series,
		&t.RecurAnchor, &t.EditedAt, &t.DedupeKey, &t.CreatedAt, &t.UpdatedAt,
		&every, &unit, &from, &assignee, &rotation, &completedBy, &t.RotationMembers)
	if errors.Is(err, pgx.ErrNoRows) {
		return Task{}, ErrNotFound
	}
	if err != nil {
		return Task{}, err
	}
	t.Visibility, t.Status, t.Origin = scope.Visibility(vis), Status(status), Origin(origin)
	t.Priority, t.Recurrence = Priority(priority), Recurrence(recurrence)
	if source != nil {
		t.SourceID = *source
	}
	if series != nil {
		t.SeriesID = *series
	}
	t.RecurEvery, t.RecurUnit, t.RecurFrom, t.Rotation = int(every), Unit(unit), RecurFrom(from), Rotation(rotation)
	if assignee != nil {
		t.AssigneeID = *assignee
	}
	if completedBy != nil {
		t.CompletedBy = *completedBy
	}
	// The turn order means something only for a round robin: the previous release switches a
	// rotation off without knowing the column.
	if t.Rotation != RotationRoundRobin {
		t.RotationMembers = nil
	}
	return t, nil
}

// uuids is ids as a query argument: NULL for nil.
func uuids(ids []uuid.UUID) any {
	if ids == nil {
		return nil
	}
	return ids
}

func getTask(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Task, error) {
	return scanTask(tx.QueryRow(ctx, `SELECT `+taskColumns+` FROM tasks WHERE id = $1`, id))
}

func nullable[T comparable](v T) any {
	var zero T
	if v == zero {
		return nil
	}
	return v
}

// insertOutcome says whether insertTask made a row.
type insertOutcome int

const (
	inserted         insertOutcome = iota
	sameProposal                   // this proposal created it on an earlier attempt
	existingByDedupe               // another call created it under the same dedupe key
	tombstoned                     // the owner deleted the task made under this dedupe key
)

// insertTask creates n for s unless a task with the same proposal or dedupe key exists; then it
// returns that one.
func insertTask(ctx context.Context, tx pgx.Tx, s scope.Scope, n NewTask, now time.Time) (Task, insertOutcome, error) {
	if n.ProposalID != uuid.Nil {
		t, err := scanTask(tx.QueryRow(ctx, `SELECT `+taskColumns+` FROM tasks WHERE proposal_id = $1`, n.ProposalID))
		if err == nil {
			return t, sameProposal, nil
		}
		if !errors.Is(err, ErrNotFound) {
			return Task{}, 0, err
		}
	}
	if n.DedupeKey != "" {
		var gone bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM task_tombstones WHERE owner_id = $1 AND dedupe_key = $2)`,
			s.UserID, n.DedupeKey).Scan(&gone); err != nil {
			return Task{}, 0, err
		}
		if gone {
			return Task{}, tombstoned, nil
		}
	}
	if n.Priority == "" {
		n.Priority = PriorityNormal
	}
	if n.RecurFrom == "" {
		n.RecurFrom = FromDue
	}
	if n.Rotation == "" {
		n.Rotation = RotationNone
	}
	id := uuid.New()
	series := n.SeriesID
	if n.Recurrence != RecurNone && series == uuid.Nil {
		series = id
	}
	var anchor *time.Time
	if n.Recurrence != RecurNone {
		anchor = n.Due
		if n.RecurAnchor != nil {
			anchor = n.RecurAnchor
		}
	}
	var escalated *time.Time
	if n.Priority == PriorityHigh {
		escalated = &now
	}
	t, err := scanTask(tx.QueryRow(ctx, `INSERT INTO tasks
		(id, owner_id, household_id, visibility, title, notes, due_on, source_kind, source_id, origin, proposal_id, dedupe_key,
		 priority, escalated_at, recurrence, series_id, recur_anchor, recur_every, recur_unit, recur_from, assignee_id,
		 rotation, snoozed_until, rotation_members)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, $24)
		ON CONFLICT (owner_id, dedupe_key) DO NOTHING
		RETURNING `+taskColumns,
		id, s.UserID, s.HouseholdID, string(n.Visibility), n.Title, n.Notes, n.Due, nullable(n.SourceKind),
		nullable(n.SourceID), string(n.Origin), nullable(n.ProposalID), nullable(n.DedupeKey),
		string(n.Priority), escalated, nullable(string(n.Recurrence)), nullable(series), anchor,
		nullable(n.RecurEvery), nullable(string(n.RecurUnit)), string(n.RecurFrom), nullable(n.AssigneeID),
		string(n.Rotation), n.SnoozedUntil, uuids(rotationMembersOf(n.Rotation, n.RotationMembers))))
	if !errors.Is(err, ErrNotFound) {
		return t, inserted, err
	}
	t, err = scanTask(tx.QueryRow(ctx, `SELECT `+taskColumns+` FROM tasks WHERE owner_id = $1 AND dedupe_key = $2`,
		s.UserID, n.DedupeKey))
	return t, existingByDedupe, err
}

func listTasks(ctx context.Context, tx pgx.Tx, f ListFilter, today time.Time) ([]Task, error) {
	order := `ORDER BY (priority = 'high') DESC, due_on ASC NULLS LAST, created_at DESC, id`
	if !f.Open {
		order = `ORDER BY completed_at DESC, id`
	}
	rows, err := tx.Query(ctx, `SELECT `+taskColumns+` FROM tasks
		WHERE ($1 = 'all' OR ($1 = 'mine' AND owner_id = lh_user_id()) OR ($1 = 'household' AND visibility = 'household'))
		  AND (status = 'open') = $2
		  AND ($4 OR NOT $2 OR snoozed_until IS NULL OR snoozed_until <= $5)
		`+order+` LIMIT $3`, string(f.Scope), f.Open, f.Limit, f.Snoozed, today)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// updateTask applies p. completed_at follows the status, escalated_at the priority; the guard
// trigger rejects a visibility change by the non-owner (mapped to ErrForbidden). A person's
// change of title, due day, visibility or priority (p.byPerson) stamps edited_at; a new due day
// or a recurrence switched on moves the recurrence anchor to the due day. completed_by follows
// the status (p.actor: who ticked it off or dismissed it; NULL when a module closed it); a task going private loses its assignee and rotation.
// A rotation's turn order goes with it: set by p.RotationMembers, cleared with the rotation, by
// p.ClearRotationMembers, and when a rotation is switched on without one (every adult again).
func updateTask(ctx context.Context, tx pgx.Tx, id uuid.UUID, p Patch, now time.Time) (Task, error) {
	var status, vis, prio, recur, unit, from, rotation *string
	var every *int16
	if p.RecurEvery != nil && *p.RecurEvery > 0 {
		e := int16(*p.RecurEvery)
		every = &e
	}
	if p.RecurUnit != nil && *p.RecurUnit != "" {
		u := string(*p.RecurUnit)
		unit = &u
	}
	if p.RecurFrom != nil {
		f := string(*p.RecurFrom)
		from = &f
	}
	if p.Rotation != nil {
		r := string(*p.Rotation)
		rotation = &r
	}
	if p.Status != nil {
		s := string(*p.Status)
		status = &s
	}
	if p.Visibility != nil {
		v := string(*p.Visibility)
		vis = &v
	}
	if p.Priority != nil {
		v := string(*p.Priority)
		prio = &v
	}
	if p.Recurrence != nil {
		v := string(*p.Recurrence)
		recur = &v
	}
	t, err := scanTask(tx.QueryRow(ctx, `UPDATE tasks SET
			title = COALESCE(btrim($2), title),
			notes = COALESCE($3, notes),
			due_on = CASE WHEN $4 THEN NULL ELSE COALESCE($5, due_on) END,
			completed_at = CASE WHEN $6::text IS NULL OR $6 = status THEN completed_at
			                    WHEN $6 = 'open' THEN NULL ELSE $8 END,
			status = COALESCE($6, status),
			visibility = COALESCE($7, visibility),
			snoozed_until = CASE WHEN $9 THEN NULL ELSE COALESCE($10, snoozed_until) END,
			escalated_at = CASE WHEN $11::text IS NULL OR $11 = priority THEN escalated_at
			                    WHEN $11 = 'high' THEN $8 ELSE NULL END,
			priority = COALESCE($11, priority),
			recurrence = CASE WHEN $12::text IS NULL THEN recurrence ELSE NULLIF($12, '') END,
			series_id = CASE WHEN $12::text IS NULL THEN series_id WHEN $12 = '' THEN NULL ELSE COALESCE(series_id, id) END,
			recur_anchor = CASE WHEN $12 = '' OR $4 THEN NULL
			                    WHEN $5::date IS NOT NULL THEN $5
			                    WHEN $12::text IS NOT NULL AND recurrence IS NULL THEN due_on
			                    ELSE recur_anchor END,
			edited_at = CASE WHEN $13 THEN $8 ELSE edited_at END,
			recur_every = CASE WHEN $12::text IS NULL THEN recur_every WHEN $12 = 'custom' THEN $14::smallint ELSE NULL END,
			recur_unit = CASE WHEN $12::text IS NULL THEN recur_unit WHEN $12 = 'custom' THEN $15::text ELSE NULL END,
			recur_from = COALESCE($16, recur_from),
			completed_by = CASE WHEN $6::text IS NULL OR $6 = status THEN completed_by
			                    WHEN $6 IN ('done', 'dismissed') THEN $20::uuid ELSE NULL END,
			assignee_id = CASE WHEN COALESCE($7, visibility) = 'private' OR $18 THEN NULL
			                   ELSE COALESCE($17::uuid, assignee_id) END,
			rotation = CASE WHEN COALESCE($7, visibility) = 'private' OR $18 OR COALESCE($17::uuid, assignee_id) IS NULL THEN 'none'
			                ELSE COALESCE($19, rotation) END,
			rotation_members = CASE WHEN COALESCE($7, visibility) = 'private' OR $18 OR COALESCE($17::uuid, assignee_id) IS NULL
			                             OR COALESCE($19, rotation) = 'none' OR $22 THEN NULL
			                        WHEN $21::uuid[] IS NOT NULL THEN $21::uuid[]
			                        WHEN rotation = 'none' THEN NULL
			                        ELSE rotation_members END
		WHERE id = $1 RETURNING `+taskColumns,
		id, p.Title, p.Notes, p.ClearDue, p.Due, status, vis, now, p.ClearSnooze, p.SnoozedUntil, prio, recur, p.edited(),
		every, unit, from, p.assignee, p.clearAssignee, rotation, nullable(p.actor), uuids(p.RotationMembers),
		p.ClearRotationMembers))
	return t, mapPGError(err)
}

func deleteTask(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Task, error) {
	return scanTask(tx.QueryRow(ctx, `DELETE FROM tasks WHERE id = $1 RETURNING `+taskColumns, id))
}

// tombstone remembers that the owner deleted the task made under key (no-op for "").
func tombstone(ctx context.Context, tx pgx.Tx, s scope.Scope, key string) error {
	if key == "" {
		return nil
	}
	_, err := tx.Exec(ctx, `INSERT INTO task_tombstones (owner_id, household_id, dedupe_key) VALUES ($1, $2, $3)
		ON CONFLICT (owner_id, dedupe_key) DO NOTHING`, s.UserID, s.HouseholdID, key)
	return err
}

func mapPGError(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "42501" {
		return ErrForbidden
	}
	return err
}
