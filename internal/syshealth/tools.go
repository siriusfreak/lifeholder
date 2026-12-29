package syshealth

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/jobctl"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Tool names (§9.67).
const (
	ToolSystemStatus = "system_status"
	ToolRetryJobs    = "retry_jobs"
)

// defaultMailKind: River kinds of the mail module (mail.*) and its Gmail actions (gmail.*).
func defaultMailKind(kind string) bool {
	return strings.HasPrefix(kind, "mail.") || strings.HasPrefix(kind, "gmail.")
}

func (s *Service) isMailKind(kind string) bool {
	if s.mailKind != nil {
		return s.mailKind(kind)
	}
	return defaultMailKind(kind)
}

// Fix is a hint naming the tool (and its arguments) that fixes an item.
type Fix struct {
	Tool string         `json:"tool"`
	Args map[string]any `json:"args,omitempty"`
	Note string         `json:"note,omitempty"`
}

// StatusIn is system_status' input.
type StatusIn struct {
	// Kind narrows the queue and failures to one River job kind.
	Kind string `json:"kind,omitempty" jsonschema:"only this background job kind, e.g. finance.match_receipts"`
}

// QueueCount is the number of jobs of one kind in one state.
type QueueCount struct {
	Kind  string `json:"kind"`
	State string `json:"state"`
	Count int    `json:"count"`
}

// StatusFailure is one recent failed job.
type StatusFailure struct {
	ID          int64     `json:"id"`
	Kind        string    `json:"kind"`
	State       string    `json:"state"`
	Attempt     int       `json:"attempt"`
	MaxAttempts int       `json:"max_attempts"`
	At          time.Time `json:"at"`
	ErrorClass  string    `json:"error_class"`
	System      bool      `json:"system"`
	Fix         []Fix     `json:"fix"`
}

// StatusSource is one source's health.
type StatusSource struct {
	Key           string     `json:"key"`
	Status        string     `json:"status"`
	LastSuccessAt *time.Time `json:"last_success_at,omitempty"`
	LastFailureAt *time.Time `json:"last_failure_at,omitempty"`
	Failures      int        `json:"failures"`
	ErrorClass    string     `json:"error_class,omitempty"`
	StaleAccounts int        `json:"stale_accounts,omitempty"`
}

// StatusBudget is the LLM budget picture: jobs held on the LLM queues and the household's spend.
type StatusBudget struct {
	ScheduledLLMJobs int     `json:"scheduled_llm_jobs"`
	Configured       bool    `json:"configured"`
	SpentTodayUSD    float64 `json:"household_spent_today_usd" jsonschema:"LLM spend today, USD"`
	LimitUSD         float64 `json:"daily_limit_usd" jsonschema:"daily LLM limit, USD"`
	RemainingUSD     float64 `json:"remaining_usd" jsonschema:"LLM budget left today, USD"`
	Exhausted        bool    `json:"exhausted"`
	Note             string  `json:"note,omitempty"`
}

// StatusStuck is a job running for a long time.
type StatusStuck struct {
	ID        int64     `json:"id"`
	Kind      string    `json:"kind"`
	StartedAt time.Time `json:"started_at"`
}

// Integration is one outbound API's health that River's jobs do not show (shipments' carrier
// APIs): whether it is configured and on, a backoff or switch-off, and today's quota.
type Integration struct {
	Key string `json:"key"` // e.g. shipments.dhl_api
	// State: enabled, backoff, disabled (rejected key, challenge page), not_configured or unused
	// (configured, but every carrier it is set for has another adapter).
	State          string     `json:"state"`
	Until          *time.Time `json:"until,omitempty"`
	Reason         string     `json:"reason,omitempty"`
	QuotaUsed      int        `json:"quota_used_today,omitempty"`
	QuotaLimit     int        `json:"quota_limit_per_day,omitempty"`
	QuotaRemaining *int       `json:"quota_remaining_today,omitempty"`
	LastOKAt       *time.Time `json:"last_ok_at,omitempty"`
	LastErrorAt    *time.Time `json:"last_error_at,omitempty"`
}

// StatusOut is system_status' result.
type StatusOut struct {
	CheckedAt     time.Time       `json:"checked_at"`
	SchemaVersion int64           `json:"schema_version"`
	Build         string          `json:"build,omitempty"`
	Queue         []QueueCount    `json:"queue"`
	Failures      []StatusFailure `json:"recent_failures"`
	Stuck         []StatusStuck   `json:"stuck_running"`
	Budget        StatusBudget    `json:"llm_budget"`
	Sources       []StatusSource  `json:"sources"`
	Integrations  []Integration   `json:"integrations"`
	MailHidden    bool            `json:"mail_hidden,omitempty"`
	// VocabularyOrphans are stored values no enabled unit registers (ADR 0002 §3), listed when
	// the whole status is asked for (no kind).
	VocabularyOrphans []StatusOrphan `json:"vocabulary_orphans,omitempty"`
	OrphansNote       string         `json:"vocabulary_orphans_note,omitempty"`
}

