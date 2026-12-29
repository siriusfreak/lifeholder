package retention

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
)

// ClearArgs clears the paper location of the owner's document after the other member shredded the
// shared paper (runs in the owner's scope). Ids only (§9.2).
type ClearArgs struct {
	jobs.ScopedArgs
	DocumentID uuid.UUID `json:"document_id"`
}

// Kind implements river.JobArgs.
func (ClearArgs) Kind() string { return "retention.clear_location" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (ClearArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 5, UniqueOpts: river.UniqueOpts{ByArgs: true}}
}

// ClearWorker runs ClearArgs.
type ClearWorker struct {
	river.WorkerDefaults[ClearArgs]
	svc *Service
}

// Timeout implements river.Worker.
func (w *ClearWorker) Timeout(*river.Job[ClearArgs]) time.Duration { return time.Minute }

// Work implements river.Worker.
func (w *ClearWorker) Work(ctx context.Context, job *river.Job[ClearArgs]) error {
	if err := w.svc.clearLocation(ctx, job.Args.Scope(), job.Args.DocumentID); err != nil {
		return jobs.Safe("retention: clearing the paper location failed", err)
	}
	return nil
}
