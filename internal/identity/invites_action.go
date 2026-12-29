package identity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/sdk/actions"
)

// The decision engine's side of household administration: the plans an invite (KindInvite) and a change of a
// relationship that binds another member (KindRelationship, invites_people.go) become in a household with other
// members. The engine collects them with the module's actions (Module.Actions).

// Actions implements module.Module: an invite, a relationship change and another member's birth date, all plans a
// person makes in the app.
func (m *Module) Actions() []actions.Action {
	return []actions.Action{InviteAction{svc: m.svc}, RelationshipAction{svc: m.svc}, BirthDateAction{svc: m.svc}}
}

// inviteField is the diff field of an invite: the household gains a member.
const inviteField = "member"

// InviteAction writes an invite the other members approved (KindInvite). Plans of it come from InviteMember
// only: the action refuses any other way to the executor (a rule's step, a plan an agent made), and the
// database's insert guard refuses an invite without its approved plan anyway.
type InviteAction struct{ svc *Service }

var (
	_ actions.Action       = InviteAction{}
	_ actions.Differ       = InviteAction{}
	_ actions.DiffSpecer   = InviteAction{}
	_ actions.DryRunner    = InviteAction{}
	_ actions.RiskClasser  = InviteAction{}
	_ actions.EmptyRefuser = InviteAction{}
)

// Kind implements actions.Action.
func (InviteAction) Kind() string { return KindInvite }

// BaseRisk implements actions.RiskClasser: who decides in the household changes (structural).
func (InviteAction) BaseRisk() actions.Risk { return actions.RiskC3 }

// DryRunSafe implements actions.DryRunner: the dry run only reads (Execute).
func (InviteAction) DryRunSafe() {}

// RefuseEmpty implements actions.EmptyRefuser.
func (InviteAction) RefuseEmpty() {}

// External says to the rule engine that household rules may not use it.
func (InviteAction) External() bool { return true }

var invitePlanSchema = json.RawMessage(`{"type":"object","additionalProperties":false,
	"required":["invite_id","email","display_name","role","days","token_hash"],
	"properties":{"invite_id":{"type":"string","format":"uuid"},"email":{"type":"string","minLength":3,"maxLength":254},
	"display_name":{"type":"string","maxLength":100},"role":{"type":"string","enum":["member"]},
	"days":{"type":"integer","minimum":1,"maximum":30},"token_hash":{"type":"string","pattern":"^[0-9a-f]{64}$"}}}`)

// ParamsSchema implements actions.Action.
func (InviteAction) ParamsSchema() json.RawMessage { return invitePlanSchema }

// inviteChange is the result (and preview) of the action: the invite it writes, without the token's hash.
type inviteChange struct {
	InviteID    uuid.UUID `json:"invite_id"`
	HouseholdID uuid.UUID `json:"household_id"`
	Email       string    `json:"email"`
	DisplayName string    `json:"display_name"`
	Role        Role      `json:"role"`
	Days        int       `json:"days"`
}

// Diff implements actions.Differ: one row on the household's record, which every member sees (so the plan
// is C3 on shared records and the quorum governs it), plus its lifetime.
func (InviteAction) Diff(params, preview json.RawMessage) ([]actions.DiffRow, error) {
	var ch inviteChange
	if len(preview) > 0 {
		var res struct{ Changes []inviteChange }
		if err := json.Unmarshal(preview, &res); err != nil {
			return nil, err
		}
		if len(res.Changes) != 1 {
			return nil, errors.New("identity: invite preview: one change expected")
		}
		ch = res.Changes[0]
	} else {
		var p invitePlan
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		ch = inviteChange{InviteID: p.InviteID, Email: p.Email, DisplayName: p.DisplayName, Role: p.Role, Days: p.Days}
	}
	id := ""
	if ch.HouseholdID != uuid.Nil {
		id = ch.HouseholdID.String()
	}
	after := ch.Email
	if ch.DisplayName != "" {
		after = ch.DisplayName + " <" + ch.Email + ">"
	}
	return []actions.DiffRow{
		{Entity: "household", ID: id, Field: inviteField, Before: "", After: after, Reason: "invite", Shared: true},
		{Entity: "household", ID: id, Field: "invite_days", Before: "", After: strconv.Itoa(ch.Days), Reason: "invite", Shared: true},
	}, nil
}

