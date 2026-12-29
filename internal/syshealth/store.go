package syshealth

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// scanWindow is how far back the river_job rows are read: River keeps finished jobs a day and
// discarded ones a week.
const scanWindow = 8 * 24 * time.Hour

// perPartition bounds the rows read per (kind, subject, state): the newest success and the latest
// failed jobs of each account are what the status needs, so a burst of one kind (a mail backfill,
// embeddings) cannot push another kind's failures or last success out of view. scanCap is only a
// safety bound on the whole read.
const (
	perPartition = 25
	scanCap      = 20000
)

// attemptError is one entry of river_job.errors (the redacted message only; never the trace).
type attemptError struct {
	At    time.Time `json:"at"`
	Error string    `json:"error"`
}

// jobRow is a river_job row as the scan sees it: no args.
type jobRow struct {
	ID          int64
	Kind        string
	Queue       string
	State       string
	Attempt     int
	MaxAttempts int
	FinalizedAt *time.Time
	Errors      []attemptError
	System      bool
	// Subject: a hash of the args' account_id or connection_id ("" without one); never shown.
	Subject string
}

// visibleJobs reads the jobs of the caller (args.user_id = me) and the unscoped system jobs,
// finished after since or not finished. River's tables have no RLS, hence the explicit filter.
func visibleJobs(ctx context.Context, tx pgx.Tx, me string, since time.Time) ([]jobRow, error) {
	rows, err := tx.Query(ctx, `
		WITH v AS (
			SELECT id, kind, queue, state, attempt, max_attempts, finalized_at, errors, NOT (args ? 'user_id') AS system,
			       COALESCE(left(md5(COALESCE(args->>'account_id', args->>'connection_id')), 16), '') AS subject
			  FROM river_job
			 WHERE (args->>'user_id' = $1 OR NOT (args ? 'user_id'))
			   AND (finalized_at IS NULL OR finalized_at > $2)
		), r AS (
			SELECT v.*, row_number() OVER (PARTITION BY kind, subject, state ORDER BY id DESC) AS rn FROM v
		)
		SELECT id, kind, queue, state::text, attempt, max_attempts, finalized_at,
		       COALESCE((SELECT jsonb_agg(jsonb_build_object('at', e->'at', 'error', e->'error'))
		                   FROM unnest(errors) AS e), '[]'::jsonb),
		       system, subject
		  FROM r
		 WHERE rn <= $3
		 ORDER BY id DESC
		 LIMIT $4`, me, since, perPartition, scanCap)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []jobRow
	for rows.Next() {
		var j jobRow
		var raw []byte
		if err := rows.Scan(&j.ID, &j.Kind, &j.Queue, &j.State, &j.Attempt, &j.MaxAttempts, &j.FinalizedAt, &raw, &j.System,
			&j.Subject); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &j.Errors); err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// llmCounts are the visible LLM-queue jobs of the last 24 h: completed ones and failed attempts.
type llmCounts struct{ completed, errors int }

// countLLM counts over every visible LLM-queue job (kinds of a named source excluded, as SourceOf
// does), not the bounded sample visibleJobs reads.
func countLLM(ctx context.Context, tx pgx.Tx, me string, since time.Time) (llmCounts, error) {
	var c llmCounts
	err := tx.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE state = 'completed' AND finalized_at > $2),
		       COALESCE(sum((SELECT count(*) FROM unnest(errors) AS e WHERE (e->>'at')::timestamptz > $2)), 0)
		  FROM river_job
		 WHERE (args->>'user_id' = $1 OR NOT (args ? 'user_id'))
		   AND (finalized_at IS NULL OR finalized_at > $2)
		   AND queue = ANY($3) AND NOT (kind = ANY($4))`, me, since, llmQueues, mappedKinds()).Scan(&c.completed, &c.errors)
	return c, err
}

// ErrRetry: the job is not the caller's (or a system job), or is running or waiting already.
var errNoRetry = errors.New("syshealth: job cannot be retried")

// retryJob makes a failed job available again, as River's JobRetry does (one more attempt when it
// used them all), for the caller's own jobs and system jobs only.
func retryJob(ctx context.Context, tx pgx.Tx, me string, id int64) error {
	tag, err := tx.Exec(ctx, `
		UPDATE river_job
		   SET state = 'available',
		       max_attempts = CASE WHEN attempt >= max_attempts THEN attempt + 1 ELSE max_attempts END,
		       finalized_at = NULL,
		       metadata = metadata - 'cancel_attempted_at',
		       scheduled_at = now()
		 WHERE id = $1
		   AND (args->>'user_id' = $2 OR NOT (args ? 'user_id'))
		   AND (state IN ('discarded', 'cancelled') OR (state = 'retryable' AND cardinality(errors) > 0))`, id, me)
	return retryOutcome(tag, err)
}

// errAlreadyQueued: an identical unique job is queued already.
var errAlreadyQueued = errors.New("syshealth: an identical job is queued already")

func retryOutcome(tag pgconn.CommandTag, err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return errAlreadyQueued
	}
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errNoRetry
	}
	return nil
}

// runNow makes one of the caller's own scheduled jobs on the LLM queues (args.user_id = me; never a
// system job, never the spouse's, never a bank or broker job waiting out a Retry-After) available
// now (§9.67): the job a budget snooze holds runs on the next fetch. A unique conflict (an identical job available already) is errAlreadyQueued.
func runNow(ctx context.Context, tx pgx.Tx, me string, id int64) error {
	tag, err := tx.Exec(ctx, `UPDATE river_job SET scheduled_at = now(), state = 'available'
		WHERE id = $1 AND args->>'user_id' = $2 AND state = 'scheduled' AND queue = ANY($3)`, id, me, llmQueues)
	return retryOutcome(tag, err)
}

func listKinds(ctx context.Context, tx pgx.Tx) (map[string]KindHealth, error) {
	rows, err := tx.Query(ctx, `SELECT kind, source, system, last_success_at, last_failure_at, failures, last_error, subjects
		FROM syshealth_kinds WHERE owner_id = lh_user_id()`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]KindHealth{}
	for rows.Next() {
		var k KindHealth
		var subjects []byte
		if err := rows.Scan(&k.Kind, &k.Source, &k.System, &k.LastSuccessAt, &k.LastFailureAt, &k.Failures, &k.LastError,
			&subjects); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(subjects, &k.Subjects); err != nil {
			return nil, err
		}
		out[k.Kind] = k
	}
	return out, rows.Err()
}

func upsertKind(ctx context.Context, tx pgx.Tx, k KindHealth) error {
	subjects := k.Subjects
	if subjects == nil {
		subjects = map[string]SubjectHealth{}
	}
	raw, err := json.Marshal(subjects)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO syshealth_kinds (owner_id, household_id, kind, source, system, last_success_at,
			last_failure_at, failures, last_error, subjects)
		VALUES (lh_user_id(), lh_household_id(), $1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (owner_id, kind) DO UPDATE SET source = EXCLUDED.source, system = EXCLUDED.system,
			last_success_at = EXCLUDED.last_success_at, last_failure_at = EXCLUDED.last_failure_at,
			failures = EXCLUDED.failures, last_error = EXCLUDED.last_error, subjects = EXCLUDED.subjects`,
		k.Kind, k.Source, k.System, k.LastSuccessAt, k.LastFailureAt, k.Failures, clip(k.LastError), raw)
	return err
}

