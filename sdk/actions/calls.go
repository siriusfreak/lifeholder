package actions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// CallNeedsApproval is the journal status of a call whose plans the policy left to the person in
// the app (apply_changes answered needs_approval): nothing was applied, and it was no error either.
const CallNeedsApproval = "needs_approval"

// maskedCounts keeps the known masking classes with a positive count.
func maskedCounts(in map[string]int) map[string]int {
	out := map[string]int{}
	for k, n := range in {
		if n > 0 && slices.Contains(agenttools.MaskClasses, k) {
			out[k] = n
		}
	}
	return out
}

// CallRetention is how long a call stays in the journal.
const CallRetention = 180 * 24 * time.Hour

// maxArgsBytes bounds a stored argument summary (the column's CHECK allows 4 KiB).
const maxArgsBytes = 3000

// CallLog is the call journal of agents (agent_calls, AGENT-FIRST §3.5): agenttools.CallLog for
// the MCP endpoint and the assistant, and the list «Журнал вызовов» reads. A row holds a summary of
// the arguments (agenttools.SummarizeArgs: no free text), never the result, only its size. Every
// write runs in the caller's scope; the table is private to its owner, so the spouse never sees a
// call. Rows past CallRetention go with the daily prune of each member (Prune, from the agent
// module's daily fan-out).
type CallLog struct {
	db     ScopedDB
	now    func() time.Time
	logger *slog.Logger

	mu      sync.Mutex
	dropped int
}

// NewCallLog builds the journal.
func NewCallLog(db ScopedDB, now func() time.Time, logger *slog.Logger) *CallLog {
	if now == nil {
		now = time.Now
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &CallLog{db: db, now: now, logger: logger}
}

var _ agenttools.CallLog = (*CallLog)(nil)

// RecordCall stores c in the journal of s's member; a failure is logged, never returned (the call
// itself already ran).
func (l *CallLog) RecordCall(ctx context.Context, s scope.Scope, c agenttools.Call) {
	if err := l.record(ctx, s, c); err != nil {
		l.mu.Lock()
		l.dropped++
		n := l.dropped
		l.mu.Unlock()
		l.logger.WarnContext(ctx, "actions: agent call not journaled", "tool", c.Tool, "dropped_total", n, "error", err)
	}
}

func (l *CallLog) record(ctx context.Context, s scope.Scope, c agenttools.Call) error {
	if err := s.Validate(); err != nil {
		return err
	}
	args, err := json.Marshal(agenttools.SummarizeArgs(c.Args))
	if err != nil {
		return err
	}
	if len(args) > maxArgsBytes {
		args = []byte(fmt.Sprintf(`{"…":"‹summary of %d bytes›"}`, len(args)))
	}
	size := 0
	if c.Result != nil {
		b, err := json.Marshal(c.Result)
		if err != nil {
			return err
		}
		size = len(b)
	}
	plans := append([]uuid.UUID{}, c.ProposalIDs...)
	for _, id := range agenttools.ResultPlanIDs(c.Result) {
		if len(plans) < 50 && !containsID(plans, id) {
			plans = append(plans, id)
		}
	}
	if len(plans) > 50 {
		plans = plans[:50]
	}
	status := "ok"
	switch {
	case c.ErrorCode != "":
		status = "error"
	case agenttools.ResultNeedsApproval(c.Result):
		status = CallNeedsApproval
	}
	masked, err := json.Marshal(maskedCounts(c.Masked))
	if err != nil {
		return err
	}
	var token, session *uuid.UUID
	if c.TokenID != uuid.Nil {
		token = &c.TokenID
	}
	if c.Session != uuid.Nil {
		session = &c.Session
	}
	label := truncate(c.ClientLabel, 80)
	return l.db.InScope(ctx, s, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO agent_calls (owner_id, household_id, surface, token_id, client_label, session_id, tool,
			risk, args, status, error_code, duration_ms, plan_ids, result_bytes, mail_taint, masked, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17)`,
			s.UserID, s.HouseholdID, c.Surface, token, label, session, c.Tool, c.Risk, args, status, errorCode(c.ErrorCode),
			max(0, c.Duration.Milliseconds()), plans, size, c.MailTaint, masked, l.now())
		return err
	})
}

// Prune deletes s's member's calls older than CallRetention (by the database's clock) and returns
// how many went.
func (l *CallLog) Prune(ctx context.Context, s scope.Scope) (int, error) {
	if err := s.Validate(); err != nil {
		return 0, err
	}
	var n int64
	err := l.db.InScope(ctx, s, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM agent_calls WHERE owner_id = lh_user_id() AND created_at < now() - make_interval(secs => $1)`,
			CallRetention.Seconds())
		n = tag.RowsAffected()
		return err
	})
	return int(n), err
}