// DiffSpec implements actions.DiffSpecer: the household's record (the rows say shared themselves).
func (InviteAction) DiffSpec() actions.DiffSpec {
	return actions.DiffSpec{Entity: "household", Field: inviteField}
}

// Execute implements actions.Action. In the plan's dry run (the proposal is not stored yet) it only checks and
// reports the invite; the approved plan writes it, in its author's scope.
func (a InviteAction) Execute(ctx context.Context, run actions.Run) (json.RawMessage, error) {
	var p invitePlan
	if err := json.Unmarshal(run.Params, &p); err != nil {
		return nil, fmt.Errorf("%w: invite: %v", actions.ErrInvalid, err)
	}
	if clean, fields := cleanInvite(InviteInput{Email: p.Email, DisplayName: p.DisplayName, Days: p.Days}); len(fields) > 0 ||
		clean.Email != p.Email || p.Role != RoleMember || p.InviteID == uuid.Nil {
		return nil, fmt.Errorf("%w: invite: the plan's invite is not valid", actions.ErrInvalid)
	}
	sc := run.Scope
	res, err := json.Marshal(map[string]any{"changes": []inviteChange{{InviteID: p.InviteID, HouseholdID: sc.HouseholdID,
		Email: p.Email, DisplayName: p.DisplayName, Role: p.Role, Days: p.Days}}})
	if err != nil {
		return nil, err
	}
	if err := lockInvites(ctx, run.Tx, sc.HouseholdID); err != nil {
		return nil, err
	}
	if _, err := a.svc.checkInviter(ctx, run.Tx, sc, p.Email); err != nil {
		if errors.Is(err, ErrOwnerOnly) || errors.As(err, new(*ValidationError)) {
			return nil, river.JobCancel(fmt.Errorf("%w: %v", actions.ErrConflict, err))
		}
		return nil, err
	}
	approved, err := planApproved(ctx, run.Tx, run.ProposalID, KindInvite)
	if errors.Is(err, pgx.ErrNoRows) {
		return res, nil // the dry run of the plan being made
	}
	if err != nil {
		return nil, err
	}
	if !approved {
		return nil, river.JobCancel(fmt.Errorf("%w: an invite is written only by InviteMember's plan, approved under the quorum",
			actions.ErrForbidden))
	}
	if _, err := a.svc.writeInvite(ctx, run.Tx, sc, p, run.ProposalID); err != nil {
		return nil, err
	}
	a.svc.logger.InfoContext(ctx, "identity: invite approved and written", "household_id", sc.HouseholdID,
		"invite_id", p.InviteID, "proposal_id", run.ProposalID)
	return res, nil
}

// Revert implements actions.Action: never. An invite is revoked (RevokeInvite), a member who joined stays.
func (InviteAction) Revert(context.Context, actions.Run, json.RawMessage) error {
	return fmt.Errorf("%w: an invite is not reverted; revoke it instead", actions.ErrConflict)
}

// planApproved reads the plan id of kind in tx (its author's scope): pgx.ErrNoRows while it is not stored
// (the dry run of the plan being made), else whether it is a person's plan in the app, C3 on shared records,
// approved by its author and approved (the engine approves a plan the quorum governs only once the quorum is
// met).
func planApproved(ctx context.Context, tx pgx.Tx, id uuid.UUID, kind string) (bool, error) {
	var ok bool
	err := tx.QueryRow(ctx, `SELECT action_kind = $2 AND origin = 'user' AND status = 'approved' AND risk_class = 'C3'
			AND shared AND author_approved_at IS NOT NULL
		FROM proposed_actions WHERE id = $1 AND owner_id = lh_user_id()`, id, kind).Scan(&ok)
	return ok, err
}
