package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Schedule limits and defaults (AGENT-FIRST §4).
const (
	MaxSchedules       = 20
	DefaultTokenBudget = 40000
	DefaultRunSteps    = 25
	DefaultRunPlans    = 20
	maxPromptRunes     = 2000
	maxScheduleName    = 80
	// RunTimeout bounds one scheduled run.
	RunTimeout = 10 * time.Minute
)

// Run statuses (agent_schedule_runs.status).
const (
	RunRunning    = "running"
	RunDone       = "done"
	RunWaiting    = "waiting"
	RunBudget     = "budget"
	RunFailed     = "failed"
	RunSuperseded = "superseded"
)

// RunErrTimeout is the error code of a run that was still running long after RunTimeout: its job
// was killed with its pod and is never retried (MaxAttempts 1), so nothing else would end it. It is
// a run's code (agent_schedule_runs.error_code), not a chat answer's, so no AppError reason.
const RunErrTimeout = "timeout"

// failStaleRuns marks the caller's runs that have been running for longer than RunTimeout (and a
// minute of slack) as failed. The system role sees no run rows, so this happens in the owner's
// scope: when a schedule runs again and when the person lists schedules or runs.
func failStaleRuns(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `UPDATE agent_schedule_runs SET status = 'failed', error_code = $1,
		finished_at = started_at + make_interval(secs => $2)
		WHERE owner_id = lh_user_id() AND status = 'running' AND started_at < now() - make_interval(secs => $2)`,
		RunErrTimeout, (RunTimeout + time.Minute).Seconds())
	return err
}

// Schedule is one of the caller's scheduled runs of the assistant.
type Schedule struct {
	ID          uuid.UUID
	Name        string
	Prompt      string
	RRule       string
	TZ          string
	Paused      bool
	AllowMail   bool
	TokenBudget int
	MaxSteps    int
	MaxPlans    int
	NextRunAt   *time.Time
	LastRunAt   *time.Time
	LastRun     *ScheduleRun
	CreatedAt   time.Time
}

// ScheduleRun is one run of a schedule.
type ScheduleRun struct {
	ID             uuid.UUID
	ScheduleID     uuid.UUID
	Status         string
	ErrorCode      string
	ConversationID *uuid.UUID
	PlanIDs        []uuid.UUID
	Plans          int
	Calls          int
	Steps          int
	Tokens         int
	StartedAt      time.Time
	FinishedAt     *time.Time
}

// ScheduleInput is a schedule as the person sets it; zero budgets take the defaults.
type ScheduleInput struct {
	Name        string
	Prompt      string
	RRule       string
	TZ          string
	Paused      bool
	AllowMail   bool
	TokenBudget int
	MaxSteps    int
	MaxPlans    int
}

// scheduleZone is the zone of a schedule that names none: the installation's (HOUSEHOLD_TZ, whose
// default is the enabled pack's), which the service's clock carries; a clock in the process's
// Local zone gives the zone of the installation's default region instead (region.Default: the
// only enabled pack's, UTC without one), since Local names no zone a schedule can store.
func (s *Service) scheduleZone() string {
	loc := s.now().Location()
	if loc == time.Local {
		loc = region.Default().Calendar.Location()
	}
	return loc.String()
}