// stuckAfter: a job running longer than this is reported as stuck.
const stuckAfter = 30 * time.Minute

// failureWindow: the failures system_status lists.
const failureWindow = 24 * time.Hour

// Status is the operator's view of the caller's background work: queue counts per kind and state,
// recent failures with their redacted error class and fix hints, long-running jobs, the LLM budget,
// the schema version and source health. Only the caller's own jobs and the unscoped system jobs
// are read (never the spouse's), and mail kinds only when mail is allowed.
func (s *Service) Status(ctx context.Context, sc scope.Scope, kind string, mailAllowed bool) (StatusOut, error) {
	now := s.now()
	out := StatusOut{CheckedAt: now, Build: s.build, MailHidden: !mailAllowed, Queue: []QueueCount{},
		Failures: []StatusFailure{}, Stuck: []StatusStuck{}, Sources: []StatusSource{}, Integrations: []Integration{}}
	if s.integrations != nil {
		out.Integrations = append(out.Integrations, s.integrations()...)
	}
	hide := func(k string) bool { return (!mailAllowed && s.isMailKind(k)) || (kind != "" && k != kind) }
	var r read
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `SELECT COALESCE(max(version_id), 0) FROM goose_db_version WHERE is_applied`).
			Scan(&out.SchemaVersion); err != nil {
			return err
		}
		me := sc.UserID.String()
		rows, err := tx.Query(ctx, `SELECT kind, state::text, count(*) FROM river_job
			WHERE (args->>'user_id' = $1 OR NOT (args ? 'user_id'))
			  AND (finalized_at IS NULL OR finalized_at > $2)
			GROUP BY kind, state ORDER BY kind, state`, me, now.Add(-failureWindow))
		if err != nil {
			return err
		}
		counts, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (QueueCount, error) {
			var q QueueCount
			return q, r.Scan(&q.Kind, &q.State, &q.Count)
		})
		if err != nil {
			return err
		}
		for _, q := range counts {
			if !hide(q.Kind) {
				out.Queue = append(out.Queue, q)
			}
		}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM river_job
			WHERE (args->>'user_id' = $1 OR NOT (args ? 'user_id')) AND state = 'scheduled' AND queue = ANY($2)`,
			me, llmQueues).Scan(&out.Budget.ScheduledLLMJobs); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT id, kind, attempted_at FROM river_job
			WHERE (args->>'user_id' = $1 OR NOT (args ? 'user_id')) AND state = 'running' AND attempted_at < $2
			ORDER BY id LIMIT 50`, me, now.Add(-stuckAfter))
		if err != nil {
			return err
		}
		stuck, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (StatusStuck, error) {
			var st StatusStuck
			return st, r.Scan(&st.ID, &st.Kind, &st.StartedAt)
		})
		if err != nil {
			return err
		}
		for _, st := range stuck {
			if !hide(st.Kind) {
				out.Stuck = append(out.Stuck, st)
			}
		}
		r, err = s.read(ctx, tx, sc, now)
		return err
	})
	if err != nil {
		return StatusOut{}, err
	}
	triggers := s.triggerSet()
	for _, f := range failedJobs(r.rows) {
		if hide(f.Kind) || now.Sub(f.At) > failureWindow {
			continue
		}
		fix := []Fix{{Tool: ToolRetryJobs, Args: map[string]any{"job_ids": []int64{f.ID}, "state": "failed"}}}
		// A trigger that touches mail (the ELSTER watcher) is named only to a token that may run it.
		if t := triggers.Covering(f.Kind); t != "" && (mailAllowed || !triggerReadsMail(triggers, t)) {
			fix = append(fix, Fix{Tool: jobctl.ToolRunJob, Args: map[string]any{"job": t},
				Note: "starts a fresh run instead of retrying this one (add year or id when the run needs it)"})
		}
		out.Failures = append(out.Failures, StatusFailure{ID: f.ID, Kind: f.Kind, State: f.State, Attempt: f.Attempt,
			MaxAttempts: f.MaxAttempts, At: f.At, ErrorClass: f.Error, System: f.System, Fix: fix})
	}
	out.Budget = s.budget(ctx, out.Budget.ScheduledLLMJobs)
	feed, err := s.feedHealth(ctx, sc)
	if err != nil {
		return StatusOut{}, err
	}
	for _, src := range aggregate(r.kinds, r.alerts, feed, now) {
		if !mailAllowed && src.Key == SourceGmail {
			continue
		}
		if src.Status == StatusIdle && src.Failures == 0 {
			continue
		}
		out.Sources = append(out.Sources, StatusSource{Key: src.Key, Status: src.Status, LastSuccessAt: src.LastSuccessAt,
			LastFailureAt: src.LastFailureAt, Failures: src.Failures, ErrorClass: src.LastError, StaleAccounts: src.StaleAccounts})
	}
	if kind == "" {
		out.VocabularyOrphans, out.OrphansNote = s.statusOrphans(ctx, sc)
	}
	return out, nil
}

