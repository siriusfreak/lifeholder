package agent

import (
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/refs"
)

// SubjectKind is the event subject of a chat session.
const SubjectKind = "chat_session"

// KindSessionUpdated is published when a session got new messages (a finished turn, or the result
// of an approved web search), so the person's other tabs refresh.
const KindSessionUpdated = "agent.session_updated"

// Role of a message.
type Role string

const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleWeb       Role = "web" // results of an approved web search: untrusted data
)

// Status of an assistant message.
type Status string

const (
	StatusComplete Status = "complete"
	StatusStopped  Status = "stopped" // the person pressed stop; content is what arrived
	StatusFailed   Status = "failed"
)

// Session is one conversation.
type Session struct {
	ID             uuid.UUID
	Title          string
	Summary        string
	SummarizedSeq  int64
	TouchedPrivate bool
	LastMessageAt  *time.Time
	CreatedAt      time.Time
}

// ToolCall is one tool the agent called in a turn, as the UI shows it: a chip with a label.
type ToolCall struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Label string `json:"label,omitempty"`
	OK    bool   `json:"ok"`
}

// ProposalRef is a proposed action created during a turn. Its status is read from
// proposed_actions when messages are listed.
type ProposalRef struct {
	ID      uuid.UUID `json:"id"`
	Summary string    `json:"summary,omitempty"`
}

// Message is one stored message.
type Message struct {
	ID        uuid.UUID
	SessionID uuid.UUID
	Seq       int64
	Role      Role
	Content   string
	ToolCalls []ToolCall
	Citations []string // "kind:uuid" keys found in Content
	Proposals []ProposalRef
	Status    Status
	ErrorCode string
	Model     string
	CreatedAt time.Time
}

// Proposal is a proposal card: the reference plus what proposed_actions says now. Kind and Params
// are empty when the proposal is not visible (any more).
type Proposal struct {
	ProposalRef
	Kind   string
	Params []byte
	Status actions.Status
}

// View is a message as the UI gets it: citations resolved for the viewer (hidden or deleted
// records are left out) and proposals with their current status.
type View struct {
	Message
	Refs      []refs.Ref
	Proposals []Proposal
}

// Limits.
const (
	MaxMessageRunes = 8000
	MaxTitleRunes   = 120
	// historyMessages is how many recent messages go to the model verbatim; older ones are
	// summarised.
	historyMessages = 16
	// summarizeAfter is how many unsummarised messages trigger folding the older ones into the
	// summary.
	summarizeAfter = 24
)

// Errors.
var (
	ErrNotFound    = errors.New("agent: session not found")
	ErrInvalid     = errors.New("agent: invalid input")
	ErrBusy        = errors.New("agent: a turn is already running in this session")
	ErrUnavailable = errors.New("agent: no language model configured")
)