// alert is an open «source failing» to-do.
type alert struct {
	Source  string
	TaskKey string
}

func listAlerts(ctx context.Context, tx pgx.Tx) (map[string]alert, error) {
	rows, err := tx.Query(ctx, `SELECT source, task_key FROM syshealth_alerts WHERE owner_id = lh_user_id()`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]alert{}
	for rows.Next() {
		var a alert
		if err := rows.Scan(&a.Source, &a.TaskKey); err != nil {
			return nil, err
		}
		out[a.Source] = a
	}
	return out, rows.Err()
}

func insertAlert(ctx context.Context, tx pgx.Tx, a alert) error {
	_, err := tx.Exec(ctx, `INSERT INTO syshealth_alerts (owner_id, household_id, source, task_key)
		VALUES (lh_user_id(), lh_household_id(), $1, $2) ON CONFLICT (owner_id, source) DO NOTHING`, a.Source, a.TaskKey)
	return err
}

func deleteAlert(ctx context.Context, tx pgx.Tx, source string) error {
	_, err := tx.Exec(ctx, `DELETE FROM syshealth_alerts WHERE owner_id = lh_user_id() AND source = $1`, source)
	return err
}

func userLocale(ctx context.Context, tx pgx.Tx) (string, error) {
	var l string
	err := tx.QueryRow(ctx, `SELECT locale FROM users WHERE id = lh_user_id()`).Scan(&l)
	return l, err
}
