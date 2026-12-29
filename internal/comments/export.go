package comments

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// exportBatch is how many threads one Each call reads per transaction.
const exportBatch = 200

// ExportThread is a thread with its comments and requests, as the archive export (§9.61) writes it.
type ExportThread struct {
	Thread   Thread
	Comments []Comment
	Requests []Request
}

// Each calls fn for every thread the member sees (under RLS: the member's own private threads and the
// household threads of records the member can still see), in id order, with all its comments and
// requests. Threads without a comment or request are skipped. fn runs outside the read transaction.
func (s *Service) Each(ctx context.Context, sc scope.Scope, fn func(ExportThread) error) error {
	after := uuid.Nil
	for {
		var batch []ExportThread
		err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			ts, err := collectThreads(tx.Query(ctx, `SELECT `+threadColumns+` FROM comment_threads t
				WHERE t.id > $1 AND (EXISTS (SELECT 1 FROM comments c WHERE c.thread_id = t.id)
				                  OR EXISTS (SELECT 1 FROM comment_requests q WHERE q.thread_id = t.id))
				ORDER BY t.id LIMIT $2`, after, exportBatch))
			if err != nil || len(ts) == 0 {
				return err
			}
			ids := make([]uuid.UUID, len(ts))
			for i, t := range ts {
				ids[i] = t.ID
			}
			cs, err := threadComments(ctx, tx, ids)
			if err != nil {
				return err
			}
			qs, err := threadRequests(ctx, tx, ids)
			if err != nil {
				return err
			}
			batch = make([]ExportThread, len(ts))
			for i, t := range ts {
				batch[i] = ExportThread{Thread: t, Comments: cs[t.ID], Requests: qs[t.ID]}
			}
			return nil
		})
		if err != nil {
			return err
		}
		for _, t := range batch {
			if err := fn(t); err != nil {
				return err
			}
		}
		if len(batch) < exportBatch {
			return nil
		}
		after = batch[len(batch)-1].Thread.ID
	}
}
