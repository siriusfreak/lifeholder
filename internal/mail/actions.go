package mail

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Action kinds (§9.3). They are the only Gmail mutations: rules, chat and the agent propose them,
// the owner approves, the actions job executes them, and each records what it changed so Revert
// can undo exactly that.
const (
	ActionLabel   = "gmail.label"
	ActionArchive = "gmail.archive"
)

// labelPattern is the allowlist: lifeholder only ever touches its own lh/* labels (plus INBOX for
// archive, which is a separate action).
const labelPattern = `^lh/[a-z0-9][a-z0-9_/-]{0,48}$`

var labelRe = regexp.MustCompile(labelPattern)

// ValidLabel reports whether name may be added or removed by gmail.label.
func ValidLabel(name string) bool { return labelRe.MatchString(name) }

// LabelParams are gmail.label's params.
type LabelParams struct {
	EmailID uuid.UUID `json:"email_id"`
	Add     []string  `json:"add,omitempty"`
	Remove  []string  `json:"remove,omitempty"`
}

// ArchiveParams are gmail.archive's params.
type ArchiveParams struct {
	EmailID uuid.UUID `json:"email_id"`
}

// modifyResult is what Execute stores and Revert reads: label ids actually added and removed.
type modifyResult struct {
	GmailID string   `json:"gmail_id"`
	Added   []string `json:"added"`
	Removed []string `json:"removed"`
}

const uuidPattern = `^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`

var labelSchema = json.RawMessage(`{
  "type": "object", "additionalProperties": false, "required": ["email_id"],
  "properties": {
    "email_id": {"type": "string", "pattern": "` + uuidPattern + `"},
    "add": {"type": "array", "maxItems": 5, "items": {"type": "string", "pattern": "` + labelPattern + `"}},
    "remove": {"type": "array", "maxItems": 5, "items": {"type": "string", "pattern": "` + labelPattern + `"}}
  }
}`)

var archiveSchema = json.RawMessage(`{
  "type": "object", "additionalProperties": false, "required": ["email_id"],
  "properties": {"email_id": {"type": "string", "pattern": "` + uuidPattern + `"}}
}`)

// gmailMutator applies label changes for the owner of the run.
type gmailMutator struct {
	tokens port.GoogleTokens
	gmail  GmailFactory
	pub    events.Publisher
}

// modify adds/removes labels (by id or by lh/* name) on the run owner's email and returns what
// changed. addNames are created in Gmail when missing.
func (m gmailMutator) modify(ctx context.Context, run actions.Run, emailID uuid.UUID, add, remove []string, byName bool) (modifyResult, error) {
	e, err := getEmail(ctx, run.Tx, emailID, false)
	if err != nil {
		return modifyResult{}, err
	}
	if e.OwnerID != run.Scope.UserID {
		// RLS already hides other users' mail; this keeps the rule explicit (§9.2).
		return modifyResult{}, ErrForbidden
	}
	ts, err := m.tokens.TokenSource(ctx, run.Scope, port.CapGmail)
	if err != nil {
		return modifyResult{}, jobs.Safe("gmail action: no usable Google grant", err)
	}
	gm, err := m.gmail(ctx, ts)
	if err != nil {
		return modifyResult{}, err
	}
	addIDs, removeIDs := add, remove
	if byName {
		labels, err := gm.Labels(ctx)
		if err != nil {
			return modifyResult{}, err
		}
		if addIDs, err = labelIDs(ctx, gm, labels, add, true); err != nil {
			return modifyResult{}, err
		}
		if removeIDs, err = labelIDs(ctx, gm, labels, remove, false); err != nil {
			return modifyResult{}, err
		}
	}
	res := modifyResult{GmailID: e.GmailID, Added: []string{}, Removed: []string{}}
	for _, id := range addIDs {
		if !slices.Contains(e.Labels, id) {
			res.Added = append(res.Added, id)
		}
	}
	for _, id := range removeIDs {
		if slices.Contains(e.Labels, id) {
			res.Removed = append(res.Removed, id)
		}
	}
	if len(addIDs) == 0 && len(removeIDs) == 0 {
		return res, nil
	}
	now, err := gm.ModifyLabels(ctx, e.GmailID, addIDs, removeIDs)
	if err != nil {
		return modifyResult{}, err
	}
	if err := setLabels(ctx, run.Tx, e.ID, nonNil(now)); err != nil {
		return modifyResult{}, err
	}
	// The notice reaches the inbox once the actions job commits the proposal's new status.
	return res, publish(ctx, m.pub, run.Tx, KindEmailUpdated, SubjectEmail, e.ID, run.Scope, scope.Private,
		"action:"+run.ProposalID.String(), nil)
}

