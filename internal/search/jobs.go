package search

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"

	"github.com/google/uuid"
)

// IndexArgs re-indexes one record in its owner's scope. Ids only (§9.2). Not unique: an event
// arriving while the record is being indexed must index it again, and an unchanged record costs
// one read.
type IndexArgs struct {
	jobs.ScopedArgs
	SubjectKind string    `json:"subject_kind"`
	SubjectID   uuid.UUID `json:"subject_id"`
}

// Kind implements river.JobArgs.
func (IndexArgs) Kind() string { return "search.index" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (IndexArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 5}
}

// IndexWorker runs IndexArgs.
type IndexWorker struct {
	river.WorkerDefaults[IndexArgs]
	index *Index
}

// Timeout implements river.Worker.
func (w *IndexWorker) Timeout(*river.Job[IndexArgs]) time.Duration { return time.Minute }

// Work implements river.Worker.
func (w *IndexWorker) Work(ctx context.Context, job *river.Job[IndexArgs]) error {
	s, err := scope.Require(ctx)
	if err != nil {
		return jobs.Safe("job has no scope", err)
	}
	_, err = w.index.Index(ctx, s, job.Args.SubjectKind, job.Args.SubjectID)
	if errors.Is(err, ErrForeignChunk) {
		return river.JobCancel(jobs.Safe("chunker returned a foreign chunk", err))
	}
	return err
}

// EmbedArgs embeds one member's pending passages. Unique per member within a minute: an index
// burst (a mail backfill page) queues one embedding run, not one per mail; what arrives while a
// run is busy is picked up by the next run or the sweep.
type EmbedArgs struct {
	jobs.ScopedArgs
}

// Kind implements river.JobArgs.
func (EmbedArgs) Kind() string { return "search.embed" }

// InsertOpts implements river.JobArgsWithInsertOpts. Low priority on the narrow embed queue
// (CPU TEI is the bottleneck, §2).
func (EmbedArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueEmbed, MaxAttempts: 10, Priority: 4,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Minute}}
}

// maxBatchesPerRun is a safety bound; a run normally ends by its time budget (EmbedConfig.RunBudget)
// or when nothing is pending. A run that leaves passages snoozes and continues shortly, which lets
// other queues' work and the other member in between.
const maxBatchesPerRun = 10_000

// busySnooze is how long a run waits after the embedder said it is overloaded.
const busySnooze = 30 * time.Second

// EmbedWorker runs EmbedArgs.
type EmbedWorker struct {
	river.WorkerDefaults[EmbedArgs]
	index *Index

	mu      sync.Mutex
	running map[uuid.UUID]bool // members with a run in progress in this process
}

// Timeout implements river.Worker: the run budget plus one request in flight plus a margin, so a
// run ends on its own and is not cut mid-batch.
func (w *EmbedWorker) Timeout(*river.Job[EmbedArgs]) time.Duration {
	c := w.index.EmbedConfig()
	return c.RunBudget + c.BatchTimeout + time.Minute
}

// claim marks a member's run as in progress; false when one already is (a second job for the
// member would read the same pending passages and embed them twice).
func (w *EmbedWorker) claim(user uuid.UUID) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.running == nil {
		w.running = map[uuid.UUID]bool{}
	}
	if w.running[user] {
		return false
	}
	w.running[user] = true
	return true
}

func (w *EmbedWorker) release(user uuid.UUID) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.running, user)
}

// Work implements river.Worker. Progress is stored per batch, so an error, a timeout or a
// shutdown never redoes finished batches; an embedder outage is retried with River's backoff, an
// overloaded embedder snoozes.
func (w *EmbedWorker) Work(ctx context.Context, _ *river.Job[EmbedArgs]) error {
	s, err := scope.Require(ctx)
	if err != nil {
		return jobs.Safe("job has no scope", err)
	}
	if !w.claim(s.UserID) {
		return nil // the member's other run picks up what is pending
	}
	defer w.release(s.UserID)
	_, more, err := w.index.EmbedPending(ctx, s, maxBatchesPerRun)
	switch {
	case errors.Is(err, ErrEmbedderBusy):
		return river.JobSnooze(busySnooze)
	case err != nil:
		return err
	case more:
		return river.JobSnooze(5 * time.Second)
	}
	return nil
}

// SweepArgs is the periodic job that queues an embedding run per member, for passages indexed
// while the embedder was down or before it was configured.
type SweepArgs struct{}

// Kind implements river.JobArgs.
func (SweepArgs) Kind() string { return "search.embed_sweep" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (SweepArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 1,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: 10 * time.Minute}}
}

// SystemDB is the part of db.DB the sweep's fan-out needs.
type SystemDB interface {
	AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error
}

// SweepWorker enumerates members on the system path (user ids only); each member's run looks
// for pending passages in their own scope.
type SweepWorker struct {
	river.WorkerDefaults[SweepArgs]
	db  SystemDB
	ins jobs.ManyInserter
}

// Work implements river.Worker.
func (w *SweepWorker) Work(ctx context.Context, _ *river.Job[SweepArgs]) error {
	_, err := jobs.FanOut(ctx, w.db, w.ins, "search: embedding sweep per member",
		`SELECT id, id, household_id FROM users`,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return EmbedArgs{ScopedArgs: jobs.Scoped(t.Scope)}, nil
		})
	return err
}

// SweepPeriod is how often pending passages are looked for.
const SweepPeriod = 15 * time.Minute

// PeriodicSweep is the periodic job definition.
func PeriodicSweep() *river.PeriodicJob {
	return river.NewPeriodicJob(river.PeriodicInterval(SweepPeriod),
		func() (river.JobArgs, *river.InsertOpts) { return SweepArgs{}, nil },
		&river.PeriodicJobOpts{RunOnStart: true})
}

// EventHandler queues re-indexing for every event about a record kind that has a chunker: a new,
// changed, extracted, re-shared or deleted record is re-chunked from its current row, so the
// index follows visibility changes and deletes without per-kind rules. The dispatcher calls it
// in the event owner's scope.
type EventHandler struct {
	db       DB
	chunkers Chunkers
	ins      Inserter
}

var _ events.Handler = (*EventHandler)(nil)

// Name implements events.Handler.
func (h *EventHandler) Name() string { return "search.index" }

// HandleEvent implements events.Handler.
func (h *EventHandler) HandleEvent(ctx context.Context, e events.Event) error {
	if _, ok := h.chunkers.Chunker(e.SubjectKind); !ok {
		return nil
	}
	s := scope.Scope{UserID: e.OwnerID, HouseholdID: e.HouseholdID}
	return h.db.InScope(ctx, s, func(tx pgx.Tx) error {
		_, err := h.ins.InsertTx(ctx, tx, IndexArgs{ScopedArgs: jobs.Scoped(s), SubjectKind: e.SubjectKind, SubjectID: e.SubjectID}, nil)
		return err
	})
}
