package events

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/observability"
)

// DispatchArgs is enqueued by Publish. The scope is the event owner's, so the dispatcher loads the
// event under RLS like any other per-owner job.
type DispatchArgs struct {
	jobs.ScopedArgs
	EventID uuid.UUID `json:"event_id"`
}

// Kind implements river.JobArgs.
func (DispatchArgs) Kind() string { return "events.dispatch" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (DispatchArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 10}
}

// Handler reacts to dispatched events. The pipelines module registers the rules engine as one.
// Handlers must be idempotent: a failure in any handler retries the whole dispatch.
type Handler interface {
	Name() string
	HandleEvent(ctx context.Context, e Event) error
}

// ScopedDB is the part of db.DB the dispatcher needs.
type ScopedDB = jobs.ScopedDB

// Dispatcher is the worker for DispatchArgs.
type Dispatcher struct {
	river.WorkerDefaults[DispatchArgs]
	db       ScopedDB
	handlers []Handler
	logger   *slog.Logger
	metrics  *observability.JobMetrics
}

// NewDispatcher builds the worker; metrics may be nil.
func NewDispatcher(db ScopedDB, logger *slog.Logger, metrics *observability.JobMetrics, handlers ...Handler) *Dispatcher {
	return &Dispatcher{db: db, handlers: handlers, logger: logger, metrics: metrics}
}

// Timeout implements river.Worker.
func (d *Dispatcher) Timeout(*river.Job[DispatchArgs]) time.Duration { return time.Minute }

// ErrEventNotFound means the event is not visible in the job's scope (or does not exist).
var ErrEventNotFound = errors.New("events: event not found")

// Work implements river.Worker.
func (d *Dispatcher) Work(ctx context.Context, job *river.Job[DispatchArgs]) error {
	var e Event
	err := jobs.InJobScope(ctx, d.db, func(tx pgx.Tx) error {
		var err error
		e, err = Load(ctx, tx, job.Args.EventID)
		return err
	})
	if errors.Is(err, ErrEventNotFound) {
		// The publishing tx committed (the job exists), so this is a scope mismatch; retrying
		// will not help.
		return river.JobCancel(err)
	}
	if err != nil {
		return err
	}
	if e.Depth >= MaxDepth {
		d.logger.WarnContext(ctx, "loop_cut", "event_id", e.ID, "kind", e.Kind, "depth", e.Depth, "correlation_id", e.CorrelationID)
		if d.metrics != nil {
			d.metrics.LoopCuts.Inc()
		}
		return nil
	}
	var errs []error
	for _, h := range d.handlers {
		if err := h.HandleEvent(ctx, e); err != nil {
			errs = append(errs, fmt.Errorf("handler %s: %w", h.Name(), err))
		}
	}
	return errors.Join(errs...)
}

// Load reads one event in tx (RLS applies).
func Load(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Event, error) {
	var e Event
	var vis string
	var causation *uuid.UUID
	err := tx.QueryRow(ctx, `SELECT id, kind, subject_kind, subject_id, owner_id, household_id, visibility, payload,
			causation_id, correlation_id, depth, origin, created_at FROM events WHERE id = $1`, id).
		Scan(&e.ID, &e.Kind, &e.SubjectKind, &e.SubjectID, &e.OwnerID, &e.HouseholdID, &vis, &e.Payload,
			&causation, &e.CorrelationID, &e.Depth, &e.Origin, &e.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Event{}, ErrEventNotFound
	}
	if err != nil {
		return Event{}, err
	}
	e.Visibility = visibility(vis)
	if causation != nil {
		e.CausationID = *causation
	}
	return e, nil
}
