package actions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Changing the approval policy (ADR 0008 §2, owner decision 17 of 2026-12-25). The quorum protects
// the other members, so the member it binds cannot switch it off alone: SetApprovalPolicy makes a
// C3 plan on shared records (kind KindApprovalPolicy, origin user) under the policy in force. It
// applies once the approvals the current policy asks are given (at once when it asks none, as in a
// one-member household), and a veto under the current policy stops it. The owner role does not
// bypass this. Every plan keeps the quorum it was made with, so a weaker policy applies only to
// plans made after it was approved.
//
// RLS lets any member update their household row, so the column has a guard of its own
// (lh_guard_approval_policy, migration 20270204040000): a member's transaction changes it only
// while it names an approved plan of this kind, which only the action's Execute does.

// KindApprovalPolicy is the action kind of a change of the household's approval policy.
const KindApprovalPolicy = "actions.approval_policy"

// ApprovalPolicyAction applies an approved change of the household's approval policy. It is not a
// module's: the composition root registers it with the modules' actions (module.Set.ActionRegistry's
// extra). Without it SetApprovalPolicy answers ErrUnknownKind.
type ApprovalPolicyAction struct{}

var (
	_ Action       = ApprovalPolicyAction{}
	_ Differ       = ApprovalPolicyAction{}
	_ DryRunner    = ApprovalPolicyAction{}
	_ RiskClasser  = ApprovalPolicyAction{}
	_ EmptyRefuser = ApprovalPolicyAction{}
)

// NewApprovalPolicyAction is the action the registry needs for SetApprovalPolicy.
func NewApprovalPolicyAction() ApprovalPolicyAction { return ApprovalPolicyAction{} }

// Kind implements Action.
func (ApprovalPolicyAction) Kind() string { return KindApprovalPolicy }

// BaseRisk implements RiskClasser: structural.
func (ApprovalPolicyAction) BaseRisk() Risk { return RiskC3 }

// DryRunSafe implements DryRunner: the dry run only reads (see Execute).
func (ApprovalPolicyAction) DryRunSafe() {}

// RefuseEmpty implements EmptyRefuser: a change to the policy in force is no plan.
func (ApprovalPolicyAction) RefuseEmpty() {}

// External says to the rule engine that household rules may not use it (they never apply it:
// Execute refuses any plan but SetApprovalPolicy's).
func (ApprovalPolicyAction) External() bool { return true }

func (ApprovalPolicyAction) fixedPlan() {}

var approvalPolicySchema = json.RawMessage(`{"type":"object","additionalProperties":false,"required":["shared_c3","veto"],
	"properties":{"shared_c3":{"type":"string","enum":["any_other_adult","all_adults","majority","none"]},
	"veto":{"type":"string","enum":["any","majority","none"]}}}`)

// ParamsSchema implements Action: the whole new policy.
func (ApprovalPolicyAction) ParamsSchema() json.RawMessage { return approvalPolicySchema }

// policyChange is the result (and preview) of the action: the household's policy before and after.
type policyChange struct {
	HouseholdID uuid.UUID      `json:"household_id"`
	Before      ApprovalPolicy `json:"before"`
	After       ApprovalPolicy `json:"after"`
}

// Diff implements Differ: one row per rule that changes, on the household's record, which every
// member sees (so the plan is C3 on shared records: the quorum governs it).
func (ApprovalPolicyAction) Diff(params, preview json.RawMessage) ([]DiffRow, error) {
	var ch policyChange
	if len(preview) > 0 {
		var res struct{ Changes []policyChange }
		if err := json.Unmarshal(preview, &res); err != nil {
			return nil, err
		}
		if len(res.Changes) != 1 {
			return nil, errors.New("actions: approval policy preview: one change expected")
		}
		ch = res.Changes[0]
	} else if err := json.Unmarshal(params, &ch.After); err != nil {
		return nil, err
	}
	id := ""
	if ch.HouseholdID != uuid.Nil {
		id = ch.HouseholdID.String()
	}
	rows := []DiffRow{}
	add := func(field, before, after string) {
		if before != after {
			rows = append(rows, DiffRow{Entity: "household", ID: id, Field: field, Before: before, After: after,
				Reason: "approval_policy", Shared: true})
		}
	}
	add("shared_c3", string(ch.Before.SharedC3), string(ch.After.SharedC3))
	add("veto", string(ch.Before.Veto), string(ch.After.Veto))
	return rows, nil
}

// DiffSpec implements DiffSpecer: the household's record (no table to read visibility from; the
// rows say shared themselves).
func (ApprovalPolicyAction) DiffSpec() DiffSpec {
	return DiffSpec{Entity: "household", Field: "approval_policy"}
}

