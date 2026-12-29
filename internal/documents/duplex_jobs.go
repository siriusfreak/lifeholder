package documents

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The duplex backfill (§9.69): scans that arrived before the detector existed (or while it was
// off) are looked at once a day and on start, the last duplexBackfillDays of each member's scanner
// output. It only proposes; nothing is merged without the owner.

const (
	duplexBackfillDays  = 14
	duplexBackfillBatch = 60
)

// DuplexBackfillArgs queues the detector for one member's recent scans. Ids only.
type DuplexBackfillArgs struct {
	jobs.ScopedArgs
}

// Kind implements river.JobArgs.
func (DuplexBackfillArgs) Kind() string { return "documents.duplex_backfill" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (DuplexBackfillArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, Priority: 4, MaxAttempts: 2,
		UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Hour}}
}

// DuplexBackfillWorker runs DuplexBackfillArgs.
type DuplexBackfillWorker struct {
	river.WorkerDefaults[DuplexBackfillArgs]
	svc *Service
}

// Timeout implements river.Worker.
func (w *DuplexBackfillWorker) Timeout(*river.Job[DuplexBackfillArgs]) time.Duration {
	return time.Minute
}

// Work implements river.Worker.
func (w *DuplexBackfillWorker) Work(ctx context.Context, job *river.Job[DuplexBackfillArgs]) error {
	_, err := w.svc.queueDuplexBackfill(ctx, job.Args.Scope(), time.Now().AddDate(0, 0, -duplexBackfillDays))
	return err
}

// queueDuplexBackfill queues the detector for the member's live, unpaired scans since since.
func (s *Service) queueDuplexBackfill(ctx context.Context, sc scope.Scope, since time.Time) (int, error) {
	n := 0
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		prof, err := loadProfile(ctx, tx)
		if err != nil || !prof.Enabled {
			return err
		}
		srcs := make([]string, len(prof.Sources))
		for i, x := range prof.Sources {
			srcs[i] = string(x)
		}
		rows, err := tx.Query(ctx, `SELECT d.id, d.filename FROM documents d
			WHERE d.owner_id = lh_user_id() AND d.mime_type = 'application/pdf' AND d.source = ANY($1)
			  AND d.status NOT IN ('split', 'merged', 'needs_password') AND d.created_at >= $2
			  AND NOT EXISTS (SELECT 1 FROM document_duplex_pairs p WHERE p.fronts_id = d.id OR p.backs_id = d.id OR p.merged_id = d.id)
			  AND NOT EXISTS (SELECT 1 FROM evidence_links l WHERE l.from_kind = 'document' AND l.from_id = d.id
			                  AND l.role IN ('split_from', 'merged_from'))
			ORDER BY d.created_at DESC LIMIT $3`, srcs, since, 8*duplexBackfillBatch)
		if err != nil {
			return err
		}
		defer rows.Close()
		var ids []uuid.UUID
		for rows.Next() {
			var id uuid.UUID
			var name string
			if err := rows.Scan(&id, &name); err != nil {
				return err
			}
			// Scanner output by name only (the pattern is a Go expression, matched here).
			if prof.scanName(name) && len(ids) < duplexBackfillBatch {
				ids = append(ids, id)
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, id := range ids {
			if _, err := s.jobs.InsertTx(ctx, tx, DuplexArgs{ScopedArgs: jobs.Scoped(sc), DocumentID: id}, nil); err != nil {
				return err
			}
			n++
		}
		return nil
	})
	return n, err
}

// DuplexPeriodicArgs fans the backfill out to the members with documents.
type DuplexPeriodicArgs struct{}

// Kind implements river.JobArgs.
func (DuplexPeriodicArgs) Kind() string { return "documents.duplex_periodic" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (DuplexPeriodicArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 1, UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Hour}}
}

// DuplexPeriodicWorker runs DuplexPeriodicArgs (system path: ids and status only).
type DuplexPeriodicWorker struct {
	river.WorkerDefaults[DuplexPeriodicArgs]
	kit *paperKit
}

// Timeout implements river.Worker.
func (w *DuplexPeriodicWorker) Timeout(*river.Job[DuplexPeriodicArgs]) time.Duration {
	return time.Minute
}

// Work implements river.Worker.
func (w *DuplexPeriodicWorker) Work(ctx context.Context, _ *river.Job[DuplexPeriodicArgs]) error {
	if w.kit == nil || w.kit.system == nil || w.kit.many == nil {
		return nil
	}
	_, err := jobs.FanOut(ctx, w.kit.system, w.kit.many, "documents: duplex backfill per member",
		`SELECT DISTINCT ON (owner_id) id, owner_id, household_id FROM documents
		 WHERE status = 'extracted' ORDER BY owner_id, id`,
		func(t jobs.Target) (river.JobArgs, *river.InsertOpts) {
			return DuplexBackfillArgs{ScopedArgs: jobs.Scoped(t.Scope)}, nil
		})
	return err
}

func duplexPeriodic() *river.PeriodicJob {
	return river.NewPeriodicJob(every(24*time.Hour),
		func() (river.JobArgs, *river.InsertOpts) { return DuplexPeriodicArgs{}, nil }, &river.PeriodicJobOpts{RunOnStart: true})
}

// DuplexApplyArgs merges (or, Undo, splits back) a pair on behalf of an approved agent proposal
// (§9.69): blob work does not belong in the actions transaction. Ids only.
type DuplexApplyArgs struct {
	jobs.ScopedArgs
	PairID     uuid.UUID `json:"pair_id"`
	ProposalID uuid.UUID `json:"proposal_id"`
	Undo       bool      `json:"undo,omitempty"`
}

// Kind implements river.JobArgs.
func (DuplexApplyArgs) Kind() string { return "documents.duplex_merge" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (DuplexApplyArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueDefault, MaxAttempts: 3, UniqueOpts: river.UniqueOpts{ByArgs: true}}
}

// DuplexApplyWorker runs DuplexApplyArgs.
type DuplexApplyWorker struct {
	river.WorkerDefaults[DuplexApplyArgs]
	svc *Service
}

// Timeout implements river.Worker.
func (w *DuplexApplyWorker) Timeout(*river.Job[DuplexApplyArgs]) time.Duration {
	return 5 * time.Minute
}

// Work implements river.Worker.
func (w *DuplexApplyWorker) Work(ctx context.Context, job *river.Job[DuplexApplyArgs]) error {
	sc := job.Args.Scope()
	var err error
	if job.Args.Undo {
		_, err = w.svc.UndoDuplex(ctx, sc, job.Args.PairID)
	} else {
		var p DuplexPair
		if p, err = w.svc.DuplexPairOf(ctx, sc, job.Args.PairID); err == nil {
			_, _, err = w.svc.mergeDuplex(ctx, sc, p.ID, DuplexPlan{Order: p.Order, DropBacks: p.DropBacks, RotateBacks: p.RotateBacks,
				proposal: job.Args.ProposalID})
		}
	}
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrPairState), errors.Is(err, ErrStale), errors.Is(err, ErrRetired),
		errors.Is(err, ErrHasParts), errors.Is(err, ErrInvalid):
		return river.JobCancel(jobs.Safe("duplex merge", err))
	}
	return jobs.Safe("duplex merge", err)
}
