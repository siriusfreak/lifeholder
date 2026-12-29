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
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/history"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/jobstest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type dryArgs struct{}

func (dryArgs) Kind() string { return "test.dry" }

// countAction is deterministic: it reports how many of the owner's proposal links exist, then adds
// one with an id derived from the proposal and queues a job, so a dry run that leaked would show.
type countAction struct {
	kind string
	jobs *river.Client[pgx.Tx]
	fail error
}

func (a *countAction) Kind() string                { return a.kind }
func (*countAction) ParamsSchema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (*countAction) DryRunSafe()                   {}
func (*countAction) MCPApplicable()                {}

func (a *countAction) Execute(ctx context.Context, run actions.Run) (json.RawMessage, error) {
	if a.fail != nil {
		return nil, a.fail
	}
	var n int
	if err := run.Tx.QueryRow(ctx, `SELECT count(*) FROM evidence_links WHERE from_kind = 'proposal' AND owner_id = $1`,
		run.Scope.UserID).Scan(&n); err != nil {
		return nil, err
	}
	link := uuid.NewSHA1(run.ProposalID, []byte("link"))
	if _, err := run.Tx.Exec(ctx, `INSERT INTO evidence_links (id, owner_id, household_id, from_kind, from_id, to_kind, to_id)
		VALUES ($1, $2, $3, 'proposal', $4, 'document', $1) ON CONFLICT (id) DO NOTHING`,
		link, run.Scope.UserID, run.Scope.HouseholdID, run.ProposalID); err != nil {
		return nil, err
	}
	if _, err := a.jobs.InsertTx(ctx, run.Tx, dryArgs{}, nil); err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"changes": []any{map[string]any{"before": n, "link": link}}})
}

func (*countAction) Revert(ctx context.Context, run actions.Run, _ json.RawMessage) error {
	_, err := run.Tx.Exec(ctx, `DELETE FROM evidence_links WHERE id = $1`, uuid.NewSHA1(run.ProposalID, []byte("link")))
	return err
}

// actorAction reports the change-history actor of its transaction; it cannot be previewed.
type actorAction struct{}

func (actorAction) Kind() string                  { return "test.actor" }
func (actorAction) ParamsSchema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (actorAction) MCPApplicable()                {}

// Diff implements actions.Differ: without a preview or params the server would have no rows and
// keep the plan for the app (no_diff).
func (actorAction) Diff(json.RawMessage, json.RawMessage) ([]actions.DiffRow, error) {
	return []actions.DiffRow{{Entity: "test", Field: "actor", After: "mcp"}}, nil
}
func (actorAction) Execute(ctx context.Context, run actions.Run) (json.RawMessage, error) {
	var actor string
	var r *uuid.UUID
	if err := run.Tx.QueryRow(ctx, `SELECT actor, run FROM lh_history_actor()`).Scan(&actor, &r); err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"actor": actor, "run": r})
}
func (actorAction) Revert(context.Context, actions.Run, json.RawMessage) error { return nil }

// appOnly is a DB-only action that must still be approved in the app (no MCPApplicable).
type appOnly struct{ inner *countAction }

func (a appOnly) Kind() string                { return a.inner.kind }
func (appOnly) ParamsSchema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (appOnly) DryRunSafe()                   {}
func (a appOnly) Execute(ctx context.Context, run actions.Run) (json.RawMessage, error) {
	return a.inner.Execute(ctx, run)
}
func (a appOnly) Revert(ctx context.Context, run actions.Run, r json.RawMessage) error {
	return a.inner.Revert(ctx, run, r)
}

const (
	tokA = "11111111-1111-4111-8111-111111111111"
	tokB = "22222222-2222-4222-8222-222222222222"
)

type planEnv struct {
	d   *dbtest.DB
	h   dbtest.Household
	svc *actions.Proposals
	act *countAction
	reg *actions.Registry
}

