package actions

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Session surfaces (agent_sessions.surface).
const (
	SurfaceMCP      = agenttools.SurfaceMCP
	SurfaceChat     = agenttools.SurfaceChat
	SurfaceSchedule = "schedule"
	SurfaceRule     = "rule"
)

// MCPSessionIdle is how long an MCP session waits for its next call before the token's next call
// starts a new one. The token's mail taint does not depend on it.
const MCPSessionIdle = 30 * time.Minute

// Session is an agent_sessions row.
type Session struct {
	ID             uuid.UUID
	OwnerID        uuid.UUID
	Surface        string
	TokenID        *uuid.UUID
	ConversationID *uuid.UUID
	ClientLabel    string
	State          string
	Provenance     Provenance
	Calls          int
	StartedAt      time.Time
	LastActivityAt time.Time
	EndedAt        *time.Time
}

// Sessions records agent sessions and what they read (AGENT-FIRST §1.4, §1.6, §2.1). The marks
// only go up (the table's trigger keeps them), and they come from the tools that ran, never from
// the agent.
type Sessions struct {
	db  ScopedDB
	now func() time.Time
}

// NewSessions builds the service; now nil is time.Now.
func NewSessions(db ScopedDB, now func() time.Time) *Sessions {
	if now == nil {
		now = time.Now
	}
	return &Sessions{db: db, now: now}
}

var (
	_ agenttools.SessionTracker = (*Sessions)(nil)
	_ agenttools.SessionMarker  = (*Sessions)(nil)
)

// maxSessionHint bounds an MCP client's session hint (agent_sessions.hint).
const maxSessionHint = 80

