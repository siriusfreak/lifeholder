package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/sdk/history"
	"github.com/siriusfreak/lifeholder/sdk/observability"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// ScopeMiddleware puts the job's scope into the worker context when its args embed ScopedArgs.
// A job whose args carry only one of the two ids is malformed and is cancelled rather than run
// with half a scope.
type ScopeMiddleware struct {
	river.MiddlewareDefaults
}

// Work implements rivertype.WorkerMiddleware.
func (m *ScopeMiddleware) Work(ctx context.Context, job *rivertype.JobRow, doInner func(context.Context) error) error {
	s, present, err := scopeFromArgs(job.EncodedArgs)
	if err != nil {
		return river.JobCancel(err)
	}
	// Who writes in this job, for the change history (§9.55); db.SetScope passes it on.
	ctx = history.With(ctx, history.ForJob(job.Kind, job.ID, job.EncodedArgs))
	if present {
		ctx = scope.With(ctx, s)
	}
	return doInner(ctx)
}

func scopeFromArgs(raw []byte) (scope.Scope, bool, error) {
	var a struct {
		UserID      *string `json:"user_id"`
		HouseholdID *string `json:"household_id"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return scope.Scope{}, false, fmt.Errorf("jobs: decode scope: %w", err)
	}
	if a.UserID == nil && a.HouseholdID == nil {
		return scope.Scope{}, false, nil
	}
	var sa ScopedArgs
	if err := json.Unmarshal(raw, &sa); err != nil {
		return scope.Scope{}, false, fmt.Errorf("jobs: decode scope: %w", err)
	}
	s := sa.Scope()
	if !s.Valid() {
		return scope.Scope{}, false, errors.New("jobs: args have an incomplete scope")
	}
	return s, true, nil
}

// SafeError carries a message that is safe to persist in river_job.errors and logs. Workers wrap
// errors with Safe when they know a useful, content-free description.
type SafeError struct {
	Msg string
	Err error
}

func (e *SafeError) Error() string { return e.Msg }
func (e *SafeError) Unwrap() error { return e.Err }

// Safe wraps err with a content-free message.
func Safe(msg string, err error) error { return &SafeError{Msg: msg, Err: err} }

// RedactMiddleware replaces worker errors with content-free text before River stores them: error
// strings from parsers, Google or LLM SDKs routinely quote subjects, addresses and amounts, and
// river_job is readable by every worker and the backup. The original error is logged at debug
// level only, with the job id so it can be correlated during local debugging.
type RedactMiddleware struct {
	river.MiddlewareDefaults
	Logger *slog.Logger
}

// Work implements rivertype.WorkerMiddleware.
func (m *RedactMiddleware) Work(ctx context.Context, job *rivertype.JobRow, doInner func(context.Context) error) error {
	err := doInner(ctx)
	if err == nil {
		return nil
	}
	// Snooze carries only a duration; pass it through untouched so River recognises it.
	var snooze *rivertype.JobSnoozeError
	if errors.As(err, &snooze) {
		return err
	}
	red := Redact(err)
	if m.Logger != nil {
		m.Logger.DebugContext(ctx, "job error", "job_id", job.ID, "kind", job.Kind, "error", err.Error())
		m.Logger.WarnContext(ctx, "job failed", "job_id", job.ID, "kind", job.Kind, "attempt", job.Attempt, "error", red.Error())
	}
	var cancel *rivertype.JobCancelError
	if errors.As(err, &cancel) {
		return river.JobCancel(red)
	}
	return red
}

// Redact returns an error whose message contains no data from err: the SafeError message if there
// is one, else the error class (Go type, SQLSTATE, context errors). A SafeError's message is
// followed by the class of its cause in parentheses, e.g. "tax: purchase register refresh failed
// (postgres 23514 tax_purchase_lines_line_no_check)", so a failure stored in river_job can be told
// apart without the debug log. The class holds only codes, schema names and Go types: never the
// cause's text.
func Redact(err error) error {
	var safe *SafeError
	if errors.As(err, &safe) {
		msg := safe.Msg
		if c := errClass(safe.Err); c != "" {
			msg += " (" + c + ")"
		}
		return &redacted{msg: msg, err: err}
	}
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return &redacted{msg: "timeout", err: err}
	case errors.Is(err, context.Canceled):
		return &redacted{msg: "canceled", err: err}
	case errors.As(err, &pgErr):
		return &redacted{msg: "postgres error " + pgClass(pgErr), err: err}
	}
	// The deepest telling type (through joins too), else the deepest error's own type.
	cls := typeClass(err)
	if cls == "" {
		cls = fmt.Sprintf("%T", innermost(err))
	}
	return &redacted{msg: "error (" + cls + ")", err: err}
}

// errClass names the class of a SafeError's cause: a nested SafeError's message (with its own
// cause's class), a context error, a SQLSTATE with the constraint, or the deepest telling Go type;
// "" for nil and for plain errors.New / fmt.Errorf chains, whose types say nothing.
func errClass(err error) string {
	if err == nil {
		return ""
	}
	var safe *SafeError
	var pgErr *pgconn.PgError
	switch {
	case errors.As(err, &safe):
		if c := errClass(safe.Err); c != "" {
			return safe.Msg + ": " + c
		}
		return safe.Msg
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.As(err, &pgErr):
		return "postgres " + pgClass(pgErr)
	}
	return typeClass(err)
}

// typeClass is the type of the deepest error in the chain that is not a plain text or wrapping
// error from the standard library ("" when there is none).
func typeClass(err error) string {
	cls := ""
	for ; err != nil; err = errors.Unwrap(err) {
		switch t := fmt.Sprintf("%T", err); t {
		case "*errors.errorString", "*fmt.wrapError", "*fmt.wrapErrors", "*errors.joinError":
		default:
			cls = t
		}
		// errors.Join and fmt.Errorf with several %w: the first branch that names a type.
		if multi, ok := err.(interface{ Unwrap() []error }); ok {
			for _, e := range multi.Unwrap() {
				if c := typeClass(e); c != "" {
					return c
				}
			}
			return cls
		}
	}
	return cls
}

// pgClass is the SQLSTATE and, for a constraint violation, the constraint's name (a schema
// identifier, never row data).
func pgClass(e *pgconn.PgError) string {
	if e.ConstraintName != "" {
		return e.Code + " " + e.ConstraintName
	}
	return e.Code
}

// innermost is the deepest error of the chain; through errors.Join (several %w) it follows the
// branch with a telling type, or the last one (the cause a join adds to its sentinel).
func innermost(err error) error {
	for {
		if multi, ok := err.(interface{ Unwrap() []error }); ok {
			errs := multi.Unwrap()
			if len(errs) == 0 {
				return err
			}
			next := errs[len(errs)-1]
			for _, e := range errs {
				if typeClass(e) != "" {
					next = e
					break
				}
			}
			err = next
			continue
		}
		next := errors.Unwrap(err)
		if next == nil {
			return err
		}
		err = next
	}
}

type redacted struct {
	msg string
	err error
}

func (r *redacted) Error() string { return r.msg }

// Unwrap keeps errors.Is/As working for code above the middleware (River's own checks).
func (r *redacted) Unwrap() error { return r.err }

// MetricsMiddleware records job outcomes and durations.
type MetricsMiddleware struct {
	river.MiddlewareDefaults
	Metrics *observability.JobMetrics
}

// Work implements rivertype.WorkerMiddleware.
func (m *MetricsMiddleware) Work(ctx context.Context, job *rivertype.JobRow, doInner func(context.Context) error) error {
	start := time.Now()
	err := doInner(ctx)
	outcome := "ok"
	var snooze *rivertype.JobSnoozeError
	var cancel *rivertype.JobCancelError
	switch {
	case err == nil:
	case errors.As(err, &snooze):
		outcome = "snoozed"
	case errors.As(err, &cancel):
		outcome = "cancelled"
	default:
		outcome = "error"
	}
	m.Metrics.Worked.WithLabelValues(job.Kind, job.Queue, outcome).Inc()
	m.Metrics.Duration.WithLabelValues(job.Kind, job.Queue).Observe(time.Since(start).Seconds())
	return err
}

// BudgetChecker reports whether today's LLM spend is over budget and, if so, how long until it
// resets. It is fed from the LLM cost counters.
type BudgetChecker interface {
	Exceeded(ctx context.Context) (bool, time.Duration, error)
}

// BudgetMiddleware snoozes jobs on LLM queues while the daily budget is exhausted (§9.2).
type BudgetMiddleware struct {
	river.MiddlewareDefaults
	Checker BudgetChecker
	Queues  []string
}

// Work implements rivertype.WorkerMiddleware.
func (m *BudgetMiddleware) Work(ctx context.Context, job *rivertype.JobRow, doInner func(context.Context) error) error {
	if slices.Contains(m.Queues, job.Queue) {
		over, wait, err := m.Checker.Exceeded(ctx)
		if err != nil {
			return Safe("llm budget check failed", err)
		}
		if over {
			return river.JobSnooze(max(wait, time.Minute))
		}
	}
	return doInner(ctx)
}