func planSetup(t *testing.T) planEnv {
	t.Helper()
	d := dbtest.New(t)
	client, err := river.NewClient(riverpgxv5.New(nil), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	act := &countAction{kind: "test.count", jobs: client}
	reg, err := actions.NewRegistry(act, actorAction{}, appOnly{&countAction{kind: "test.app_only", jobs: client}},
		&countAction{kind: "gmail.test", jobs: client})
	if err != nil {
		t.Fatal(err)
	}
	e := planEnv{d: d, h: d.SeedHousehold(t), svc: actions.NewProposals(d, reg, client), act: act, reg: reg}
	// The tokens the plans name: an MCP plan of a token its author does not have goes to the app.
	for _, tk := range []struct {
		s  scope.Scope
		id string
	}{{e.h.A, tokA}, {e.h.B, tokB}} {
		if err := d.InScope(context.Background(), tk.s, func(tx pgx.Tx) error {
			_, err := tx.Exec(context.Background(), `INSERT INTO mcp_tokens (id, owner_id, household_id, name, token_hash, hint, scopes, mode,
				allow_write) VALUES ($1, $2, $3, 'Ноутбук', sha256(gen_random_uuid()::text::bytea), 'abcd', $4, 'interactive', true)`,
				tk.id, tk.s.UserID, tk.s.HouseholdID, []string{"records:read", "records:plan", "records:apply"})
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	return e
}

func (e planEnv) plan(t *testing.T, s scope.Scope, kind, tok string) actions.Planned {
	t.Helper()
	p, err := e.svc.Plan(context.Background(), s, actions.NewProposal{Kind: kind, Origin: actions.OriginMCP,
		OriginRef: actions.MCPRef(tok), Summary: "count things"})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func (e planEnv) links(t *testing.T, s scope.Scope) int {
	t.Helper()
	var n int
	if err := e.d.InScope(context.Background(), s, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT count(*) FROM evidence_links WHERE from_kind = 'proposal'`).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestPlanPreviewPersistsNothing(t *testing.T) {
	e := planSetup(t)
	p := e.plan(t, e.h.A, "test.count", tokA)
	if p.Status != actions.StatusProposed || p.Origin != actions.OriginMCP || p.Summary != "count things" ||
		len(p.PreviewDigest) != 32 || !strings.Contains(string(p.Preview), `"before": 0`) && !strings.Contains(string(p.Preview), `"before":0`) {
		t.Fatalf("plan = %+v %s", p, p.Preview)
	}
	if !p.ExpiresAt.Equal(p.CreatedAt.Add(actions.PlanTTL)) {
		t.Fatalf("expires = %v", p.ExpiresAt)
	}
	if n := e.links(t, e.h.A); n != 0 {
		t.Fatalf("dry run left %d links", n)
	}
	if n := countJobs(t, e.d, "test.dry"); n != 0 {
		t.Fatalf("dry run left %d jobs", n)
	}
	// The digest is deterministic: canonical JSON of the changes, key order does not matter.
	if d, _ := actions.Digest(p.Preview); string(d) != string(p.PreviewDigest) {
		t.Fatal("stored digest differs")
	}
	d1, _ := actions.Digest(json.RawMessage(`{"changes":[{"b":1,"a":2}],"note":"x"}`))
	d2, _ := actions.Digest(json.RawMessage(`{"note":"y","changes":[{"a":2,"b":1}]}`))
	if string(d1) != string(d2) {
		t.Fatal("digest depends on key order or on fields besides changes")
	}
	e.plan(t, e.h.A, "test.count", tokA)
	// A failing preview stores nothing.
	e.act.fail = errors.New("nope")
	if _, err := e.svc.Plan(context.Background(), e.h.A, actions.NewProposal{Kind: "test.count", Origin: actions.OriginMCP,
		OriginRef: actions.MCPRef(tokA)}); err == nil {
		t.Fatal("failing preview planned")
	}
	e.act.fail = nil
	if list, _ := e.svc.ListByOrigin(context.Background(), e.h.A, actions.OriginFilter{Origin: actions.OriginMCP}); len(list) != 2 {
		t.Fatalf("plans = %d", len(list))
	}
	// An MCP origin needs its token.
	if _, err := e.svc.Plan(context.Background(), e.h.A, actions.NewProposal{Kind: "test.count", Origin: actions.OriginMCP}); !errors.Is(err, actions.ErrInvalid) {
		t.Fatalf("mcp without ref: %v", err)
	}
}

func TestApplyNow(t *testing.T) {
	e := planSetup(t)
	ctx := context.Background()
	p := e.plan(t, e.h.A, "test.count", tokA)
	res, err := e.svc.ApplyNow(ctx, e.h.A, []uuid.UUID{p.ID}, actions.MCPRef(tokA))
	if err != nil || len(res) != 1 || res[0].Status != actions.ApplyExecuted {
		t.Fatalf("apply = %+v, %v", res, err)
	}
	if n := e.links(t, e.h.A); n != 1 {
		t.Fatalf("links = %d", n)
	}
	if n := countJobs(t, e.d, "test.dry"); n != 1 {
		t.Fatalf("jobs = %d", n)
	}
	// Idempotent: a second call reports it applied and changes nothing.
	res, err = e.svc.ApplyNow(ctx, e.h.A, []uuid.UUID{p.ID, p.ID}, actions.MCPRef(tokA))
	if err != nil || len(res) != 1 || res[0].Status != actions.ApplyAlreadyApplied || e.links(t, e.h.A) != 1 {
		t.Fatalf("second apply = %+v, %v", res, err)
	}
	got, _ := e.svc.Get(ctx, e.h.A, p.ID)
	if got.Status != actions.StatusExecuted || got.DecidedAt == nil || got.ExecutedAt == nil {
		t.Fatalf("after apply = %+v", got)
	}

	// Revert: only the person's MCP changes, synchronously.
	if _, err := e.svc.RevertNow(ctx, e.h.B, p.ID); !errors.Is(err, actions.ErrNotFound) {
		t.Fatalf("B reverts A's change: %v", err)
	}
	rev, err := e.svc.RevertNow(ctx, e.h.A, p.ID)
	if err != nil || rev.Status != actions.StatusReverted || e.links(t, e.h.A) != 0 {
		t.Fatalf("revert = %+v, %v", rev, err)
	}
	if _, err := e.svc.RevertNow(ctx, e.h.A, p.ID); !errors.Is(err, actions.ErrConflict) {
		t.Fatalf("revert twice: %v", err)
	}
	chat, _ := e.svc.Propose(ctx, e.h.A, actions.NewProposal{Kind: "test.count", Origin: actions.OriginChat})
	if _, err := e.svc.RevertNow(ctx, e.h.A, chat.ID); !errors.Is(err, actions.ErrConflict) {
		t.Fatalf("revert of a chat proposal over MCP: %v", err)
	}
}

func TestApplyNowRefusals(t *testing.T) {
	e := planSetup(t)
	ctx := context.Background()
	refused := func(s scope.Scope, id uuid.UUID, tok, want string) {
		t.Helper()
		res, err := e.svc.ApplyNow(ctx, s, []uuid.UUID{id}, actions.MCPRef(tok))
		if err != nil || len(res) != 1 || res[0].Status != actions.ApplyRefused || res[0].ErrorClass != want {
			t.Fatalf("apply = %+v, %v; want refused %s", res, err, want)
		}
	}
	other := e.plan(t, e.h.A, "test.count", tokB)
	refused(e.h.A, other.ID, tokA, "not_this_tokens_plan")

	chat, _ := e.svc.Propose(ctx, e.h.A, actions.NewProposal{Kind: "test.count", Origin: actions.OriginChat})
	refused(e.h.A, chat.ID, tokA, "not_this_tokens_plan")
	rule, _ := e.svc.Propose(ctx, e.h.A, actions.NewProposal{Kind: "test.count", Origin: actions.OriginRule})
	refused(e.h.A, rule.ID, tokA, "not_this_tokens_plan")

	expired := e.plan(t, e.h.A, "test.count", tokA)
	e.d.MustExec(t, e.h.A, `UPDATE proposed_actions SET created_at = now() - interval '31 minutes',
		expires_at = now() - interval '1 minute' WHERE id = $1`, expired.ID)
	refused(e.h.A, expired.ID, tokA, "expired")

	app := e.plan(t, e.h.A, "test.app_only", tokA)
	refused(e.h.A, app.ID, tokA, "approve_in_app")

	mail := e.plan(t, e.h.A, "gmail.test", tokA)
	refused(e.h.A, mail.ID, tokA, "mail_never_applicable")

	// The spouse cannot apply A's plan, even naming A's token.
	mine := e.plan(t, e.h.A, "test.count", tokA)
	refused(e.h.B, mine.ID, tokA, "not_found")

	if n := e.links(t, e.h.A); n != 0 {
		t.Fatalf("a refused apply wrote %d links", n)
	}
	if _, err := e.svc.ApplyNow(ctx, e.h.A, nil, actions.MCPRef(tokA)); !errors.Is(err, actions.ErrInvalid) {
		t.Fatalf("no ids: %v", err)
	}
	if _, err := e.svc.ApplyNow(ctx, e.h.A, []uuid.UUID{mine.ID}, "chat"); !errors.Is(err, actions.ErrInvalid) {
		t.Fatalf("no token: %v", err)
	}
}

func TestApplyNowStaleAndFailure(t *testing.T) {
	e := planSetup(t)
	ctx := context.Background()
	stale := e.plan(t, e.h.A, "test.count", tokA)
	// The data changes after the plan: another plan applied in between adds a link.
	other := e.plan(t, e.h.A, "test.count", tokA)
	if res, _ := e.svc.ApplyNow(ctx, e.h.A, []uuid.UUID{other.ID}, actions.MCPRef(tokA)); res[0].Status != actions.ApplyExecuted {
		t.Fatalf("other = %+v", res)
	}
	res, err := e.svc.ApplyNow(ctx, e.h.A, []uuid.UUID{stale.ID}, actions.MCPRef(tokA))
	if err != nil || res[0].Status != actions.ApplyStale || !strings.Contains(string(res[0].Preview), "before") {
		t.Fatalf("stale = %+v, %v", res, err)
	}
	if n := e.links(t, e.h.A); n != 1 {
		t.Fatalf("a stale apply wrote: links = %d", n)
	}
	// The stale plan is withdrawn: neither applicable nor approvable in the app.
	if got, _ := e.svc.Get(ctx, e.h.A, stale.ID); got.Status != actions.StatusRejected || got.Error != actions.ApplyStale {
		t.Fatalf("stale plan = %s %q", got.Status, got.Error)
	}
	if _, err := e.svc.Approve(ctx, e.h.A, stale.ID); !errors.Is(err, actions.ErrConflict) {
		t.Fatalf("approve a stale plan: %v", err)
	}

	fail := e.plan(t, e.h.A, "test.count", tokA)
	e.act.fail = errors.New("bank said: account of anna@example.test is closed")
	res, err = e.svc.ApplyNow(ctx, e.h.A, []uuid.UUID{fail.ID}, actions.MCPRef(tokA))
	if err != nil || res[0].Status != actions.ApplyFailed || res[0].ErrorClass == "" || strings.Contains(res[0].ErrorClass, "anna") {
		t.Fatalf("failed = %+v, %v", res, err)
	}
	got, _ := e.svc.Get(ctx, e.h.A, fail.ID)
	if got.Status != actions.StatusFailed || got.Error != res[0].ErrorClass {
		t.Fatalf("failed plan = %+v", got)
	}
}

func TestMCPHistoryActor(t *testing.T) {
	e := planSetup(t)
	ctx := context.Background()
	p := e.plan(t, e.h.A, "test.actor", tokA)
	if p.Preview != nil {
		t.Fatalf("an action that is not DryRunSafe was previewed: %s", p.Preview)
	}
	res, err := e.svc.ApplyNow(ctx, e.h.A, []uuid.UUID{p.ID}, actions.MCPRef(tokA))
	if err != nil || res[0].Status != actions.ApplyExecuted {
		t.Fatalf("apply = %+v, %v", res, err)
	}
	var got struct {
		Actor string    `json:"actor"`
		Run   uuid.UUID `json:"run"`
	}
	if err := json.Unmarshal(res[0].Result, &got); err != nil || got.Actor != "mcp" || got.Run != p.ID {
		t.Fatalf("history actor = %+v, %v", got, err)
	}
	// An MCP plan the person approves in the app runs as the actions job (actor "action"): the
	// trigger resolves it to mcp as well, the run being the proposal.
	q := e.plan(t, e.h.A, "test.actor", tokA)
	if _, err := e.svc.Approve(ctx, e.h.A, q.ID); err != nil {
		t.Fatal(err)
	}
	hctx := history.With(ctx, history.New(history.Action, q.ID, "actions.execute"))
	var actor string
	if err := e.d.InScope(hctx, e.h.A, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT actor FROM lh_history_actor()`).Scan(&actor)
	}); err != nil || actor != "mcp" {
		t.Fatalf("approved MCP plan actor = %q, %v", actor, err)
	}
	if _, err := jobstest.Run(t, e.d, actions.NewExecutor(e.svc, discard),
		actions.ExecuteArgs{ScopedArgs: jobs.Scoped(e.h.A), ProposalID: q.ID}, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.svc.Get(ctx, e.h.A, q.ID); got.Status != actions.StatusExecuted {
		t.Fatalf("approved MCP plan = %s", got.Status)
	}
}

func TestOriginCheck(t *testing.T) {
	e := planSetup(t)
	ctx := context.Background()
	err := e.d.InScope(ctx, e.h.A, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO proposed_actions (owner_id, household_id, action_kind, origin)
			VALUES ($1, $2, 'test.count', 'mcp')`, e.h.A.UserID, e.h.A.HouseholdID)
		return err
	})
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23514" {
		t.Fatalf("mcp origin without a token ref: %v", err)
	}
}

func TestOpTools(t *testing.T) {
	e := planSetup(t)
	tools, err := actions.OpTools(e.svc)
	if err != nil || len(tools) != 4 {
		t.Fatalf("tools = %v, %v", tools, err)
	}
	if _, err := agenttools.NewOpsRegistry(tools...); err != nil {
		t.Fatal(err)
	}
	if _, err := agenttools.NewRegistry(tools...); err == nil {
		t.Fatal("the chat registry took the operator tools")
	}
}

func TestRevertNowOnlyApplicableKinds(t *testing.T) {
	e := planSetup(t)
	ctx := context.Background()
	// A proposal of an app-only kind made over MCP (as propose_calendar_event is), approved and
	// executed in the app: revert_change must leave it to the app.
	for _, kind := range []string{"test.app_only", "gmail.test"} {
		p, err := e.svc.Propose(ctx, e.h.A, actions.NewProposal{Kind: kind, Origin: actions.OriginMCP, OriginRef: actions.MCPRef(tokA)})
		if err != nil {
			t.Fatal(err)
		}
		e.d.MustExec(t, e.h.A, `UPDATE proposed_actions SET status = 'executed', result = '{}', executed_at = now() WHERE id = $1`, p.ID)
		if _, err := e.svc.RevertNow(ctx, e.h.A, p.ID); !errors.Is(err, actions.ErrConflict) || !strings.Contains(err.Error(), "revert_in_app") {
			t.Fatalf("%s reverted over MCP: %v", kind, err)
		}
		if got, _ := e.svc.Get(ctx, e.h.A, p.ID); got.Status != actions.StatusExecuted {
			t.Fatalf("%s status = %s", kind, got.Status)
		}
	}
}

func TestApplyNowTransientAndPartial(t *testing.T) {
	e := planSetup(t)
	ctx := context.Background()
	ok := e.plan(t, e.h.A, "test.count", tokA)
	if res, _ := e.svc.ApplyNow(ctx, e.h.A, []uuid.UUID{ok.ID}, actions.MCPRef(tokA)); res[0].Status != actions.ApplyExecuted {
		t.Fatalf("first = %+v", res)
	}
	flaky := e.plan(t, e.h.A, "test.count", tokA)
	other := e.plan(t, e.h.A, "test.app_only", tokA)
	e.act.fail = &pgconn.PgError{Code: "40P01", Message: "deadlock detected"}
	res, err := e.svc.ApplyNow(ctx, e.h.A, []uuid.UUID{ok.ID, flaky.ID, other.ID}, actions.MCPRef(tokA))
	e.act.fail = nil
	// Every id is reported: the earlier one as applied, the transient failure as error, the rest
	// still tried.
	if err != nil || len(res) != 3 || res[0].Status != actions.ApplyAlreadyApplied || res[1].Status != actions.ApplyError ||
		res[1].ErrorClass == "" || res[2].Status != actions.ApplyRefused {
		t.Fatalf("apply = %+v, %v", res, err)
	}
	// A transient failure leaves the plan open: it can be applied again.
	if got, _ := e.svc.Get(ctx, e.h.A, flaky.ID); got.Status != actions.StatusProposed {
		t.Fatalf("after a deadlock = %s", got.Status)
	}
	e.act.fail = context.DeadlineExceeded
	res, _ = e.svc.ApplyNow(ctx, e.h.A, []uuid.UUID{flaky.ID}, actions.MCPRef(tokA))
	e.act.fail = nil
	if res[0].Status != actions.ApplyError {
		t.Fatalf("timeout = %+v", res)
	}
	if got, _ := e.svc.Get(ctx, e.h.A, flaky.ID); got.Status != actions.StatusProposed {
		t.Fatalf("after a timeout = %s", got.Status)
	}
}

func TestPlansExpireAndDiscard(t *testing.T) {
	e := planSetup(t)
	ctx := context.Background()
	old := e.plan(t, e.h.A, "test.count", tokA)
	appOld, err := e.svc.Propose(ctx, e.h.A, actions.NewProposal{Kind: "test.app_only", Origin: actions.OriginMCP, OriginRef: actions.MCPRef(tokA)})
	if err != nil {
		t.Fatal(err)
	}
	// An MCP plan lives PlanTTL; an MCP proposal of an app-only kind waits QueueTTL in the app.
	if !appOld.ExpiresAt.Equal(appOld.CreatedAt.Add(actions.QueueTTL)) {
		t.Fatalf("app-only proposal expires %v", appOld.ExpiresAt)
	}
	e.d.MustExec(t, e.h.A, `UPDATE proposed_actions SET created_at = now() - interval '31 minutes',
		expires_at = created_at - interval '31 minutes' + make_interval(secs => $2) WHERE id = ANY($1)`,
		[]uuid.UUID{old.ID, appOld.ID}, actions.PlanTTL.Seconds())
	e.d.MustExec(t, e.h.A, `UPDATE proposed_actions SET expires_at = created_at + make_interval(secs => $2) WHERE id = $1`,
		appOld.ID, actions.QueueTTL.Seconds())
	// The app inbox withdraws the expired plan; a proposal of an app-only kind stays.
	list, err := e.svc.List(ctx, e.h.A, actions.ListFilter{Status: actions.StatusProposed})
	if err != nil {
		t.Fatal(err)
	}
	for _, pr := range list {
		if pr.ID == old.ID {
			t.Fatal("the inbox offers an expired MCP plan")
		}
	}
	if got, _ := e.svc.Get(ctx, e.h.A, old.ID); got.Status != actions.StatusRejected || got.Error != "expired" {
		t.Fatalf("expired plan = %s %q", got.Status, got.Error)
	}
	if got, _ := e.svc.Get(ctx, e.h.A, appOld.ID); got.Status != actions.StatusProposed {
		t.Fatalf("app-only proposal = %s", got.Status)
	}
	if _, err := e.svc.Approve(ctx, e.h.A, old.ID); !errors.Is(err, actions.ErrConflict) {
		t.Fatalf("approve an expired plan: %v", err)
	}

	// Discard: only this token's plans that are still proposed.
	mine := e.plan(t, e.h.A, "test.count", tokA)
	theirs := e.plan(t, e.h.A, "test.count", tokB)
	res, err := e.svc.DiscardNow(ctx, e.h.A, []uuid.UUID{mine.ID, theirs.ID, old.ID}, actions.MCPRef(tokA))
	if err != nil || len(res) != 3 || res[0].Status != actions.DiscardDone || res[1].Status != actions.DiscardNotFound ||
		res[2].Status != actions.DiscardNotFound {
		t.Fatalf("discard = %+v, %v", res, err)
	}
	if got, _ := e.svc.Get(ctx, e.h.A, mine.ID); got.Status != actions.StatusRejected || got.Error != "discarded" {
		t.Fatalf("discarded plan = %s %q", got.Status, got.Error)
	}
	if res, _ := e.svc.DiscardNow(ctx, e.h.B, []uuid.UUID{theirs.ID}, actions.MCPRef(tokB)); res[0].Status != actions.DiscardNotFound {
		t.Fatalf("B discarded A's plan: %+v", res)
	}
	if got, _ := e.svc.Get(ctx, e.h.A, theirs.ID); got.Status != actions.StatusProposed {
		t.Fatalf("other token's plan = %s", got.Status)
	}
}

func TestApprovedMCPPlanChecksItsPreview(t *testing.T) {
	e := planSetup(t)
	ctx := context.Background()
	stale := e.plan(t, e.h.A, "test.count", tokA)
	other := e.plan(t, e.h.A, "test.count", tokA)
	if res, _ := e.svc.ApplyNow(ctx, e.h.A, []uuid.UUID{other.ID}, actions.MCPRef(tokA)); res[0].Status != actions.ApplyExecuted {
		t.Fatalf("other = %+v", res)
	}
	if _, err := e.svc.Approve(ctx, e.h.A, stale.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := jobstest.Run(t, e.d, actions.NewExecutor(e.svc, discard),
		actions.ExecuteArgs{ScopedArgs: jobs.Scoped(e.h.A), ProposalID: stale.ID}, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.svc.Get(ctx, e.h.A, stale.ID); got.Status != actions.StatusFailed || got.Error != "stale_plan" {
		t.Fatalf("approved stale plan = %s %q", got.Status, got.Error)
	}
	if n := e.links(t, e.h.A); n != 1 {
		t.Fatalf("a stale approval wrote: links = %d", n)
	}
}

func TestForModel(t *testing.T) {
	changes := make([]map[string]any, 60)
	for i := range changes {
		changes[i] = map[string]any{"i": i, "before": map[string]any{"candidates": []any{1, 2, 3}}}
	}
	raw, _ := json.Marshal(map[string]any{"changes": changes, "counts": 1})
	var got struct {
		Changes []struct {
			Before map[string]any `json:"before"`
		} `json:"changes"`
		Total     int  `json:"changes_total"`
		Truncated bool `json:"changes_truncated"`
		Counts    int  `json:"counts"`
	}
	if err := json.Unmarshal(actions.ForModel(raw), &got); err != nil || len(got.Changes) != actions.MaxModelChanges ||
		got.Total != 60 || !got.Truncated || got.Counts != 1 || got.Changes[0].Before["candidates"] == nil {
		t.Fatalf("ForModel = %+v, %v", got, err)
	}
	short := json.RawMessage(`{"changes":[1]}`)
	if string(actions.ForModel(short)) != string(short) {
		t.Fatal("a short result was rewritten")
	}
	// The revert's state stays with the server: it holds the rows from before, text included.
	withUndo := json.RawMessage(`{"changes":[{"id":"x"}],"undo":[{"before":{"status_text":"Sendung 00340434161094000501"}}]}`)
	if got := string(actions.ForModel(withUndo)); got != `{"changes":[{"id":"x"}]}` {
		t.Fatalf("ForModel kept the undo state: %s", got)
	}
}
