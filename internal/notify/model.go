package notify

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/sdk/crypto"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// DB is the scoped database port.
type DB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
}

// ModuleDB adds the system path for fan-out (ids only, §9.1) and the feed token lookup.
type ModuleDB interface {
	DB
	AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error
}

// Inserter enqueues jobs inside a transaction (River client or jobs.Deferred).
type Inserter interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// JobClient enqueues single jobs and fan-out batches.
type JobClient interface {
	Inserter
	jobs.ManyInserter
}

// Sealer seals channel targets (platform/crypto.Sealer).
type Sealer interface {
	Seal(plaintext []byte, ad crypto.AD) (string, error)
	Open(sealed string, ad crypto.AD) ([]byte, error)
}

// Deadline is one row of the recipient's deadlines list (tasks' merged list: open tasks that are
// deadlines and upcoming deadlines of other modules), as the adapter in server reads it in
// the recipient's scope.
type Deadline struct {
	// Key is stable per deadline: "task:<id>" for a task, the upcoming key otherwise.
	Key      string
	Category string // document, tax, subscription, invoice, other
	Kind     string // "task", or the upcoming kind (cancel_by, filing, voluntary, pay_by, debit_on, ...)
	// Label is the task title, the subscription's name or the invoice's merchant; empty for tax
	// deadlines (named by kind).
	Label      string
	Due        *time.Time // a calendar day; nil = undated
	Year       int        // tax year, 0 otherwise
	TaskID     uuid.UUID  // uuid.Nil for an upcoming deadline
	OwnerID    uuid.UUID  // uuid.Nil = the household's (tax)
	Visibility scope.Visibility
	Snoozed    bool
	High       bool // escalated
	// AssigneeID is the member a shared chore is for (uuid.Nil = anyone); a deadline assigned to
	// the other member is theirs to be reminded of (§9.23 rotation).
	AssigneeID uuid.UUID
	// CauseKey groups deadlines about one record ("src:<kind>:<id>" of the record a to-do is
	// about; empty = its own): the digest shows them as one line.
	CauseKey string
}

// forOther reports whether a deadline assigned to someone (assignee) is not the member me's.
func forOther(assignee, me uuid.UUID) bool { return assignee != uuid.Nil && assignee != me }

// DeadlineSource lists the deadlines visible in s due up to horizonDays ahead (plus open overdue
// tasks) and the household's today.
type DeadlineSource interface {
	Deadlines(ctx context.Context, s scope.Scope, horizonDays int) ([]Deadline, time.Time, error)
	// HouseholdDeadlines is the household-visible part, where only a household-visible item
	// covers a shared deadline (the household calendar feed).
	HouseholdDeadlines(ctx context.Context, s scope.Scope, horizonDays int) ([]Deadline, time.Time, error)
}

// Subject is an event's subject as the recipient sees it now.
type Subject struct {
	Label string
	Due   *time.Time
	// Open is false for a task that is done or dismissed (nothing to remind of).
	Open bool
	// SourceKind/SourceID: the record a task is about (tax_year, subscription, ...), so a task and
	// the event it was made from dedupe into one push.
	SourceKind string
	SourceID   uuid.UUID
	Year       int
	// AssigneeID is the member a shared chore is for (uuid.Nil = anyone).
	AssigneeID uuid.UUID
	// Topic names what kind of to-do this is for muting (TaskTopic; empty for other subjects,
	// whose event kind is the topic).
	Topic string
	// Dismissed: a task dismissed rather than done (Open is false then too); ClosedBy is who
	// dismissed it (uuid.Nil: a module, e.g. the document sync). Only the member's own dismissals
	// count towards a mute suggestion.
	Dismissed bool
	ClosedBy  uuid.UUID
	// High: an escalated task; it pushes at once, never merges into another push, is never muted
	// and never suggested for muting.
	High bool
	// ByAgent: an agent made it (an applied plan of the assistant, an MCP client or a schedule;
	// for a proposal, the plan itself). Its push is a template with numbers and a deep link
	// (AGENT-FIRST §1.5, ag-agent-mcp-notify): never its label, which an agent wrote, so neither a
	// leak to the push service nor a channel an injected instruction could send data through.
	ByAgent bool
	// Count: for a proposal, how many decisions wait for the member.
	Count int
}

