package actions_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/db"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	actionsv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/actions/v1"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/jobstest"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The approval quorum (ADR 0008 §2) on real RLS, with one, two and three members: who is asked, how
// many approvals complete a C3 plan on shared records, how many vetoes stop it, and the change of
// the policy itself, which needs the other members whatever the author's role.

type qEnv struct {
	d   *dbtest.DB
	h   dbtest.HouseholdN
	svc *actions.Proposals
}

func quorumSetup(t *testing.T, adults int) qEnv {
	t.Helper()
	return quorumSetupOn(t, adults)
}

// quorumSetupOn is quorumSetup on a database migrated with opts.
func quorumSetupOn(t *testing.T, adults int, opts ...dbtest.Option) qEnv {
	t.Helper()
	d := dbtest.New(t, opts...)
	client, err := river.NewClient(riverpgxv5.New(nil), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	reg, err := actions.NewRegistry(applicableTaskStatus{taskStatus{kind: "test.task_status"}},
		taskStatus{kind: "test.task_rule", risk: actions.RiskC3, app: true}, actions.NewApprovalPolicyAction())
	if err != nil {
		t.Fatal(err)
	}
	svc := actions.NewProposals(d, reg, client)
	svc.UsePublisher(&recorder{})
	svc.UseRefs(taskRefs{})
	return qEnv{d: d, h: d.SeedHouseholdN(t, adults, 0), svc: svc}
}

func (e qEnv) env() decEnv {
	return decEnv{d: e.d, svc: e.svc, sessions: actions.NewSessions(e.d, nil), pub: &recorder{}}
}

// rule is a C3 plan of s on a new household-visible task.
func (e qEnv) rule(t *testing.T, s scope.Scope) actions.Planned {
	t.Helper()
	task := e.env().task(t, s, scope.Household, "Regel")
	return e.env().plan(t, s, "test.task_rule", uuid.Nil, taskStatusParams{IDs: []uuid.UUID{task}, Status: "done"})
}

func (e qEnv) setPolicy(t *testing.T, raw string) {
	t.Helper()
	ctx := context.Background()
	if err := e.d.AsSystem(ctx, "test", func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE households SET approval_policy = $2::jsonb WHERE id = $1`, e.h.ID, raw)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func (e qEnv) policy(t *testing.T) actions.ApprovalPolicy {
	t.Helper()
	pol, _, err := e.svc.GetApprovalPolicy(context.Background(), e.h.Owner())
	if err != nil {
		t.Fatal(err)
	}
	return pol
}

func (e qEnv) status(t *testing.T, id uuid.UUID) actions.Status {
	t.Helper()
	pr, err := e.svc.Get(context.Background(), e.h.Owner(), id)
	if err != nil {
		t.Fatal(err)
	}
	return pr.Status
}

func (e qEnv) decision(t *testing.T, s scope.Scope, id uuid.UUID) actions.Decision {
	t.Helper()
	d, err := e.svc.GetDecision(context.Background(), s, id)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func sameMembers(a []uuid.UUID, b ...scope.Scope) bool {
	if len(a) != len(b) {
		return false
	}
	for _, s := range b {
		if !slices.Contains(a, s.UserID) {
			return false
		}
	}
	return true
}

// One member: nobody else to ask, so a C3 plan on shared records completes on its author's
// approval (it used to wait until it expired), and so does a plan the previous release stored.
func TestQuorumOneMemberCompletesOnTheAuthor(t *testing.T) {
	e := quorumSetup(t, 1)
	ctx := context.Background()
	a := e.h.Owner()
	pl := e.rule(t, a)
	if pl.Risk != actions.RiskC3 || !pl.Shared || pl.NeedsSecond || pl.ApprovalsNeeded != 0 || len(pl.Approvers) != 0 ||
		slices.Contains(pl.RiskReasons, actions.ReasonSecond) {
		t.Fatalf("one-member plan = %+v", pl.Proposal)
	}
	d := e.decision(t, a, pl.ID)
	if !d.Can.Approve || d.NeedsSecond || d.ApprovalsNeeded != 0 {
		t.Fatalf("decision = %+v", d)
	}
	got, err := e.svc.Approve(ctx, a, pl.ID)
	if err != nil || got.Status != actions.StatusApproved {
		t.Fatalf("approve = %+v %v", got, err)
	}
	if n := countJobs(t, e.d, "actions.execute"); n != 1 {
		t.Fatalf("execute jobs = %d", n)
	}

}

// Two members: today's rule, exactly. One approval of the other member and the author's complete
// the plan, in either order; the other member's veto rejects it (TestSecondApprovalAndVeto covers
// the flow; this test the quorum it is made of).
func TestQuorumTwoMembersIsTodaysRule(t *testing.T) {
	e := quorumSetup(t, 2)
	ctx := context.Background()
	a, b := e.h.Adults[0], e.h.Adults[1]
	pl := e.rule(t, a)
	if !pl.NeedsSecond || pl.ApprovalsNeeded != 1 || pl.VetoesNeeded != 1 || !sameMembers(pl.Approvers, b) ||
		!slices.Contains(pl.RiskReasons, actions.ReasonSecond) {
		t.Fatalf("plan = %+v", pl.Proposal)
	}
	theirs := e.decision(t, b, pl.ID)
	if !theirs.Can.SecondApprove || !theirs.Can.Veto || theirs.ApprovalsNeeded != 1 || theirs.ApprovalsGiven != 0 {
		t.Fatalf("B's item = %+v", theirs)
	}
	if err := e.svc.SecondApprove(ctx, b, pl.ID); err != nil {
		t.Fatal(err)
	}
	mine := e.decision(t, a, pl.ID)
	if mine.ApprovalsGiven != 1 || !mine.SpouseApproved || !slices.Equal(mine.ApprovedBy, []uuid.UUID{b.UserID}) || !mine.Can.Approve {
		t.Fatalf("A's item after B = %+v", mine)
	}
	if p, err := e.svc.Approve(ctx, a, pl.ID); err != nil || p.Status != actions.StatusApproved {
		t.Fatalf("A after B = %+v %v", p, err)
	}

	vetoed := e.rule(t, a)
	if _, err := e.svc.Approve(ctx, a, vetoed.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Veto(ctx, b, vetoed.ID, "nein"); err != nil {
		t.Fatal(err)
	}
	if st := e.status(t, vetoed.ID); st != actions.StatusRejected {
		t.Fatalf("vetoed = %s", st)
	}
}

// Three members: the default asks one of the two others; all_adults both; a majority veto needs
// both vetoes, unless one veto already leaves too few approvers; a member who joins later is not
// asked about an open plan.
func TestQuorumThreeMembers(t *testing.T) {
	e := quorumSetup(t, 3)
	ctx := context.Background()
	a, b, c := e.h.Adults[0], e.h.Adults[1], e.h.Adults[2]

	// Default: any other adult.
	pl := e.rule(t, a)
	if pl.ApprovalsNeeded != 1 || pl.VetoesNeeded != 1 || !sameMembers(pl.Approvers, b, c) {
		t.Fatalf("default quorum = %+v", pl.Proposal)
	}
	if _, err := e.svc.Approve(ctx, a, pl.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.SecondApprove(ctx, c, pl.ID); err != nil {
		t.Fatal(err)
	}
	if st := e.status(t, pl.ID); st != actions.StatusApproved {
		t.Fatalf("after one of two = %s", st)
	}
	if d := e.decision(t, b, pl.ID); d.Can.SecondApprove || d.Can.Veto {
		t.Fatalf("B on a decided plan = %+v", d.Can)
	}
	vetoed := e.rule(t, a)
	if err := e.svc.Veto(ctx, b, vetoed.ID, ""); err != nil {
		t.Fatal(err)
	}
	if st := e.status(t, vetoed.ID); st != actions.StatusRejected {
		t.Fatalf("one veto of two under any = %s", st)
	}

	// All adults: both others approve.
	e.setPolicy(t, `{"shared_c3": "all_adults", "veto": "any"}`)
	all := e.rule(t, a)
	if all.ApprovalsNeeded != 2 || !all.NeedsSecond {
		t.Fatalf("all_adults quorum = %+v", all.Proposal)
	}
	if _, err := e.svc.Approve(ctx, a, all.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.SecondApprove(ctx, b, all.ID); err != nil {
		t.Fatal(err)
	}
	if d := e.decision(t, a, all.ID); d.Status != actions.StatusProposed || d.ApprovalsGiven != 1 || d.ApprovalsNeeded != 2 ||
		d.BatchBlock != "awaiting_second" {
		t.Fatalf("1 of 2 = %+v", d)
	}
	if err := e.svc.SecondApprove(ctx, c, all.ID); err != nil {
		t.Fatal(err)
	}
	if st := e.status(t, all.ID); st != actions.StatusApproved {
		t.Fatalf("2 of 2 = %s", st)
	}

	// A majority veto: one veto of two waits, and that member neither approves nor vetoes again.
	e.setPolicy(t, `{"shared_c3": "any_other_adult", "veto": "majority"}`)
	maj := e.rule(t, a)
	if maj.VetoesNeeded != 2 {
		t.Fatalf("majority veto of 2 = %d", maj.VetoesNeeded)
	}
	if err := e.svc.Veto(ctx, b, maj.ID, "lieber nicht"); err != nil {
		t.Fatal(err)
	}
	if d := e.decision(t, b, maj.ID); d.Status != actions.StatusProposed || d.Can.Veto || d.Can.SecondApprove || !d.Can.Object {
		t.Fatalf("B after a minority veto = %+v", d)
	}
	if err := e.svc.SecondApprove(ctx, b, maj.ID); !errors.Is(err, actions.ErrConflict) {
		t.Fatalf("approve after one's own veto = %v", err)
	}
	if err := e.svc.SecondApprove(ctx, c, maj.ID); err != nil {
		t.Fatal(err)
	}
	if p, err := e.svc.Approve(ctx, a, maj.ID); err != nil || p.Status != actions.StatusApproved {
		t.Fatalf("approved despite a minority veto = %+v %v", p, err)
	}
	// Under all_adults one veto leaves too few approvers, whatever the veto rule.
	e.setPolicy(t, `{"shared_c3": "all_adults", "veto": "majority"}`)
	stuck := e.rule(t, a)
	if err := e.svc.Veto(ctx, c, stuck.ID, ""); err != nil {
		t.Fatal(err)
	}
	if st := e.status(t, stuck.ID); st != actions.StatusRejected {
		t.Fatalf("unreachable quorum = %s", st)
	}

	// No veto: nobody vetoes, an objection still works.
	e.setPolicy(t, `{"shared_c3": "any_other_adult", "veto": "none"}`)
	noVeto := e.rule(t, a)
	if err := e.svc.Veto(ctx, b, noVeto.ID, ""); !errors.Is(err, actions.ErrForbidden) {
		t.Fatalf("veto under none = %v", err)
	}
	if err := e.svc.Object(ctx, b, noVeto.ID, "hm"); err != nil {
		t.Fatal(err)
	}

	// A member who joins later is not asked about the open plan; the quorum stays.
	e.setPolicy(t, `{"shared_c3": "all_adults", "veto": "any"}`)
	open := e.rule(t, a)
	late := scope.Scope{UserID: uuid.New(), HouseholdID: e.h.ID}
	if err := e.d.AsSystem(ctx, "test", func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO users (id, household_id, email, display_name) VALUES ($1, $2, $3, 'D')`,
			late.UserID, e.h.ID, late.UserID.String()+"@example.test")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if d := e.decision(t, late, open.ID); d.Can.SecondApprove || d.Can.Veto || d.ApprovalsNeeded != 2 {
		t.Fatalf("the late member's item = %+v", d)
	}
	if err := e.svc.SecondApprove(ctx, late, open.ID); !errors.Is(err, actions.ErrForbidden) {
		t.Fatalf("the late member approves = %v", err)
	}
	if err := e.svc.Veto(ctx, late, open.ID, ""); !errors.Is(err, actions.ErrForbidden) {
		t.Fatalf("the late member vetoes = %v", err)
	}
	for _, s := range []scope.Scope{b, c} {
		if err := e.svc.SecondApprove(ctx, s, open.ID); err != nil {
			t.Fatal(err)
		}
	}
	if p, err := e.svc.Approve(ctx, a, open.ID); err != nil || p.Status != actions.StatusApproved {
		t.Fatalf("the snapshot's quorum = %+v %v", p, err)
	}
	// A new plan asks the new member too.
	if next := e.rule(t, a); next.ApprovalsNeeded != 3 || len(next.Approvers) != 3 {
		t.Fatalf("a new plan = %+v", next.Proposal)
	}
}

// A plan the release before the quorum wrote (before wave 1, or after a rollback to it) has
// needs_second and none of the quorum's columns. The contract release's migration
// (20270204230500) gives it the quorum it was read with: one approval of the other adults, any one
// of whom vetoes it; then the column goes. The INSERTs are that release's own.
func TestNeedsSecondContract(t *testing.T) {
	e := quorumSetupOn(t, 3, dbtest.WithMigrations(preContract(t)))
	ctx := context.Background()
	a, b, c := e.h.Adults[0], e.h.Adults[1], e.h.Adults[2]
	insertOld := func() uuid.UUID {
		t.Helper()
		id := uuid.New()
		task := e.env().task(t, a, scope.Household, "alt")
		diff, _ := json.Marshal([]actions.DiffRow{{Entity: "task", ID: task.String(), Field: "status", Before: "open", After: "done",
			Shared: true}})
		params, _ := json.Marshal(taskStatusParams{IDs: []uuid.UUID{task}, Status: "done"})
		e.d.MustExec(t, a, `INSERT INTO proposed_actions
			(id, owner_id, household_id, visibility, action_kind, params, origin, origin_ref, summary, preview, preview_digest,
			 session_id, plan_group, diff, risk_class, risk_reasons, approval, needs_second, shared, provenance, cites, expires_at)
			VALUES ($1, $2, $3, 'private', 'test.task_rule', $4, 'chat', NULL, NULL, NULL, NULL, NULL, NULL, $5, 'C3',
			        '{shared_record,second_approval}', 'human_in_app', true, true, '{"read_untrusted":false,"sources":[],"mail_taint":false}',
			        '{}', now() + interval '7 days')`, id, a.UserID, a.HouseholdID, params, diff)
		e.d.MustExec(t, a, `INSERT INTO action_shared (id, owner_id, household_id, action_kind, origin, surface, risk_class,
			needs_second, mail_taint, only_shared, diff, status, expires_at, created_at)
			VALUES ($1, $2, $3, 'test.task_rule', 'chat', 'chat', 'C3', true, false, true, $4, 'proposed', now() + interval '7 days', now())`,
			id, a.UserID, a.HouseholdID, diff)
		return id
	}

	old, vetoed := insertOld(), insertOld()
	// What the previous release's start filled (identity.FillSettings), so the contract's preflight passes.
	e.d.MustExec(t, a, `UPDATE households SET country = 'DE', timezone = 'Europe/Berlin' WHERE id = $1`, a.HouseholdID)
	if err := db.Migrate(ctx, e.d.OwnerDSN, dbtest.CoreFS(t), slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	e.d.AppPool().Reset() // the pool's statements were described on the old columns
	var columns int
	if err := e.d.AsSystem(ctx, "test", func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM pg_attribute WHERE attname = 'needs_second' AND NOT attisdropped
			AND attrelid IN ('proposed_actions'::regclass, 'action_shared'::regclass)`).Scan(&columns)
	}); err != nil || columns != 0 {
		t.Fatalf("needs_second columns after the contract = %d %v", columns, err)
	}
	for _, s := range []scope.Scope{b, c} {
		if d := e.decision(t, s, old); !d.NeedsSecond || d.ApprovalsNeeded != 1 || !d.Can.SecondApprove || !d.Can.Veto {
			t.Fatalf("an old plan for another member = %+v", d)
		}
	}
	if d := e.decision(t, a, old); !d.NeedsSecond || d.ApprovalsNeeded != 1 {
		t.Fatalf("an old plan for its author = %+v", d)
	}
	if err := e.svc.SecondApprove(ctx, b, old); err != nil {
		t.Fatal(err)
	}
	if p, err := e.svc.Approve(ctx, a, old); err != nil || p.Status != actions.StatusApproved {
		t.Fatalf("one approval completes an old plan = %+v %v", p, err)
	}
	if err := e.svc.Veto(ctx, c, vetoed, ""); err != nil {
		t.Fatal(err)
	}
	if st := e.status(t, vetoed); st != actions.StatusRejected {
		t.Fatalf("one veto stops an old plan = %s", st)
	}
}

// The policy changes only by a plan under the policy in force: one adult of two cannot weaken it
// alone, the owner role included; the other member's veto stops it, their approval applies it,
// and the plans made before keep their quorum. One member applies a change at once.
func TestApprovalPolicyChangeNeedsTheOthers(t *testing.T) {
	e := quorumSetup(t, 2)
	ctx := context.Background()
	owner, member := e.h.Adults[0], e.h.Adults[1]
	none := actions.ApprovalPolicy{SharedC3: actions.QuorumNone, Veto: actions.VetoNone}

	// The column cannot be written around the plan.
	if err := e.d.InScope(ctx, owner, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE households SET approval_policy = '{"shared_c3": "none", "veto": "none"}' WHERE id = $1`, e.h.ID)
		return err
	}); err == nil || !strings.Contains(err.Error(), "approval policy") {
		t.Fatalf("a direct write by the owner = %v", err)
	}
	// Nor by an agent.
	agent := agenttools.WithCaller(ctx, agenttools.ChatCaller)
	if _, err := e.svc.SetApprovalPolicy(agent, owner, none); !errors.Is(err, actions.ErrForbidden) {
		t.Fatalf("an agent changes the policy = %v", err)
	}
	if _, err := e.svc.SetApprovalPolicy(ctx, owner, actions.ApprovalPolicy{SharedC3: "everyone"}); !errors.Is(err, actions.ErrInvalid) {
		t.Fatalf("an unknown rule = %v", err)
	}
	if res, err := e.svc.SetApprovalPolicy(ctx, owner, actions.DefaultApprovalPolicy()); err != nil || res.Plan != nil ||
		res.Policy != actions.DefaultApprovalPolicy() {
		t.Fatalf("the policy in force again = %+v %v", res, err)
	}

	before := e.rule(t, owner) // made under the default: one approval of the member

	// The owner proposes none: it waits for the member.
	res, err := e.svc.SetApprovalPolicy(ctx, owner, none)
	if err != nil || res.Applied || res.Plan == nil || res.Policy != actions.DefaultApprovalPolicy() {
		t.Fatalf("the owner's change = %+v %v", res, err)
	}
	change := res.Plan.ID
	if res.Plan.Kind != actions.KindApprovalPolicy || res.Plan.Risk != actions.RiskC3 || res.Plan.ApprovalsNeeded != 1 ||
		res.Plan.AuthorApprovedAt == nil || res.Plan.Status != actions.StatusProposed {
		t.Fatalf("the change's plan = %+v", res.Plan)
	}
	if e.policy(t) != actions.DefaultApprovalPolicy() {
		t.Fatal("the owner weakened the policy alone")
	}
	if _, err := e.svc.SetApprovalPolicy(ctx, member, actions.ApprovalPolicy{SharedC3: actions.QuorumAllAdults}); !errors.Is(err, actions.ErrConflict) {
		t.Fatalf("a second open change = %v", err)
	}
	pol, pending, err := e.svc.GetApprovalPolicy(ctx, member)
	if err != nil || pol != actions.DefaultApprovalPolicy() || pending == nil || pending.ID != change || !pending.Can.SecondApprove ||
		!pending.Can.Veto || pending.Can.Revert || len(pending.Diff) != 2 || !pending.Diff[0].Shared {
		t.Fatalf("the member's view = %+v %+v %v", pol, pending, err)
	}

	// The member vetoes: nothing changes.
	if err := e.svc.Veto(ctx, member, change, "nein"); err != nil {
		t.Fatal(err)
	}
	if st := e.status(t, change); st != actions.StatusRejected || e.policy(t) != actions.DefaultApprovalPolicy() {
		t.Fatalf("vetoed change = %s %+v", st, e.policy(t))
	}

	// The member proposes it; the owner approves: it applies.
	res, err = e.svc.SetApprovalPolicy(ctx, member, none)
	if err != nil || res.Applied || res.Plan == nil {
		t.Fatalf("the member's change = %+v %v", res, err)
	}
	if err := e.svc.SecondApprove(ctx, owner, res.Plan.ID); err != nil {
		t.Fatal(err)
	}
	if st := e.status2(t, member, res.Plan.ID); st != actions.StatusApproved {
		t.Fatalf("approved change = %s", st)
	}
	e.env().execute(t, member, res.Plan.ID)
	if got := e.policy(t); got != none {
		t.Fatalf("policy after the approvals = %+v", got)
	}
	if _, err := e.svc.Revert(ctx, member, res.Plan.ID); !errors.Is(err, actions.ErrConflict) {
		t.Fatalf("revert of a policy change = %v", err)
	}
	if d := e.decision(t, member, res.Plan.ID); d.Can.Revert || d.Can.Edit {
		t.Fatalf("the applied change offers %+v", d.Can)
	}

	// The plan made before keeps its quorum; a new one has none.
	if p, err := e.svc.Approve(ctx, owner, before.ID); err != nil || p.Status != actions.StatusProposed {
		t.Fatalf("the earlier plan after the change = %+v %v", p, err)
	}
	if after := e.rule(t, owner); after.NeedsSecond || after.ApprovalsNeeded != 0 {
		t.Fatalf("a plan under none = %+v", after.Proposal)
	} else if p, err := e.svc.Approve(ctx, owner, after.ID); err != nil || p.Status != actions.StatusApproved {
		t.Fatalf("approve under none = %+v %v", p, err)
	}

	// Under none a change applies at once.
	res, err = e.svc.SetApprovalPolicy(ctx, owner, actions.DefaultApprovalPolicy())
	if err != nil || !res.Applied || res.Plan == nil || res.Plan.Status != actions.StatusExecuted ||
		res.Policy != actions.DefaultApprovalPolicy() || e.policy(t) != actions.DefaultApprovalPolicy() {
		t.Fatalf("a change under none = %+v %v", res, err)
	}
}

