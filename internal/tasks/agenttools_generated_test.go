package tasks_test

import (
	"context"
	"encoding/json"
	"iter"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/adk/agent"
	"google.golang.org/adk/agent/llmagent"
	"google.golang.org/adk/model"
	"google.golang.org/adk/runner"
	"google.golang.org/adk/session"
	"google.golang.org/adk/tool"
	"google.golang.org/adk/tool/toolconfirmation"
	"google.golang.org/genai"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/siriusfreak/lifeholder/gen/go/lhtools"
	tasksv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/tasks/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/tasks/v1/tasksv1connect"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	agentv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/agent/v1"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The SDK's generated-tool path (lifeholder/sdk/agenttools) through the core's registry
// (gen/go/lhtools), with this module's TasksAgentService as the fixture. It lived in
// sdk/agenttools until the SDK became a module that imports nothing of the core (roadmap F10b).

// fakeTasks is the pilot's TasksAgentService: it records what reached it through the Agent server.
type fakeTasks struct {
	tasksv1connect.UnimplementedTasksAgentServiceHandler
	mu     sync.Mutex
	list   *tasksv1.TasksAgentServiceListTasksRequest
	plan   *tasksv1.TasksAgentServicePlanTaskUpdateRequest
	scope  scope.Scope
	caller rpc.Caller
	err    error
}

func (f *fakeTasks) seen(ctx context.Context) {
	f.scope, _ = scope.From(ctx)
	f.caller, _ = rpc.CallerFrom(ctx)
}

func (f *fakeTasks) ListTasks(ctx context.Context, req *tasksv1.TasksAgentServiceListTasksRequest) (*tasksv1.TasksAgentServiceListTasksResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seen(ctx)
	f.list = req
	if f.err != nil {
		return nil, f.err
	}
	return &tasksv1.TasksAgentServiceListTasksResponse{Tasks: []*tasksv1.AgentTask{{Ref: "task:1", Title: "Renew consent", Status: "open", Mine: true}}}, nil
}

func (f *fakeTasks) PlanTaskUpdate(ctx context.Context, req *tasksv1.TasksAgentServicePlanTaskUpdateRequest) (*agentv1.Plan, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seen(ctx)
	f.plan = req
	preview, _ := structpb.NewValue(map[string]any{"changes": []any{"done"}})
	return &agentv1.Plan{ProposalId: "p1", Status: "proposed", Summary: "1 to-do done", Preview: preview, Next: "approve"}, nil
}

// generatedTools serves fake on an Agent server with the generated scopes and builds the generated
// tools over its in-process client, as the composition root will.
func generatedTools(t *testing.T, fake *fakeTasks) map[string]agenttools.Tool {
	t.Helper()
	srvs, err := rpc.New(rpc.Config{AgentScopes: lhtools.ScopesFor})
	if err != nil {
		t.Fatal(err)
	}
	tasksv1connect.RegisterTasksAgentServiceHandler(srvs.Agent, fake)
	ts, err := lhtools.Tools(srvs.AgentClient())
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]agenttools.Tool{}
	for _, tl := range ts {
		out[tl.Name()] = tl
	}
	return out
}

func TestGeneratedToolsClassifyLikeHandWrittenOnes(t *testing.T) {
	ts := generatedTools(t, &fakeTasks{})
	list, plan := ts["list_tasks"], ts["plan_task_update"]
	if list == nil || plan == nil || len(ts) != len(lhtools.Specs) {
		t.Fatalf("tools %v", ts)
	}
	if list.Mutating() || agenttools.IsCorrection(list) || !plan.Mutating() || !agenttools.IsCorrection(plan) {
		t.Fatal("list_tasks reads, plan_task_update is a correction")
	}
	if _, op := agenttools.Op(plan); op {
		t.Fatal("a plan tool is no operator tool")
	}
	// The assistant's registry takes both (plans only record), as it takes NewPlanning's tools.
	if _, err := agenttools.NewRegistry(list, plan); err != nil {
		t.Fatal(err)
	}
	if _, err := agenttools.NewOpsRegistry(list); err == nil {
		t.Fatal("the ops registry took a read tool")
	}
	spec, ok := agenttools.ProtoSpec(plan)
	if !ok || spec.Tool.GetActionKind() != "tasks.update" || spec.Procedure != tasksv1connect.TasksAgentServicePlanTaskUpdateProcedure {
		t.Fatalf("spec %+v", spec)
	}
	if lhtools.ActionDefaults["tasks.update"].Mode != agentv1.Mode_MODE_AGENT_APPLY {
		t.Fatalf("action defaults %v", lhtools.ActionDefaults)
	}
	for i := 1; i < len(lhtools.Specs); i++ {
		if lhtools.Specs[i-1].Tool.GetName() >= lhtools.Specs[i].Tool.GetName() {
			t.Fatal("Specs are not sorted by name")
		}
	}
}

