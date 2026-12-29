package actions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Run is what an action executes against: the proposal id is the idempotency key (a retried job
// calls Execute again with the same id), and Tx is the owner-scoped transaction in which the
// proposal row is locked, so internal mutations commit atomically with the status change.
type Run struct {
	ProposalID uuid.UUID
	Scope      scope.Scope
	Params     json.RawMessage
	Tx         pgx.Tx
	// report collects what a Revert left alone (Skip); nil outside a revert.
	report *reportSink
	// author is the plan's author when a Revert runs in the spouse's scope (zero otherwise).
	author scope.Scope
}

// AsAuthor runs fn with Tx in the plan author's RLS scope and switches back to Run.Scope after.
// A spouse's revert runs in the spouse's scope, so an action that keeps its undo state in the
// author's own rows (a bulk run's items) reads and closes them through AsAuthor and still sets
// the records back as the spouse. Outside a spouse's revert it just runs fn.
func (r Run) AsAuthor(ctx context.Context, fn func() error) error {
	if r.author.UserID == uuid.Nil || r.author.UserID == r.Scope.UserID {
		return fn()
	}
	if err := asMember(ctx, r.Tx, r.author); err != nil {
		return err
	}
	ferr := fn()
	if err := asMember(ctx, r.Tx, r.Scope); err != nil {
		return err
	}
	return ferr
}

// Action is something rules, chat or the agent can ask for and a user approves (§9.3).
// Execute must be idempotent by Run.ProposalID; Revert undoes it using the stored result, leaves a
// record changed since alone and says so with Run.Skip (the revert report, AGENT-FIRST §1.3).
type Action interface {
	Kind() string
	ParamsSchema() json.RawMessage // JSON Schema shown to the agent and the approval UI
	Execute(ctx context.Context, run Run) (result json.RawMessage, err error)
	Revert(ctx context.Context, run Run, result json.RawMessage) error
}

var kindPattern = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`)

// Registry indexes actions by kind and holds each action's compiled params schema.
type Registry struct {
	actions map[string]Action
	schemas map[string]*jsonschema.Resolved
	// defaults are the autonomy policy's declared default modes (UseDefaultModes).
	defaults map[string]Mode
}

// NewRegistry validates kinds, rejects duplicates and compiles every ParamsSchema, so a broken
// schema stops startup instead of letting any params through.
func NewRegistry(actions ...Action) (*Registry, error) {
	r := &Registry{actions: map[string]Action{}, schemas: map[string]*jsonschema.Resolved{}}
	for _, a := range actions {
		if a == nil {
			continue
		}
		if !kindPattern.MatchString(a.Kind()) {
			return nil, fmt.Errorf("actions: invalid kind %q", a.Kind())
		}
		if _, dup := r.actions[a.Kind()]; dup {
			return nil, fmt.Errorf("actions: duplicate kind %q", a.Kind())
		}
		rs, err := compileParams(a.ParamsSchema())
		if err != nil {
			return nil, fmt.Errorf("actions: %s: params schema: %w", a.Kind(), err)
		}
		r.actions[a.Kind()] = a
		r.schemas[a.Kind()] = rs
	}
	return r, nil
}

func compileParams(raw json.RawMessage) (*jsonschema.Resolved, error) {
	if len(raw) == 0 {
		return nil, errors.New("empty schema")
	}
	var s jsonschema.Schema
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, err
	}
	return s.Resolve(nil)
}

// ValidateParams checks params (a JSON object) against the kind's ParamsSchema. Proposals are
// checked when they are made, so the user never approves something that can only fail later.
func (r *Registry) ValidateParams(kind string, params json.RawMessage) error {
	rs, ok := r.schemas[kind]
	if !ok {
		return fmt.Errorf("%w: %s", ErrUnknownKind, kind)
	}
	// jsonschema-go validates the generic form encoding/json produces.
	var generic any
	if err := json.Unmarshal(params, &generic); err != nil {
		return fmt.Errorf("%w: params are not JSON", ErrInvalid)
	}
	if _, isObj := generic.(map[string]any); !isObj {
		return fmt.Errorf("%w: params must be a JSON object", ErrInvalid)
	}
	if err := rs.Validate(generic); err != nil {
		return fmt.Errorf("%w: params: %v", ErrInvalid, err)
	}
	return nil
}

// Get returns the action for kind.
func (r *Registry) Get(kind string) (Action, bool) {
	a, ok := r.actions[kind]
	return a, ok
}

// Kinds returns the registered kinds, sorted.
func (r *Registry) Kinds() []string {
	out := make([]string, 0, len(r.actions))
	for k := range r.actions {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// Status of a proposal.
type Status string

const (
	StatusProposed Status = "proposed"
	StatusApproved Status = "approved"
	StatusRejected Status = "rejected"
	StatusExecuted Status = "executed"
	StatusReverted Status = "reverted"
	StatusFailed   Status = "failed"
	// StatusSuperseded: a newer plan of the same plan group (a schedule's next run) or the
	// person's edit of the plan replaced it.
	StatusSuperseded Status = "superseded"
)

// validStatus reports whether s is a status (or "" for any).
func validStatus(s Status) bool {
	switch s {
	case "", StatusProposed, StatusApproved, StatusRejected, StatusExecuted, StatusReverted, StatusFailed, StatusSuperseded:
		return true
	}
	return false
}

// Origin of a proposal.
type Origin string

const (
	OriginChat  Origin = "chat"
	OriginRule  Origin = "rule"
	OriginAgent Origin = "agent"
	// OriginSchedule is a scheduled agent run: it only plans; a person approves in the app.
	OriginSchedule Origin = "schedule"
	// OriginUser is a person's own edit of an agent's plan.
	OriginUser Origin = "user"
)

// Proposal is a proposed_actions row.
type Proposal struct {
	ID            uuid.UUID
	OwnerID       uuid.UUID
	HouseholdID   uuid.UUID
	Visibility    scope.Visibility
	Kind          string
	Params        json.RawMessage
	Origin        Origin
	OriginRef     string
	Summary       string          // what the plan said it would do (MCP plans, §9.67)
	Preview       json.RawMessage // the plan's dry-run result
	PreviewDigest []byte
	Status        Status
	Result        json.RawMessage
	Error         string
	CreatedAt     time.Time
	UpdatedAt     time.Time
	DecidedAt     *time.Time
	ExecutedAt    *time.Time
	RevertedAt    *time.Time

	// What the server knows about the plan (AGENT-FIRST §2.2), apart from the agent's Summary.
	SessionID        *uuid.UUID
	PlanGroup        string
	Diff             []DiffRow // nil for a proposal made before diffs were stored
	Risk             Risk      // "" for such old proposals
	RiskReasons      []string
	Approval         Approval
	NeedsSecond      bool // = ApprovalsNeeded > 0 (read so; the column went with the contract release, ADR 0008 §2)
	Shared           bool
	Provenance       Provenance
	Cites            []string
	DecidedBy        *uuid.UUID
	Consent          Consent
	DecisionNote     string
	AuthorApprovedAt *time.Time
	ExpiresAt        *time.Time
	RevertReport     *RevertReport
	RevertedBy       *uuid.UUID
	// The approval quorum when the plan was made (quorum.go): the other adults asked, how many
	// approve it and how many vetoes stop it (0: none). All zero for a plan it does not govern.
	Approvers       []uuid.UUID
	ApprovalsNeeded int
	VetoesNeeded    int
}

// Open reports whether the proposal still waits for a decision.
func (p Proposal) Open() bool { return p.Status == StatusProposed }

// Errors returned by Proposals.
var (
	ErrUnknownKind = errors.New("actions: unknown action kind")
	ErrNotFound    = errors.New("actions: proposal not found")
	ErrConflict    = errors.New("actions: proposal is not in a state that allows this")
	ErrInvalid     = errors.New("actions: invalid proposal")
	// ErrForbidden: the caller may not do this to the proposal (not its author, or the spouse on
	// a plan they may only see).
	ErrForbidden = errors.New("actions: not allowed for this member")
	// ErrNeedsApproval: the plan must be approved by its author in the app.
	ErrNeedsApproval = errors.New("actions: needs approval in the app")
	// ErrTooMany: a schedule has too many open plans, or a batch is too large.
	ErrTooMany = errors.New("actions: too many open plans")
)
