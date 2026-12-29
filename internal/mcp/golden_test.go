package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/gen/go/lhtools"
	tasksv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/tasks/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/tasks/v1/tasksv1connect"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	agentv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/agent/v1"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// golden is internal/mcp/testdata/tools.golden.json: the tools (the 51 frozen ones and those added
// since) and the instructions as the composed server serves them (server
// TestMCPToolsGolden writes and checks it).
type golden struct {
	Instructions struct {
		ReadOnly string `json:"read_only"`
		Write    string `json:"write"`
	} `json:"instructions"`
	Tools []struct {
		Name   string          `json:"name"`
		Access string          `json:"access"`
		Tool   json.RawMessage `json:"tool"`
	} `json:"tools"`
}

func readGolden(t *testing.T) golden {
	t.Helper()
	b, err := os.ReadFile("testdata/tools.golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var g golden
	if err := json.Unmarshal(b, &g); err != nil {
		t.Fatal(err)
	}
	return g
}

func canonical(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var x any
	if err := json.Unmarshal(b, &x); err != nil {
		t.Fatal(err)
	}
	b, _ = json.Marshal(x)
	return string(b)
}

// generatedEnv serves the generated tools (lhtools) on an Endpoint, each calling svc through an
// Agent server with the generated scopes, the way the composition root will wire them.
func generatedEnv(t *testing.T, svc tasksv1connect.TasksAgentServiceHandler) (*env, map[string]Principal) {
	t.Helper()
	srvs, err := rpc.New(rpc.Config{AgentScopes: lhtools.ScopesFor})
	if err != nil {
		t.Fatal(err)
	}
	tasksv1connect.RegisterTasksAgentServiceHandler(srvs.Agent, svc)
	built, err := lhtools.Tools(srvs.AgentClient())
	if err != nil {
		t.Fatal(err)
	}
	var plain, ops []agenttools.Tool
	var policy Policy
	for _, tl := range built {
		if _, op := agenttools.Op(tl); op {
			ops = append(ops, tl)
		} else {
			plain = append(plain, tl)
		}
		if spec, _ := agenttools.ProtoSpec(tl); slices.Contains(spec.Tool.GetScopes(), agenttools.ScopeMailReadSelf) {
			policy.MailTools = append(policy.MailTools, tl.Name())
		}
	}
	reg, err := agenttools.NewRegistry(plain...)
	if err != nil {
		t.Fatal(err)
	}
	opsReg, err := agenttools.NewOpsRegistry(ops...)
	if err != nil {
		t.Fatal(err)
	}
	sc := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	tokens := map[string]Principal{
		"lhmcp_ro": {Scope: sc, TokenID: uuid.New()},
		"lhmcp_rw": {Scope: sc, TokenID: uuid.New(), AllowWrite: true, AllowMail: true},
	}
	e := &env{auth: &fakeAuth{tokens: tokens}}
	e.srv = httptest.NewServer(NewEndpoint(e.auth, reg, policy, Limits{}, "test", discard).WithOps(opsReg))
	t.Cleanup(e.srv.Close)
	return e, tokens
}

// access is the token a tool needs, in the golden's words.
func access(spec agenttools.Spec) string {
	mail := slices.Contains(spec.Tool.GetScopes(), agenttools.ScopeMailReadSelf)
	var write bool
	switch spec.Tool.GetKind() {
	case agentv1.ToolKind_TOOL_KIND_PLAN, agentv1.ToolKind_TOOL_KIND_APPLY, agentv1.ToolKind_TOOL_KIND_OPS:
		write = true
	}
	switch {
	case mail && write:
		return "mail+write"
	case mail:
		return "mail"
	case write:
		return "write"
	}
	return "read"
}

// The tools generated from proto (protoc-gen-lh-tools) are served exactly as the golden pins them:
// name, description, input schema and annotations, to the same tokens. A frozen tool (one of the
// 51 of today) must be in the golden; a new one is in it once it was added deliberately
// (server TestMCPToolsGolden -update-mcp-golden), and is then pinned the same way.
func TestGeneratedToolsMatchTheGolden(t *testing.T) {
	g := readGolden(t)
	want := map[string]int{}
	for i, tl := range g.Tools {
		want[tl.Name] = i
	}
	e, _ := generatedEnv(t, tasksv1connect.UnimplementedTasksAgentServiceHandler{})
	ro, err := e.connect(t, "lhmcp_ro")
	if err != nil {
		t.Fatal(err)
	}
	rw, err := e.connect(t, "lhmcp_rw")
	if err != nil {
		t.Fatal(err)
	}
	roTools, rwTools := toolNames(t, ro), toolNames(t, rw)
	if len(lhtools.Specs) == 0 {
		t.Fatal("no generated tools")
	}
	for _, spec := range lhtools.Specs {
		name := spec.Tool.GetName()
		i, pinned := want[name]
		frozen := spec.Tool.GetFrozen()
		if frozen && !pinned {
			t.Errorf("%s is frozen but not in the golden", name)
			continue
		}
		served := rwTools[name]
		if served == nil {
			t.Errorf("%s is not served to a write+mail token", name)
			continue
		}
		if roTools[name] != nil != (access(spec) == "read") {
			t.Errorf("%s: served read-only = %v, access %s", name, roTools[name] != nil, access(spec))
		}
		if !pinned {
			continue
		}
		gt := g.Tools[i]
		if got, w := canonical(t, served), canonical(t, gt.Tool); got != w {
			t.Errorf("%s differs from the golden:\n got %s\nwant %s", name, got, w)
		}
		if access(spec) != gt.Access {
			t.Errorf("%s: access %s, golden %s", name, access(spec), gt.Access)
		}
		// The option's MCP hints say what the endpoint serves today, so serving them from the
		// option (R0.6) changes nothing.
		var ann struct {
			ReadOnly    bool `json:"readOnlyHint"`
			Destructive bool `json:"destructiveHint"`
			Idempotent  bool `json:"idempotentHint"`
			OpenWorld   bool `json:"openWorldHint"`
		}
		var gtool struct {
			Annotations json.RawMessage `json:"annotations"`
		}
		_ = json.Unmarshal(gt.Tool, &gtool)
		_ = json.Unmarshal(gtool.Annotations, &ann)
		o := spec.Tool
		if ann.ReadOnly != o.GetReadOnly() || ann.Destructive != o.GetDestructive() || ann.Idempotent != o.GetIdempotent() || ann.OpenWorld != o.GetOpenWorld() {
			t.Errorf("%s: option hints %v/%v/%v/%v, golden %s", name, o.GetReadOnly(), o.GetDestructive(), o.GetIdempotent(), o.GetOpenWorld(), gtool.Annotations)
		}
	}
	if ro.InitializeResult().Instructions != g.Instructions.ReadOnly || rw.InitializeResult().Instructions != g.Instructions.Write {
		t.Error("the server instructions differ from the golden")
	}
}

type goldenTasks struct {
	tasksv1connect.UnimplementedTasksAgentServiceHandler
	callers []rpc.Caller
}

func (g *goldenTasks) ListTasks(ctx context.Context, _ *tasksv1.TasksAgentServiceListTasksRequest) (*tasksv1.TasksAgentServiceListTasksResponse, error) {
	c, _ := rpc.CallerFrom(ctx)
	g.callers = append(g.callers, c)
	return &tasksv1.TasksAgentServiceListTasksResponse{Tasks: []*tasksv1.AgentTask{{Ref: "task:1", Title: "Pick up parcel", Status: "open"}}}, nil
}

// An MCP call of a generated tool runs through the endpoint (audit, budget) and the Agent server
// with the token's scopes; the result is the response's JSON, and the call is audited by name.
func TestGeneratedToolCallThroughMCP(t *testing.T) {
	svc := &goldenTasks{}
	e, tokens := generatedEnv(t, svc)
	s, err := e.connect(t, "lhmcp_ro")
	if err != nil {
		t.Fatal(err)
	}
	out, isErr := call(t, s, "list_tasks", map[string]any{"limit": 3})
	if isErr || !strings.Contains(out, `"title":"Pick up parcel"`) {
		t.Fatalf("list_tasks = %v %s", isErr, out)
	}
	// The generated path goes through the same envelope: the task title is a person's text.
	if m := envelopeOf(t, out).Untrusted["tasks[].title"]; m.Source != agenttools.SourceUser {
		t.Fatalf("list_tasks envelope = %s", out)
	}
	if len(svc.callers) != 1 || svc.callers[0].Surface != rpc.SurfaceMCP || svc.callers[0].TokenID != tokens["lhmcp_ro"].TokenID.String() ||
		svc.callers[0].Has(agenttools.ScopeRecordsPlan) {
		t.Fatalf("callers %+v", svc.callers)
	}
	if out, isErr := call(t, s, "list_tasks", map[string]any{"limit": "three"}); !isErr {
		t.Fatalf("a wrong argument type passed: %s", out)
	}
	if !bytes.Contains([]byte(strings.Join(e.auth.calls, ",")), []byte("list_tasks")) {
		t.Fatalf("audit %v", e.auth.calls)
	}
	// The plan reaches an unimplemented service: its error comes back as {code, message, ...}.
	w, err := e.connect(t, "lhmcp_rw")
	if err != nil {
		t.Fatal(err)
	}
	out, isErr = call(t, w, "plan_task_update", map[string]any{"items": []any{map[string]any{"id": "task:1", "op": "done"}}})
	var te agenttools.ToolError
	if !isErr || json.Unmarshal([]byte(out), &te) != nil || te.Code != "unimplemented" {
		t.Fatalf("plan_task_update = %v %s", isErr, out)
	}
}
