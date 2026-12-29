package agenttools

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/adk/agent"
	"google.golang.org/adk/agent/llmagent"
	"google.golang.org/adk/model"
	"google.golang.org/adk/runner"
	"google.golang.org/adk/session"
	"google.golang.org/adk/tool"
	"google.golang.org/genai"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// scriptedLLM calls one tool with fixed args, then answers with text; it keeps the requests so
// the tool's result can be inspected.
type scriptedLLM struct {
	tool string
	args map[string]any
	mu   sync.Mutex
	reqs []*model.LLMRequest
}

func (s *scriptedLLM) Name() string { return "scripted" }

func (s *scriptedLLM) GenerateContent(_ context.Context, req *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		s.mu.Lock()
		s.reqs = append(s.reqs, req)
		n := len(s.reqs)
		s.mu.Unlock()
		if n == 1 {
			yield(&model.LLMResponse{Content: &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{
				{FunctionCall: &genai.FunctionCall{ID: "call_1", Name: s.tool, Args: s.args}}}}, TurnComplete: true}, nil)
			return
		}
		yield(&model.LLMResponse{Content: genai.NewContentFromText("done", genai.RoleModel), TurnComplete: true}, nil)
	}
}

// toolResult is the response the runner sent back for the call.
func (s *scriptedLLM) toolResult(t *testing.T) map[string]any {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.reqs) < 2 {
		t.Fatalf("the model was asked %d times", len(s.reqs))
	}
	for _, c := range s.reqs[1].Contents {
		for _, p := range c.Parts {
			if p.FunctionResponse != nil {
				return p.FunctionResponse.Response
			}
		}
	}
	t.Fatal("no tool result in the second request")
	return nil
}

// runTurn runs one agent turn with the given tools.
func runTurn(t *testing.T, llm model.LLM, tools []tool.Tool) {
	t.Helper()
	a, err := llmagent.New(llmagent.Config{Name: "assistant", Model: llm, Instruction: "help", Tools: tools})
	if err != nil {
		t.Fatal(err)
	}
	sessions := session.InMemoryService()
	r, err := runner.New(runner.Config{AppName: "test", Agent: a, SessionService: sessions})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	sess, err := sessions.Create(ctx, &session.CreateRequest{AppName: "test", UserID: "u"})
	if err != nil {
		t.Fatal(err)
	}
	for _, err := range r.Run(ctx, "u", sess.Session.ID(), genai.NewContentFromText("go", genai.RoleUser), agent.RunConfig{}) {
		if err != nil {
			t.Fatal(err)
		}
	}
}

type listArgs struct {
	Status string `json:"status" jsonschema:"shipment status to filter by"`
}

type listOut struct {
	Owner string `json:"owner"`
	Count int    `json:"count"`
}

func testScope() scope.Scope { return scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()} }

