// Package tasks is tasks' published port: creating and closing a member's to-dos.
//
// What other modules may import from tasks (§9.7): the tax module (deadlines) and
// others create to-dos for their owner without depending on tasks' internals.
//
// Its declarations moved here from internal/tasks/port (roadmap F10b), which aliases them for the
// module and the core.
//
// Stability: experimental
package tasks

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// NewTask is a to-do another module asks for. Only ids and short texts cross the boundary.
type NewTask struct {
	// Title in the owner's locale (§9.8); German tax terms stay German.
	Title string
	Notes string
	// Due is a calendar day in the household's zone; nil = no due date.
	Due *time.Time
	// The record the task is about (e.g. "tax_deadline", id); both empty or both set.
	SourceKind string
	SourceID   uuid.UUID
	// DedupeKey makes Create idempotent per owner: a second call with the same key returns the
	// existing task instead of a duplicate (e.g. "tax.deadline:2025:return").
	DedupeKey  string
	Visibility scope.Visibility // default private
	// Recurrence ("", "monthly", "quarterly", "yearly") creates the next occurrence when the task
	// is done; it needs Due.
	Recurrence string
}

// FollowDocumentPrefix starts the DedupeKey of a to-do another module builds from a document's
// content (SourceKind "document"): such a to-do follows its document like the documents' own
// to-dos — made private when the document is, dismissed when it is deleted (tasks.DocumentDerived).
const FollowDocumentPrefix = "follow.doc."

// Creator creates tasks in the caller's scope (the owner is s.UserID).
type Creator interface {
	CreateTask(ctx context.Context, s scope.Scope, t NewTask) (id uuid.UUID, created bool, err error)
}

// Closer marks a to-do another module created as done once its reason is gone (an invoice got
// paid), by the dedupe key it was created with. Only the caller's own open task changes; a task
// the owner deleted, dismissed or completed is left alone. closed says whether one was closed.
type Closer interface {
	CloseTask(ctx context.Context, s scope.Scope, dedupeKey string) (closed bool, err error)
}