// Execute implements Action. In the plan's dry run (the proposal is not stored yet) it only reports
// the change. The approved plan applies it only when it was made by SetApprovalPolicy and its
// quorum is met (with its author's approval and no veto that stops it): any other way to the
// executor (a rule's step, a proposal made elsewhere) is cancelled, and the column's guard would
// refuse the write anyway.
func (ApprovalPolicyAction) Execute(ctx context.Context, run Run) (json.RawMessage, error) {
	var want ApprovalPolicy
	if err := json.Unmarshal(run.Params, &want); err != nil {
		return nil, fmt.Errorf("%w: approval policy: %v", ErrInvalid, err)
	}
	if err := want.Validate(); err != nil {
		return nil, err
	}
	before, err := householdPolicy(ctx, run.Tx)
	if err != nil {
		return nil, err
	}
	var hh uuid.UUID
	if err := run.Tx.QueryRow(ctx, `SELECT lh_household_id()`).Scan(&hh); err != nil {
		return nil, err
	}
	res, err := json.Marshal(map[string]any{"changes": []policyChange{{HouseholdID: hh, Before: before, After: want}}})
	if err != nil {
		return nil, err
	}
	if before == want {
		return res, nil // nothing to write (an empty plan is refused when it is made)
	}
	pr, err := scan(run.Tx.QueryRow(ctx, `SELECT `+columns+` FROM proposed_actions WHERE id = $1`, run.ProposalID))
	if errors.Is(err, ErrNotFound) {
		return res, nil // the dry run of the plan being made
	}
	if err != nil {
		return nil, err
	}
	if err := policyPlanApproved(ctx, run.Tx, pr); err != nil {
		return nil, river.JobCancel(err)
	}
	raw, err := json.Marshal(want)
	if err != nil {
		return nil, err
	}
	if _, err := run.Tx.Exec(ctx, `SELECT set_config('lh.approval_policy_plan', $1, true)`, pr.ID.String()); err != nil {
		return nil, err
	}
	if _, err := run.Tx.Exec(ctx, `UPDATE households SET approval_policy = approval_policy || $1::jsonb WHERE id = lh_household_id()`,
		raw); err != nil {
		return nil, err
	}
	if _, err := run.Tx.Exec(ctx, `SELECT set_config('lh.approval_policy_plan', '', true)`); err != nil {
		return nil, err
	}
	return res, nil
}

// errPolicyPlan: the plan may not change the approval policy.
var errPolicyPlan = fmt.Errorf("%w: the approval policy changes only through SetApprovalPolicy, under the quorum", ErrForbidden)

// policyPlanApproved checks that pr is SetApprovalPolicy's plan, approved by its author and by the
// quorum it was made with, and not stopped by a veto.
func policyPlanApproved(ctx context.Context, tx pgx.Tx, pr Proposal) error {
	if pr.Kind != KindApprovalPolicy || pr.Origin != OriginUser || pr.Status != StatusApproved || pr.Diff == nil ||
		pr.Risk != RiskC3 || !pr.Shared || pr.AuthorApprovedAt == nil {
		return errPolicyPlan
	}
	q, err := quorumOfProposal(ctx, tx, pr)
	if err != nil {
		return err
	}
	rs, err := reactionsOf(ctx, tx, pr.ID)
	if err != nil {
		return err
	}
	if t := q.count(rs); !q.met(t) || q.stopped(t) {
		return fmt.Errorf("%w: its quorum is not met", errPolicyPlan)
	}
	return nil
}

// Revert implements Action: never. Setting the old policy back is a change like any other, under
// the quorum (SetApprovalPolicy again).
func (ApprovalPolicyAction) Revert(context.Context, Run, json.RawMessage) error {
	return fmt.Errorf("%w: an approval policy change is not reverted; propose the earlier policy instead", ErrConflict)
}

// fixedPlan marks a kind whose plans are neither edited nor reverted (the approval policy: a change
// is undone by another change, under the quorum).
type fixedPlan interface{ fixedPlan() }

// fixed reports whether kind's plans are neither edited nor reverted.
func (r *Registry) fixed(kind string) bool {
	a, ok := r.actions[kind]
	if !ok {
		return false
	}
	_, f := a.(fixedPlan)
	return f
}

// ApprovalPolicyChange is what SetApprovalPolicy did.
type ApprovalPolicyChange struct {
	// Policy is the policy in force after the call: the new one when it applied at once.
	Policy ApprovalPolicy
	// Plan is the change's plan; nil when the policy already was the one asked for.
	Plan *Proposal
	// Applied: the current policy asked no other member, so the change applied at once.
	Applied bool
}