// The in-app assistant runs a generated tool through ADK: the arguments reach the service as the
// request message, scope and an assistant Caller in the context, and the answer comes back as the
// response's JSON.
func TestGeneratedToolInTheAssistant(t *testing.T) {
	fake := &fakeTasks{}
	ts := generatedTools(t, fake)
	s := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}

	res := turn(t, ts["list_tasks"].Build(s), "list_tasks", map[string]any{"closed": true, "limit": 5})
	if fake.list == nil || !fake.list.GetClosed() || fake.list.GetLimit() != 5 || fake.scope != s {
		t.Fatalf("request %v scope %v", fake.list, fake.scope)
	}
	if fake.caller.Surface != rpc.SurfaceChat || !fake.caller.Has(agenttools.ScopeRecordsPlan) || fake.caller.Has(agenttools.ScopeRecordsApply) {
		t.Fatalf("caller %+v", fake.caller)
	}
	// An unset optional field is left out, as the hand-written tool's omitempty did.
	tasks, _ := res["tasks"].([]any)
	if _, due := tasks[0].(map[string]any)["due"]; len(tasks) != 1 || tasks[0].(map[string]any)["title"] != "Renew consent" || due {
		t.Fatalf("result %v", res)
	}

	// A plan comes wrapped in result, as the hand-written plan tools' answers always have.
	res = turn(t, ts["plan_task_update"].Build(s), "plan_task_update", map[string]any{"items": []any{map[string]any{"id": "task:1", "op": "done"}}})
	plan, _ := res["result"].(map[string]any)
	if fake.plan == nil || fake.plan.GetItems()[0].GetOp() != "done" || plan["proposal_id"] != "p1" {
		t.Fatalf("plan %v result %v", fake.plan, res)
	}
	if p, _ := plan["preview"].(map[string]any); p == nil || p["changes"] == nil {
		t.Fatalf("preview %v", plan["preview"])
	}

	// Strict arguments: the schema refuses an unknown one, the service never sees it.
	fake.list = nil
	res = turn(t, ts["list_tasks"].Build(s), "list_tasks", map[string]any{"clsoed": true})
	if fake.list != nil || !strings.Contains(res["error"].(string), "clsoed") {
		t.Fatalf("unknown argument reached the service: %v", res)
	}
	// protovalidate on the Agent server: items is required.
	fake.plan = nil
	res = turn(t, ts["plan_task_update"].Build(s), "plan_task_update", map[string]any{"items": []any{}})
	if fake.plan != nil || !strings.Contains(res["error"].(string), `"code":"invalid_argument"`) {
		t.Fatalf("empty plan reached the service: %v", res)
	}
	// A service error reaches the agent as {code, message, retryable, hint}.
	fake.err = apperr.NotFound.WithHint("list_tasks")
	res = turn(t, ts["list_tasks"].Build(s), "list_tasks", map[string]any{})
	var te agenttools.ToolError
	if err := json.Unmarshal([]byte(res["error"].(string)), &te); err != nil || te.Code != "not_found" || te.Hint != "list_tasks" {
		t.Fatalf("error %v (%v)", res, err)
	}
}