// Mark implements agenttools.SessionMarker: what a tool result's envelope carried (its untrusted
// fields' sources, mail among them) goes onto the caller's session. The marks only go up (the
// trigger unions them); another member's session is not touched.
func (ss *Sessions) Mark(ctx context.Context, s scope.Scope, id uuid.UUID, src agenttools.Sources) error {
	src = agenttools.Sources{}.Merge(src)
	if id == uuid.Nil || (len(src.Untrusted) == 0 && !src.Mail) {
		return nil
	}
	sources := slices.DeleteFunc(slices.Clone(src.Untrusted), func(x string) bool { return !slices.Contains(sessionSources, x) })
	return ss.db.InScope(ctx, s, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE agent_sessions SET read_untrusted = true, mail_taint = $2, sources = $3
			WHERE id = $1 AND owner_id = lh_user_id()`, id, src.Mail, sources)
		return err
	})
}

// sessionSources are the values agent_sessions.sources admits.
var sessionSources = []string{agenttools.SourceMail, agenttools.SourceScan, agenttools.SourceStatement,
	agenttools.SourceWeb, agenttools.SourceUser}

const sessionColumns = `id, owner_id, surface, token_id, conversation_id, client_label, state, read_untrusted, sources,
	mail_taint, calls, started_at, last_activity_at, ended_at`

func scanSession(row pgx.Row) (Session, error) {
	var s Session
	err := row.Scan(&s.ID, &s.OwnerID, &s.Surface, &s.TokenID, &s.ConversationID, &s.ClientLabel, &s.State,
		&s.Provenance.ReadUntrusted, &s.Provenance.Sources, &s.Provenance.MailTaint, &s.Calls, &s.StartedAt,
		&s.LastActivityAt, &s.EndedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Session{}, ErrNotFound
	}
	return s, err
}

// Track implements agenttools.SessionTracker: the MCP token's open session (or a new one, tainted
// from the start for a mail token), or the chat conversation's, marked with the call's sources.
func (ss *Sessions) Track(ctx context.Context, s scope.Scope, t agenttools.SessionTrack) (uuid.UUID, error) {
	var id uuid.UUID
	err := ss.db.InScope(ctx, s, func(tx pgx.Tx) error {
		var err error
		id, err = ss.track(ctx, tx, s, t)
		return err
	})
	return id, err
}

func (ss *Sessions) track(ctx context.Context, tx pgx.Tx, s scope.Scope, t agenttools.SessionTrack) (uuid.UUID, error) {
	now := ss.now()
	src := agenttools.Sources{}.Merge(t.Sources)
	mail := src.Mail || t.MailToken
	untrusted := len(src.Untrusted) > 0 || mail
	sources := append([]string{}, src.Untrusted...)
	if mail && !slices.Contains(sources, agenttools.SourceMail) {
		sources = append(sources, agenttools.SourceMail)
	}
	var id uuid.UUID
	switch t.Surface {
	case SurfaceMCP:
		if t.TokenID == uuid.Nil {
			return uuid.Nil, fmt.Errorf("%w: an MCP session needs its token", ErrInvalid)
		}
		hint := truncate(strings.TrimSpace(t.Hint), maxSessionHint)
		var open struct {
			hint      *string
			mail, unt bool
			sources   []string
		}
		err := tx.QueryRow(ctx, `SELECT id, hint, mail_taint, read_untrusted, sources FROM agent_sessions
			WHERE owner_id = lh_user_id() AND surface = 'mcp' AND token_id = $1 AND ended_at IS NULL
			  AND last_activity_at > $2 ORDER BY last_activity_at DESC LIMIT 1 FOR UPDATE`,
			t.TokenID, now.Add(-MCPSessionIdle)).Scan(&id, &open.hint, &open.mail, &open.unt, &open.sources)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return uuid.Nil, err
		case hint != "" && open.hint != nil && *open.hint != hint:
			// The client names another task: a new session, but a hint only groups calls and
			// never clears what the token's context already holds (AGENT-FIRST §2.1), so it
			// starts with the open session's marks.
			mail, untrusted = mail || open.mail, untrusted || open.unt
			for _, src := range open.sources {
				if !slices.Contains(sources, src) {
					sources = append(sources, src)
				}
			}
			slices.Sort(sources)
			id = uuid.Nil
		case hint != "" && open.hint == nil:
			if _, err := tx.Exec(ctx, `UPDATE agent_sessions SET hint = $2 WHERE id = $1`, id, hint); err != nil {
				return uuid.Nil, err
			}
		}
		if id == uuid.Nil {
			// The previous session (if any) is over.
			if _, err := tx.Exec(ctx, `UPDATE agent_sessions SET state = 'done', ended_at = last_activity_at
				WHERE owner_id = lh_user_id() AND surface = 'mcp' AND token_id = $1 AND ended_at IS NULL`, t.TokenID); err != nil {
				return uuid.Nil, err
			}
			err = tx.QueryRow(ctx, `INSERT INTO agent_sessions (owner_id, household_id, surface, token_id, client_label,
				hint, mail_taint, read_untrusted, sources, calls, started_at, last_activity_at)
				VALUES ($1, $2, 'mcp', $3, $4, NULLIF($5, ''), $6, $7, $8, 1, $9, $9) RETURNING id`,
				s.UserID, s.HouseholdID, t.TokenID, truncate(t.ClientLabel, 80), hint, mail, untrusted, sources, now).Scan(&id)
			return id, err
		}
	case SurfaceChat, SurfaceSchedule:
		if t.ConversationID == uuid.Nil {
			return uuid.Nil, fmt.Errorf("%w: a chat or schedule session needs its conversation", ErrInvalid)
		}
		var sched *uuid.UUID
		if t.Surface == SurfaceSchedule {
			if t.ScheduleID == uuid.Nil {
				return uuid.Nil, fmt.Errorf("%w: a schedule session needs its schedule", ErrInvalid)
			}
			sched = &t.ScheduleID
		}
		err := tx.QueryRow(ctx, `INSERT INTO agent_sessions (owner_id, household_id, surface, conversation_id, schedule_id, client_label,
			mail_taint, read_untrusted, sources, calls, started_at, last_activity_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 0, $10, $10)
			ON CONFLICT (conversation_id) WHERE conversation_id IS NOT NULL DO NOTHING RETURNING id`,
			s.UserID, s.HouseholdID, t.Surface, t.ConversationID, sched, truncate(t.ClientLabel, 80), mail, untrusted, sources, now).Scan(&id)
		if err == nil {
			return id, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return uuid.Nil, err
		}
		if err := tx.QueryRow(ctx, `SELECT id FROM agent_sessions WHERE conversation_id = $1 AND owner_id = lh_user_id() FOR UPDATE`,
			t.ConversationID).Scan(&id); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return uuid.Nil, ErrNotFound
			}
			return uuid.Nil, err
		}
	default:
		return uuid.Nil, fmt.Errorf("%w: surface %q", ErrInvalid, t.Surface)
	}
	_, err := tx.Exec(ctx, `UPDATE agent_sessions SET calls = calls + 1, last_activity_at = $2, state = 'active',
		mail_taint = $3, read_untrusted = $4, sources = $5 WHERE id = $1`, id, now, mail, untrusted, sources)
	return id, err
}

// Get returns one of the caller's sessions.
func (ss *Sessions) Get(ctx context.Context, s scope.Scope, id uuid.UUID) (Session, error) {
	var out Session
	err := ss.db.InScope(ctx, s, func(tx pgx.Tx) error {
		var err error
		out, err = scanSession(tx.QueryRow(ctx, `SELECT `+sessionColumns+` FROM agent_sessions WHERE id = $1`, id))
		return err
	})
	return out, err
}

// sessionProvenance is the session's marks, read in tx (zero for uuid.Nil or a session the caller
// does not own: another member's session never taints a plan of this one's).
func sessionProvenance(ctx context.Context, tx pgx.Tx, id *uuid.UUID) (Provenance, error) {
	if id == nil || *id == uuid.Nil {
		return Provenance{Sources: []string{}}, nil
	}
	var p Provenance
	err := tx.QueryRow(ctx, `SELECT read_untrusted, sources, mail_taint FROM agent_sessions WHERE id = $1 AND owner_id = lh_user_id()`,
		*id).Scan(&p.ReadUntrusted, &p.Sources, &p.MailTaint)
	if errors.Is(err, pgx.ErrNoRows) {
		return Provenance{}, fmt.Errorf("%w: unknown session", ErrInvalid)
	}
	if p.Sources == nil {
		p.Sources = []string{}
	}
	return p, err
}

// SessionSummary is one session with what its plans did, for the activity feed.
type SessionSummary struct {
	Session
	Plans    int // plans and proposals made
	Waiting  int // still waiting for a decision
	Applied  int // executed (and not reverted)
	Reverted int
	Failed   int
}

// Recent lists the caller's sessions active since t, most recent first, with their plan counts.
func (ss *Sessions) Recent(ctx context.Context, s scope.Scope, since time.Time, limit int) ([]SessionSummary, error) {
	return ss.List(ctx, s, SessionFilter{Since: since, Limit: limit})
}

// SessionFilter narrows List.
type SessionFilter struct {
	// Active at or after it.
	Since time.Time
	// Only the session of this assistant conversation.
	ConversationID *uuid.UUID
	// 50 when out of 1..200.
	Limit int
}

// List lists the caller's sessions that match f, most recent first, with their plan counts. Only
// the owner's own sessions: another member's never show, whatever they changed.
func (ss *Sessions) List(ctx context.Context, s scope.Scope, f SessionFilter) ([]SessionSummary, error) {
	limit := f.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var out []SessionSummary
	err := ss.db.InScope(ctx, s, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+prefixed("s.", sessionColumns)+`,
			count(p.id), count(p.id) FILTER (WHERE p.status = 'proposed'), count(p.id) FILTER (WHERE p.status = 'executed'),
			count(p.id) FILTER (WHERE p.status = 'reverted'), count(p.id) FILTER (WHERE p.status = 'failed')
			FROM agent_sessions s LEFT JOIN proposed_actions p ON p.session_id = s.id
			WHERE s.owner_id = lh_user_id() AND s.last_activity_at >= $1 AND ($3::uuid IS NULL OR s.conversation_id = $3)
			GROUP BY s.id ORDER BY s.last_activity_at DESC, s.id LIMIT $2`, f.Since, limit, f.ConversationID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var x SessionSummary
			if err := rows.Scan(&x.ID, &x.OwnerID, &x.Surface, &x.TokenID, &x.ConversationID, &x.ClientLabel, &x.State,
				&x.Provenance.ReadUntrusted, &x.Provenance.Sources, &x.Provenance.MailTaint, &x.Calls, &x.StartedAt,
				&x.LastActivityAt, &x.EndedAt, &x.Plans, &x.Waiting, &x.Applied, &x.Reverted, &x.Failed); err != nil {
				return err
			}
			out = append(out, x)
		}
		return rows.Err()
	})
	return out, err
}

// prefixed qualifies every column of a column list with a table alias.
func prefixed(alias, cols string) string {
	parts := strings.Split(cols, ",")
	for i, c := range parts {
		parts[i] = alias + strings.TrimSpace(c)
	}
	return strings.Join(parts, ", ")
}