// clean checks in; defaultTZ is the zone of a schedule that names none (scheduleZone).
func (in ScheduleInput) clean(defaultTZ string) (ScheduleInput, Rule, *time.Location, error) {
	in.Name = strings.Join(strings.Fields(in.Name), " ")
	in.Prompt = strings.TrimSpace(in.Prompt)
	if in.Name == "" || utf8.RuneCountInString(in.Name) > maxScheduleName {
		return in, Rule{}, nil, fmt.Errorf("%w: name must be 1..%d characters", ErrInvalid, maxScheduleName)
	}
	if in.Prompt == "" || utf8.RuneCountInString(in.Prompt) > maxPromptRunes {
		return in, Rule{}, nil, fmt.Errorf("%w: prompt must be 1..%d characters", ErrInvalid, maxPromptRunes)
	}
	rule, err := ParseRule(in.RRule)
	if err != nil {
		return in, Rule{}, nil, err
	}
	in.RRule = rule.String()
	if in.TZ == "" {
		in.TZ = defaultTZ
	}
	loc, err := time.LoadLocation(in.TZ)
	if err != nil || in.TZ == "Local" {
		return in, Rule{}, nil, fmt.Errorf("%w: unknown time zone %q", ErrInvalid, in.TZ)
	}
	def := func(v *int, d, lo, hi int, name string) error {
		if *v == 0 {
			*v = d
		}
		if *v < lo || *v > hi {
			return fmt.Errorf("%w: %s must be %d..%d", ErrInvalid, name, lo, hi)
		}
		return nil
	}
	if err := errors.Join(def(&in.TokenBudget, DefaultTokenBudget, 1000, 500000, "token_budget"),
		def(&in.MaxSteps, DefaultRunSteps, 2, 30, "max_steps"), def(&in.MaxPlans, DefaultRunPlans, 1, 50, "max_plans")); err != nil {
		return in, Rule{}, nil, err
	}
	return in, rule, loc, nil
}

const scheduleColumns = `id, name, prompt, rrule, tz, paused, allow_mail, token_budget, max_steps, max_plans, next_run_at, last_run_at,
	created_at`

func scanSchedule(row pgx.Row) (Schedule, error) {
	var sc Schedule
	err := row.Scan(&sc.ID, &sc.Name, &sc.Prompt, &sc.RRule, &sc.TZ, &sc.Paused, &sc.AllowMail, &sc.TokenBudget, &sc.MaxSteps,
		&sc.MaxPlans, &sc.NextRunAt, &sc.LastRunAt, &sc.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Schedule{}, fmt.Errorf("%w: schedule", ErrNotFound)
	}
	return sc, err
}

const runColumns = `id, schedule_id, status, error_code, conversation_id, plan_ids, plans, calls, steps, tokens, started_at, finished_at`

func scanRun(row pgx.Row) (ScheduleRun, error) {
	var r ScheduleRun
	err := row.Scan(&r.ID, &r.ScheduleID, &r.Status, &r.ErrorCode, &r.ConversationID, &r.PlanIDs, &r.Plans, &r.Calls, &r.Steps,
		&r.Tokens, &r.StartedAt, &r.FinishedAt)
	if r.PlanIDs == nil {
		r.PlanIDs = []uuid.UUID{}
	}
	return r, err
}

func getSchedule(ctx context.Context, tx pgx.Tx, id uuid.UUID, lock bool) (Schedule, error) {
	q := `SELECT ` + scheduleColumns + ` FROM agent_schedules WHERE id = $1 AND owner_id = lh_user_id()`
	if lock {
		q += ` FOR UPDATE`
	}
	return scanSchedule(tx.QueryRow(ctx, q, id))
}

func withLastRun(ctx context.Context, tx pgx.Tx, sc *Schedule) error {
	r, err := scanRun(tx.QueryRow(ctx, `SELECT `+runColumns+` FROM agent_schedule_runs WHERE schedule_id = $1
		ORDER BY started_at DESC, id DESC LIMIT 1`, sc.ID))
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return nil
	case err != nil:
		return err
	}
	sc.LastRun = &r
	return nil
}

