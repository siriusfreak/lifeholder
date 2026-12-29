package tasks

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Category is what a deadline is about, derived from a task's source kind.
type Category string

const (
	CatDocument     Category = "document"
	CatTax          Category = "tax"
	CatSubscription Category = "subscription"
	CatInvoice      Category = "invoice"
	CatOther        Category = "other"
)

// CategoryOf maps a task's source kind (the subject kinds of the modules that create to-dos).
func CategoryOf(sourceKind string) Category {
	switch sourceKind {
	case "document":
		return CatDocument
	case "tax_year", "tax_finding":
		return CatTax
	case "subscription", "subscription_signal":
		return CatSubscription
	case "mail_extraction":
		return CatInvoice
	}
	return CatOther
}

// Upcoming is a deadline another module knows that is not (yet) a task: a subscription's
// Kündigung date before its reminder window, a tax year's deadlines before their announcement, an
// open mail invoice's due day (no «pay by» to-do yet, or a direct debit).
type Upcoming struct {
	Category   Category
	Kind       string // cancel_by, filing, voluntary, lst_ermaessigung, pay_by, debit_on, ...
	Label      string // subscription name, invoice merchant; empty for tax (the UI names the kind and year)
	Due        time.Time
	Year       int // tax year, 0 otherwise
	SourceKind string
	SourceID   uuid.UUID // uuid.Nil when there is no record (a tax year never opened)
	OwnerID    uuid.UUID
	Visibility scope.Visibility
}

// UpcomingSource lists upcoming deadlines visible in s with due in [from, to] (adapters in
// server over the subscriptions, tax and finance modules).
type UpcomingSource interface {
	Upcoming(ctx context.Context, s scope.Scope, from, to time.Time) ([]Upcoming, error)
}

// DeadlineItem is one row of the deadlines list: a task, or an upcoming deadline (Task nil).
type DeadlineItem struct {
	Key      string
	Category Category
	Kind     string
	Label    string
	Due      *time.Time
	Year     int
	Task     *Task
	Upcoming *Upcoming
}

// Default and maximum horizon of the deadlines list.
const (
	DefaultHorizonDays = 120
	MaxHorizonDays     = 400
)

// maxDeadlineTasks bounds the open tasks the list reads (a household has dozens).
const maxDeadlineTasks = 500

// Deadlines merges the open tasks that are deadlines (a due date, an escalation or a source
// module) with the upcoming deadlines of the sources up to horizonDays ahead. Snoozed tasks are
// included (the caller marks them). An upcoming deadline a task already covers (same category
// and due day, and the same record when the task names one) is dropped. A failing source is
// skipped (its deadlines still reach the list as tasks once announced).
func (s *Service) Deadlines(ctx context.Context, sc scope.Scope, horizonDays int) ([]DeadlineItem, time.Time, error) {
	return s.deadlines(ctx, sc, horizonDays, false)
}

// HouseholdDeadlines is the household-visible part of Deadlines, as a shared calendar shows it:
// household tasks and household upcoming deadlines, where only a household task covers an
// upcoming deadline (a member's private to-do for a shared tax deadline does not hide it).
func (s *Service) HouseholdDeadlines(ctx context.Context, sc scope.Scope, horizonDays int) ([]DeadlineItem, time.Time, error) {
	return s.deadlines(ctx, sc, horizonDays, true)
}

func (s *Service) deadlines(ctx context.Context, sc scope.Scope, horizonDays int, householdOnly bool) ([]DeadlineItem, time.Time, error) {
	if horizonDays == 0 {
		horizonDays = DefaultHorizonDays
	}
	if horizonDays < 1 || horizonDays > MaxHorizonDays {
		return nil, time.Time{}, fmt.Errorf("%w: horizon must be 1..%d days", ErrInvalid, MaxHorizonDays)
	}
	today := dateOnly(s.clock.Now())
	until := today.AddDate(0, 0, horizonDays)
	var open, closed []Task
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if open, err = listTasks(ctx, tx, ListFilter{Scope: ListAll, Open: true, Snoozed: true, Limit: maxDeadlineTasks}, today); err != nil {
			return err
		}
		closed, err = closedDue(ctx, tx, today, until)
		return err
	})
	if err != nil {
		return nil, today, err
	}
	if householdOnly {
		notShared := func(t Task) bool { return t.Visibility != scope.Household }
		open, closed = slices.DeleteFunc(open, notShared), slices.DeleteFunc(closed, notShared)
	}
	var out []DeadlineItem
	for _, t := range open {
		cat := CategoryOf(t.SourceKind)
		if t.Due == nil && t.Priority != PriorityHigh && cat == CatOther {
			continue
		}
		if t.Due != nil && t.Due.After(until) {
			continue
		}
		task := t
		out = append(out, DeadlineItem{Key: "task:" + t.ID.String(), Category: cat, Kind: "task", Label: t.Title, Due: t.Due, Task: &task})
	}
	for _, src := range s.upcoming {
		ups, err := src.Upcoming(ctx, sc, today, until)
		if err != nil {
			s.logger.WarnContext(ctx, "tasks: upcoming deadlines unavailable", "err", err)
			continue
		}
		for _, u := range ups {
			if u.Due.Before(today) || u.Due.After(until) || covered(open, u) || covered(closed, u) ||
				(householdOnly && u.Visibility != scope.Household) {
				continue
			}
			up, due := u, u.Due
			out = append(out, DeadlineItem{Key: upcomingKey(u), Category: u.Category, Kind: u.Kind, Label: u.Label,
				Due: &due, Year: u.Year, Upcoming: &up})
		}
	}
	slices.SortStableFunc(out, func(a, b DeadlineItem) int {
		switch {
		case a.Due == nil && b.Due == nil:
			return 0
		case a.Due == nil:
			return 1
		case b.Due == nil:
			return -1
		}
		return a.Due.Compare(*b.Due)
	})
	return out, today, nil
}

func upcomingKey(u Upcoming) string {
	ref := u.SourceID.String()
	if u.SourceID == uuid.Nil {
		ref = fmt.Sprint(u.Year)
	}
	return fmt.Sprintf("%s:%s:%s:%s", u.Category, u.Kind, ref, u.Due.Format(time.DateOnly))
}

// closedDue are the done or dismissed tasks visible in the scope due in [from, to] that a module
// made: a deadline its to-do was closed for stays off the list (done: handled; dismissed: not wanted).
func closedDue(ctx context.Context, tx pgx.Tx, from, to time.Time) ([]Task, error) {
	rows, err := tx.Query(ctx, `SELECT `+taskColumns+` FROM tasks
		WHERE status <> 'open' AND source_kind IS NOT NULL AND due_on BETWEEN $1 AND $2
		ORDER BY due_on LIMIT $3`, from, to, maxDeadlineTasks)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Task, error) { return scanTask(r) })
}

// covered reports whether one of tasks (open or closed) already stands for u.
func covered(tasks []Task, u Upcoming) bool {
	return slices.ContainsFunc(tasks, func(t Task) bool {
		if t.Due == nil || !t.Due.Equal(dateOnly(u.Due)) || CategoryOf(t.SourceKind) != u.Category {
			return false
		}
		return u.Category == CatTax || u.SourceID == uuid.Nil || t.SourceID == u.SourceID
	})
}