func (e qEnv) status2(t *testing.T, s scope.Scope, id uuid.UUID) actions.Status {
	t.Helper()
	pr, err := e.svc.Get(context.Background(), s, id)
	if err != nil {
		t.Fatal(err)
	}
	return pr.Status
}

func TestApprovalPolicyOneMemberAppliesAtOnce(t *testing.T) {
	e := quorumSetup(t, 1)
	ctx := context.Background()
	want := actions.ApprovalPolicy{SharedC3: actions.QuorumAllAdults, Veto: actions.VetoMajority}
	res, err := e.svc.SetApprovalPolicy(ctx, e.h.Owner(), want)
	if err != nil || !res.Applied || res.Policy != want || res.Plan == nil || res.Plan.Status != actions.StatusExecuted {
		t.Fatalf("one member's change = %+v %v", res, err)
	}
	pol, pending, err := e.svc.GetApprovalPolicy(ctx, e.h.Owner())
	if err != nil || pol != want || pending != nil {
		t.Fatalf("policy = %+v %+v %v", pol, pending, err)
	}
	if n := countJobs(t, e.d, "actions.execute"); n != 0 {
		t.Fatalf("applied at once, yet %d jobs", n)
	}
}

// Without the action registered (a composition root that does not pass it) the RPC refuses.
func TestApprovalPolicyNeedsItsAction(t *testing.T) {
	e := decSetup(t)
	if _, err := e.svc.SetApprovalPolicy(context.Background(), e.h.A, actions.ApprovalPolicy{SharedC3: actions.QuorumNone}); !errors.Is(err, actions.ErrUnknownKind) {
		t.Fatalf("without the action = %v", err)
	}
}