// ListSchedules returns the caller's schedules, oldest first, with their latest runs.
func (s *Service) ListSchedules(ctx context.Context, sc scope.Scope) ([]Schedule, error) {
	out := []Schedule{}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := failStaleRuns(ctx, tx); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT `+scheduleColumns+` FROM agent_schedules WHERE owner_id = lh_user_id() ORDER BY created_at, id`)
		if err != nil {
			return err
		}
		if out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Schedule, error) { return scanSchedule(r) }); err != nil {
			return err
		}
		for i := range out {
			if err := withLastRun(ctx, tx, &out[i]); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

// nextRun is the schedule's next run after the database's clock, which the tick compares with.
func nextRun(ctx context.Context, tx pgx.Tx, in ScheduleInput, rule Rule, loc *time.Location) (*time.Time, error) {
	if in.Paused {
		return nil, nil
	}
	var now time.Time
	if err := tx.QueryRow(ctx, `SELECT now()`).Scan(&now); err != nil {
		return nil, err
	}
	n := rule.Next(now, loc)
	return &n, nil
}

// CreateSchedule adds a schedule for the caller.
func (s *Service) CreateSchedule(ctx context.Context, sc scope.Scope, in ScheduleInput) (Schedule, error) {
	if err := byPerson(ctx); err != nil {
		return Schedule{}, err
	}
	in, rule, loc, err := in.clean(s.scheduleZone())
	if err != nil {
		return Schedule{}, err
	}
	var out Schedule
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM agent_schedules WHERE owner_id = lh_user_id()`).Scan(&n); err != nil {
			return err
		}
		if n >= MaxSchedules {
			return fmt.Errorf("%w: at most %d schedules", ErrInvalid, MaxSchedules)
		}
		next, err := nextRun(ctx, tx, in, rule, loc)
		if err != nil {
			return err
		}
		out, err = scanSchedule(tx.QueryRow(ctx, `INSERT INTO agent_schedules (owner_id, household_id, name, prompt, rrule, tz, paused,
			allow_mail, token_budget, max_steps, max_plans, next_run_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12) RETURNING `+scheduleColumns,
			sc.UserID, sc.HouseholdID, in.Name, in.Prompt, in.RRule, in.TZ, in.Paused, in.AllowMail, in.TokenBudget, in.MaxSteps,
			in.MaxPlans, next))
		return err
	})
	return out, err
}

// UpdateSchedule replaces a schedule's settings; its next run follows the new rule.
func (s *Service) UpdateSchedule(ctx context.Context, sc scope.Scope, id uuid.UUID, in ScheduleInput) (Schedule, error) {
	if err := byPerson(ctx); err != nil {
		return Schedule{}, err
	}
	in, rule, loc, err := in.clean(s.scheduleZone())
	if err != nil {
		return Schedule{}, err
	}
	var out Schedule
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		cur, err := getSchedule(ctx, tx, id, true)
		if err != nil {
			return err
		}
		next, err := nextRun(ctx, tx, in, rule, loc)
		if err != nil {
			return err
		}
		// A pending «Запустить сейчас» (a next run that is already due) survives the edit.
		if cur.NextRunAt != nil {
			var due bool
			if err := tx.QueryRow(ctx, `SELECT $1::timestamptz <= now()`, *cur.NextRunAt).Scan(&due); err != nil {
				return err
			}
			if due {
				next = cur.NextRunAt
			}
		}
		out, err = scanSchedule(tx.QueryRow(ctx, `UPDATE agent_schedules SET name = $2, prompt = $3, rrule = $4, tz = $5, paused = $6,
			allow_mail = $7, token_budget = $8, max_steps = $9, max_plans = $10, next_run_at = $11
			WHERE id = $1 AND owner_id = lh_user_id() RETURNING `+scheduleColumns,
			id, in.Name, in.Prompt, in.RRule, in.TZ, in.Paused, in.AllowMail, in.TokenBudget, in.MaxSteps, in.MaxPlans,
			next))
		if err != nil {
			return err
		}
		return withLastRun(ctx, tx, &out)
	})
	return out, err
}

