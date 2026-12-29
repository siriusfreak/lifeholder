package actions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// The approval quorum (ADR 0008 §2): a C3 plan on shared records protects the other members, so
// besides its author some of them approve it, as many as the household's approval policy asks of
// the adults other than the author. Which members those are, and how many approvals and vetoes
// decide, is a snapshot taken when the plan is made (proposed_actions.approvers, approvals_needed,
// vetoes_needed, mirrored into action_shared): a member who joins later, or a policy changed later,
// does not change an open plan. A one-member household has nobody to ask: such a plan completes on
// its author's approval.
//
// Every login is an adult in R2 (children are persons without a login, ADR 0008 §1), so the
// household's adults are its users.

// Quorum is how many of the other adults approve a C3 plan on shared records.
type Quorum string

const (
	// QuorumAnyOtherAdult: one of them (with one other adult, that one: the rule before the
	// quorum, and the default).
	QuorumAnyOtherAdult Quorum = "any_other_adult"
	// QuorumAllAdults: every one of them.
	QuorumAllAdults Quorum = "all_adults"
	// QuorumMajority: more than half of them.
	QuorumMajority Quorum = "majority"
	// QuorumNone: none; the author's approval alone completes the plan.
	QuorumNone Quorum = "none"
)

// Valid reports a known quorum.
func (q Quorum) Valid() bool {
	switch q {
	case QuorumAnyOtherAdult, QuorumAllAdults, QuorumMajority, QuorumNone:
		return true
	}
	return false
}

// of is the number of approvals out of n eligible approvers: the policy's count clamped to n.
func (q Quorum) of(n int) int {
	switch q {
	case QuorumAnyOtherAdult:
		return min(1, n)
	case QuorumMajority:
		return majorityOf(n)
	case QuorumNone:
		return 0
	}
	return n // all_adults, and fail closed for anything else
}

// VetoRule is how many of the other adults stop a C3 plan on shared records by a veto.
type VetoRule string

const (
	// VetoAny: one veto stops it (the rule before the quorum, and the default).
	VetoAny VetoRule = "any"
	// VetoMajority: vetoes of more than half of them stop it.
	VetoMajority VetoRule = "majority"
	// VetoNone: nobody vetoes (an objection stays possible).
	VetoNone VetoRule = "none"
)

// Valid reports a known veto rule.
func (v VetoRule) Valid() bool {
	switch v {
	case VetoAny, VetoMajority, VetoNone:
		return true
	}
	return false
}

// of is the number of vetoes out of n eligible members that stop a plan (0: no veto).
func (v VetoRule) of(n int) int {
	switch v {
	case VetoMajority:
		return majorityOf(n)
	case VetoNone:
		return 0
	}
	return min(1, n) // any, and fail closed for anything else
}

// majorityOf is "more than half" of n (0 for n = 0).
func majorityOf(n int) int {
	if n <= 0 {
		return 0
	}
	return n/2 + 1
}

// MaxApprovers bounds the other adults one plan asks (the columns' CHECK).
const MaxApprovers = 20

// ApprovalPolicy is a household's approval policy (households.approval_policy).
type ApprovalPolicy struct {
	SharedC3 Quorum   `json:"shared_c3"`
	Veto     VetoRule `json:"veto"`
}

// DefaultApprovalPolicy is the column default: the rule of the two-member household before the
// quorum (one approval of the other adult, any one of them vetoes).
func DefaultApprovalPolicy() ApprovalPolicy {
	return ApprovalPolicy{SharedC3: QuorumAnyOtherAdult, Veto: VetoAny}
}

// Validate checks that both rules are known.
func (p ApprovalPolicy) Validate() error {
	if !p.SharedC3.Valid() {
		return fmt.Errorf("%w: approval policy: shared_c3 %q", ErrInvalid, p.SharedC3)
	}
	if !p.Veto.Valid() {
		return fmt.Errorf("%w: approval policy: veto %q", ErrInvalid, p.Veto)
	}
	return nil
}

// parsePolicy reads a stored policy: a missing rule is the default's, an unknown one (a later
// release's) the strictest (fail closed: all adults approve, any one vetoes).
func parsePolicy(raw []byte) ApprovalPolicy {
	out := DefaultApprovalPolicy()
	var stored struct {
		SharedC3 *Quorum   `json:"shared_c3"`
		Veto     *VetoRule `json:"veto"`
	}
	if err := json.Unmarshal(raw, &stored); err != nil {
		return ApprovalPolicy{SharedC3: QuorumAllAdults, Veto: VetoAny}
	}
	if stored.SharedC3 != nil {
		out.SharedC3 = *stored.SharedC3
		if !out.SharedC3.Valid() {
			out.SharedC3 = QuorumAllAdults
		}
	}
	if stored.Veto != nil {
		out.Veto = *stored.Veto
		if !out.Veto.Valid() {
			out.Veto = VetoAny
		}
	}
	return out
}

// quorum is what decides one plan: the approvers asked and how many approvals complete it and how
// many vetoes stop it (0: no veto).
type quorum struct {
	approvers []uuid.UUID
	needed    int
	vetoes    int
}

// quorumOf is the quorum of a new plan of an author whose household's other adults are others.
func quorumOf(pol ApprovalPolicy, others []uuid.UUID) quorum {
	n := len(others)
	return quorum{approvers: slices.Clone(others), needed: pol.SharedC3.of(n), vetoes: pol.Veto.of(n)}
}

// approver reports whether member is asked.
func (q quorum) approver(member uuid.UUID) bool { return slices.Contains(q.approvers, member) }