// triggerReadsMail reports whether the named run_job trigger touches mail (jobctl.Trigger.Mail).
func triggerReadsMail(set *jobctl.Set, name string) bool {
	t, ok := set.Get(name)
	return ok && t.Mail
}

func (s *Service) budget(ctx context.Context, scheduled int) StatusBudget {
	b := StatusBudget{ScheduledLLMJobs: scheduled}
	if s.llm == nil {
		return b
	}
	b.Configured = true
	b.SpentTodayUSD, b.LimitUSD = s.llm.SpentToday(ctx), s.llm.LimitUSD()
	if b.LimitUSD > 0 {
		b.RemainingUSD = max(0, b.LimitUSD-b.SpentTodayUSD)
		b.Exhausted = b.RemainingUSD <= 0
	}
	if b.Exhausted {
		b.Note = s.budgetNote()
	}
	return b
}

// budgetNote says when the exhausted daily LLM budget refills (midnight in the household's zone).
func (s *Service) budgetNote() string {
	local := s.now().In(s.loc)
	next := time.Date(local.Year(), local.Month(), local.Day()+1, 0, 0, 0, 0, s.loc)
	return fmt.Sprintf("LLM budget exhausted until %s; LLM-queue jobs will be snoozed again until then (the budget is deploy configuration)",
		next.Format("2006-01-02 15:04 MST"))
}

func (s *Service) triggerSet() *jobctl.Set {
	if s.triggers == nil {
		return nil
	}
	return s.triggers()
}

// Retry outcomes per job.
const (
	RetryQueued        = "queued"
	RetryAlreadyQueued = "already_queued"
	RetryNotFound      = "not_found"
	RetryMailRefused   = "mail_not_allowed"
	// RetryRunNowRefused: a scheduled job off the LLM queues (a bank or broker sync waiting out a
	// provider's Retry-After, a periodic job): run-now is only for jobs the LLM budget holds back.
	RetryRunNowRefused = "run_now_not_allowed"
)

// RetryItem is one job's outcome.
type RetryItem struct {
	ID     int64  `json:"id"`
	Kind   string `json:"kind,omitempty"`
	Status string `json:"status"`
}

// RetryOut is retry_jobs' result.
type RetryOut struct {
	Items []RetryItem `json:"items"`
	Note  string      `json:"note,omitempty"`
}

// maxRetry bounds one retry_jobs call.
const maxRetry = 200

// RetryJobs retries failed jobs (discarded, cancelled, retryable with errors: the caller's own and
// system jobs, as the page's retry) or runs the caller's own scheduled jobs now (never system jobs,
// never the spouse's). Without ids, kind selects the matching jobs. Mail kinds need mailAllowed.
func (s *Service) RetryJobs(ctx context.Context, sc scope.Scope, ids []int64, kind, state string, mailAllowed bool) (RetryOut, error) {
	if state != "failed" && state != "scheduled" {
		return RetryOut{}, fmt.Errorf("%w: state must be failed or scheduled", ErrInvalid)
	}
	if len(ids) > maxRetry || (len(ids) == 0 && kind == "") || (len(ids) > 0 && kind != "") {
		return RetryOut{}, fmt.Errorf("%w: give 1..%d job_ids or a kind", ErrInvalid, maxRetry)
	}
	if kind != "" && !mailAllowed && s.isMailKind(kind) {
		return RetryOut{}, fmt.Errorf("%w: this token has no access to mail jobs", ErrInvalid)
	}
	out := RetryOut{Items: []RetryItem{}}
	llm := false
	me := sc.UserID.String()
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		jobs, err := retryCandidates(ctx, tx, me, ids, kind, state)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if _, ok := jobs[id]; !ok {
				out.Items = append(out.Items, RetryItem{ID: id, Status: RetryNotFound})
			}
		}
		keys := make([]int64, 0, len(jobs))
		for id := range jobs {
			keys = append(keys, id)
		}
		slices.Sort(keys)
		for _, id := range keys {
			j := jobs[id]
			it := RetryItem{ID: id, Kind: j.kind}
			if !mailAllowed && s.isMailKind(j.kind) {
				it.Status = RetryMailRefused
				out.Items = append(out.Items, it)
				continue
			}
			if state == "scheduled" && !slices.Contains(llmQueues, j.queue) {
				it.Status = RetryRunNowRefused
				out.Items = append(out.Items, it)
				continue
			}
			// Each job in a savepoint: a unique conflict must not abort the others.
			err := pgx.BeginFunc(ctx, tx, func(sp pgx.Tx) error {
				if state == "scheduled" {
					return runNow(ctx, sp, me, id)
				}
				return retryJob(ctx, sp, me, id)
			})
			switch {
			case err == nil:
				it.Status = RetryQueued
				llm = llm || slices.Contains(llmQueues, j.queue)
			case errors.Is(err, errAlreadyQueued):
				it.Status = RetryAlreadyQueued
			case errors.Is(err, errNoRetry):
				it.Status = RetryNotFound
			default:
				return err
			}
			out.Items = append(out.Items, it)
		}
		return nil
	})
	if err != nil {
		return RetryOut{}, err
	}
	if llm && s.budget(ctx, 0).Exhausted {
		out.Note = s.budgetNote()
	}
	return out, nil
}

