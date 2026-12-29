package shipments

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
)

// TrackArgs asks the carrier API about one parcel, in its owner's scope. Ids only (§9.2).
type TrackArgs struct {
	jobs.ScopedArgs
	ShipmentID uuid.UUID `json:"shipment_id"`
}

// Kind implements river.JobArgs.
func (TrackArgs) Kind() string { return "shipments.track" }

// InsertOpts implements river.JobArgsWithInsertOpts. Unique per parcel within a few minutes, so a
// poll and a click on "refresh" do not spend two calls of the carrier's daily quota.
func (TrackArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: 5 * time.Minute}}
}

// TrackWorker runs TrackArgs.
type TrackWorker struct {
	river.WorkerDefaults[TrackArgs]
	db     DB
	svc    *Service
	logger *slog.Logger
}

// NewTrackWorker builds the worker over the service's carriers and clock.
func NewTrackWorker(db DB, svc *Service, logger *slog.Logger) *TrackWorker {
	return &TrackWorker{db: db, svc: svc, logger: logger}
}

// Timeout implements river.Worker: the DHL limiter may make a call wait a few seconds.
func (w *TrackWorker) Timeout(*river.Job[TrackArgs]) time.Duration { return 2 * time.Minute }

// Work implements river.Worker.
func (w *TrackWorker) Work(ctx context.Context, job *river.Job[TrackArgs]) error {
	var sh Shipment
	err := jobs.InJobScope(ctx, w.db, func(tx pgx.Tx) error {
		var err error
		sh, err = getShipment(ctx, tx, job.Args.ShipmentID, false)
		return err
	})
	if errors.Is(err, ErrNotFound) {
		// Deleted meanwhile, or not the job scope's parcel: nothing to retry.
		return river.JobCancel(jobs.Safe("shipment not found", err))
	}
	if err != nil {
		return err
	}
	// Delivered and returned are final; an expired parcel is asked only when its owner refreshes it
	// (polling never schedules it), and fresh news reopens it.
	if sh.Status.Terminal() && sh.Status != StatusExpired {
		return nil
	}
	carrier := w.svc.carriers.Get(sh.Carrier)
	st, evs, terr := carrier.Track(ctx, sh.TrackingNumber)
	now := w.svc.clock.Now()
	var rl *jobs.RateLimitError
	var off *UnavailableError
	switch {
	case errors.As(terr, &rl):
		return jobs.SnoozeOnRateLimit(terr, time.Hour)
	case errors.As(terr, &off):
		// The adapter is off for a while: ask again when it is back (no call was made), but no later
		// than unavailableRecheck from now. A switch-off «until restart» must not park the parcel for
		// good: after a restart with a corrected key it is due again within hours, and while the
		// adapter is still off the next ask costs nothing.
		return w.inScope(ctx, func(tx pgx.Tx) error {
			cur, err := getShipment(ctx, tx, sh.ID, true)
			if err != nil {
				return err
			}
			if cur.NextCheckAt == nil && cur.ClosedReason != ClosedNone {
				return nil // closed by the expire run: a refresh does not re-arm polling
			}
			next := w.svc.nextCheck(cur.Carrier, cur.Status, cur.LastNews(), now)
			if back := minTime(off.Until, now.Add(unavailableRecheck)); next != nil && next.Before(back) {
				next = &back
			}
			return reschedule(ctx, tx, cur.ID, next)
		})
	case errors.Is(terr, ErrMailOnly):
		// The carrier lost its API (configuration changed): stop polling, nothing was asked.
		return w.inScope(ctx, func(tx pgx.Tx) error {
			return reschedule(ctx, tx, sh.ID, nil)
		})
	case errors.Is(terr, ErrUnknownNumber):
		// Not scanned yet, or a typo: keep asking for UnknownNumberCutoff, then stop (the expire
		// run closes it as unknown_number).
		return w.inScope(ctx, func(tx pgx.Tx) error {
			cur, err := getShipment(ctx, tx, sh.ID, true)
			if err != nil {
				return err
			}
			since := now
			if cur.UnknownSince != nil {
				since = *cur.UnknownSince
			}
			next := w.svc.nextCheck(cur.Carrier, cur.Status, cur.LastNews(), now)
			if now.Sub(since) > UnknownNumberCutoff {
				next = nil
			}
			return markChecked(ctx, tx, cur.ID, now, next, &since)
		})
	case terr != nil:
		// Any other carrier error (a rejected number, an unexpected 4xx, an undecodable answer): move
		// the parcel to its next regular poll, never sooner than the carrier allows, and do not let
		// River retry it, so one bad number cannot spend the daily quota every 15 minutes. The error
		// is content-free (status codes), but wrap it so redaction keeps it.
		if err := w.inScope(ctx, func(tx pgx.Tx) error {
			cur, err := getShipment(ctx, tx, sh.ID, true)
			if err != nil || cur.NextCheckAt == nil {
				return err // not polled (closed, or a refresh of an expired parcel): nothing to move
			}
			next := now.Add(w.svc.interval(cur.Carrier, cur.Status))
			if cur.NextCheckAt.After(next) {
				return nil
			}
			return reschedule(ctx, tx, cur.ID, &next)
		}); err != nil {
			return err
		}
		return river.JobCancel(jobs.Safe("carrier tracking failed", terr))
	}
	return w.inScope(ctx, func(tx pgx.Tx) error {
		cur, err := getShipment(ctx, tx, sh.ID, true)
		if err != nil {
			return err
		}
		return w.svc.apply(ctx, tx, cur, st, evs, "api", now)
	})
}