// storedQuorum is the quorum of a stored plan: its columns. A plan of the release before the quorum
// (needs_second alone) got the quorum it was read with by the contract release's migration
// (20270204230500_platform_actions_needs_second_contract.sql).
func storedQuorum(needed, vetoes int, approvers []uuid.UUID) quorum {
	return quorum{approvers: approvers, needed: needed, vetoes: vetoes}
}

// tally is a plan's reactions as the quorum counts them: approvals of approvers who did not veto,
// and the approvers' vetoes (a veto after an approval withdraws it).
type tally struct {
	approvedBy []uuid.UUID
	vetoedBy   []uuid.UUID
}

// reactionRow is one reaction that counts (approval or veto) of a plan.
type reactionRow struct {
	by   uuid.UUID
	kind string
}

// count tallies rs for q: only the approvers' reactions count.
func (q quorum) count(rs []reactionRow) tally {
	var t tally
	for _, r := range rs {
		if r.kind == ReactionVeto && q.approver(r.by) && !slices.Contains(t.vetoedBy, r.by) {
			t.vetoedBy = append(t.vetoedBy, r.by)
		}
	}
	for _, r := range rs {
		if r.kind == ReactionApproval && q.approver(r.by) && !slices.Contains(t.vetoedBy, r.by) &&
			!slices.Contains(t.approvedBy, r.by) {
			t.approvedBy = append(t.approvedBy, r.by)
		}
	}
	return t
}

// met reports whether the approvals complete the plan (with its author's approval).
func (q quorum) met(t tally) bool { return len(t.approvedBy) >= q.needed }

// stopped reports whether the vetoes reject the plan: as many as the veto rule asks, or so many
// that the approvals left can no longer reach the quorum.
func (q quorum) stopped(t tally) bool {
	if q.vetoes > 0 && len(t.vetoedBy) >= q.vetoes {
		return true
	}
	return q.needed > 0 && len(q.approvers)-len(t.vetoedBy) < q.needed
}

// householdPolicy is the approval policy of the scope's household.
func householdPolicy(ctx context.Context, tx pgx.Tx) (ApprovalPolicy, error) {
	var raw []byte
	err := tx.QueryRow(ctx, `SELECT approval_policy FROM households WHERE id = lh_household_id()`).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return ApprovalPolicy{}, ErrNotFound
	}
	if err != nil {
		return ApprovalPolicy{}, err
	}
	return parsePolicy(raw), nil
}

// householdMembers are the users of the scope's household, oldest first.
func householdMembers(ctx context.Context, tx pgx.Tx) ([]uuid.UUID, error) {
	rows, err := tx.Query(ctx, `SELECT id FROM users WHERE household_id = lh_household_id() ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
}

// newQuorum is the quorum of a plan the scope's member makes now under the household's policy.
func newQuorum(ctx context.Context, tx pgx.Tx) (quorum, error) {
	pol, err := householdPolicy(ctx, tx)
	if err != nil {
		return quorum{}, err
	}
	var me uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT lh_user_id()`).Scan(&me); err != nil {
		return quorum{}, err
	}
	all, err := householdMembers(ctx, tx)
	if err != nil {
		return quorum{}, err
	}
	others := slices.DeleteFunc(all, func(id uuid.UUID) bool { return id == me })
	if len(others) > MaxApprovers {
		// Fail closed: such a plan cannot be decided by the stored quorum.
		return quorum{}, fmt.Errorf("%w: the approval quorum asks at most %d other adults", ErrInvalid, MaxApprovers)
	}
	return quorumOf(pol, others), nil
}

// reactionsOf are the approvals and vetoes of plan id visible in tx.
func reactionsOf(ctx context.Context, tx pgx.Tx, id uuid.UUID) ([]reactionRow, error) {
	rows, err := tx.Query(ctx, `SELECT owner_id, kind FROM action_reactions WHERE proposal_id = $1 AND kind IN ('approval', 'veto')
		ORDER BY created_at, id`, id)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (reactionRow, error) {
		var rr reactionRow
		err := r.Scan(&rr.by, &rr.kind)
		return rr, err
	})
}

// lockDecision serializes the decisions on plan id for the rest of tx: the author's approval and
// the other members' approvals and vetoes each read the others' committed reactions, so the last
// one to arrive completes or stops the plan (without it, two approvals at once could both find the
// other missing and leave the plan waiting). It is taken before any row lock of the transaction
// (expiry included), so a decision waits for another only while it holds nothing else.
func lockDecision(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('proposal_decision:' || $1::text, 0))`, id)
	return err
}

// quorumOfProposal is pr's quorum (in its author's scope or any member's).
func quorumOfProposal(_ context.Context, _ pgx.Tx, pr Proposal) (quorum, error) {
	return storedQuorum(pr.ApprovalsNeeded, pr.VetoesNeeded, pr.Approvers), nil
}

// quorumOfShared is the quorum of a shared view (in any member's scope).
func quorumOfShared(_ context.Context, _ pgx.Tx, sh sharedView) (quorum, error) {
	return storedQuorum(sh.ApprovalsNeeded, sh.VetoesNeeded, sh.Approvers), nil
}

// The database's backstop (migration 20270204180000_platform_actions_quorum_guard.sql, ADR 0008 §2):
// triggers on proposed_actions and action_shared refuse a plan the quorum governs that becomes
// approved without its approvals, a quorum that is not the household's when the plan takes it, and
// a quorum changed afterwards. Go decides first, so the guard fires only on a path that skipped the
// rule; quorumGuardErr turns its refusal into ErrForbidden instead of an internal error.
func quorumGuardErr(err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "42501" &&
		(strings.HasPrefix(pg.Message, "proposed_actions: ") || strings.HasPrefix(pg.Message, "action_shared: ")) {
		return fmt.Errorf("%w: %s", ErrForbidden, pg.Message)
	}
	return err
}