// labelIDs maps lh/* names to Gmail label ids, creating missing ones when create is set; a name
// that does not exist and need not be created is simply absent from the result.
func labelIDs(ctx context.Context, gm Gmail, labels []Label, names []string, create bool) ([]string, error) {
	var out []string
	for _, n := range names {
		if !ValidLabel(n) {
			return nil, ErrLabelNotAllowed
		}
		i := slices.IndexFunc(labels, func(l Label) bool { return l.Name == n })
		switch {
		case i >= 0:
			out = append(out, labels[i].ID)
		case create:
			l, err := gm.CreateLabel(ctx, n)
			if err != nil {
				return nil, err
			}
			out = append(out, l.ID)
		}
	}
	return out, nil
}

// revert undoes a stored modifyResult.
func (m gmailMutator) revert(ctx context.Context, run actions.Run, emailID uuid.UUID, raw json.RawMessage) error {
	var r modifyResult
	if err := json.Unmarshal(raw, &r); err != nil {
		return fmt.Errorf("%w: result", ErrInvalid)
	}
	if len(r.Added) == 0 && len(r.Removed) == 0 {
		return nil
	}
	_, err := m.modify(ctx, run, emailID, r.Removed, r.Added, false)
	return err
}

// LabelAction is gmail.label: add/remove lh/* labels only.
type LabelAction struct{ m gmailMutator }

var _ actions.Action = LabelAction{}

// Kind implements actions.Action.
func (LabelAction) Kind() string { return ActionLabel }

// ParamsSchema implements actions.Action.
func (LabelAction) ParamsSchema() json.RawMessage { return labelSchema }

// Execute implements actions.Action.
func (a LabelAction) Execute(ctx context.Context, run actions.Run) (json.RawMessage, error) {
	var p LabelParams
	if err := json.Unmarshal(run.Params, &p); err != nil {
		return nil, fmt.Errorf("%w: params", ErrInvalid)
	}
	if err := checkLabelParams(p); err != nil {
		return nil, err
	}
	res, err := a.m.modify(ctx, run, p.EmailID, p.Add, p.Remove, true)
	if err != nil {
		return nil, err
	}
	return json.Marshal(res)
}

// Revert implements actions.Action.
func (a LabelAction) Revert(ctx context.Context, run actions.Run, result json.RawMessage) error {
	var p LabelParams
	if err := json.Unmarshal(run.Params, &p); err != nil {
		return fmt.Errorf("%w: params", ErrInvalid)
	}
	return a.m.revert(ctx, run, p.EmailID, result)
}

// checkLabelParams enforces the allowlist in code as well as in the schema: a registry without
// schema validation must still never touch a system or user label.
func checkLabelParams(p LabelParams) error {
	if p.EmailID == uuid.Nil || len(p.Add)+len(p.Remove) == 0 {
		return fmt.Errorf("%w: email_id and at least one label", ErrInvalid)
	}
	for _, l := range slices.Concat(p.Add, p.Remove) {
		if !ValidLabel(l) {
			return ErrLabelNotAllowed
		}
	}
	return nil
}

// ArchiveAction is gmail.archive: remove INBOX.
type ArchiveAction struct{ m gmailMutator }

var _ actions.Action = ArchiveAction{}

// Kind implements actions.Action.
func (ArchiveAction) Kind() string { return ActionArchive }

// ParamsSchema implements actions.Action.
func (ArchiveAction) ParamsSchema() json.RawMessage { return archiveSchema }

// Execute implements actions.Action.
func (a ArchiveAction) Execute(ctx context.Context, run actions.Run) (json.RawMessage, error) {
	var p ArchiveParams
	if err := json.Unmarshal(run.Params, &p); err != nil || p.EmailID == uuid.Nil {
		return nil, fmt.Errorf("%w: params", ErrInvalid)
	}
	res, err := a.m.modify(ctx, run, p.EmailID, nil, []string{"INBOX"}, false)
	if err != nil {
		return nil, err
	}
	return json.Marshal(res)
}

// Revert implements actions.Action.
func (a ArchiveAction) Revert(ctx context.Context, run actions.Run, result json.RawMessage) error {
	var p ArchiveParams
	if err := json.Unmarshal(run.Params, &p); err != nil {
		return fmt.Errorf("%w: params", ErrInvalid)
	}
	return a.m.revert(ctx, run, p.EmailID, result)
}

// Proposer is the slice of actions.Proposals the inbox buttons need. The integrator passes the
// platform's Proposals (built after the module set, so through a late-bound wrapper).
type Proposer interface {
	Propose(ctx context.Context, s scope.Scope, in actions.NewProposal) (actions.Proposal, error)
	Approve(ctx context.Context, s scope.Scope, id uuid.UUID) (actions.Proposal, error)
	RequestRevert(ctx context.Context, s scope.Scope, id uuid.UUID) error
}

var errNoProposer = errors.New("mail: action proposals are not wired")
