// Package history is the change history «История» (ARCHITECTURE.md §9.55): what the trigger
// lh_history() recorded in entity_changes — per record (GET /history/{table}/{id}, the HistoryDrawer
// of a booking, document, tax item or subscription) and per run (one request, job or approved
// proposal; GET /history/runs) — and "revert this run": every record the run updated gets its old
// values back where the current value still equals the run's new value; records changed since,
// records the caller may not change and records the run created or deleted are listed and left
// alone. Attribution (who, which run) is platform/history's: module code is never touched.
//
// Everything runs in the caller's scope: history rows carry the record's owner and a visibility that
// is household only when the record was shared before and after the change, so a spouse never sees
// a private value, and a revert changes only what RLS lets the caller change. A daily per-member job
// prunes the member's own rows older than two years in bounded batches.
package history

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Errors of the use cases.
var (
	ErrNotFound = errors.New("history: not found")
	ErrInvalid  = errors.New("history: invalid input")
	ErrTooLarge = errors.New("history: run too large to revert at once")
)

// Tables are the records with history (the migration attaches lh_history to exactly these).
var Tables = []string{"transactions", "finance_tx_splits", "finance_tx_split_parts", "documents", "tax_items", "subscriptions"}

// IsTable reports whether t has history.
func IsTable(t string) bool { return slices.Contains(Tables, t) }

// Op of a change.
type Op string

const (
	OpInsert Op = "insert"
	OpUpdate Op = "update"
	OpDelete Op = "delete"
)

// Field is one changed column; values are the JSON the trigger stored (exact: numerics stay strings
// of digits as Postgres printed them).
type Field struct {
	Column string
	Old    json.RawMessage
	New    json.RawMessage
}

// Change is one history row.
type Change struct {
	ID        int64
	Table     string
	RowID     uuid.UUID
	Op        Op
	Fields    []Field
	ActorKind string
	ActorID   *uuid.UUID
	RunID     *uuid.UUID
	RunLabel  string
	At        time.Time
}

// Run summarises what one run changed among the rows the caller sees.
type Run struct {
	RunID     uuid.UUID
	ActorKind string
	ActorID   *uuid.UUID
	Label     string
	StartedAt time.Time
	EndedAt   time.Time
	Rows      int
	Updates   int
	Inserts   int
	Deletes   int
	Tables    []string
}

// RunFilter narrows the run list.
type RunFilter struct {
	Days  int
	Actor string
	Limit int
}

// ConflictReason says why a record was not reverted.
type ConflictReason string

const (
	// ChangedSince: a column the run changed has another value now.
	ChangedSince ConflictReason = "changed_since"
	// NotAllowed: RLS or a guard does not let the caller change the record.
	NotAllowed ConflictReason = "not_allowed"
	// Gone: the record no longer exists (or the caller no longer sees it).
	Gone ConflictReason = "gone"
	// NotRevertable: the run changed only derived (generated) columns, or it also created or deleted
	// rows that belong to the record (a split of a booking), which a column revert cannot undo.
	NotRevertable ConflictReason = "not_revertable"
)

// Conflict is a record a revert left alone.
type Conflict struct {
	Table   string
	RowID   uuid.UUID
	Reason  ConflictReason
	Columns []string
}

// RevertResult is what a revert did (or, as a preview, would do).
type RevertResult struct {
	Reverted  int
	Conflicts []Conflict
	Skipped   int
}

// RunDetail is a run with its changes and a revert preview.
type RunDetail struct {
	Run       Run
	Items     []Change
	Truncated bool
	Preview   RevertResult
	// TooLarge: the run updated more than MaxRevertRows records; it is listed but not revertable at
	// once (Preview is empty).
	TooLarge bool
}

// Limits.
const (
	// MaxRunItems is how many changes a run detail lists.
	MaxRunItems = 500
	// MaxRevertRows bounds one revert (each record is one savepoint in one transaction).
	MaxRevertRows = 5000
	// maxRevertChanges bounds the history rows one revert reads (insert markers of a large import
	// included); a run with more is too large.
	maxRevertChanges = MaxRevertRows * 20
	// Retention is how long history is kept.
	Retention = 2 * 365 * 24 * time.Hour
	// pruneBatch and pruneBatches bound one prune job.
	pruneBatch   = 5000
	pruneBatches = 20
)

// DB is the scoped database.
type DB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
}

// ModuleDB adds the system path for the daily fan-out over members.
type ModuleDB interface {
	DB
	AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error
}

// JobClient inserts the fan-out jobs.
type JobClient interface {
	InsertManyTx(ctx context.Context, tx pgx.Tx, params []river.InsertManyParams) ([]*rivertype.JobInsertResult, error)
}