// AgentRuns tells whether an executed proposal (an event's origin action:<id>) was an agent's.
// Optional: without it only the subject reader's ByAgent counts.
type AgentRuns interface {
	AgentMade(ctx context.Context, s scope.Scope, proposalID uuid.UUID) (bool, error)
}

// SubjectReader reads an event's subject in s (RLS decides). ok is false when the recipient cannot
// see it (or it is gone, or the kind is unknown).
type SubjectReader interface {
	Subject(ctx context.Context, s scope.Scope, kind string, id uuid.UUID) (sub Subject, ok bool, err error)
}

const (
	KindNtfy    ChannelKind = "ntfy"
	KindWebhook ChannelKind = "webhook"
)

// Detail says how much a push may say.
type Detail string

const (
	DetailFull    Detail = "full"    // title, due day, link
	DetailMinimal Detail = "minimal" // «a reminder in Lifeholder» and the link
)

// Quiet hours in minutes after local midnight, [Start, End), may wrap midnight.
type Quiet struct{ Start, End int }

// Channel is one of the caller's push targets. The target itself never leaves the server.
type Channel struct {
	ID         uuid.UUID
	OwnerID    uuid.UUID
	Kind       ChannelKind
	Label      string
	TargetHint string
	Enabled    bool
	Detail     Detail
	Quiet      *Quiet
	LastSentAt *time.Time
	LastError  string
	CreatedAt  time.Time
	sealed     string
}

// NewChannel is the input to CreateChannel.
type NewChannel struct {
	Kind   ChannelKind
	Label  string
	Target Target
	Detail Detail
	Quiet  *Quiet
}

// ChannelPatch replaces a channel's settings (the target is not editable: add a new channel).
type ChannelPatch struct {
	Label   string
	Enabled bool
	Detail  Detail
	Quiet   *Quiet
}

// Prefs are what the caller wants pushed.
type Prefs struct {
	Events   bool
	Due      bool
	LeadDays int
	Digest   bool
}

// DefaultPrefs apply until the member saves their own.
var DefaultPrefs = Prefs{Events: true, Due: true, LeadDays: 3, Digest: true}

// Feed kinds.
const (
	FeedMine      = "mine"
	FeedHousehold = "household"
)

// Feed is one calendar feed token of the caller (the token itself is shown once, at creation).
type Feed struct {
	ID         uuid.UUID
	Feed       string
	TokenHint  string
	CreatedAt  time.Time
	RevokedAt  *time.Time
	LastUsedAt *time.Time
}

// Delivery statuses.
const (
	StatusPending = "pending"
	StatusSent    = "sent"
	StatusSkipped = "skipped"
	StatusFailed  = "failed"
)

// Delivery is one push to one channel (ids, keys and enums only).
type Delivery struct {
	ID         uuid.UUID
	ChannelID  uuid.UUID
	DedupeKey  string
	Reason     Reason
	EventID    uuid.UUID
	EventKind  string
	ItemKey    string
	DueOn      *time.Time
	Topic      string
	CauseKeys  []string
	MergedInto uuid.UUID
	Status     string
	StatusCode string
	SendAfter  time.Time
	SentAt     *time.Time
	CreatedAt  time.Time
}

// Errors returned by the service.
var (
	ErrNotFound = errors.New("notify: not found")
	// ErrTooMany: the per-member cap on channels or feeds.
	ErrTooMany = errors.New("notify: too many")
)

// Limits.
const (
	maxChannels = 5
	maxFeeds    = 10
	maxLabel    = 80
)
