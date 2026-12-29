package syshealth

import (
	"context"
	"log/slog"
	"time"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// ScanArgs scans one member's jobs (Service.Scan) in their scope. Ids only (§9.2).
type ScanArgs struct {
	jobs.ScopedArgs
}

// Kind implements river.JobArgs.
func (ScanArgs) Kind() string { return "syshealth.scan" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (ScanArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 2,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: []rivertype.JobState{rivertype.JobStateAvailable,
			rivertype.JobStatePending, rivertype.JobStateRunning, rivertype.JobStateRetryable, rivertype.JobStateScheduled}}}
}

// Scanner is the part of Service the worker needs.
type Scanner interface {
	Scan(ctx context.Context, sc scope.Scope) (ScanResult, error)
}

// ScanWorker runs ScanArgs.
type ScanWorker struct {
	river.WorkerDefaults[ScanArgs]
	svc    Scanner
	logger *slog.Logger
}

// Timeout implements river.Worker: one bounded read of river_job and a few upserts.
func (w *ScanWorker) Timeout(*river.Job[ScanArgs]) time.Duration { return time.Minute }

// Work implements river.Worker.
func (w *ScanWorker) Work(ctx context.Context, job *river.Job[ScanArgs]) error {
	res, err := w.svc.Scan(ctx, job.Args.Scope())
	if err != nil {
		return jobs.Safe("source health scan failed", err)
	}
	if res.Changed+res.Alerted+res.Cleared > 0 {
		w.logger.InfoContext(ctx, "syshealth: scanned", "kinds", res.Kinds, "changed", res.Changed, "alerted", res.Alerted,
			"cleared", res.Cleared)
	}
	return nil
}

// PeriodicArgs fans out one ScanArgs per member; every scanEvery and on start.
type PeriodicArgs struct{}

// Kind implements river.JobArgs.
func (PeriodicArgs) Kind() string { return "syshealth.periodic" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (PeriodicArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 1,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: 5 * time.Minute}}
}

// PeriodicWorker fans out.
type PeriodicWorker struct {
	river.WorkerDefaults[PeriodicArgs]
	db  ModuleDB
	ins jobs.ManyInserter
}

// Timeout implements river.Worker.
func (w *PeriodicWorker) Timeout(*river.Job[PeriodicArgs]) time.Duration { return time.Minute }

// Work implements river.Worker.
func (w *PeriodicWorker) Work(ctx context.Context, _ *river.Job[PeriodicArgs]) error {
	_, err := jobs.FanOut(ctx, w.db, w.ins, "syshealth: scan per member",
		`SELECT id, id, household_id FROM users`,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return ScanArgs{ScopedArgs: jobs.Scoped(t.Scope)}, nil
		})
	return err
}

// scanEvery is the scan cycle: a failure becomes a remembered row and, after alertAfter attempts,
// a to-do within one cycle (the page itself reads River live).
const scanEvery = 15 * time.Minute

func periodicJobs() []*river.PeriodicJob {
	return []*river.PeriodicJob{river.NewPeriodicJob(river.PeriodicInterval(scanEvery),
		func() (river.JobArgs, *river.InsertOpts) { return PeriodicArgs{}, nil }, &river.PeriodicJobOpts{RunOnStart: true})}
}