func TestGeneratedToolNeedsTheCallersScope(t *testing.T) {
	fake := &fakeTasks{}
	ts := generatedTools(t, fake)
	s := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	// A read-only MCP token has records:read only: the Agent server refuses the plan.
	ro := agenttools.WithCaller(context.Background(), agenttools.Caller{Surface: agenttools.SurfaceMCP, Ref: "tok"})
	ctx := toolCtx{ctx: ro}
	_, err := run(t, ts["plan_task_update"].Build(s), ctx, map[string]any{"items": []any{map[string]any{"id": "x", "op": "done"}}})
	if err == nil || !strings.Contains(err.Error(), `"code":"forbidden_scope"`) || fake.plan != nil {
		t.Fatalf("read-only token planned: %v", err)
	}
	rw := agenttools.WithCaller(context.Background(), agenttools.Caller{Surface: agenttools.SurfaceMCP, Ref: "tok", Write: true})
	if _, err := run(t, ts["plan_task_update"].Build(s), toolCtx{ctx: rw}, map[string]any{"items": []any{map[string]any{"id": "x", "op": "done"}}}); err != nil {
		t.Fatal(err)
	}
	if fake.caller.Surface != rpc.SurfaceMCP || fake.caller.TokenID != "tok" || fake.caller.Mode != rpc.ModeInteractive || fake.caller.Has(agenttools.ScopeMailReadSelf) {
		t.Fatalf("caller %+v", fake.caller)
	}
}

// A generated tool run without a caller (a schedule or job that forgot to say who it is) fails
// closed instead of getting the assistant's scopes and mail; so do a schedule caller that names
// no schedule and an unknown surface.
func TestGeneratedToolWithoutACallerFailsClosed(t *testing.T) {
	fake := &fakeTasks{}
	ts := generatedTools(t, fake)
	s := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	for name, ctx := range map[string]context.Context{
		"none":     context.Background(),
		"schedule": agenttools.WithCaller(context.Background(), agenttools.Caller{Surface: "schedule", Mail: true, Write: true}),
		"cron":     agenttools.WithCaller(context.Background(), agenttools.Caller{Surface: "cron", Ref: "x", Mail: true, Write: true}),
	} {
		for tool, args := range map[string]map[string]any{
			"list_tasks":       {},
			"plan_task_update": {"items": []any{map[string]any{"id": "x", "op": "done"}}},
		} {
			_, err := run(t, ts[tool].Build(s), toolCtx{ctx: ctx}, args)
			if err == nil || !strings.Contains(err.Error(), `"code":"forbidden_scope"`) {
				t.Errorf("%s: %s ran: %v", name, tool, err)
			}
		}
	}
	if fake.list != nil || fake.plan != nil {
		t.Fatal("the service was reached")
	}
}

func TestArgsAndResultsUseShortEnums(t *testing.T) {
	id := uuid.NewString()
	var ref commonv1.Ref
	if err := agenttools.DecodeArgs(map[string]any{"kind": "transaction", "id": id}, &ref); err != nil {
		t.Fatal(err)
	}
	if ref.GetKind() != commonv1.RecordKind_RECORD_KIND_TRANSACTION || ref.GetId() != id {
		t.Fatalf("ref %v", &ref)
	}
	for _, bad := range []map[string]any{{"kind": "RECORD_KIND_NOPE"}, {"kind": "nope"}, {"knd": "transaction"}} {
		if err := agenttools.DecodeArgs(bad, &commonv1.Ref{}); err == nil {
			t.Errorf("%v decoded", bad)
		}
	}
	out, err := agenttools.EncodeResult(&commonv1.UntrustedText{Text: "x", Source: commonv1.UntrustedSource_UNTRUSTED_SOURCE_MAIL})
	if err != nil || out["source"] != "mail" || out["owner_ref"] != "" {
		t.Fatalf("result %v %v", out, err)
	}
	if out, _ := agenttools.EncodeResult(&commonv1.UntrustedText{}); out["source"] != "" {
		t.Fatalf("zero enum = %v", out["source"])
	}
}

// --- running a tool outside and inside an ADK turn ---

// runnable is ADK's function tool, as the MCP endpoint calls it.
type runnable interface {
	tool.Tool
	Run(ctx agent.ToolContext, args any) (map[string]any, error)
}

// toolCtx is the bare agent.ToolContext of a call outside a chat turn (the MCP endpoint builds a
// richer one); generated tools use only the context.Context part.
type toolCtx struct {
	agent.ToolContext
	ctx context.Context
}

