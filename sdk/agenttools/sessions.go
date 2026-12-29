package agenttools

import (
	"context"
	"slices"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Untrusted sources a tool result can carry (AGENT-FIRST §1.4): the values of agent_sessions.sources.
const (
	SourceMail      = "mail"
	SourceScan      = "scan"
	SourceStatement = "statement"
	SourceWeb       = "web"
	SourceUser      = "user"
)

// Sources is what untrusted text one tool's result can carry: the server marks the calling
// session with it (read_untrusted, sources) and, for Mail, taints it with the owner's mail. It is
// declared per tool by the composition root (ToolSources), never by the agent, and marks the
// session before the call runs; the result's envelope (Seal) then adds what its fields carried.
type Sources struct {
	Untrusted []string
	// Mail: the result can carry text from the owner's mail (mail tools, and records made from
	// mail: workday reasons, parcels, receipts and extractions).
	Mail bool
}

// Merge is the union of s and t.
func (s Sources) Merge(t Sources) Sources {
	out := Sources{Mail: s.Mail || t.Mail, Untrusted: append(slices.Clone(s.Untrusted), t.Untrusted...)}
	if out.Mail {
		out.Untrusted = append(out.Untrusted, SourceMail)
	}
	slices.Sort(out.Untrusted)
	out.Untrusted = slices.Compact(out.Untrusted)
	return out
}

// SourceTable says what each tool's result can carry; a tool missing from it is read as carrying
// statement text (merchant names and purposes are in almost every record).
type SourceTable map[string]Sources

// Of is the sources of tool name.
func (t SourceTable) Of(name string) Sources {
	if s, ok := t[name]; ok {
		return Sources{}.Merge(s)
	}
	return Sources{Untrusted: []string{SourceStatement}}
}

// SessionTrack is one call of an agent surface, for the session it belongs to.
type SessionTrack struct {
	Surface string
	// MCP: the token and the owner's name for it; a new session starts after 30 minutes without
	// a call. MailToken: the token may read mail or once could (mcp_tokens.mail_tainted_at), so
	// its sessions start mail-tainted.
	TokenID     uuid.UUID
	ClientLabel string
	MailToken   bool
	// Hint is the client's name for the task its calls belong to (MCP _meta
	// "lifeholder/session_hint"): another hint starts another session, which keeps the marks of
	// the one before (a hint groups calls, it never clears what the client's context holds).
	Hint string
	// Chat: the conversation (one session for its whole life). Schedule: the run's conversation
	// and its schedule.
	ConversationID uuid.UUID
	ScheduleID     uuid.UUID
	// What the call's tools can bring into the agent's context.
	Sources Sources
}

// SessionTracker finds or starts the session of a call and marks it with what the call read
// (actions.Sessions implements it). It returns the session id for Caller.Session.
type SessionTracker interface {
	Track(ctx context.Context, s scope.Scope, t SessionTrack) (uuid.UUID, error)
}