// A policy plan that did not come through SetApprovalPolicy and its quorum: the database refuses a
// rule's proposal approved outside the quorum (owner decision 24), and the executor still refuses
// one the database lets through (here: a rule's C3 plan on shared records in a one-member household,
// whose quorum asks nobody).
func TestApprovalPolicyPlanOutsideTheQuorumIsCancelled(t *testing.T) {
	ctx := context.Background()
	e := quorumSetup(t, 2)
	a := e.h.Adults[0]
	if err := e.d.InScope(ctx, a, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO proposed_actions (owner_id, household_id, action_kind, params, origin, status, decided_at)
			VALUES ($1, $2, $3, '{"shared_c3": "none", "veto": "none"}', 'rule', 'approved', now())`,
			a.UserID, a.HouseholdID, actions.KindApprovalPolicy)
		return err
	}); !isGuard(err) {
		t.Fatalf("a rule's approved policy plan = %v", err)
	}

	o := e.d.SeedHouseholdN(t, 1, 0).Owner()
	id := uuid.New()
	e.d.MustExec(t, o, `INSERT INTO proposed_actions (id, owner_id, household_id, action_kind, params, origin, status, decided_at,
		risk_class, shared, author_approved_at)
		VALUES ($1, $2, $3, $4, '{"shared_c3": "none", "veto": "none"}', 'rule', 'approved', now(), 'C3', true, now())`,
		id, o.UserID, o.HouseholdID, actions.KindApprovalPolicy)
	_, _ = jobstest.Run(t, e.d, actions.NewExecutor(e.svc, discard), actions.ExecuteArgs{ScopedArgs: jobs.Scoped(o), ProposalID: id}, nil)
	if pr, err := e.svc.Get(ctx, o, id); err != nil || pr.Status != actions.StatusFailed {
		t.Fatalf("a rule's policy change = %+v %v", pr.Status, err)
	}
	if got, _, err := e.svc.GetApprovalPolicy(ctx, o); err != nil || got != actions.DefaultApprovalPolicy() {
		t.Fatalf("policy = %+v %v", got, err)
	}
}

// The autonomy policy's refusal names the page in the author's UI language (a text key, ADR 0009).
func TestPolicyForbiddenHintFollowsTheAuthorsLocale(t *testing.T) {
	e := polSetup(t) // its members read Russian
	own := e.task(t, e.h.A, scope.Private, "own")
	e.set(t, e.h.A, actions.PolicyInput{Kind: "test.task_status", Surface: actions.PolicyChat, Mode: actions.ModeForbidden})
	hint := func() string {
		t.Helper()
		_, err := e.chatPlan(e.h.A, "test.task_status", own)
		ae, ok := errors.AsType[*apperr.Error](err)
		if !ok || !errors.Is(err, actions.ErrPolicyForbidden) || !errors.Is(err, actions.ErrForbidden) {
			t.Fatalf("plan = %v", err)
		}
		return ae.Hint
	}
	if h := hint(); !strings.Contains(h, "Система → Агенты → Автономия") {
		t.Fatalf("ru hint = %q", h)
	}
	e.d.MustExec(t, e.h.A, `UPDATE users SET locale = 'en' WHERE id = lh_user_id()`)
	if h := hint(); h != actions.HintText(actions.HintPolicyForbidden, "en") || strings.Contains(h, "Автономия") {
		t.Fatalf("en hint = %q", h)
	}
}

func TestApprovalPolicyRPC(t *testing.T) {
	e := quorumSetup(t, 2)
	owner, member := e.h.Adults[0], e.h.Adults[1]
	anna, boris := e.env().app(t, owner), e.env().app(t, member)

	var set actionsv1.SetApprovalPolicyResponse
	if code, reason := rpctest.Call(t, anna, svcPath+"SetApprovalPolicy", &actionsv1.SetApprovalPolicyRequest{
		SharedC3: actionsv1.ApprovalQuorum_APPROVAL_QUORUM_NONE}, &set); code != http.StatusOK {
		t.Fatalf("set = %d %s", code, reason)
	}
	d := set.GetDecision()
	if set.GetApplied() || set.GetPolicy().GetSharedC3() != actionsv1.ApprovalQuorum_APPROVAL_QUORUM_ANY_OTHER_ADULT ||
		set.GetPolicy().GetVeto() != actionsv1.VetoRule_VETO_RULE_ANY || d.GetKind() != actions.KindApprovalPolicy ||
		d.GetApprovalsNeeded() != 1 || d.GetApprovalsGiven() != 0 || !d.GetNeedsSecond() || d.GetCan().GetApprove() ||
		d.GetRiskClass() != actionsv1.RiskClass_RISK_CLASS_C3 || len(d.GetDiff()) != 1 || d.GetDiff()[0].GetField() != "shared_c3" ||
		d.GetDiff()[0].GetBefore() != "any_other_adult" || d.GetDiff()[0].GetAfter() != "none" {
		t.Fatalf("set = %v", &set)
	}
	var got actionsv1.GetApprovalPolicyResponse
	if code, _ := rpctest.Call(t, boris, svcPath+"GetApprovalPolicy", &actionsv1.GetApprovalPolicyRequest{}, &got); code != http.StatusOK ||
		got.GetPending().GetId() != d.GetId() || !got.GetPending().GetCan().GetSecondApprove() ||
		got.GetPolicy().GetSharedC3() != actionsv1.ApprovalQuorum_APPROVAL_QUORUM_ANY_OTHER_ADULT {
		t.Fatalf("get = %d %v", code, &got)
	}
	var second actionsv1.SecondApproveDecisionResponse
	if code, _ := rpctest.Call(t, boris, svcPath+"SecondApproveDecision", &actionsv1.SecondApproveDecisionRequest{Id: d.GetId()},
		&second); code != http.StatusOK || second.GetDecision().GetApprovalsGiven() != 1 || !second.GetDecision().GetSpouseApproved() ||
		!slices.Equal(second.GetDecision().GetApprovedBy(), []string{member.UserID.String()}) ||
		second.GetDecision().GetStatus() != actionsv1.DecisionStatus_DECISION_STATUS_APPROVED {
		t.Fatalf("second approval = %d %v", code, &second)
	}
	if code, _ := rpctest.Call(t, anna, svcPath+"SetApprovalPolicy", &actionsv1.SetApprovalPolicyRequest{
		Veto: actionsv1.VetoRule(99)}, &actionsv1.SetApprovalPolicyResponse{}); code != http.StatusBadRequest {
		t.Fatalf("an undefined rule = %d", code)
	}
	// The change waits for its job; another one meanwhile is a conflict.
	if code, reason := rpctest.Call(t, anna, svcPath+"SetApprovalPolicy", &actionsv1.SetApprovalPolicyRequest{
		Veto: actionsv1.VetoRule_VETO_RULE_NONE}, &actionsv1.SetApprovalPolicyResponse{}); code != http.StatusConflict || reason != "conflict" {
		t.Fatalf("a change while one applies = %d %s", code, reason)
	}
}

// Two approvals at the same moment: the later one sees the earlier and completes the plan.
func TestQuorumConcurrentApprovalsComplete(t *testing.T) {
	e := quorumSetup(t, 3)
	ctx := context.Background()
	a, b, c := e.h.Adults[0], e.h.Adults[1], e.h.Adults[2]
	e.setPolicy(t, `{"shared_c3": "all_adults", "veto": "any"}`)
	for range 5 {
		pl := e.rule(t, a)
		if _, err := e.svc.Approve(ctx, a, pl.ID); err != nil {
			t.Fatal(err)
		}
		errs := make(chan error, 2)
		for _, s := range []scope.Scope{b, c} {
			go func() { errs <- e.svc.SecondApprove(ctx, s, pl.ID) }()
		}
		for range 2 {
			if err := <-errs; err != nil {
				t.Fatal(err)
			}
		}
		if st := e.status(t, pl.ID); st != actions.StatusApproved {
			t.Fatalf("after two approvals at once = %s", st)
		}
	}
}
