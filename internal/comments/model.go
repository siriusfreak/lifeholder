package comments

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Record kinds a thread can be about (the subject tables lh_comment_subject_vis reads).
const (
	KindTransaction  = "transaction"
	KindDocument     = "document"
	KindSubscription = "subscription"
)

// SubjectThread is the refs/tasks subject kind of a thread (a to-do's source, a citation).
const SubjectThread = "comment_thread"

// ValidKind reports whether kind is a record kind threads can be about.
func ValidKind(kind string) bool {
	return kind == KindTransaction || kind == KindDocument || kind == KindSubscription
}

// Request kinds and statuses.
const (
	RequestQuestion = "question" // «спросить супруга»: answer a question about a shared record
	RequestReview   = "review"   // «проверить»: a member reviews a shared record

	StatusOpen      = "open"
	StatusDone      = "done"
	StatusWithdrawn = "withdrawn"
)

// Event kinds; ids only, visibility of the thread (§9.2).
const (
	KindPosted    = "comment.posted"    // a comment was added to a thread
	KindUpdated   = "comment.updated"   // a comment edited or deleted, a thread resolved or reopened
	KindRequested = "comment.requested" // a question or review request opened or closed
)

// KindSpecs declares the module's events.
func KindSpecs() []events.KindSpec {
	return []events.KindSpec{
		{Kind: KindPosted, SubjectKind: SubjectThread, Description: "a comment was posted on a booking, document or contract (ids only)"},
		{Kind: KindUpdated, SubjectKind: SubjectThread, Description: "a comment was edited or deleted, or a thread resolved or reopened"},
		{Kind: KindRequested, SubjectKind: SubjectThread, Description: "a question or review request was opened or closed"},
	}
}

// Limits.
const (
	MaxBody     = 2000
	maxMentions = 10
	maxInbox    = 100
	sweepBatch  = 200
)

// Errors the HTTP layer maps.
var (
	ErrNotFound  = errors.New("comments: not found")
	ErrInvalid   = errors.New("comments: invalid input")
	ErrForbidden = errors.New("comments: not allowed")
)

// Member is a household member as threads name them.
type Member struct {
	ID   uuid.UUID
	Name string
}

// Subject is the record a thread is about, as the caller sees it (refs in the caller's scope).
type Subject struct {
	Kind       string
	ID         uuid.UUID
	Title      string
	URL        string
	Visibility scope.Visibility
}

// Comment is one message.
type Comment struct {
	ID        uuid.UUID
	ThreadID  uuid.UUID
	AuthorID  uuid.UUID
	Body      string
	Mentions  []uuid.UUID
	EditedAt  *time.Time
	CreatedAt time.Time
}

// Request is a question or review request.
type Request struct {
	ID         uuid.UUID
	ThreadID   uuid.UUID
	Kind       string
	AskerID    uuid.UUID
	AssigneeID uuid.UUID
	CommentID  uuid.UUID
	Status     string
	ClosedAt   *time.Time
	ClosedBy   uuid.UUID
	CreatedAt  time.Time
}

// Thread is the discussion of one record for one audience.
type Thread struct {
	ID          uuid.UUID
	OwnerID     uuid.UUID
	SubjectKind string
	SubjectID   uuid.UUID
	Visibility  scope.Visibility
	ResolvedAt  *time.Time
	ResolvedBy  uuid.UUID
	CreatedAt   time.Time
	Comments    []Comment
	Requests    []Request
	ReadAt      *time.Time
	Unread      int
}

// SubjectView is everything a record's comments panel shows.
type SubjectView struct {
	Subject Subject
	// Audience is where a new comment goes: household on a shared record, private on the caller's own
	// private record.
	Audience scope.Visibility
	// Threads: the active one first; a household thread on a record made private again is read-only
	// and only its owner still sees it.
	Threads []Thread
	Members []Member
}

// InboxItem is one thread in the caller's list.
type InboxItem struct {
	Thread    Thread
	Subject   Subject
	Last      *Comment
	Count     int
	Unread    int
	Mentioned bool
	ForMe     []Request // open requests the caller is asked to answer or review
	ByMe      []Request // open requests the caller made
}

// Inbox is the caller's comments page.
type Inbox struct {
	Items   []InboxItem
	Members []Member
}

// Summary is the sidebar badge: threads with unread comments or an open request for the caller.
type Summary struct {
	Threads   int
	Unread    int
	ForMe     int
	Mentioned int
}

// ---- ports ----

// DB runs scoped transactions (platform/db).
type DB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
}

// ModuleDB adds the system path for the daily fan-out.
type ModuleDB interface {
	DB
	AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error
}

// Inserter enqueues jobs inside a transaction.
type Inserter interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// JobClient is Inserter plus batch inserts (the fan-out).
type JobClient interface {
	Inserter
	InsertManyTx(ctx context.Context, tx pgx.Tx, params []river.InsertManyParams) ([]*rivertype.JobInsertResult, error)
}

// Refs resolves records in the viewer's transaction (platform/refs.Registry, late-bound in main): a
// record the viewer cannot see resolves to nothing.
type Refs interface {
	Resolve(ctx context.Context, tx pgx.Tx, keys []refs.Key) ([]refs.Ref, error)
}

// Tasks makes and closes the to-do of the person asked (tasks/port), always in that person's scope.
type Tasks interface {
	tasksport.Creator
	tasksport.Closer
}