// lockPolicyChanges serializes the changes of the scope's household's approval policy for the rest
// of tx (one open change at a time).
func lockPolicyChanges(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('approval_policy:' || lh_household_id()::text, 0))`)
	return err
}

// GetApprovalPolicy is the household's approval policy and the change waiting for approval, if any
// (any member's, as the caller sees it).
func (p *Proposals) GetApprovalPolicy(ctx context.Context, s scope.Scope) (ApprovalPolicy, *Decision, error) {
	var pol ApprovalPolicy
	var pending *Decision
	err := p.db.InScope(ctx, s, func(tx pgx.Tx) error {
		if err := p.expirePlans(ctx, tx); err != nil {
			return err
		}
		var err error
		if pol, err = householdPolicy(ctx, tx); err != nil {
			return err
		}
		var id uuid.UUID
		err = tx.QueryRow(ctx, `SELECT id FROM action_shared WHERE action_kind = $1 AND status IN ('proposed', 'approved')
			ORDER BY created_at DESC, id LIMIT 1`, KindApprovalPolicy).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		ds, err := p.decisions(ctx, tx, s, QueueFilter{}, nil, id)
		if err != nil || len(ds) == 0 {
			return err
		}
		pending = &ds[0]
		return nil
	})
	return pol, pending, err
}

// SetApprovalPolicy proposes want as the household's approval policy (a rule left empty keeps the
// current one), as the caller's own approved plan: under the current policy it applies at once when
// that asks no other member, otherwise when their approvals arrive (SecondApprove), and their veto
// stops it. One change waits at a time (ErrConflict while another one is open). Only a person
// changes the policy, in the app: a call carrying an agent's caller is refused.
func (p *Proposals) SetApprovalPolicy(ctx context.Context, s scope.Scope, want ApprovalPolicy) (ApprovalPolicyChange, error) {
	if fromAgent(ctx) {
		return ApprovalPolicyChange{}, fmt.Errorf("%w: an agent cannot change the approval policy", ErrForbidden)
	}
	action, ok := p.registry.Get(KindApprovalPolicy)
	if !ok {
		return ApprovalPolicyChange{}, fmt.Errorf("%w: %s", ErrUnknownKind, KindApprovalPolicy)
	}
	var out ApprovalPolicyChange
	err := p.db.InScope(ctx, s, func(tx pgx.Tx) error {
		// The household's lock comes before expiry's row locks (as lockDecision does): a second
		// change waits for the first while it holds nothing the first may still need.
		if err := lockPolicyChanges(ctx, tx); err != nil {
			return err
		}
		if err := p.expirePlans(ctx, tx); err != nil {
			return err
		}
		cur, err := householdPolicy(ctx, tx)
		if err != nil {
			return err
		}
		out.Policy = cur
		if want.SharedC3 == "" {
			want.SharedC3 = cur.SharedC3
		}
		if want.Veto == "" {
			want.Veto = cur.Veto
		}
		if err := want.Validate(); err != nil {
			return err
		}
		if want == cur {
			return nil
		}
		var busy bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM action_shared WHERE action_kind = $1 AND status IN ('proposed', 'approved'))`,
			KindApprovalPolicy).Scan(&busy); err != nil {
			return err
		}
		if busy {
			return fmt.Errorf("%w: a change of the approval policy waits for approval; decide it first", ErrConflict)
		}
		params, err := json.Marshal(want)
		if err != nil {
			return err
		}
		in := NewProposal{Kind: KindApprovalPolicy, Params: params, Origin: OriginUser}
		if err := p.validate(&in); err != nil {
			return err
		}
		pr, err := p.planTx(ctx, tx, s, action, in)
		if err != nil {
			return err
		}
		if pr.Risk != RiskC3 || !pr.Shared {
			return fmt.Errorf("actions: approval policy plan is %s, shared=%v", pr.Risk, pr.Shared)
		}
		q, err := quorumOfProposal(ctx, tx, pr)
		if err != nil {
			return err
		}
		if q.needed > 0 {
			// The caller's own approval is the call; the others' arrive with SecondApprove.
			if pr, err = p.approveTx(ctx, tx, s, pr.ID); err != nil {
				return err
			}
			out.Plan = &pr
			return nil
		}
		if pr, err = p.applyInTx(ctx, tx, s, pr); err != nil {
			return err
		}
		out.Plan, out.Policy, out.Applied = &pr, want, true
		return nil
	})
	return out, err
}

// applyInTx approves the caller's own plan pr (consent app) and executes it in tx right away (the
// approval policy when nobody else is asked): the same core as the actions job, with the same check
// that the result is what the plan's preview showed.
func (p *Proposals) applyInTx(ctx context.Context, tx pgx.Tx, s scope.Scope, pr Proposal) (Proposal, error) {
	pr, err := scan(tx.QueryRow(ctx, `UPDATE proposed_actions SET status = 'approved', decided_at = now(), decided_by = $2,
		consent = 'app', author_approved_at = now() WHERE id = $1 AND status = 'proposed' AND owner_id = lh_user_id()
		RETURNING `+columns, pr.ID, s.UserID))
	if errors.Is(err, ErrNotFound) {
		return Proposal{}, ErrConflict
	}
	if err != nil {
		return Proposal{}, err
	}
	if err := p.publish(ctx, tx, pr, KindDecided, "user"); err != nil {
		return Proposal{}, err
	}
	result, err := p.registry.exec(ctx, tx, pr)
	if err != nil {
		return Proposal{}, err
	}
	if len(pr.PreviewDigest) > 0 {
		d, err := Digest(result)
		if err != nil {
			return Proposal{}, err
		}
		if !bytes.Equal(d, pr.PreviewDigest) {
			return Proposal{}, errStale{fresh: result}
		}
	}
	if err := p.markExecuted(ctx, tx, pr, result); err != nil {
		return Proposal{}, err
	}
	return lockOwn(ctx, tx, pr.ID)
}