// unavailableRecheck is the longest a parcel waits for an adapter that is off: a switch-off until
// restart (a rejected key) is not written into the row.
const unavailableRecheck = 6 * time.Hour

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func (w *TrackWorker) inScope(ctx context.Context, fn func(pgx.Tx) error) error {
	err := jobs.InJobScope(ctx, w.db, fn)
	if errors.Is(err, ErrNotFound) {
		return river.JobCancel(jobs.Safe("shipment not found", err))
	}
	return err
}

// PollArgs is the periodic job: it fans out one PollUserArgs per household member.
type PollArgs struct{}

// Kind implements river.JobArgs.
func (PollArgs) Kind() string { return "shipments.poll" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (PollArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 1,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: 10 * time.Minute}}
}

// SystemDB is the part of db.DB the fan-out needs.
type SystemDB interface {
	AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error
}

// PollWorker enumerates members on the system path (users only: ids, nothing else) and leaves the
// choice of due parcels to a job in each member's own scope, so no shipment row is ever read
// without RLS.
type PollWorker struct {
	river.WorkerDefaults[PollArgs]
	db  SystemDB
	ins jobs.ManyInserter
}

// NewPollWorker builds the worker.
func NewPollWorker(db SystemDB, ins jobs.ManyInserter) *PollWorker {
	return &PollWorker{db: db, ins: ins}
}

// Work implements river.Worker.
func (w *PollWorker) Work(ctx context.Context, _ *river.Job[PollArgs]) error {
	_, err := jobs.FanOut(ctx, w.db, w.ins, "shipments: poll fan-out per member",
		`SELECT id, id, household_id FROM users`,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return PollUserArgs{ScopedArgs: jobs.Scoped(t.Scope)}, nil
		})
	return err
}

// PollUserArgs queues TrackArgs for one member's due parcels.
type PollUserArgs struct {
	jobs.ScopedArgs
}

// Kind implements river.JobArgs.
func (PollUserArgs) Kind() string { return "shipments.poll_user" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (PollUserArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: 10 * time.Minute}}
}

// maxDuePerRun bounds one member's batch; the rest is due again on the next run.
const maxDuePerRun = 50

// PollUserWorker runs PollUserArgs.
type PollUserWorker struct {
	river.WorkerDefaults[PollUserArgs]
	db  DB
	svc *Service
	ins Inserter
}

// NewPollUserWorker builds the worker.
func NewPollUserWorker(db DB, svc *Service, ins Inserter) *PollUserWorker {
	return &PollUserWorker{db: db, svc: svc, ins: ins}
}

// Work implements river.Worker: first it arms parcels that should be polled but are not (an API
// key added after they arrived), then queues the due ones.
func (w *PollUserWorker) Work(ctx context.Context, job *river.Job[PollUserArgs]) error {
	now := w.svc.clock.Now()
	return jobs.InJobScope(ctx, w.db, func(tx pgx.Tx) error {
		for _, c := range w.svc.carriers.APITrackedIDs() {
			if _, err := armUnscheduled(ctx, tx, []CarrierID{c}, now.Add(-w.svc.horizon(c)), now.Add(-UnknownNumberCutoff), now); err != nil {
				return err
			}
		}
		ids, err := dueShipments(ctx, tx, now, maxDuePerRun)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if _, err := w.ins.InsertTx(ctx, tx, TrackArgs{ScopedArgs: job.Args.ScopedArgs, ShipmentID: id}, nil); err != nil {
				return err
			}
		}
		return nil
	})
}

// PollPeriod is how often due parcels are looked for; each parcel is still asked only every
// PollInterval.
const PollPeriod = 15 * time.Minute

// PeriodicPoll is the periodic job definition.
func PeriodicPoll() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(PollPeriod),
		func() (river.JobArgs, *river.InsertOpts) { return PollArgs{}, nil },
		&river.PeriodicJobOpts{RunOnStart: true})
}
