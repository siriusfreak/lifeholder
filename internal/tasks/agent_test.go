package tasks

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"google.golang.org/adk/agent"
	"google.golang.org/adk/tool"
	"google.golang.org/adk/tool/toolconfirmation"

	"github.com/siriusfreak/lifeholder/gen/go/lhtools"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/tasks/v1/tasksv1connect"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The generated list_tasks and plan_task_update over the real AgentServer (ARCH-V2 R0.6): they
// answer as the hand-written tools did (fields, omitted empties, plan notes per surface), plans
// carry the MCP token as their origin, and use-case errors reach the agent with their codes.

// testPlanner is server's toolProposals: an MCP call plans as origin mcp bound to the token.
type testPlanner struct{ p *actions.Proposals }

func (t testPlanner) Plan(ctx context.Context, s scope.Scope, in agenttools.Proposal) (agenttools.PlanResult, error) {
	origin, ref := actions.OriginAgent, ""
	if c, ok := agenttools.CallerFrom(ctx); ok && c.Surface == agenttools.SurfaceMCP {
		origin, ref = actions.OriginMCP, actions.MCPRef(c.Ref)
	}
	pl, err := t.p.Plan(ctx, s, actions.NewProposal{Kind: in.Kind, Params: in.Params, Origin: origin, OriginRef: ref, Summary: in.Summary})
	if err != nil {
		return agenttools.PlanResult{}, err
	}
	out := agenttools.PlanResult{ID: pl.ID, Preview: actions.ForModel(pl.Preview)}
	if origin == actions.OriginMCP {
		out.ExpiresAt = pl.ExpiresAt
	}
	return out, nil
}

type toolCtx struct {
	agent.ToolContext
	ctx context.Context
}

func (c toolCtx) Deadline() (time.Time, bool)                        { return c.ctx.Deadline() }
func (c toolCtx) Done() <-chan struct{}                              { return c.ctx.Done() }
func (c toolCtx) Err() error                                         { return c.ctx.Err() }
func (c toolCtx) Value(k any) any                                    { return c.ctx.Value(k) }
func (toolCtx) ToolConfirmation() *toolconfirmation.ToolConfirmation { return nil }

func runTool(t *testing.T, tl tool.Tool, ctx context.Context, args map[string]any) (map[string]any, error) {
	t.Helper()
	r, ok := tl.(interface {
		Run(ctx agent.ToolContext, args any) (map[string]any, error)
	})
	if !ok {
		t.Fatalf("%s is not an ADK function tool", tl.Name())
	}
	return r.Run(toolCtx{ctx: ctx}, args)
}

