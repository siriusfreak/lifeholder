package pipelines

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Subject kinds of this module's events.
const (
	SubjectRule = "pipeline_rule"
	SubjectRun  = "pipeline_run"
)

// Origin says who made a rule.
type Origin string

const (
	OriginSystem Origin = "system" // built in, seeded per user, only toggled
	OriginUser   Origin = "user"
	OriginAgent  Origin = "agent" // proposed in chat; lands disabled as a trial
)

// Step is one action of a rule. Params is a JSON object; a string value starting with "=" is an
// expression evaluated against the same environment as the condition ("==" escapes a literal "=").
type Step struct {
	Action string         `json:"action"`
	Params map[string]any `json:"params"`
	// Auto approves the proposal right away. Honoured only for actions that declare
	// AutoApprove() true (internal, reversible); everything else waits for the owner (§9.3).
	Auto bool `json:"auto,omitempty"`
}

// Draft is a rule as written by a user or the agent, before it is stored.
type Draft struct {
	Name        string
	TriggerKind string
	Condition   string
	Steps       []Step
	Visibility  scope.Visibility
}

// Rule is a stored rule.
type Rule struct {
	ID          uuid.UUID
	OwnerID     uuid.UUID
	HouseholdID uuid.UUID
	Visibility  scope.Visibility
	Name        string
	TriggerKind string
	Condition   string
	Steps       []Step
	Enabled     bool
	Trial       bool
	Origin      Origin
	SystemKey   string
	RunCount    int
	LastRunAt   *time.Time
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// Draft returns the editable part of r.
func (r Rule) Draft() Draft {
	return Draft{Name: r.Name, TriggerKind: r.TriggerKind, Condition: r.Condition, Steps: r.Steps, Visibility: r.Visibility}
}

// sees reports whether the rule reacts to an event of owner/visibility: a private rule only to its
// owner's events, a household rule only to household-visible ones (§9.2).
func (r Rule) sees(eventOwner uuid.UUID, v scope.Visibility) bool {
	if r.Visibility == scope.Household {
		return v == scope.Household
	}
	return eventOwner == r.OwnerID
}

// RunStatus is the outcome of one rule run.
type RunStatus string

const (
	RunMatched RunStatus = "matched"
	RunFailed  RunStatus = "failed"
	RunLoopCut RunStatus = "loop_cut"
)

// RunStep is one proposal a run created.
type RunStep struct {
	Action     string    `json:"action"`
	ProposalID uuid.UUID `json:"proposal_id"`
	Auto       bool      `json:"auto"`
	// Status of the proposal, filled when listing (proposed, executed, rejected, ...).
	Status string `json:"-"`
}

// Run is one journal entry.
type Run struct {
	ID          uuid.UUID
	OwnerID     uuid.UUID
	Visibility  scope.Visibility
	RuleID      uuid.UUID
	RuleName    string
	EventID     uuid.UUID
	EventKind   string
	SubjectKind string
	SubjectID   uuid.UUID
	Status      RunStatus
	Error       string
	Steps       []RunStep
	CreatedAt   time.Time
}

// Errors returned by the service.
var (
	ErrNotFound  = errors.New("pipelines: not found")
	ErrForbidden = errors.New("pipelines: only the owner may do this")
	ErrSystem    = errors.New("pipelines: built-in rules can only be switched on or off")
	ErrInvalid   = errors.New("pipelines: invalid input")
	ErrNotBound  = errors.New("pipelines: module not bound to the event catalog and action registry")
)

// Problem is one validation finding, addressed by field path (name, trigger_kind, condition,
// steps[1].params.title) so the editor can show it next to the input.
type Problem struct {
	Field   string
	Message string
}

// ValidationError lists everything wrong with a draft; errors.Is(err, ErrInvalid) holds.
type ValidationError struct{ Problems []Problem }

func (e *ValidationError) Error() string {
	parts := make([]string, len(e.Problems))
	for i, p := range e.Problems {
		parts[i] = p.Field + ": " + p.Message
	}
	return "pipelines: invalid rule: " + strings.Join(parts, "; ")
}

// Unwrap makes errors.Is(err, ErrInvalid) true.
func (e *ValidationError) Unwrap() error { return ErrInvalid }

func stepField(i int, rest string) string {
	f := fmt.Sprintf("steps[%d]", i)
	if rest != "" {
		f += "." + rest
	}
	return f
}

// ListScope narrows a rule list by ownership.
type ListScope string

const (
	ListMine      ListScope = "mine"
	ListHousehold ListScope = "household"
	ListAll       ListScope = "all"
)

// Patch changes a rule; nil fields stay.
type Patch struct {
	Name        *string
	TriggerKind *string
	Condition   *string
	Steps       *[]Step
	Visibility  *scope.Visibility
	Enabled     *bool
}

func (p Patch) onlyEnabled() bool {
	return p.Name == nil && p.TriggerKind == nil && p.Condition == nil && p.Steps == nil && p.Visibility == nil
}

func (p Patch) apply(d Draft) Draft {
	if p.Name != nil {
		d.Name = *p.Name
	}
	if p.TriggerKind != nil {
		d.TriggerKind = *p.TriggerKind
	}
	if p.Condition != nil {
		d.Condition = *p.Condition
	}
	if p.Steps != nil {
		d.Steps = *p.Steps
	}
	if p.Visibility != nil {
		d.Visibility = *p.Visibility
	}
	return d
}
