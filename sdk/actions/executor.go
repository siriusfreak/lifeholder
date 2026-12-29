package actions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// ExecuteArgs runs an approved proposal on the actions queue.
type ExecuteArgs struct {
	jobs.ScopedArgs
	ProposalID uuid.UUID `json:"proposal_id"`
}

// Kind implements river.JobArgs.
func (ExecuteArgs) Kind() string { return "actions.execute" }

// InsertOpts implements river.JobArgsWithInsertOpts. Unique by args: approving twice (double
// click, retried request) still executes once.
func (ExecuteArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueActions, MaxAttempts: 5, UniqueOpts: river.UniqueOpts{ByArgs: true}}
}

// RevertArgs reverts an executed proposal.
type RevertArgs struct {
	jobs.ScopedArgs
	ProposalID uuid.UUID `json:"proposal_id"`
}

// Kind implements river.JobArgs.
func (RevertArgs) Kind() string { return "actions.revert" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (RevertArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueActions, MaxAttempts: 5, UniqueOpts: river.UniqueOpts{ByArgs: true}}
}

// Executor works ExecuteArgs. The proposal row is locked FOR UPDATE for the duration, so two
// workers can never execute the same proposal concurrently, and the status is checked first, so a
// retried job after a successful commit is a no-op.
type Executor struct {
	river.WorkerDefaults[ExecuteArgs]
	db       ScopedDB
	registry *Registry
	p        *Proposals
	logger   *slog.Logger
}

// NewExecutor builds the worker over the proposals service (its events, its revert path).
func NewExecutor(p *Proposals, logger *slog.Logger) *Executor {
	return &Executor{db: p.db, registry: p.registry, p: p, logger: logger}
}

// Timeout implements river.Worker.
func (e *Executor) Timeout(*river.Job[ExecuteArgs]) time.Duration { return 2 * time.Minute }

// Work implements river.Worker.
func (e *Executor) Work(ctx context.Context, job *river.Job[ExecuteArgs]) error {
	err := jobs.InJobScope(ctx, e.db, func(tx pgx.Tx) error {
		pr, err := lock(ctx, tx, job.Args.ProposalID)
		if err != nil {
			return err
		}
		if pr.Status != StatusApproved {
			// Executed already (retry after commit), or rejected/reverted meanwhile.
			e.logger.InfoContext(ctx, "action skipped", "proposal_id", pr.ID, "status", pr.Status)
			return nil
		}
		result, err := e.registry.exec(ctx, tx, pr)
		if errors.Is(err, ErrUnknownKind) {
			return river.JobCancel(err)
		}
		if err != nil {
			return err
		}
		// A plan approved in the app runs only while it still is what its preview showed, whatever
		// made it (AGENT-FIRST §4: the same guarantees for every origin).
		if len(pr.PreviewDigest) > 0 {
			d, err := Digest(result)
			if err != nil {
				return err
			}
			if !bytes.Equal(d, pr.PreviewDigest) {
				return errStale{fresh: result}
			}
		}
		return e.p.markExecuted(ctx, tx, pr, result)
	})
	if errors.As(err, new(errStale)) {
		e.logger.InfoContext(ctx, "action stale", "proposal_id", job.Args.ProposalID)
		return jobs.InJobScope(ctx, e.db, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE proposed_actions SET status = 'failed', error = 'stale_plan'
				WHERE id = $1 AND status = 'approved'`, job.Args.ProposalID)
			return err
		})
	}
	var cancel *rivertype.JobCancelError
	if err == nil || (job.Attempt < job.MaxAttempts && !errors.As(err, &cancel)) {
		return err
	}
	// Last attempt: record the failure (redacted) so the UI shows it, in a fresh transaction
	// because the execution one rolled back.
	msg := jobs.Redact(err).Error()
	if ferr := jobs.InJobScope(ctx, e.db, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE proposed_actions SET status = 'failed', error = $2 WHERE id = $1 AND status = 'approved'`, job.Args.ProposalID, msg)
		return err
	}); ferr != nil {
		return errors.Join(err, ferr)
	}
	return err
}

// Reverter works RevertArgs: the revert the REST API enqueues, through the one revert path.
type Reverter struct {
	river.WorkerDefaults[RevertArgs]
	p *Proposals
}

// NewReverter builds the worker.
func NewReverter(p *Proposals) *Reverter { return &Reverter{p: p} }

// Timeout implements river.Worker.
func (r *Reverter) Timeout(*river.Job[RevertArgs]) time.Duration { return 2 * time.Minute }

// Work implements river.Worker.
func (r *Reverter) Work(ctx context.Context, job *river.Job[RevertArgs]) error {
	s, err := scope.Require(ctx)
	if err != nil {
		return jobs.Safe("job has no scope", err)
	}
	return jobs.InJobScope(ctx, r.p.db, func(tx pgx.Tx) error {
		pr, err := lock(ctx, tx, job.Args.ProposalID)
		if err != nil {
			return err
		}
		if pr.Status != StatusExecuted {
			return nil
		}
		_, _, err = r.p.revertLocked(ctx, tx, pr, s, s.UserID)
		if errors.Is(err, ErrUnknownKind) {
			return river.JobCancel(err)
		}
		return err
	})
}

// exec is the one execution core of the actions job and of an MCP apply (§9.67): the proposal's
// action runs in tx, in the proposal owner's scope, with the proposal id as idempotency key.
func (r *Registry) exec(ctx context.Context, tx pgx.Tx, pr Proposal) (json.RawMessage, error) {
	action, ok := r.Get(pr.Kind)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrUnknownKind, pr.Kind)
	}
	result, err := action.Execute(ctx, runOf(pr, tx))
	if err != nil {
		return nil, err
	}
	if len(result) == 0 {
		result = json.RawMessage(`{}`)
	}
	return result, nil
}

func runOf(pr Proposal, tx pgx.Tx) Run {
	return Run{ProposalID: pr.ID, Scope: jobs.ScopedArgs{UserID: pr.OwnerID, HouseholdID: pr.HouseholdID}.Scope(), Params: pr.Params, Tx: tx}
}

// markExecuted stores an executed plan's result and publishes actions.executed.
func (p *Proposals) markExecuted(ctx context.Context, tx pgx.Tx, pr Proposal, result json.RawMessage) error {
	out, err := scan(tx.QueryRow(ctx, `UPDATE proposed_actions SET status = 'executed', result = $2, error = NULL, executed_at = now()
		WHERE id = $1 RETURNING `+columns, pr.ID, result))
	if err != nil {
		return err
	}
	return p.publish(ctx, tx, out, KindExecuted, "action:"+pr.ID.String())
}

// lock reads the proposal FOR UPDATE; only the owner's rows are lockable under RLS.
func lock(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Proposal, error) {
	pr, err := scan(tx.QueryRow(ctx, `SELECT `+columns+` FROM proposed_actions WHERE id = $1 AND owner_id = lh_user_id() FOR UPDATE`, id))
	if errors.Is(err, ErrNotFound) {
		return Proposal{}, river.JobCancel(err)
	}
	return pr, err
}

// Register adds the executor and reverter of p to a jobs registry.
func Register(r jobs.Registry, p *Proposals, logger *slog.Logger) error {
	if err := jobs.AddWorker(r, NewExecutor(p, logger)); err != nil {
		return err
	}
	return jobs.AddWorker(r, NewReverter(p))
}
