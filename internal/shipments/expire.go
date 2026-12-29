package shipments

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Thresholds of the expire run (§9.9), counted from Shipment.LastNews (the newest carrier event or
// mail, else when the parcel was added).
const (
	// ExpireOutForDelivery: a mail-only parcel «out for delivery» this long ago has probably
	// arrived without a mail saying so.
	ExpireOutForDelivery = 3 * 24 * time.Hour
	// ExpireMailOnly: a mail-only parcel in transit or pending without news.
	ExpireMailOnly = 14 * 24 * time.Hour
	// ExpireAPI: a parcel of an API-tracked carrier without any event.
	ExpireAPI = 30 * 24 * time.Hour
	// ExpireUnknownNumber: an API carrier that has not known the number for this long.
	ExpireUnknownNumber = 7 * 24 * time.Hour
	// PickupHold: shops and carriers keep a parcel at a pickup point about a week; after this it is
	// a problem (exception, pickup_expired), probably on its way back. It is never marked returned
	// here: only a carrier or return/refund mail says so (the purchases' refund check follows that).
	PickupHold = 10 * 24 * time.Hour
	// ExpireException: a problem without news (ExpireException after PickupHold for a pickup).
	ExpireException = 14 * 24 * time.Hour
)

// expireVerdict is what the run does with one parcel.
type expireVerdict struct {
	status StatusCode
	reason ClosedReason
}

// expireRule applies the thresholds to one open parcel; ok is false when it stays as it is.
func expireRule(sh Shipment, apiTracked bool, now time.Time) (expireVerdict, bool) {
	age := now.Sub(sh.LastNews())
	switch sh.Status {
	case StatusReadyForPickup:
		switch {
		case age > PickupHold+ExpireException:
			return expireVerdict{StatusExpired, ClosedPickupExpired}, true
		case age > PickupHold:
			return expireVerdict{StatusException, ClosedPickupExpired}, true
		}
		return expireVerdict{}, false
	case StatusException:
		limit, reason := ExpireException, ClosedStale
		if sh.ClosedReason == ClosedPickupExpired {
			limit, reason = PickupHold+ExpireException, ClosedPickupExpired
		}
		if age > limit {
			return expireVerdict{StatusExpired, reason}, true
		}
		return expireVerdict{}, false
	}
	if apiTracked && sh.UnknownSince != nil && sh.LastNews().After(*sh.UnknownSince) {
		// The carrier API does not know the number but mails have reported it since: mail is what
		// tracks this parcel, so the mail-only thresholds apply, not the unknown-number verdict.
		apiTracked = false
	}
	if apiTracked {
		if sh.UnknownSince != nil && now.Sub(*sh.UnknownSince) > ExpireUnknownNumber {
			return expireVerdict{StatusExpired, ClosedUnknownNumber}, true
		}
		if age > ExpireAPI {
			return expireVerdict{StatusExpired, ClosedStale}, true
		}
		return expireVerdict{}, false
	}
	limit := ExpireMailOnly
	if sh.Status == StatusOutForDelivery {
		limit = ExpireOutForDelivery
	}
	if age > limit {
		return expireVerdict{StatusExpired, ClosedStale}, true
	}
	return expireVerdict{}, false
}

// ExpireResult counts one member's run.
type ExpireResult struct {
	Expired    int
	Exceptions int
}

// Expire closes the caller's own parcels nobody heard of for too long (expireRule): status,
// closed_reason, no more polling, a history entry with source system, and shipment.status_changed
// (origin system; the purchases sync reacts to it). Running it again changes nothing.
func (s *Service) Expire(ctx context.Context, sc scope.Scope) (ExpireResult, error) {
	now := s.clock.Now()
	var res ExpireResult
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		open, err := openShipments(ctx, tx)
		if err != nil {
			return err
		}
		for _, sh := range open {
			v, ok := expireRule(sh, s.carriers.APITracked(sh.Carrier), now)
			if !ok || (v.status == sh.Status && v.reason == sh.ClosedReason) {
				continue
			}
			if err := closeShipment(ctx, tx, sh.ID, v.status, v.reason); err != nil {
				return err
			}
			if _, err := insertEvents(ctx, tx, sh, []Event{{At: now, Code: v.status}}, "system"); err != nil {
				return err
			}
			if err := s.publish(ctx, tx, sh, KindStatusChanged, sh.Visibility, "system"); err != nil {
				return err
			}
			if v.status == StatusExpired {
				res.Expired++
			} else {
				res.Exceptions++
			}
		}
		return nil
	})
	return res, err
}

// ExpireArgs is the daily expire run: it fans out one ExpireUserArgs per member.
type ExpireArgs struct{}

// Kind implements river.JobArgs.
func (ExpireArgs) Kind() string { return "shipments.expire" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (ExpireArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 1, UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Hour}}
}

// ExpireWorker enumerates members on the system path (ids only).
type ExpireWorker struct {
	river.WorkerDefaults[ExpireArgs]
	db  SystemDB
	ins jobs.ManyInserter
}

// NewExpireWorker builds the worker.
func NewExpireWorker(db SystemDB, ins jobs.ManyInserter) *ExpireWorker {
	return &ExpireWorker{db: db, ins: ins}
}

// Work implements river.Worker.
func (w *ExpireWorker) Work(ctx context.Context, _ *river.Job[ExpireArgs]) error {
	_, err := jobs.FanOut(ctx, w.db, w.ins, "shipments: expire fan-out per member",
		`SELECT id, id, household_id FROM users`,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return ExpireUserArgs{ScopedArgs: jobs.Scoped(t.Scope)}, nil
		})
	return err
}

// ExpireUserArgs runs Service.Expire for one member, in their scope.
type ExpireUserArgs struct {
	jobs.ScopedArgs
}

// Kind implements river.JobArgs.
func (ExpireUserArgs) Kind() string { return "shipments.expire_user" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (ExpireUserArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinishedStates}}
}

// ExpireUserWorker runs ExpireUserArgs.
type ExpireUserWorker struct {
	river.WorkerDefaults[ExpireUserArgs]
	svc    *Service
	logger *slog.Logger
}

// NewExpireUserWorker builds the worker.
func NewExpireUserWorker(svc *Service, logger *slog.Logger) *ExpireUserWorker {
	return &ExpireUserWorker{svc: svc, logger: logger}
}

// Work implements river.Worker.
func (w *ExpireUserWorker) Work(ctx context.Context, job *river.Job[ExpireUserArgs]) error {
	res, err := w.svc.Expire(ctx, job.Args.Scope())
	if err != nil {
		return err
	}
	if w.logger != nil && res.Expired+res.Exceptions > 0 {
		w.logger.InfoContext(ctx, "shipments: stale parcels closed", "expired", res.Expired, "pickup_expired", res.Exceptions)
	}
	return nil
}

// PeriodicExpire runs the expire fan-out daily at 06:20 household time, and once on start: the
// first start after the expire migration closes the backfill's stale parcels.
func PeriodicExpire(loc *time.Location) *river.PeriodicJob {
	return river.NewPeriodicJob(dailyAt{loc: loc, hour: 6, mins: 20},
		func() (river.JobArgs, *river.InsertOpts) { return ExpireArgs{}, nil }, &river.PeriodicJobOpts{RunOnStart: true})
}