func (c toolCtx) Deadline() (time.Time, bool) { return c.ctx.Deadline() }
func (c toolCtx) Done() <-chan struct{}       { return c.ctx.Done() }
func (c toolCtx) Err() error                  { return c.ctx.Err() }
func (c toolCtx) Value(k any) any             { return c.ctx.Value(k) }

// ToolConfirmation: no confirmation was asked for (the only other method functiontool calls).
func (toolCtx) ToolConfirmation() *toolconfirmation.ToolConfirmation { return nil }

func run(t *testing.T, tl tool.Tool, ctx agent.ToolContext, args map[string]any) (map[string]any, error) {
	t.Helper()
	r, ok := tl.(runnable)
	if !ok {
		t.Fatalf("%s is not an ADK function tool", tl.Name())
	}
	return r.Run(ctx, args)
}

// turn runs one assistant turn in which the model calls name with args, and returns the tool's
// response as the model received it.
func turn(t *testing.T, tl tool.Tool, name string, args map[string]any) map[string]any {
	t.Helper()
	llm := &oneCall{tool: name, args: args}
	a, err := llmagent.New(llmagent.Config{Name: "assistant", Model: llm, Instruction: "help", Tools: []tool.Tool{tl}})
	if err != nil {
		t.Fatal(err)
	}
	sessions := session.InMemoryService()
	r, err := runner.New(runner.Config{AppName: "test", Agent: a, SessionService: sessions})
	if err != nil {
		t.Fatal(err)
	}
	// What the assistant's turn puts into its context.
	ctx := agenttools.WithCaller(context.Background(), agenttools.ChatCaller)
	sess, err := sessions.Create(ctx, &session.CreateRequest{AppName: "test", UserID: "u"})
	if err != nil {
		t.Fatal(err)
	}
	for _, err := range r.Run(ctx, "u", sess.Session.ID(), genai.NewContentFromText("go", genai.RoleUser), agent.RunConfig{}) {
		if err != nil {
			t.Fatal(err)
		}
	}
	return llm.result(t)
}

type oneCall struct {
	tool string
	args map[string]any
	mu   sync.Mutex
	reqs []*model.LLMRequest
}

func (o *oneCall) Name() string { return "one-call" }

func (o *oneCall) GenerateContent(_ context.Context, req *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		o.mu.Lock()
		o.reqs = append(o.reqs, req)
		n := len(o.reqs)
		o.mu.Unlock()
		if n == 1 {
			yield(&model.LLMResponse{Content: &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{
				{FunctionCall: &genai.FunctionCall{ID: "call_1", Name: o.tool, Args: o.args}}}}, TurnComplete: true}, nil)
			return
		}
		yield(&model.LLMResponse{Content: genai.NewContentFromText("done", genai.RoleModel), TurnComplete: true}, nil)
	}
}

func (o *oneCall) result(t *testing.T) map[string]any {
	t.Helper()
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.reqs) < 2 {
		t.Fatalf("the model was asked %d times", len(o.reqs))
	}
	for _, c := range o.reqs[1].Contents {
		for _, p := range c.Parts {
			if p.FunctionResponse != nil {
				return p.FunctionResponse.Response
			}
		}
	}
	t.Fatal("no tool result in the second request")
	return nil
}

// A scheduled run's caller reads and plans, autonomously, with the owner's mail only when its
// schedule allows it.
func TestGeneratedToolOnASchedule(t *testing.T) {
	fake := &fakeTasks{}
	ts := generatedTools(t, fake)
	s := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	ctx := agenttools.WithCaller(context.Background(), agenttools.Caller{Surface: agenttools.SurfaceSchedule, Ref: "sched-1"})
	if _, err := run(t, ts["list_tasks"].Build(s), toolCtx{ctx: ctx}, map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if fake.caller.Surface != rpc.SurfaceSchedule || fake.caller.Mode != rpc.ModeAutonomous || fake.caller.Has(agenttools.ScopeMailReadSelf) ||
		!fake.caller.Has(agenttools.ScopeRecordsPlan) || fake.caller.Has(agenttools.ScopeRecordsApply) || fake.caller.TokenID != "sched-1" {
		t.Fatalf("caller %+v", fake.caller)
	}
}
