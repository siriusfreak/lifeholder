package finance

import (
	"context"
	"time"

	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// FeedHealthArgs runs the bank feed checks over one member's own accounts (queued by the daily
// upkeep, which also runs on start: the backfill after a deploy). Ids only.
type FeedHealthArgs struct {
	jobs.ScopedArgs
}

// Kind implements river.JobArgs.
func (FeedHealthArgs) Kind() string { return "finance.feed_health" }

// InsertOpts implements river.JobArgsWithInsertOpts: one queued or running check per member.
func (FeedHealthArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 3,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

// FeedHealthWorker runs FeedHealthArgs.
type FeedHealthWorker struct {
	river.WorkerDefaults[FeedHealthArgs]
	svc *Service
}

// Timeout implements river.Worker.
func (w *FeedHealthWorker) Timeout(*river.Job[FeedHealthArgs]) time.Duration { return 2 * time.Minute }

// Work implements river.Worker.
func (w *FeedHealthWorker) Work(ctx context.Context, job *river.Job[FeedHealthArgs]) error {
	if err := w.svc.CheckFeedHealth(ctx, job.Args.Scope()); err != nil {
		return jobs.Safe("bank feed check failed", err)
	}
	return nil
}

// feedHealthReader serves port.FeedHealth.
type feedHealthReader struct{ svc *Service }

var _ port.FeedHealth = feedHealthReader{}

// AccountHealth implements port.FeedHealth.
func (r feedHealthReader) AccountHealth(ctx context.Context, s scope.Scope) ([]port.AccountHealth, error) {
	hs, err := r.svc.FeedHealth(ctx, s)
	if err != nil {
		return nil, err
	}
	out := make([]port.AccountHealth, len(hs))
	for i, h := range hs {
		out[i] = port.AccountHealth{AccountID: h.AccountID, OwnerID: h.OwnerID, Shared: h.Shared,
			Status: string(h.Status), CheckedAt: h.CheckedAt, Balance: h.Reported, BalanceAt: h.ReportedAt,
			Drift: h.Drift, LastSyncedAt: h.LastSyncedAt, StaleSince: h.StaleSince,
			Reliable: h.Status != HealthStale && h.Status != HealthDrift}
	}
	return out, nil
}
