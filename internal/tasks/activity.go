package tasks

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// MemberActivity is one household member's share of a month's household tasks.
type MemberActivity struct {
	UserID uuid.UUID
	Name   string
	Done   int
	// Assigned counts the household tasks due that month that were assigned to the member.
	Assigned int
}

// DoneItem is one household task ticked off in the month.
type DoneItem struct {
	TaskID      uuid.UUID
	Title       string
	CompletedAt time.Time
	// By is who ticked it off (the owner for tasks done before this was recorded).
	By        uuid.UUID
	Recurring bool
}

// MonthActivity is «who did what» for one month: household tasks only, never a private one.
type MonthActivity struct {
	Month   time.Time // first day of the month
	Members []MemberActivity
	Items   []DoneItem
}

// maxActivityItems bounds a month's list.
const maxActivityItems = 500

// Activity returns «who did what» in month (any day of it, in the household's zone).
func (s *Service) Activity(ctx context.Context, sc scope.Scope, month time.Time) (MonthActivity, error) {
	if month.IsZero() {
		month = s.clock.Now().In(s.loc)
	}
	y, m, _ := month.Date()
	if y < 2000 || y > 2100 {
		return MonthActivity{}, fmt.Errorf("%w: month", ErrInvalid)
	}
	from := time.Date(y, m, 1, 0, 0, 0, 0, s.loc)
	to := from.AddDate(0, 1, 0)
	out := MonthActivity{Month: time.Date(y, m, 1, 0, 0, 0, 0, time.UTC)}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, display_name FROM users ORDER BY created_at, id`)
		if err != nil {
			return err
		}
		out.Members, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (MemberActivity, error) {
			var a MemberActivity
			return a, r.Scan(&a.UserID, &a.Name)
		})
		if err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT id, title, completed_at, COALESCE(completed_by, owner_id), recurrence IS NOT NULL
			FROM tasks WHERE visibility = 'household' AND status = 'done' AND completed_at >= $1 AND completed_at < $2
			ORDER BY completed_at DESC, id LIMIT $3`, from, to, maxActivityItems)
		if err != nil {
			return err
		}
		out.Items, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (DoneItem, error) {
			var d DoneItem
			return d, r.Scan(&d.TaskID, &d.Title, &d.CompletedAt, &d.By, &d.Recurring)
		})
		if err != nil {
			return err
		}
		assigned := map[uuid.UUID]int{}
		rows, err = tx.Query(ctx, `SELECT assignee_id, count(*) FROM tasks
			WHERE visibility = 'household' AND assignee_id IS NOT NULL AND status <> 'dismissed'
			  AND due_on >= $1::date AND due_on < $2::date GROUP BY assignee_id`, out.Month, out.Month.AddDate(0, 1, 0))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id uuid.UUID
			var n int
			if err := rows.Scan(&id, &n); err != nil {
				return err
			}
			assigned[id] = n
		}
		if err := rows.Err(); err != nil {
			return err
		}
		done := map[uuid.UUID]int{}
		for _, it := range out.Items {
			done[it.By]++
		}
		for i := range out.Members {
			out.Members[i].Done, out.Members[i].Assigned = done[out.Members[i].UserID], assigned[out.Members[i].UserID]
		}
		return nil
	})
	return out, err
}
