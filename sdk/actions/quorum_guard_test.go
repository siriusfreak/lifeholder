package actions_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The database's backstop of the approval quorum (owner decision 24, ADR 0008 §2, migration
// 20270204180000): statements of the application role that skip Go's rule are refused. The flows
// through the service (one member, the other adult's approval, the veto, three members, the previous
// release's rows) are the tests in quorum_test.go and decisions_test.go, which run with the guard.

// isGuard reports the guard's refusal.
func isGuard(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "42501" &&
		(strings.HasPrefix(pg.Message, "proposed_actions: ") || strings.HasPrefix(pg.Message, "action_shared: "))
}

// exec runs one statement in s's scope and returns its error.
func (e qEnv) exec(t *testing.T, s scope.Scope, sql string, args ...any) error {
	t.Helper()
	ctx := context.Background()
	return e.d.InScope(ctx, s, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, sql, args...)
		return err
	})
}

// sharedStatus is the status the other members' copy shows.
func (e qEnv) sharedStatus(t *testing.T, s scope.Scope, id uuid.UUID) string {
	t.Helper()
	ctx := context.Background()
	var st string
	if err := e.d.InScope(ctx, s, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT status FROM action_shared WHERE id = $1`, id).Scan(&st)
	}); err != nil {
		t.Fatal(err)
	}
	return st
}

// Two adults: the author alone cannot move a plan the quorum governs to approved, before or after
// their own approval, nor rewrite its quorum, nor make the other member's copy look approved.
func TestQuorumGuardTwoAdults(t *testing.T) {
	e := quorumSetup(t, 2)
	ctx := context.Background()
	a, b := e.h.Adults[0], e.h.Adults[1]
	pl := e.rule(t, a)
	if pl.ApprovalsNeeded != 1 {
		t.Fatalf("plan = %+v", pl.Proposal)
	}
	approve := `UPDATE proposed_actions SET status = 'approved', decided_at = now(), author_approved_at = now() WHERE id = $1`
	if err := e.exec(t, a, approve, pl.ID); !isGuard(err) {
		t.Fatalf("approved by its author's UPDATE = %v", err)
	}
	if p, err := e.svc.Approve(ctx, a, pl.ID); err != nil || p.Status != actions.StatusProposed {
		t.Fatalf("the author's approval = %+v %v", p, err)
	}
	for _, sql := range []string{
		approve,
		`UPDATE proposed_actions SET status = 'executed', executed_at = now() WHERE id = $1`,
		`UPDATE proposed_actions SET approvals_needed = 0 WHERE id = $1`,
		`UPDATE proposed_actions SET approvers = '{}' WHERE id = $1`,
		`UPDATE proposed_actions SET vetoes_needed = 0 WHERE id = $1`,
		`UPDATE proposed_actions SET approvers = ARRAY[owner_id] WHERE id = $1`,
		// What the approvers approve stays what it was.
		`UPDATE proposed_actions SET params = '{"ids": [], "status": "open"}' WHERE id = $1`,
		`UPDATE proposed_actions SET diff = '[]' WHERE id = $1`,
		`UPDATE proposed_actions SET action_kind = 'test.task_status' WHERE id = $1`,
		`UPDATE proposed_actions SET preview_digest = '\x00'::bytea || substr(sha256(''::bytea), 2) WHERE id = $1`,
	} {
		if err := e.exec(t, a, sql, pl.ID); !isGuard(err) {
			t.Fatalf("%s = %v", sql, err)
		}
	}
	// The other member's copy shows the plan's state, whatever the statement says.
	if err := e.exec(t, a, `UPDATE action_shared SET status = 'approved', approvals_needed = 0 WHERE id = $1`, pl.ID); err != nil {
		t.Fatal(err)
	}
	if st := e.sharedStatus(t, b, pl.ID); st != "proposed" {
		t.Fatalf("the copy = %s", st)
	}
	var before, after string
	if err := e.d.InScope(ctx, b, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT diff::text FROM action_shared WHERE id = $1`, pl.ID).Scan(&before)
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.exec(t, a, `UPDATE action_shared SET diff = '[]', action_kind = 'test.task_status' WHERE id = $1`, pl.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.d.InScope(ctx, b, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT diff::text FROM action_shared WHERE id = $1 AND action_kind = 'test.task_rule'`, pl.ID).Scan(&after)
	}); err != nil || after != before {
		t.Fatalf("the copy's diff = %s (was %s) %v", after, before, err)
	}
	if d := e.decision(t, b, pl.ID); !d.Can.SecondApprove || d.ApprovalsNeeded != 1 {
		t.Fatalf("B's item = %+v", d)
	}
	// The other adult's approval completes it, through the service.
	if err := e.svc.SecondApprove(ctx, b, pl.ID); err != nil {
		t.Fatal(err)
	}
	if st := e.status(t, pl.ID); st != actions.StatusApproved {
		t.Fatalf("after B = %s", st)
	}
	if st := e.sharedStatus(t, b, pl.ID); st != "approved" {
		t.Fatalf("the copy after B = %s", st)
	}

	// A vetoed plan stays rejected.
	vetoed := e.rule(t, a)
	if err := e.svc.Veto(ctx, b, vetoed.ID, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.exec(t, a, approve, vetoed.ID); !isGuard(err) {
		t.Fatalf("a vetoed plan approved = %v", err)
	}

	// A plan cannot take a quorum other than the household's.
	task := e.env().task(t, a, scope.Household, "forged")
	diff, _ := json.Marshal([]actions.DiffRow{{Entity: "task", ID: task.String(), Field: "status", Before: "open", After: "done",
		Shared: true}})
	params, _ := json.Marshal(taskStatusParams{IDs: []uuid.UUID{task}, Status: "done"})
	insert := `INSERT INTO proposed_actions (owner_id, household_id, action_kind, params, origin, diff, risk_class, approval,
		shared, approvers, approvals_needed, vetoes_needed, status, author_approved_at)
		VALUES ($1, $2, 'test.task_rule', $3, 'chat', $4, 'C3', 'human_in_app', true, $5, $6, $7, $8,
		        CASE WHEN $8 = 'approved' THEN now() END)`
	for _, tc := range []struct {
		name      string
		approvers []uuid.UUID
		needed    int
		vetoes    int
		status    string
	}{
		{"nobody asked", []uuid.UUID{}, 0, 0, "proposed"},
		{"nobody asked, approved", []uuid.UUID{}, 0, 0, "approved"},
		{"the wrong approver", []uuid.UUID{uuid.New()}, 1, 1, "proposed"},
		{"no veto", []uuid.UUID{b.UserID}, 1, 0, "proposed"},
		{"the household's, approved at once", []uuid.UUID{b.UserID}, 1, 1, "approved"},
	} {
		if err := e.exec(t, a, insert, a.UserID, a.HouseholdID, params, diff, tc.approvers, tc.needed, tc.vetoes,
			tc.status); !isGuard(err) {
			t.Errorf("%s = %v", tc.name, err)
		}
	}
	if err := e.exec(t, a, insert, a.UserID, a.HouseholdID, params, diff, []uuid.UUID{b.UserID}, 1, 1, "proposed"); err != nil {
		t.Fatalf("the household's quorum = %v", err)
	}

	// A plan raised to C3 on shared records later takes the household's quorum then.
	low := uuid.New()
	e.d.MustExec(t, a, `INSERT INTO proposed_actions (id, owner_id, household_id, action_kind, params, origin, diff, risk_class,
		approval, shared) VALUES ($1, $2, $3, 'test.task_rule', $4, 'chat', $5, 'C2', 'human_in_app', true)`,
		low, a.UserID, a.HouseholdID, params, diff)
	if err := e.exec(t, a, `UPDATE proposed_actions SET risk_class = 'C3' WHERE id = $1`, low); !isGuard(err) {
		t.Fatalf("raised without its quorum = %v", err)
	}
	if err := e.exec(t, a, `UPDATE proposed_actions SET risk_class = 'C3', approvers = $2,
		approvals_needed = 1, vetoes_needed = 1 WHERE id = $1`, low, []uuid.UUID{b.UserID}); err != nil {
		t.Fatalf("raised with the household's quorum = %v", err)
	}

}

// Three adults: under all_adults one approval of two does not complete a plan; only the approvers'
// approvals count (not a member who joined later); a plan in the previous release's shape is refused
// when the policy asks more than one approval.
func TestQuorumGuardThreeAdults(t *testing.T) {
	e := quorumSetup(t, 3)
	ctx := context.Background()
	a, b := e.h.Adults[0], e.h.Adults[1]
	e.setPolicy(t, `{"shared_c3": "all_adults", "veto": "any"}`)
	pl := e.rule(t, a)
	if pl.ApprovalsNeeded != 2 {
		t.Fatalf("plan = %+v", pl.Proposal)
	}
	if _, err := e.svc.Approve(ctx, a, pl.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.SecondApprove(ctx, b, pl.ID); err != nil {
		t.Fatal(err)
	}
	approve := `UPDATE proposed_actions SET status = 'approved', decided_at = now() WHERE id = $1`
	if err := e.exec(t, a, approve, pl.ID); !isGuard(err) {
		t.Fatalf("one approval of two = %v", err)
	}
	late := scope.Scope{UserID: uuid.New(), HouseholdID: e.h.ID}
	if err := e.d.AsSystem(ctx, "test", func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO users (id, household_id, email, display_name) VALUES ($1, $2, $3, 'D')`,
			late.UserID, e.h.ID, late.UserID.String()+"@example.test")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	e.d.MustExec(t, late, `INSERT INTO action_reactions (proposal_id, owner_id, household_id, kind) VALUES ($1, $2, $3, 'approval')`,
		pl.ID, late.UserID, late.HouseholdID)
	if err := e.exec(t, a, approve, pl.ID); !isGuard(err) {
		t.Fatalf("with a late member's approval = %v", err)
	}
}

// Plans of the kinds other guards trust (the approval policy, invites, relationships, birth dates) are approved
// only as C3 on shared records; any other kind's plan outside the quorum is not the guard's business.
func TestQuorumGuardTrustedKinds(t *testing.T) {
	e := quorumSetup(t, 2)
	a := e.h.Adults[0]
	for _, kind := range []string{actions.KindApprovalPolicy, "identity.invite", "identity.relationship", "identity.birth_date", "tax.unit_member"} {
		if err := e.exec(t, a, `INSERT INTO proposed_actions (owner_id, household_id, action_kind, origin, status, decided_at)
			VALUES ($1, $2, $3, 'rule', 'approved', now())`, a.UserID, a.HouseholdID, kind); !isGuard(err) {
			t.Errorf("%s approved outside the quorum = %v", kind, err)
		}
	}
	if err := e.exec(t, a, `INSERT INTO proposed_actions (owner_id, household_id, action_kind, origin, status, decided_at)
		VALUES ($1, $2, 'test.task_status', 'rule', 'approved', now())`, a.UserID, a.HouseholdID); err != nil {
		t.Fatalf("a rule's ordinary step = %v", err)
	}
}