func TestGeneratedTasksTools(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	src := uuid.New()
	own, _, err := f.svc.Create(ctx, a, NewTask{Title: "Paket abholen", Origin: OriginUser, Due: day("2026-12-01"),
		SourceKind: "shipment", SourceID: src})
	if err != nil {
		t.Fatal(err)
	}
	plain, _, err := f.svc.Create(ctx, a, NewTask{Title: "Ohne Datum", Origin: OriginUser})
	if err != nil {
		t.Fatal(err)
	}
	spouse, _, err := f.svc.Create(ctx, b, NewTask{Title: "privat", Origin: OriginUser})
	if err != nil {
		t.Fatal(err)
	}

	client, err := river.NewClient(riverpgxv5.New(nil), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	reg, err := actions.NewRegistry(UpdateAction{svc: f.svc})
	if err != nil {
		t.Fatal(err)
	}
	props := actions.NewProposals(f.db, reg, client)
	srvs, err := rpc.New(rpc.Config{Logger: discard, AgentScopes: lhtools.ScopesFor})
	if err != nil {
		t.Fatal(err)
	}
	tasksv1connect.RegisterTasksAgentServiceHandler(srvs.Agent, &AgentServer{svc: f.svc, planner: testPlanner{props}})
	built, err := lhtools.Tools(srvs.AgentClient())
	if err != nil {
		t.Fatal(err)
	}
	tools := map[string]agenttools.Tool{}
	for _, tl := range built {
		tools[tl.Name()] = tl
	}
	token := dbtest.MCPToken(t, f.db, a)
	mcpRO := agenttools.WithCaller(ctx, agenttools.Caller{Surface: agenttools.SurfaceMCP, Ref: token})
	mcpRW := agenttools.WithCaller(ctx, agenttools.Caller{Surface: agenttools.SurfaceMCP, Ref: token, Write: true})

	res, err := runTool(t, tools["list_tasks"].Build(a), mcpRO, map[string]any{"limit": 10})
	if err != nil {
		t.Fatal(err)
	}
	byRef := map[string]map[string]any{}
	for _, x := range res["tasks"].([]any) {
		m := x.(map[string]any)
		byRef[m["ref"].(string)] = m
	}
	if len(byRef) != 2 || byRef["task:"+spouse.ID.String()] != nil {
		t.Fatalf("list_tasks = %v", res)
	}
	got := byRef["task:"+own.ID.String()]
	if got["due"] != "2026-12-01" || got["source"] != "shipment:"+src.String() || got["mine"] != true || got["status"] != "open" {
		t.Errorf("task = %v", got)
	}
	// The hand-written tool's omitempty: no due or source key without one.
	keys := func(m map[string]any) []string {
		var out []string
		for k := range m {
			out = append(out, k)
		}
		slices.Sort(out)
		return out
	}
	if k := keys(byRef["task:"+plain.ID.String()]); !slices.Equal(k, []string{"mine", "ref", "shared", "status", "title"}) {
		t.Errorf("keys without due and source = %v", k)
	}

	args := map[string]any{"items": []any{map[string]any{"id": "task:" + own.ID.String(), "op": "done"}}}
	if _, err := runTool(t, tools["plan_task_update"].Build(a), mcpRO, args); err == nil || !strings.Contains(err.Error(), "forbidden_scope") {
		t.Fatalf("read-only token planned: %v", err)
	}
	res, err = runTool(t, tools["plan_task_update"].Build(a), mcpRW, args)
	if err != nil {
		t.Fatal(err)
	}
	res = res["result"].(map[string]any) // the plan tools' answer shape
	if res["status"] != "proposed" || res["summary"] != "To-dos: done 1" || res["expires_at"] == nil ||
		!strings.Contains(res["next"].(string), "apply_changes") || res["preview"] == nil {
		t.Fatalf("plan = %v", res)
	}
	id, err := uuid.Parse(res["proposal_id"].(string))
	if err != nil {
		t.Fatal(err)
	}
	// Only this token applies it (origin mcp, bound to the token).
	if out, err := props.ApplyNow(ctx, a, []uuid.UUID{id}, actions.MCPRef(token)); err != nil || out[0].Status != actions.ApplyExecuted {
		t.Fatalf("apply = %+v %v", out, err)
	}
	if tk, _ := f.svc.Get(ctx, a, own.ID); tk.Status != StatusDone {
		t.Fatalf("after apply: %s", tk.Status)
	}

	// The assistant: no expiry, the approve-in-the-app note.
	res, err = runTool(t, tools["plan_task_update"].Build(a), agenttools.WithCaller(ctx, agenttools.ChatCaller), map[string]any{"items": []any{
		map[string]any{"id": plain.ID.String(), "op": "snooze", "until": "2026-12-24"}}})
	if err != nil {
		t.Fatal(err)
	}
	res = res["result"].(map[string]any)
	if _, has := res["expires_at"]; has || !strings.Contains(res["next"].(string), "approve") {
		t.Fatalf("assistant plan = %v", res)
	}

	// Use-case errors keep their codes.
	for _, tc := range []struct {
		items []any
		code  string
	}{
		// RLS hides the spouse's private to-do: not found, as on the page.
		{[]any{map[string]any{"id": spouse.ID.String(), "op": "done"}}, "not_found"},
		{[]any{map[string]any{"id": "nope", "op": "done"}}, "bad_request"},
		{[]any{map[string]any{"id": plain.ID.String(), "op": "snooze"}}, "bad_request"},
		{[]any{map[string]any{"id": uuid.NewString(), "op": "done"}}, "not_found"},
		{[]any{}, "invalid_argument"},
	} {
		_, err := runTool(t, tools["plan_task_update"].Build(a), mcpRW, map[string]any{"items": tc.items})
		var te agenttools.ToolError
		if err == nil || json.Unmarshal([]byte(err.Error()), &te) != nil || te.Code != tc.code {
			t.Errorf("%v: %v, want %s", tc.items, err, tc.code)
		}
	}
}
