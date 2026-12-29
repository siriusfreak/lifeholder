package finance

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	identport "github.com/siriusfreak/lifeholder/internal/identity/port"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
)

// SystemDB is the part of db.DB the periodic fan-outs need.
type SystemDB interface {
	AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error
}

// CompleteLinkArgs exchanges a bank's authorisation code for a session (§9.6: link attempts with
// retry). Ids only; the code itself stays sealed in the attempt row.
type CompleteLinkArgs struct {
	jobs.ScopedArgs
	AttemptID uuid.UUID `json:"attempt_id"`
}

// Kind implements river.JobArgs.
func (CompleteLinkArgs) Kind() string { return "finance.complete_link" }

// InsertOpts implements river.JobArgsWithInsertOpts. Codes are short-lived: a few quick retries.
func (CompleteLinkArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueBank, MaxAttempts: 4, UniqueOpts: river.UniqueOpts{ByArgs: true}}
}

// CompleteLinkWorker runs CompleteLinkArgs.
type CompleteLinkWorker struct {
	river.WorkerDefaults[CompleteLinkArgs]
	bank *Bank
}

// Timeout implements river.Worker.
func (w *CompleteLinkWorker) Timeout(*river.Job[CompleteLinkArgs]) time.Duration {
	return 2 * time.Minute
}

// NextRetry implements river.Worker: seconds, not River's growing minutes (the code expires).
func (w *CompleteLinkWorker) NextRetry(job *river.Job[CompleteLinkArgs]) time.Time {
	return time.Now().Add(time.Duration(job.Attempt*job.Attempt) * 5 * time.Second)
}

// Work implements river.Worker.
func (w *CompleteLinkWorker) Work(ctx context.Context, job *river.Job[CompleteLinkArgs]) error {
	err := w.bank.CompleteLink(ctx, job.Args.Scope(), job.Args.AttemptID, job.Attempt >= job.MaxAttempts)
	var retry errRetry
	switch {
	case errors.As(err, &retry):
		return jobs.Safe("bank session exchange failed", err)
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrNotConfigured):
		return river.JobCancel(jobs.Safe("link attempt cannot complete", err))
	}
	return err
}

// SyncAccountArgs fetches one account's new bookings in its owner's scope. FromStart fetches
// everything since the household's "load data since" date again (the date moved earlier).
type SyncAccountArgs struct {
	jobs.ScopedArgs
	AccountID uuid.UUID `json:"account_id"`
	Scheduled bool      `json:"scheduled,omitempty"`
	FromStart bool      `json:"from_start,omitempty"`
}

// Kind implements river.JobArgs.
func (SyncAccountArgs) Kind() string { return "finance.sync_account" }

// InsertOpts implements river.JobArgsWithInsertOpts. A from-start re-sync collapses only with
// one not finished yet: the date may move earlier again minutes after a re-sync completed, and
// that second catch-up must run.
func (a SyncAccountArgs) InsertOpts() river.InsertOpts {
	if a.FromStart {
		return river.InsertOpts{Queue: jobs.QueueBank, MaxAttempts: 3,
			UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
	}
	return river.InsertOpts{Queue: jobs.QueueBank, MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: 10 * time.Minute}}
}

// unfinished are the job states a catch-up collapses with: queued, waiting or running.
var unfinished = []rivertype.JobState{rivertype.JobStateAvailable, rivertype.JobStatePending,
	rivertype.JobStateRunning, rivertype.JobStateScheduled, rivertype.JobStateRetryable}

// SyncAccountWorker runs SyncAccountArgs.
type SyncAccountWorker struct {
	river.WorkerDefaults[SyncAccountArgs]
	bank *Bank
}

// Timeout implements river.Worker: a first sync pages through months of history.
func (w *SyncAccountWorker) Timeout(*river.Job[SyncAccountArgs]) time.Duration {
	return 5 * time.Minute
}

// Work implements river.Worker. A 429 snoozes (§9.6); a gone consent or a used quota is recorded,
// not retried.
func (w *SyncAccountWorker) Work(ctx context.Context, job *river.Job[SyncAccountArgs]) error {
	var err error
	if job.Args.FromStart {
		_, err = w.bank.Resync(ctx, job.Args.Scope(), job.Args.AccountID)
		if errors.Is(err, errQuota) {
			// The unattended syncs of the day are used: the catch-up waits for the next day
			// instead of being dropped.
			return river.JobSnooze(w.bank.untilNextQuotaDay())
		}
	} else {
		_, err = w.bank.Sync(ctx, job.Args.Scope(), job.Args.AccountID, nil, job.Args.Scheduled)
	}
	var rl *jobs.RateLimitError
	switch {
	case err == nil, errors.Is(err, ErrConsentExpired), errors.Is(err, errQuota):
		return nil
	case errors.As(err, &rl):
		return jobs.SnoozeOnRateLimit(err, time.Hour)
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrForbidden), errors.Is(err, ErrNotLinked), errors.Is(err, ErrNotConfigured):
		return river.JobCancel(jobs.Safe("account cannot sync", err))
	}
	return jobs.Safe("bank sync failed", err)
}