// DeleteSchedule deletes a schedule and its history; its plans stay in the queue.
func (s *Service) DeleteSchedule(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	if err := byPerson(ctx); err != nil {
		return err
	}
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM agent_schedules WHERE id = $1 AND owner_id = lh_user_id()`, id)
		if err == nil && tag.RowsAffected() == 0 {
			return fmt.Errorf("%w: schedule", ErrNotFound)
		}
		return err
	})
}

// RunScheduleNow makes a schedule due now: the next tick (within a minute) runs it once. A paused
// schedule stays paused: the run sets no next run for it.
func (s *Service) RunScheduleNow(ctx context.Context, sc scope.Scope, id uuid.UUID) (Schedule, error) {
	if err := byPerson(ctx); err != nil {
		return Schedule{}, err
	}
	var out Schedule
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if _, err := getSchedule(ctx, tx, id, true); err != nil {
			return err
		}
		var err error
		// The database's clock, as the tick and the run read it.
		out, err = scanSchedule(tx.QueryRow(ctx, `UPDATE agent_schedules SET next_run_at = now()
			WHERE id = $1 AND owner_id = lh_user_id() RETURNING `+scheduleColumns, id))
		if err != nil {
			return err
		}
		return withLastRun(ctx, tx, &out)
	})
	return out, err
}

// ListScheduleRuns returns a schedule's runs, newest first, and how many there are.
func (s *Service) ListScheduleRuns(ctx context.Context, sc scope.Scope, id uuid.UUID, offset, limit int) ([]ScheduleRun, int, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	out := []ScheduleRun{}
	total := 0
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if _, err := getSchedule(ctx, tx, id, false); err != nil {
			return err
		}
		if err := failStaleRuns(ctx, tx); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM agent_schedule_runs WHERE schedule_id = $1`, id).Scan(&total); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT `+runColumns+` FROM agent_schedule_runs WHERE schedule_id = $1
			ORDER BY started_at DESC, id DESC OFFSET $2 LIMIT $3`, id, offset, limit)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (ScheduleRun, error) { return scanRun(r) })
		return err
	})
	return out, total, err
}

// errNotDue: the schedule was paused, deleted or already run when its job came.
var errNotDue = errors.New("agent: schedule not due")

// RunScheduled runs one due schedule of the caller (agent.scheduled_run): the assistant gets the
// schedule's prompt in a new conversation, on surface schedule, under the owner's policies, with
// the schedule's budget, without a person. It only reads and plans; its plans wait in the app, and
// the open plans of the schedule's earlier runs are replaced by this run's. The run's history row
// says how it ended.
func (s *Service) RunScheduled(ctx context.Context, sc scope.Scope, id uuid.UUID) (ScheduleRun, error) {
	var now time.Time
	var sched Schedule
	var run ScheduleRun
	var sess Session
	var p prefs
	var question Message
	var given []Instruction
	var dbStart time.Time
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		// The database's clock throughout, as the tick that found the schedule due (next_run_at <= now()).
		if err := tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&dbStart); err != nil {
			return err
		}
		now = dbStart
		if sched, err = getSchedule(ctx, tx, id, true); err != nil {
			return err
		}
		if err := failStaleRuns(ctx, tx); err != nil {
			return err
		}
		if sched.NextRunAt == nil || sched.NextRunAt.After(now) {
			return errNotDue
		}
		rule, err := ParseRule(sched.RRule)
		if err != nil {
			return err
		}
		loc, err := time.LoadLocation(sched.TZ)
		if err != nil {
			return err
		}
		var next *time.Time
		if !sched.Paused {
			n := rule.Next(now, loc)
			next = &n
		}
		if _, err := tx.Exec(ctx, `UPDATE agent_schedules SET next_run_at = $2, last_run_at = $3 WHERE id = $1`, id, next, now); err != nil {
			return err
		}
		title := truncateRunes(sched.Name+" · "+now.In(loc).Format("02.01. 15:04"), MaxTitleRunes)
		if sess, err = insertSession(ctx, tx, sc, title); err != nil {
			return err
		}
		if run, err = scanRun(tx.QueryRow(ctx, `INSERT INTO agent_schedule_runs (owner_id, household_id, schedule_id, conversation_id, started_at)
			VALUES ($1, $2, $3, $4, $5) RETURNING `+runColumns, sc.UserID, sc.HouseholdID, id, sess.ID, dbStart)); err != nil {
			return err
		}
		if p, err = userPrefs(ctx, tx); err != nil {
			return err
		}
		if given, err = activeInstructions(ctx, tx); err != nil {
			return err
		}
		question, err = insertMessage(ctx, tx, sc, Message{SessionID: sess.ID, Role: RoleUser, Content: sched.Prompt})
		return err
	})
	if err != nil {
		return ScheduleRun{}, err
	}
	s.householdPeople(ctx, sc, &p)
	spec := &runSpec{scheduleID: id, runID: run.ID, allowMail: sched.AllowMail, maxSteps: sched.MaxSteps, tokenBudget: sched.TokenBudget,
		maxPlans: sched.MaxPlans}
	var out *outcome
	if s.models == nil {
		out = &outcome{status: StatusFailed, code: CodeUnavailable}
	} else {
		frames := make(chan Frame, 64)
		done := make(chan struct{})
		go func() {
			defer close(done)
			for range frames {
			}
		}()
		out = s.turn(ctx, sc, sess, p, nil, question, frames, given, spec)
		close(frames)
		<-done
	}
	if out == nil {
		out = &outcome{status: StatusFailed, code: CodeLLM}
	}
	run.Status = RunDone
	switch {
	case out.status == StatusFailed && (out.code == CodeBudget || out.code == CodeStepLimit):
		run.Status = RunBudget
	case out.status != StatusComplete:
		run.Status = RunFailed
	case len(out.planIDs) > 0:
		run.Status = RunWaiting
	}
	run.ErrorCode = out.code
	run.PlanIDs = out.planIDs
	if run.PlanIDs == nil {
		run.PlanIDs = []uuid.UUID{} // plan_ids is NOT NULL: a run that only read planned nothing
	}
	if len(run.PlanIDs) > 50 {
		run.PlanIDs = run.PlanIDs[:50]
	}
	run.Plans, run.Calls, run.Steps, run.Tokens = len(out.planIDs), int(spec.calls.Load()), int(spec.steps.Load()), int(spec.tokens.Load())
	bg := context.WithoutCancel(ctx)
	// The plans of this schedule's earlier runs that still wait are replaced by this run's, but only
	// by a run that ended well: one stopped at its budget or failed leaves them waiting.
	var replaced []uuid.UUID
	if s.supersede != nil && (run.Status == RunDone || run.Status == RunWaiting) {
		if replaced, err = s.supersede.SupersedeSchedule(bg, sc, ScheduleOrigin(id), dbStart); err != nil {
			s.logger.WarnContext(bg, "agent: superseding a schedule's plans failed", "schedule_id", id, "error", err)
		}
	}
	// Recorded on a context the run's timeout does not cancel: a run cut at RunTimeout still ends.
	err = s.db.InScope(bg, sc, func(tx pgx.Tx) error {
		var finished time.Time
		if err := tx.QueryRow(bg, `SELECT clock_timestamp()`).Scan(&finished); err != nil {
			return err
		}
		ended, err := scanRun(tx.QueryRow(bg, `UPDATE agent_schedule_runs SET status = $2, error_code = $3, plan_ids = $4, plans = $5,
			calls = $6, steps = $7, tokens = $8, finished_at = $9 WHERE id = $1 RETURNING `+runColumns,
			run.ID, run.Status, run.ErrorCode, run.PlanIDs, run.Plans, run.Calls, run.Steps, run.Tokens, finished))
		if err != nil {
			return err
		}
		run = ended
		if len(replaced) == 0 {
			return nil
		}
		_, err = tx.Exec(bg, `UPDATE agent_schedule_runs SET status = 'superseded'
			WHERE schedule_id = $1 AND id <> $2 AND status = 'waiting' AND plan_ids && $3`, id, run.ID, replaced)
		return err
	})
	if err != nil {
		// The run must not stay «running»: mark it failed with what still can be written.
		s.logger.WarnContext(bg, "agent: recording a scheduled run failed", "schedule_id", id, "run_id", run.ID, "error", err)
		if ferr := s.db.InScope(bg, sc, func(tx pgx.Tx) error {
			_, err := tx.Exec(bg, `UPDATE agent_schedule_runs SET status = 'failed', error_code = $2, finished_at = clock_timestamp()
				WHERE id = $1 AND status = 'running'`, run.ID, CodeUnavailable)
			return err
		}); ferr != nil {
			s.logger.WarnContext(bg, "agent: marking a scheduled run failed failed too", "run_id", run.ID, "error", ferr)
		}
		run.Status, run.ErrorCode = RunFailed, CodeUnavailable
	}
	return run, err
}

// ScheduleOrigin is the origin_ref of a schedule's plans (actions.ScheduleRef).
func ScheduleOrigin(id uuid.UUID) string { return "schedule:" + id.String() }

func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}