type candidate struct{ kind, queue string }

// retryCandidates reads the jobs a retry may touch: failed ones of the caller or the system, or
// the caller's own scheduled ones.
func retryCandidates(ctx context.Context, tx pgx.Tx, me string, ids []int64, kind, state string) (map[int64]candidate, error) {
	q := `SELECT id, kind, queue FROM river_job WHERE `
	if state == "scheduled" {
		q += `args->>'user_id' = $1 AND state = 'scheduled'`
	} else {
		q += `(args->>'user_id' = $1 OR NOT (args ? 'user_id'))
			AND (state IN ('discarded', 'cancelled') OR (state = 'retryable' AND cardinality(errors) > 0))`
	}
	var args = []any{me}
	if len(ids) > 0 {
		q += ` AND id = ANY($2)`
		args = append(args, ids)
	} else {
		q += ` AND kind = $2`
		args = append(args, kind)
	}
	q += ` ORDER BY id LIMIT ` + fmt.Sprint(maxRetry)
	rows, err := tx.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]candidate{}
	for rows.Next() {
		var id int64
		var c candidate
		if err := rows.Scan(&id, &c.kind, &c.queue); err != nil {
			return nil, err
		}
		out[id] = c
	}
	return out, rows.Err()
}

// Tools are the module's agent tools: system_status (diagnostics, served to chat and every MCP
// token).
func (s *Service) Tools() ([]agenttools.Tool, error) {
	status, err := agenttools.NewFunc(ToolSystemStatus,
		"Background work and data sources at a glance: schema version, job counts per kind and state (the person's "+
			"own and system jobs), failures of the last 24 hours with their error class and fix hints (retry_jobs, "+
			"run_job), jobs running for over 30 minutes, the LLM budget (jobs held on the LLM queues, the household's "+
			"spend and limit), source health and outbound integrations (carrier tracking APIs: configured or not, "+
			"switched off, today's quota). Start here when something looks out of date.",
		func(ctx context.Context, sc scope.Scope, in StatusIn) (StatusOut, error) {
			return s.Status(ctx, sc, strings.TrimSpace(in.Kind), agenttools.MailAllowed(ctx))
		})
	if err != nil {
		return nil, err
	}
	return []agenttools.Tool{status}, nil
}

// RetryIn is retry_jobs' input.
type RetryIn struct {
	JobIDs []int64 `json:"job_ids,omitempty" jsonschema:"ids of jobs from system_status (1..200); or give kind instead"`
	Kind   string  `json:"kind,omitempty" jsonschema:"every matching job of this kind instead of job_ids"`
	State  string  `json:"state" jsonschema:"failed: retry failed jobs; scheduled: run the person's own scheduled (waiting) jobs on the LLM queues now"`
}

// OpTools are the module's MCP operator tools: retry_jobs (only for tokens with allow_write).
func (s *Service) OpTools() ([]agenttools.Tool, error) {
	retry, err := agenttools.NewOp(ToolRetryJobs,
		"Retries failed background jobs (state failed: the person's own and system jobs) or runs the person's own "+
			"waiting jobs now (state scheduled). Per job: queued, already_queued (an identical job waits already) or "+
			"not_found (not the person's, or not in that state). Run-now is only for jobs on the LLM queues "+
			"(held back by the LLM budget); other scheduled jobs (bank and broker syncs waiting out a provider's "+
			"rate limit, periodic jobs) are run_now_not_allowed. Jobs on the LLM queues wait again while the daily "+
			"LLM budget is exhausted.",
		agenttools.OpSpec{Scope: agenttools.ScopeJobsRun},
		func(ctx context.Context, sc scope.Scope, in RetryIn) (RetryOut, error) {
			return s.RetryJobs(ctx, sc, in.JobIDs, strings.TrimSpace(in.Kind), in.State, agenttools.MailAllowed(ctx))
		})
	if err != nil {
		return nil, err
	}
	return []agenttools.Tool{retry}, nil
}