// fanOutUsers is the member enumeration of the periodic jobs: ids only, every row read later in
// the member's own scope.
const fanOutUsers = `SELECT id, id, household_id FROM users`

// PeriodicSyncArgs is the scheduled sync: one SyncUserArgs per member.
type PeriodicSyncArgs struct{}

// Kind implements river.JobArgs.
func (PeriodicSyncArgs) Kind() string { return "finance.periodic_sync" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (PeriodicSyncArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueBank, MaxAttempts: 1,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Hour}}
}

// PeriodicSyncWorker fans out.
type PeriodicSyncWorker struct {
	river.WorkerDefaults[PeriodicSyncArgs]
	db  SystemDB
	ins jobs.ManyInserter
}

// Work implements river.Worker.
func (w *PeriodicSyncWorker) Work(ctx context.Context, _ *river.Job[PeriodicSyncArgs]) error {
	_, err := jobs.FanOut(ctx, w.db, w.ins, "finance: scheduled bank sync per member", fanOutUsers,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return SyncUserArgs{ScopedArgs: jobs.Scoped(t.Scope)}, nil
		})
	return err
}

// SyncUserArgs queues a scheduled sync of each of one member's linked accounts.
type SyncUserArgs struct {
	jobs.ScopedArgs
}

// Kind implements river.JobArgs.
func (SyncUserArgs) Kind() string { return "finance.sync_user" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (SyncUserArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueBank, MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Hour}}
}

// SyncUserWorker runs SyncUserArgs.
type SyncUserWorker struct {
	river.WorkerDefaults[SyncUserArgs]
	db  DB
	ins Inserter
}

// Work implements river.Worker.
func (w *SyncUserWorker) Work(ctx context.Context, job *river.Job[SyncUserArgs]) error {
	return jobs.InJobScope(ctx, w.db, func(tx pgx.Tx) error {
		ids, err := syncableAccounts(ctx, tx)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if _, err := w.ins.InsertTx(ctx, tx, SyncAccountArgs{ScopedArgs: job.Args.ScopedArgs, AccountID: id, Scheduled: true}, nil); err != nil {
				return err
			}
		}
		return nil
	})
}

// ResyncUserArgs re-syncs each of one member's linked accounts from the household's "load data
// since" date, after it moved earlier.
type ResyncUserArgs struct {
	jobs.ScopedArgs
}

// Kind implements river.JobArgs.
func (ResyncUserArgs) Kind() string { return "finance.resync_user" }

// InsertOpts implements river.JobArgsWithInsertOpts: repeated changes collapse while one is not
// finished yet (a completed one never swallows a later move).
func (ResyncUserArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueBank, MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

// ResyncUserWorker runs ResyncUserArgs.
type ResyncUserWorker struct {
	river.WorkerDefaults[ResyncUserArgs]
	db  DB
	ins Inserter
}

// Work implements river.Worker.
func (w *ResyncUserWorker) Work(ctx context.Context, job *river.Job[ResyncUserArgs]) error {
	return jobs.InJobScope(ctx, w.db, func(tx pgx.Tx) error {
		ids, err := syncableAccounts(ctx, tx)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if _, err := w.ins.InsertTx(ctx, tx, SyncAccountArgs{ScopedArgs: job.Args.ScopedArgs, AccountID: id, FromStart: true}, nil); err != nil {
				return err
			}
		}
		return nil
	})
}

// householdMembers enumerates one household's members for fan-out: ids only.
const householdMembers = `SELECT id, id, household_id FROM users WHERE household_id = $1`

// HistoryHandler reacts to identity.household_updated: when the "load data since" date moved
// earlier, each member of the household gets a ResyncUserArgs in their own scope. The members'
// bank connections are private, so they are found later in each member's scope; the system path
// only lists the members (§9.1).
type HistoryHandler struct {
	db  SystemDB
	ins jobs.ManyInserter
}

// Name implements events.Handler.
func (h *HistoryHandler) Name() string { return "finance.history_start" }

// HandleEvent implements events.Handler. Idempotent: the jobs are unique for ten minutes and a
// re-sync stores nothing twice.
func (h *HistoryHandler) HandleEvent(ctx context.Context, e events.Event) error {
	if !identport.MovedEarlier(e) {
		return nil
	}
	return h.db.AsSystem(ctx, "finance: re-sync bank accounts from the earlier load-data-since date, per member", func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, householdMembers, e.HouseholdID)
		if err != nil {
			return err
		}
		targets, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (jobs.Target, error) {
			var t jobs.Target
			err := r.Scan(&t.ID, &t.Scope.UserID, &t.Scope.HouseholdID)
			return t, err
		})
		if err != nil || len(targets) == 0 {
			return err
		}
		params := make([]river.InsertManyParams, len(targets))
		for i, t := range targets {
			params[i] = river.InsertManyParams{Args: ResyncUserArgs{ScopedArgs: jobs.Scoped(t.Scope)}}
		}
		_, err = h.ins.InsertManyTx(ctx, tx, params)
		return err
	})
}

