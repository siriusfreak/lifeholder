package notify

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// unfinished are the job states a new request collapses with (River needs at least these four
// plus the ones a custom set adds).
var unfinished = []rivertype.JobState{rivertype.JobStateAvailable, rivertype.JobStatePending,
	rivertype.JobStateRunning, rivertype.JobStateRetryable, rivertype.JobStateScheduled}

// SendArgs sends one delivery in its recipient's scope (ids only, §9.2).
type SendArgs struct {
	jobs.ScopedArgs
	DeliveryID uuid.UUID `json:"delivery_id"`
}

// Kind implements river.JobArgs.
func (SendArgs) Kind() string { return "notify.send" }

// sendAttempts: about an hour and a half of River's backoff for an unreachable push server.
const sendAttempts = 6

// InsertOpts implements river.JobArgsWithInsertOpts.
func (SendArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: sendAttempts,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

// SendWorker runs SendArgs.
type SendWorker struct {
	river.WorkerDefaults[SendArgs]
	svc *Service
}

// Timeout implements river.Worker.
func (w *SendWorker) Timeout(*river.Job[SendArgs]) time.Duration { return time.Minute }

// Work implements river.Worker.
func (w *SendWorker) Work(ctx context.Context, job *river.Job[SendArgs]) error {
	sc, err := scope.Require(ctx)
	if err != nil {
		return jobs.Safe("job has no scope", err)
	}
	err = w.svc.Send(ctx, sc, job.Args.DeliveryID, job.Attempt >= job.MaxAttempts)
	if q, ok := errors.AsType[*QuietError](err); ok {
		return river.JobSnooze(max(q.Until.Sub(w.svc.clock.Now()), time.Second))
	}
	return err
}

// RouteArgs plans an allowlisted event's push for one member, in their scope.
type RouteArgs struct {
	jobs.ScopedArgs
	EventID uuid.UUID `json:"event_id"`
}

// Kind implements river.JobArgs.
func (RouteArgs) Kind() string { return "notify.route" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (RouteArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 5,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

// RouteWorker runs RouteArgs.
type RouteWorker struct {
	river.WorkerDefaults[RouteArgs]
	svc *Service
}

// Timeout implements river.Worker.
func (w *RouteWorker) Timeout(*river.Job[RouteArgs]) time.Duration { return time.Minute }

// Work implements river.Worker.
func (w *RouteWorker) Work(ctx context.Context, job *river.Job[RouteArgs]) error {
	sc, err := scope.Require(ctx)
	if err != nil {
		return jobs.Safe("job has no scope", err)
	}
	if _, err := w.svc.Route(ctx, sc, job.Args.EventID); err != nil {
		return jobs.Safe("notify: routing an event failed", err)
	}
	return nil
}

// DueArgs plans one member's due reminders.
type DueArgs struct{ jobs.ScopedArgs }

// Kind implements river.JobArgs.
func (DueArgs) Kind() string { return "notify.due" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (DueArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

// DueWorker runs DueArgs.
type DueWorker struct {
	river.WorkerDefaults[DueArgs]
	svc    *Service
	logger *slog.Logger
}

// Timeout implements river.Worker.
func (w *DueWorker) Timeout(*river.Job[DueArgs]) time.Duration { return 2 * time.Minute }

// Work implements river.Worker.
func (w *DueWorker) Work(ctx context.Context, job *river.Job[DueArgs]) error {
	n, err := w.svc.PlanDue(ctx, job.Args.Scope())
	if err != nil {
		return jobs.Safe("notify: planning due reminders failed", err)
	}
	// What became of the to-dos recent pushes announced (bounded; feeds the mute suggestions).
	// A failure here must not repeat the reminders above, so it is only logged.
	if _, err := w.svc.ResolveOutcomes(ctx, job.Args.Scope()); err != nil {
		w.logger.WarnContext(ctx, "notify: reading push outcomes failed", "error_class", "outcomes")
	}
	if n > 0 {
		w.logger.InfoContext(ctx, "notify: due reminders planned", "deliveries", n)
	}
	return nil
}

// DigestArgs plans one member's weekly digest.
type DigestArgs struct{ jobs.ScopedArgs }

// Kind implements river.JobArgs.
func (DigestArgs) Kind() string { return "notify.digest" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (DigestArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

// DigestWorker runs DigestArgs.
type DigestWorker struct {
	river.WorkerDefaults[DigestArgs]
	svc *Service
}

// Timeout implements river.Worker.
func (w *DigestWorker) Timeout(*river.Job[DigestArgs]) time.Duration { return time.Minute }

// Work implements river.Worker.
func (w *DigestWorker) Work(ctx context.Context, job *river.Job[DigestArgs]) error {
	if _, err := w.svc.PlanDigest(ctx, job.Args.Scope()); err != nil {
		return jobs.Safe("notify: planning the digest failed", err)
	}
	return nil
}

// fanOutMembers lists each member with an enabled channel once (ids only; enabled is the one
// non-id column the system role may read).
const fanOutMembers = `SELECT DISTINCT ON (owner_id) id, owner_id, household_id FROM notify_channels
	WHERE enabled ORDER BY owner_id, id`

// PeriodicArgs fans out the hourly due scan or the Monday digest.
type PeriodicArgs struct {
	Digest bool `json:"digest,omitempty"`
}

// Kind implements river.JobArgs.
func (PeriodicArgs) Kind() string { return "notify.periodic" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (PeriodicArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 1,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: 30 * time.Minute}}
}

// PeriodicWorker fans out.
type PeriodicWorker struct {
	river.WorkerDefaults[PeriodicArgs]
	db  ModuleDB
	ins jobs.ManyInserter
	svc *Service
}

// Work implements river.Worker.
func (w *PeriodicWorker) Work(ctx context.Context, job *river.Job[PeriodicArgs]) error {
	reason := "notify: hourly due reminders per member with a channel"
	if job.Args.Digest {
		if !w.svc.digestDay() {
			return nil // the digest runs on start too: outside Monday morning it waits
		}
		reason = "notify: weekly digest per member with a channel"
	}
	_, err := jobs.FanOut(ctx, w.db, w.ins, reason, fanOutMembers, func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
		if job.Args.Digest {
			return DigestArgs{ScopedArgs: jobs.Scoped(t.Scope)}, nil
		}
		return DueArgs{ScopedArgs: jobs.Scoped(t.Scope)}, nil
	})
	return err
}

// hourly fires at the top of every hour.
type hourly struct{}

// Next implements river.PeriodicSchedule.
func (hourly) Next(t time.Time) time.Time { return t.Truncate(time.Hour).Add(time.Hour) }

// weeklyAt fires on a weekday at a local time.
type weeklyAt struct {
	loc        *time.Location
	weekday    time.Weekday
	hour, mins int
}

// Next implements river.PeriodicSchedule.
func (w weeklyAt) Next(t time.Time) time.Time {
	local := t.In(w.loc)
	for i := 0; i <= 7; i++ {
		d := local.AddDate(0, 0, i)
		c := time.Date(d.Year(), d.Month(), d.Day(), w.hour, w.mins, 0, 0, w.loc)
		if c.Weekday() == w.weekday && c.After(t) {
			return c
		}
	}
	return local.AddDate(0, 0, 7) // unreachable
}

func periodicJobs(loc *time.Location) []*river.PeriodicJob {
	return []*river.PeriodicJob{
		river.NewPeriodicJob(hourly{}, func() (river.JobArgs, *river.InsertOpts) { return PeriodicArgs{}, nil },
			&river.PeriodicJobOpts{RunOnStart: true}),
		// RunOnStart catches up a Monday digest a restart around 07:00 missed (the week's dedupe
		// key keeps it to one); PeriodicWorker drops it on every other day.
		river.NewPeriodicJob(weeklyAt{loc: loc, weekday: time.Monday, hour: digestHour}, func() (river.JobArgs, *river.InsertOpts) {
			return PeriodicArgs{Digest: true}, nil
		}, &river.PeriodicJobOpts{RunOnStart: true}),
	}
}

// householdMembers lists a household's members (ids only).
const householdMembers = `SELECT id, id, household_id FROM users WHERE household_id = $1`

// EventHandler fans an allowlisted event out to the members who may see it: the owner of a
// private event, every member of a shared one. Each member's RouteWorker then reads the event and
// its subject in their own scope; nothing about the event is copied here.
type EventHandler struct {
	db  ModuleDB
	ins JobClient
}

var _ events.Handler = (*EventHandler)(nil)

// Name implements events.Handler.
func (h *EventHandler) Name() string { return "notify" }

// HandleEvent implements events.Handler.
func (h *EventHandler) HandleEvent(ctx context.Context, e events.Event) error {
	if _, ok := Allowlist[e.Kind]; !ok {
		return nil
	}
	if e.Visibility != scope.Household {
		s := scope.Scope{UserID: e.OwnerID, HouseholdID: e.HouseholdID}
		return h.db.InScope(ctx, s, func(tx pgx.Tx) error {
			_, err := h.ins.InsertTx(ctx, tx, RouteArgs{ScopedArgs: jobs.Scoped(s), EventID: e.ID}, nil)
			return err
		})
	}
	return h.db.AsSystem(ctx, "notify: route a shared event to each member", func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, householdMembers, e.HouseholdID)
		if err != nil {
			return err
		}
		targets, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (jobs.Target, error) {
			var t jobs.Target
			err := r.Scan(&t.ID, &t.Scope.UserID, &t.Scope.HouseholdID)
			return t, err
		})
		if err != nil {
			return err
		}
		for _, t := range targets {
			if _, err := h.ins.InsertTx(ctx, tx, RouteArgs{ScopedArgs: jobs.Scoped(t.Scope), EventID: e.ID}, nil); err != nil {
				return err
			}
		}
		return nil
	})
}
