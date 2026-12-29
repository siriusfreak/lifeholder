package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/pipelines/port"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// ActionCreate is the kind of the task.create action.
const ActionCreate = "task.create"

// Causes finds the event behind a rule-made proposal (satisfied by the pipelines module), so the
// task.created event of a rule's task is one level deeper than its trigger. nil = no causation.
type Causes = port.Causes

// CreateAction lets rules, chat and the agent create tasks through proposals (§9.3). It only
// touches lifeholder's own data and is undone by deleting the task, so rules may auto-approve it
// and household rules may use it.
type CreateAction struct {
	svc    *Service
	causes Causes
}

var _ actions.Action = (*CreateAction)(nil)

// NewCreateAction builds the action; causes may be nil.
func NewCreateAction(svc *Service, causes Causes) *CreateAction {
	return &CreateAction{svc: svc, causes: causes}
}

// Kind implements actions.Action.
func (*CreateAction) Kind() string { return ActionCreate }

// BaseRisk implements actions.RiskClasser: a new to-do of one's own, removed by a revert.
func (*CreateAction) BaseRisk() actions.Risk { return actions.RiskC1 }

// DiffSpec implements actions.DiffSpecer: the new to-do's fields.
func (*CreateAction) DiffSpec() actions.DiffSpec { return actions.DiffSpec{Entity: SubjectKind} }

// AutoApprove marks the action safe to run without a click when a rule step asks for it.
func (*CreateAction) AutoApprove() bool { return true }

// External reports that the action changes no external system (Gmail, banks), so household rules
// may use it.
func (*CreateAction) External() bool { return false }

var createSchema = json.RawMessage(fmt.Sprintf(`{
  "type": "object",
  "additionalProperties": false,
  "required": ["title"],
  "properties": {
    "title": {"type": "string", "minLength": 1, "maxLength": %d, "description": "what to do, in the owner's language"},
    "notes": {"type": "string", "maxLength": %d},
    "due": {"type": "string", "pattern": "^[0-9]{4}-[0-9]{2}-[0-9]{2}$", "description": "due day, YYYY-MM-DD"},
    "visibility": {"type": "string", "enum": ["private", "household"]},
    "source_kind": {"type": "string", "pattern": "^[a-z][a-z0-9_]*$", "description": "kind of the record the task is about"},
    "source_id": {"type": "string", "pattern": "^[0-9a-fA-F-]{36}$"},
    "dedupe_key": {"type": "string", "minLength": 1, "maxLength": %d, "description": "one task per key and owner"}
  }
}`, maxTitle, maxNotes, maxKey))

// ParamsSchema implements actions.Action.
func (*CreateAction) ParamsSchema() json.RawMessage { return createSchema }

// CreateParams are task.create's params.
type CreateParams struct {
	Title      string           `json:"title"`
	Notes      string           `json:"notes,omitempty"`
	Due        string           `json:"due,omitempty"`
	Visibility scope.Visibility `json:"visibility,omitempty"`
	SourceKind string           `json:"source_kind,omitempty"`
	SourceID   string           `json:"source_id,omitempty"`
	DedupeKey  string           `json:"dedupe_key,omitempty"`
}

// CreateResult is what Execute stores; Revert reads it.
type CreateResult struct {
	TaskID  uuid.UUID `json:"task_id"`
	Created bool      `json:"created"`
}

func (p CreateParams) newTask(proposal uuid.UUID) (NewTask, error) {
	n := NewTask{Title: p.Title, Notes: p.Notes, Visibility: p.Visibility, SourceKind: p.SourceKind,
		DedupeKey: p.DedupeKey, Origin: OriginAction, ProposalID: proposal}
	if p.Due != "" {
		d, err := time.Parse(time.DateOnly, p.Due)
		if err != nil {
			return n, fmt.Errorf("%w: due", ErrInvalid)
		}
		n.Due = &d
	}
	if p.SourceID != "" {
		id, err := uuid.Parse(p.SourceID)
		if err != nil {
			return n, fmt.Errorf("%w: source_id", ErrInvalid)
		}
		n.SourceID = id
	}
	return n, nil
}

// Execute implements actions.Action: idempotent by proposal id (a retry finds the task it made).
func (a *CreateAction) Execute(ctx context.Context, run actions.Run) (json.RawMessage, error) {
	var p CreateParams
	if err := json.Unmarshal(run.Params, &p); err != nil {
		return nil, fmt.Errorf("%w: params", ErrInvalid)
	}
	n, err := p.newTask(run.ProposalID)
	if err != nil {
		return nil, err
	}
	cause, err := a.cause(ctx, run.Tx, run.ProposalID)
	if err != nil {
		return nil, err
	}
	t, created, err := a.svc.createTx(ctx, run.Tx, run.Scope, n, cause)
	if err != nil {
		return nil, err
	}
	return json.Marshal(CreateResult{TaskID: t.ID, Created: created})
}

func (a *CreateAction) cause(ctx context.Context, tx pgx.Tx, proposal uuid.UUID) (func(events.Event) events.Event, error) {
	if a.causes == nil {
		return nil, nil
	}
	c, ok, err := a.causes.CauseOf(ctx, tx, proposal)
	if err != nil || !ok {
		return nil, err
	}
	return func(e events.Event) events.Event { return c.Apply(e, proposal) }, nil
}

// Revert implements actions.Action: deletes the task this proposal created (a task that already
// existed under the same dedupe key is left alone).
func (a *CreateAction) Revert(ctx context.Context, run actions.Run, result json.RawMessage) error {
	var r CreateResult
	if err := json.Unmarshal(result, &r); err != nil {
		return fmt.Errorf("%w: result", ErrInvalid)
	}
	if !r.Created {
		return nil
	}
	t, err := deleteOwnTask(ctx, run.Tx, r.TaskID, run.ProposalID)
	if errors.Is(err, ErrNotFound) {
		return nil // deleted by hand meanwhile
	}
	if err != nil {
		return err
	}
	e := a.svc.event(t, KindDeleted, run.Scope, t.Visibility, "user")
	e.Origin = fmt.Sprintf("action:%s", run.ProposalID)
	return a.svc.publisher.Publish(ctx, run.Tx, e)
}

func deleteOwnTask(ctx context.Context, tx pgx.Tx, id, proposal uuid.UUID) (Task, error) {
	return scanTask(tx.QueryRow(ctx, `DELETE FROM tasks WHERE id = $1 AND proposal_id = $2 RETURNING `+taskColumns, id, proposal))
}