// PeriodicUpkeepArgs is the daily upkeep: one UpkeepUserArgs per member.
type PeriodicUpkeepArgs struct{}

// Kind implements river.JobArgs.
func (PeriodicUpkeepArgs) Kind() string { return "finance.periodic_upkeep" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (PeriodicUpkeepArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 1,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Hour}}
}

// PeriodicUpkeepWorker fans out.
type PeriodicUpkeepWorker struct {
	river.WorkerDefaults[PeriodicUpkeepArgs]
	db  SystemDB
	ins jobs.ManyInserter
}

// Work implements river.Worker.
func (w *PeriodicUpkeepWorker) Work(ctx context.Context, _ *river.Job[PeriodicUpkeepArgs]) error {
	_, err := jobs.FanOut(ctx, w.db, w.ins, "finance: daily consent check per member", fanOutUsers,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return UpkeepUserArgs{ScopedArgs: jobs.Scoped(t.Scope)}, nil
		})
	return err
}

// UpkeepUserArgs checks one member's consents (expiry reminder 14 days ahead), drops their expired
// statement uploads (uploads.go), fills SEPA creditor ids and mandates read from their bookings'
// purposes, derives names of their nameless bookings, sweeps their uncategorised transactions,
// re-pairs bookings between own accounts and re-runs receipt matching.
// It runs on start too, which makes it the backfill of names and matches after a deploy.
type UpkeepUserArgs struct {
	jobs.ScopedArgs
}

// Kind implements river.JobArgs.
func (UpkeepUserArgs) Kind() string { return "finance.upkeep_user" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (UpkeepUserArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Hour}}
}

// UpkeepUserWorker runs UpkeepUserArgs.
type UpkeepUserWorker struct {
	river.WorkerDefaults[UpkeepUserArgs]
	db   DB
	bank *Bank
	ins  Inserter
	pub  events.Publisher
}

// Work implements river.Worker.
func (w *UpkeepUserWorker) Work(ctx context.Context, job *river.Job[UpkeepUserArgs]) error {
	if err := w.bank.CheckConsents(ctx, job.Args.Scope()); err != nil {
		return err
	}
	return jobs.InJobScope(ctx, w.db, func(tx pgx.Tx) error {
		if _, err := deleteExpiredUploads(ctx, tx, time.Now()); err != nil {
			return err
		}
		if _, err := fillSEPARefs(ctx, tx); err != nil {
			return err
		}
		if _, err := repairWalletMerchants(ctx, tx); err != nil {
			return err
		}
		if _, err := flagModelTransfers(ctx, tx); err != nil {
			return err
		}
		if w.pub != nil {
			if _, err := refreshNames(ctx, tx, w.pub, job.Args.Scope()); err != nil {
				return err
			}
		}
		if _, err := w.ins.InsertTx(ctx, tx, CategorizeArgs{ScopedArgs: job.Args.ScopedArgs}, nil); err != nil {
			return err
		}
		// Pairing between own accounts (and the account kinds it guesses): the backfill of existing
		// bookings after a deploy, and a daily re-check.
		if err := queuePair(ctx, w.ins, tx, job.Args.Scope(), nil); err != nil {
			return err
		}
		if _, err := w.ins.InsertTx(ctx, tx, FeedHealthArgs{ScopedArgs: job.Args.ScopedArgs}, nil); err != nil {
			return err
		}
		_, err := w.ins.InsertTx(ctx, tx, MatchReceiptsArgs{ScopedArgs: job.Args.ScopedArgs}, nil)
		return err
	})
}

// dailyAt is a periodic schedule firing at fixed local times of day.
type dailyAt struct {
	loc   *time.Location
	times [][2]int // hour, minute
}

// Next implements river.PeriodicSchedule.
func (d dailyAt) Next(t time.Time) time.Time {
	local := t.In(d.loc)
	var best time.Time
	for day := 0; day < 2; day++ {
		for _, hm := range d.times {
			c := time.Date(local.Year(), local.Month(), local.Day()+day, hm[0], hm[1], 0, 0, d.loc)
			if c.After(t) && (best.IsZero() || c.Before(best)) {
				best = c
			}
		}
	}
	return best
}

// Scheduled sync twice a day (§9.6: at most two unattended syncs per account), consent upkeep
// once, in the household's zone.
func periodicJobs(loc *time.Location) []*river.PeriodicJob {
	return []*river.PeriodicJob{
		river.NewPeriodicJob(dailyAt{loc: loc, times: [][2]int{{6, 15}, {18, 15}}},
			func() (river.JobArgs, *river.InsertOpts) { return PeriodicSyncArgs{}, nil }, nil),
		river.NewPeriodicJob(dailyAt{loc: loc, times: [][2]int{{7, 30}}},
			func() (river.JobArgs, *river.InsertOpts) { return PeriodicUpkeepArgs{}, nil },
			&river.PeriodicJobOpts{RunOnStart: true}),
	}
}
