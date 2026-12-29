package llmlog

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// clip keeps a label within its column's CHECK (task 80, provider 40, model 120 characters).
func clip(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		r = r[:n]
	}
	if len(r) == 0 {
		return "unknown"
	}
	return string(r)
}

func outcome(o string) string {
	switch o {
	case llm.OutcomeOK, llm.OutcomeError, llm.OutcomeRefused:
		return o
	}
	return llm.OutcomeError
}

func insertCall(ctx context.Context, tx pgx.Tx, c llm.Call) error {
	masked, err := json.Marshal(nonNil(c.Redaction.Masked))
	if err != nil {
		return err
	}
	kept, err := json.Marshal(nonNil(c.Redaction.Kept))
	if err != nil {
		return err
	}
	started := c.StartedAt
	if started.IsZero() {
		started = time.Now()
	}
	_, err = tx.Exec(ctx, `INSERT INTO llm_calls (owner_id, household_id, task, provider, model, started_at, duration_ms,
			outcome, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, masked, kept, attachments)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)`,
		c.Scope.UserID, c.Scope.HouseholdID, clip(c.Task, 80), clip(c.Provider, 40), clip(c.Model, 120), started,
		max(c.Duration.Milliseconds(), 0), outcome(c.Outcome), max(c.Usage.InputTokens, 0), max(c.Usage.OutputTokens, 0),
		max(c.Usage.CacheReadTokens, 0), max(c.Usage.CacheWriteTokens, 0), masked, kept, max(c.Redaction.Attachments, 0))
	return err
}

func nonNil[V any](m map[llm.Class]V) map[llm.Class]V {
	if m == nil {
		return map[llm.Class]V{}
	}
	return m
}

func pruneCalls(ctx context.Context, tx pgx.Tx, owner uuid.UUID, before time.Time) error {
	_, err := tx.Exec(ctx, `DELETE FROM llm_calls WHERE owner_id = $1 AND started_at < $2`, owner, before)
	return err
}

func listCalls(ctx context.Context, tx pgx.Tx, after *cursorKey, limit int, task string) ([]Call, error) {
	var at *time.Time
	var id *uuid.UUID
	if after != nil {
		at, id = &after.at, &after.id
	}
	// RLS shows only the caller's rows (private-only table); the explicit filter is not needed.
	rows, err := tx.Query(ctx, `SELECT id, task, provider, model, started_at, duration_ms, outcome, input_tokens,
			output_tokens, cache_read_tokens, cache_write_tokens, masked, kept, attachments
		  FROM llm_calls
		 WHERE ($1::timestamptz IS NULL OR (started_at, id) < ($1, $2::uuid))
		   AND ($3 = '' OR task = $3)
		 ORDER BY started_at DESC, id DESC
		 LIMIT $4`, at, id, task, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Call
	for rows.Next() {
		var c Call
		var masked, kept []byte
		if err := rows.Scan(&c.ID, &c.Task, &c.Provider, &c.Model, &c.StartedAt, &c.DurationMS, &c.Outcome,
			&c.Usage.InputTokens, &c.Usage.OutputTokens, &c.Usage.CacheReadTokens, &c.Usage.CacheWriteTokens,
			&masked, &kept, &c.Attachments); err != nil {
			return nil, err
		}
		c.Provider = llm.CanonicalProvider(c.Provider) // a label stored under an old provider id
		if err := json.Unmarshal(masked, &c.Masked); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(kept, &c.Kept); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func summarize(ctx context.Context, tx pgx.Tx, since time.Time) (Summary, error) {
	out := Summary{Masked: map[llm.Class]int{}, Kept: map[llm.Class]llm.Kept{}}
	rows, err := tx.Query(ctx, `SELECT provider, model, count(*), COALESCE(sum(input_tokens + cache_read_tokens + cache_write_tokens), 0)::bigint,
			COALESCE(sum(output_tokens), 0)::bigint, COALESCE(sum(attachments), 0)::bigint
		  FROM llm_calls WHERE started_at >= $1
		 GROUP BY provider, model ORDER BY count(*) DESC, provider, model`, since)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var m ModelUse
		var att int64
		if err := rows.Scan(&m.Provider, &m.Model, &m.Calls, &m.Input, &m.Output, &att); err != nil {
			rows.Close()
			return out, err
		}
		out.Calls += m.Calls
		out.Attachments += int(att)
		// A label stored under an old provider id joins the row of the provider it names now.
		m.Provider = llm.CanonicalProvider(m.Provider)
		if i := slices.IndexFunc(out.Models, func(x ModelUse) bool { return x.Provider == m.Provider && x.Model == m.Model }); i >= 0 {
			out.Models[i].Calls += m.Calls
			out.Models[i].Input += m.Input
			out.Models[i].Output += m.Output
			continue
		}
		out.Models = append(out.Models, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, err
	}
	rows, err = tx.Query(ctx, `SELECT m.key, COALESCE(sum(m.value::int), 0)::bigint
		  FROM llm_calls, jsonb_each_text(masked) AS m
		 WHERE started_at >= $1 GROUP BY m.key`, since)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var k string
		var n int64
		if err := rows.Scan(&k, &n); err != nil {
			rows.Close()
			return out, err
		}
		out.Masked[llm.Class(k)] = int(n)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, err
	}
	// Kept per class; a class kept for both reasons reports the task (it cannot be switched on).
	rows, err = tx.Query(ctx, `SELECT k.key, COALESCE(sum((k.value->>'n')::int), 0)::bigint,
			bool_or(k.value->>'reason' = 'task')
		  FROM llm_calls, jsonb_each(kept) AS k
		 WHERE started_at >= $1 GROUP BY k.key`, since)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var n int64
		var byTask bool
		if err := rows.Scan(&k, &n, &byTask); err != nil {
			return out, err
		}
		reason := llm.KeptBySetting
		if byTask {
			reason = llm.KeptByTask
		}
		out.Kept[llm.Class(k)] = llm.Kept{N: int(n), Reason: reason}
	}
	return out, rows.Err()
}

func loadDisabled(ctx context.Context, tx pgx.Tx) ([]llm.Class, error) {
	var raw []string
	err := tx.QueryRow(ctx, `SELECT disabled FROM llm_redaction_settings WHERE owner_id = lh_user_id()`).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := make([]llm.Class, 0, len(raw))
	for _, r := range raw {
		out = append(out, llm.Class(r))
	}
	return out, nil
}

func saveDisabled(ctx context.Context, tx pgx.Tx, sc scope.Scope, disabled []llm.Class) error {
	raw := make([]string, 0, len(disabled))
	for _, c := range disabled {
		raw = append(raw, string(c))
	}
	_, err := tx.Exec(ctx, `INSERT INTO llm_redaction_settings (owner_id, household_id, disabled) VALUES ($1, $2, $3)
		ON CONFLICT (owner_id) DO UPDATE SET disabled = EXCLUDED.disabled`, sc.UserID, sc.HouseholdID, raw)
	return err
}