func TestFuncToolIsScopeBound(t *testing.T) {
	var gotScope scope.Scope
	var gotArgs listArgs
	list, err := NewFunc("list_shipments", "List the user's shipments.",
		func(_ context.Context, s scope.Scope, in listArgs) (listOut, error) {
			gotScope, gotArgs = s, in
			return listOut{Owner: s.UserID.String(), Count: 2}, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	if list.Mutating() || list.Name() != "list_shipments" {
		t.Fatal("read-only tool")
	}
	s := testScope()
	llm := &scriptedLLM{tool: "list_shipments", args: map[string]any{"status": "in_transit"}}
	runTurn(t, llm, []tool.Tool{list.Build(s)})

	if gotScope != s || gotArgs.Status != "in_transit" {
		t.Fatalf("scope %v args %+v", gotScope, gotArgs)
	}
	if res := llm.toolResult(t); res["count"] != float64(2) && res["count"] != 2 {
		t.Fatalf("result %v", res)
	}
}

func TestFuncToolRejectsEmptyScope(t *testing.T) {
	called := false
	list, err := NewFunc("list_shipments", "List.", func(context.Context, scope.Scope, listArgs) (listOut, error) {
		called = true
		return listOut{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	llm := &scriptedLLM{tool: "list_shipments", args: map[string]any{}}
	runTurn(t, llm, []tool.Tool{list.Build(scope.Scope{})})
	if called {
		t.Fatal("a tool bound to an empty scope must not run")
	}
	if res := llm.toolResult(t); !strings.Contains(strings.ToLower(asJSON(res)), "error") {
		t.Fatalf("the model should see an error: %v", res)
	}
}

func asJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

type fakeProposals struct {
	mu    sync.Mutex
	got   []Proposal
	scope scope.Scope
	err   error
}

func (f *fakeProposals) Propose(_ context.Context, s scope.Scope, p Proposal) (uuid.UUID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return uuid.Nil, f.err
	}
	f.got = append(f.got, p)
	f.scope = s
	return uuid.MustParse("11111111-2222-3333-4444-555555555555"), nil
}

type labelArgs struct {
	MessageID string `json:"message_id"`
	Label     string `json:"label"`
}

func TestProposingToolOnlyProposes(t *testing.T) {
	props := &fakeProposals{}
	label, err := NewProposing("label_email", "Propose a Gmail label.", "gmail.label", props,
		func(_ context.Context, _ scope.Scope, in labelArgs) (string, error) {
			if in.Label == "" {
				return "", errors.New("label is required")
			}
			return "Add label " + in.Label, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	if !label.Mutating() {
		t.Fatal("mutating")
	}
	s := testScope()
	llm := &scriptedLLM{tool: "label_email", args: map[string]any{"message_id": "m1", "label": "lh/receipt"}}
	runTurn(t, llm, []tool.Tool{label.Build(s)})

	if len(props.got) != 1 || props.scope != s {
		t.Fatalf("proposals %+v scope %v", props.got, props.scope)
	}
	p := props.got[0]
	if p.Kind != "gmail.label" || p.Origin != "agent" || p.Summary != "Add label lh/receipt" || string(p.Params) != `{"message_id":"m1","label":"lh/receipt"}` {
		t.Fatalf("proposal %+v params %s", p, p.Params)
	}
	res := llm.toolResult(t)
	if res["status"] != "proposed" || res["proposal_id"] != "11111111-2222-3333-4444-555555555555" || !strings.Contains(asJSON(res), "approve") {
		t.Fatalf("result %v", res)
	}

	// Invalid arguments: describe refuses, nothing is proposed.
	llm = &scriptedLLM{tool: "label_email", args: map[string]any{"message_id": "m1"}}
	runTurn(t, llm, []tool.Tool{label.Build(s)})
	if len(props.got) != 1 {
		t.Fatal("no proposal for invalid arguments")
	}
}

func TestNewProposingNeedsDeps(t *testing.T) {
	describe := func(context.Context, scope.Scope, labelArgs) (string, error) { return "", nil }
	if _, err := NewProposing[labelArgs]("x", "x", "", &fakeProposals{}, describe); err == nil {
		t.Error("action kind required")
	}
	if _, err := NewProposing[labelArgs]("x", "x", "k", nil, describe); err == nil {
		t.Error("creator required")
	}
	if _, err := NewFunc("bad", "args must be a struct", func(context.Context, scope.Scope, string) (string, error) { return "", nil }); err == nil {
		t.Error("a non-struct input must fail at wiring time")
	}
}

// directMutation claims to mutate without going through proposals.
type directMutation struct{}

func (directMutation) Name() string                { return "delete_everything" }
func (directMutation) Mutating() bool              { return true }
func (directMutation) Build(scope.Scope) tool.Tool { return nil }

func TestRegistry(t *testing.T) {
	read, _ := NewFunc("b_search", "Search.", func(context.Context, scope.Scope, listArgs) (listOut, error) { return listOut{}, nil })
	other, _ := NewFunc("c_list", "List.", func(context.Context, scope.Scope, listArgs) (listOut, error) { return listOut{}, nil })
	write, _ := NewProposing("a_label", "Label.", "gmail.label", &fakeProposals{},
		func(context.Context, scope.Scope, labelArgs) (string, error) { return "", nil })

	r, err := NewRegistry(read, write, other, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(r.Names(), ","); got != "a_label,b_search,c_list" {
		t.Fatalf("names %s", got)
	}
	s := testScope()
	all := r.Build(s)
	if len(all) != 3 || all[0].Name() != "a_label" {
		t.Fatalf("built %d", len(all))
	}
	ro := r.BuildWhere(s, ReadOnly)
	if len(ro) != 2 || ro[0].Name() != "b_search" {
		t.Fatalf("read-only %d", len(ro))
	}

	if _, err := NewRegistry(read, read); err == nil {
		t.Error("duplicate names")
	}
	if _, err := NewRegistry(directMutation{}); !errors.Is(err, ErrDirectMutation) {
		t.Errorf("direct mutation: %v", err)
	}
}