// errorCode keeps an envelope code within the column's shape.
func errorCode(code string) string {
	for _, r := range code {
		if (r < 'a' || r > 'z') && r != '_' {
			return "failed"
		}
	}
	return truncate(code, 40)
}

func containsID(ids []uuid.UUID, id uuid.UUID) bool {
	for _, x := range ids {
		if x == id {
			return true
		}
	}
	return false
}

// AgentCall is one journaled call as its owner reads it.
type AgentCall struct {
	ID          uuid.UUID
	Surface     string
	TokenID     *uuid.UUID
	ClientLabel string
	SessionID   *uuid.UUID
	Tool        string
	Risk        Risk
	Args        json.RawMessage
	Status      string
	ErrorCode   string
	Duration    time.Duration
	PlanIDs     []uuid.UUID
	ResultBytes int
	MailTaint   bool
	// Masked is what the token's masking hid in the result, per class.
	Masked map[string]int
	At     time.Time
}

const callColumns = `id, surface, token_id, client_label, session_id, tool, risk, args, status, error_code, duration_ms,
	plan_ids, result_bytes, mail_taint, masked, created_at`

func scanCall(row pgx.Row) (AgentCall, error) {
	var c AgentCall
	var risk string
	var ms int64
	err := row.Scan(&c.ID, &c.Surface, &c.TokenID, &c.ClientLabel, &c.SessionID, &c.Tool, &risk, &c.Args, &c.Status, &c.ErrorCode,
		&ms, &c.PlanIDs, &c.ResultBytes, &c.MailTaint, &c.Masked, &c.At)
	if errors.Is(err, pgx.ErrNoRows) {
		return AgentCall{}, ErrNotFound
	}
	c.Risk, c.Duration = Risk(risk), time.Duration(ms)*time.Millisecond
	if c.PlanIDs == nil {
		c.PlanIDs = []uuid.UUID{}
	}
	return c, err
}

// CallFilter narrows List.
type CallFilter struct {
	Surface   string
	TokenID   *uuid.UUID
	SessionID *uuid.UUID
	Tool      string
	Status    string // ok, error, needs_approval or "" for all
	Offset    int
	Limit     int // default 50, at most 200
}

// List returns the caller's calls, newest first, and how many match.
func (l *CallLog) List(ctx context.Context, s scope.Scope, f CallFilter) ([]AgentCall, int, error) {
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 50
	}
	out := []AgentCall{}
	total := 0
	err := l.db.InScope(ctx, s, func(tx pgx.Tx) error {
		where := `owner_id = lh_user_id() AND ($1 = '' OR surface = $1) AND ($2::uuid IS NULL OR token_id = $2)
			AND ($3::uuid IS NULL OR session_id = $3) AND ($4 = '' OR tool = $4) AND ($5 = '' OR status = $5)`
		args := []any{f.Surface, f.TokenID, f.SessionID, f.Tool, f.Status}
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM agent_calls WHERE `+where, args...).Scan(&total); err != nil {
			return err
		}
		q, err := tx.Query(ctx, `SELECT `+callColumns+` FROM agent_calls WHERE `+where+`
			ORDER BY created_at DESC, id DESC OFFSET $6 LIMIT $7`, append(args, f.Offset, f.Limit)...)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(q, func(row pgx.CollectableRow) (AgentCall, error) { return scanCall(row) })
		return err
	})
	return out, total, err
}

// Get returns one of the caller's calls.
func (l *CallLog) Get(ctx context.Context, s scope.Scope, id uuid.UUID) (AgentCall, error) {
	var out AgentCall
	err := l.db.InScope(ctx, s, func(tx pgx.Tx) error {
		var err error
		out, err = scanCall(tx.QueryRow(ctx, `SELECT `+callColumns+` FROM agent_calls WHERE id = $1 AND owner_id = lh_user_id()`, id))
		return err
	})
	return out, err
}
