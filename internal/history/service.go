package history

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/clock"
	plhistory "github.com/siriusfreak/lifeholder/sdk/history"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Service holds the use cases.
type Service struct {
	db     DB
	clock  clock.Clock
	logger *slog.Logger
}

// NewService builds the use cases.
func NewService(db DB, c clock.Clock, logger *slog.Logger) *Service {
	if c == nil {
		c = clock.System{}
	}
	return &Service{db: db, clock: c, logger: logger}
}

// RecordHistory lists the changes of one record the caller sees, newest first.
func (s *Service) RecordHistory(ctx context.Context, sc scope.Scope, table string, id uuid.UUID, limit int) ([]Change, error) {
	if !IsTable(table) {
		return nil, fmt.Errorf("%w: table %q has no history", ErrInvalid, table)
	}
	limit = clamp(limit, 100, 500)
	var out []Change
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, err = recordChanges(ctx, tx, table, id, limit)
		return err
	})
	return out, err
}

// Runs lists recent runs among the rows the caller sees.
func (s *Service) Runs(ctx context.Context, sc scope.Scope, f RunFilter) ([]Run, error) {
	f.Days = clamp(f.Days, 30, 730)
	f.Limit = clamp(f.Limit, 50, 200)
	if f.Actor != "" && !slices.Contains(plhistory.Kinds, plhistory.Kind(f.Actor)) {
		return nil, fmt.Errorf("%w: actor %q", ErrInvalid, f.Actor)
	}
	var out []Run
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, err = listRuns(ctx, tx, f, s.clock.Now())
		return err
	})
	return out, err
}

// Run returns a run with its changes and what a revert would do now (computed by reverting in a
// transaction that is rolled back).
func (s *Service) Run(ctx context.Context, sc scope.Scope, run uuid.UUID) (RunDetail, error) {
	var d RunDetail
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if d.Run, err = getRun(ctx, tx, run); err != nil {
			return err
		}
		if d.Items, err = runChanges(ctx, tx, run, MaxRunItems+1); err != nil {
			return err
		}
		if len(d.Items) > MaxRunItems {
			d.Items, d.Truncated = d.Items[:MaxRunItems], true
		}
		return nil
	})
	if err != nil {
		return RunDetail{}, err
	}
	d.Preview, err = s.revert(ctx, sc, run, true)
	if errors.Is(err, ErrTooLarge) {
		// Listed, but not revertable in one go: said so, not shown as "nothing to revert".
		d.TooLarge = true
		return d, nil
	}
	return d, err
}

// Revert restores the old values of the run's records where nothing changed them since.
func (s *Service) Revert(ctx context.Context, sc scope.Scope, run uuid.UUID) (RevertResult, error) {
	res, err := s.revert(ctx, sc, run, false)
	if err == nil {
		s.logger.InfoContext(ctx, "history: run reverted", "run_id", run, "reverted", res.Reverted,
			"conflicts", len(res.Conflicts), "skipped", res.Skipped)
	}
	return res, err
}

func (s *Service) revert(ctx context.Context, sc scope.Scope, run uuid.UUID, dry bool) (RevertResult, error) {
	var res RevertResult
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		changes, err := runChanges(ctx, tx, run, maxRevertChanges)
		if err != nil {
			return err
		}
		if len(changes) == 0 {
			return ErrNotFound
		}
		if len(changes) >= maxRevertChanges {
			// Not all of the run was read: a partial revert would be wrong.
			return ErrTooLarge
		}
		if res, err = revertRun(ctx, tx, changes); err != nil {
			return err
		}
		if dry {
			return errDryRun
		}
		return nil
	})
	if errors.Is(err, errDryRun) {
		err = nil
	}
	return res, err
}

// Prune deletes the caller's own history older than Retention, in bounded batches.
func (s *Service) Prune(ctx context.Context, sc scope.Scope) (int, error) {
	cutoff := s.clock.Now().Add(-Retention)
	var n int
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		n, err = prune(ctx, tx, cutoff, pruneBatch, pruneBatches)
		return err
	})
	return n, err
}

func clamp(v, def, maxV int) int {
	if v <= 0 {
		return def
	}
	return min(v, maxV)
}
