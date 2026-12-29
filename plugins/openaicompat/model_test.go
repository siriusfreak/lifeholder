package openaicompat

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"google.golang.org/adk/model"
	"google.golang.org/genai"

	"github.com/siriusfreak/lifeholder/sdk/llm"
)

// fakeAPI is a Chat Completions endpoint answering with replies in turn and recording bodies.
func fakeAPI(t *testing.T, replies ...func(w http.ResponseWriter)) (url string, sent func() []map[string]any) {
	t.Helper()
	var mu sync.Mutex
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer key" {
			t.Errorf("unexpected request %s auth=%q", r.URL.Path, r.Header.Get("Authorization"))
		}
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Errorf("body: %v", err)
		}
		mu.Lock()
		bodies = append(bodies, body)
		n := len(bodies)
		mu.Unlock()
		if n > len(replies) {
			t.Errorf("unexpected request #%d", n)
			w.WriteHeader(500)
			return
		}
		replies[n-1](w)
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/v1", func() []map[string]any {
		mu.Lock()
		defer mu.Unlock()
		return append([]map[string]any(nil), bodies...)
	}
}

func reply(body string) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	}
}

func status(code int) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.WriteHeader(code)
		_, _ = io.WriteString(w, `{"error":"secret prompt echoed here"}`)
	}
}

func testModel(url string) *Model {
	return New("key", "zai-org/GLM-5.3", url, WithBackoff(0), WithReasoningEffort("low"))
}

func run(m *Model, req *model.LLMRequest) (*model.LLMResponse, error) {
	var out *model.LLMResponse
	var gotErr error
	for r, err := range m.GenerateContent(context.Background(), req, false) {
		out, gotErr = r, err
	}
	return out, gotErr
}

const okText = `{"model":"zai-org/GLM-5.3","choices":[{"message":{"content":"<think>hidden</think>Ответ.","reasoning_content":"secret"},"finish_reason":"stop"}],
	"usage":{"prompt_tokens":100,"completion_tokens":7,"prompt_tokens_details":{"cached_tokens":40}}}`

func TestGenerateRequestAndResponse(t *testing.T) {
	url, sent := fakeAPI(t, reply(okText))
	resp, err := run(testModel(url), &model.LLMRequest{
		Contents: []*genai.Content{
			genai.NewContentFromText("вопрос", genai.RoleUser),
			{Role: genai.RoleModel, Parts: []*genai.Part{
				{Thought: true, Text: "plan"},
				{Text: "ищу"},
				{FunctionCall: &genai.FunctionCall{ID: "c1", Name: "search", Args: map[string]any{"q": "a"}}},
				{FunctionCall: &genai.FunctionCall{ID: "c2", Name: "search", Args: map[string]any{"q": "b"}}},
			}},
			{Role: genai.RoleUser, Parts: []*genai.Part{
				{FunctionResponse: &genai.FunctionResponse{ID: "c1", Name: "search", Response: map[string]any{"r": 1}}},
				{FunctionResponse: &genai.FunctionResponse{ID: "c2", Name: "search", Response: map[string]any{"r": 2}}},
			}},
		},
		Config: &genai.GenerateContentConfig{
			SystemInstruction: genai.NewContentFromText("be brief", genai.RoleUser),
			Tools: []*genai.Tool{{FunctionDeclarations: []*genai.FunctionDeclaration{
				{Name: "search", Description: "Search.", ParametersJsonSchema: map[string]any{"type": "object", "properties": map[string]any{"q": map[string]any{"type": "string"}}}},
				{Name: "legacy", Parameters: &genai.Schema{Type: genai.TypeObject, Properties: map[string]*genai.Schema{"x": {Type: genai.TypeInteger}}}},
			}}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	body := sent()[0]
	msgs, _ := json.Marshal(body["messages"])
	want := `[{"content":"be brief","role":"system"},{"content":"вопрос","role":"user"},` +
		`{"content":"ищу","role":"assistant","tool_calls":[{"function":{"arguments":"{\"q\":\"a\"}","name":"search"},"id":"c1","type":"function"},` +
		`{"function":{"arguments":"{\"q\":\"b\"}","name":"search"},"id":"c2","type":"function"}]},` +
		`{"content":"{\"r\":1}","name":"search","role":"tool","tool_call_id":"c1"},{"content":"{\"r\":2}","name":"search","role":"tool","tool_call_id":"c2"}]`
	if string(msgs) != want {
		t.Errorf("messages\n got %s\nwant %s", msgs, want)
	}
	tools, _ := json.Marshal(body["tools"])
	if !strings.Contains(string(tools), `"properties":{"q":{"type":"string"}}`) || !strings.Contains(string(tools), `"x":{"type":"integer"}`) {
		t.Errorf("tools %s", tools)
	}
	if body["reasoning_effort"] != "low" || body["max_tokens"] != float64(DefaultMaxTokens) {
		t.Errorf("body %v", body)
	}
	if resp.Content.Parts[0].Text != "Ответ." || resp.FinishReason != genai.FinishReasonStop || resp.ModelVersion != "zai-org/GLM-5.3" {
		t.Fatalf("response %+v", resp)
	}
	if llm.ProviderOf(resp) != ProviderName {
		t.Errorf("provider %q", llm.ProviderOf(resp))
	}
	if u := llm.UsageOf(resp); u != (llm.Usage{InputTokens: 60, OutputTokens: 7, CacheReadTokens: 40}) {
		t.Errorf("usage %+v", u)
	}
}

func TestResponseFormat(t *testing.T) {
	schema := map[string]any{"type": "object"}
	for _, tc := range []struct {
		name string
		cfg  *genai.GenerateContentConfig
		want string
	}{
		{"json schema", &genai.GenerateContentConfig{ResponseJsonSchema: schema}, `{"json_schema":{"name":"answer","schema":{"type":"object"},"strict":true},"type":"json_schema"}`},
		{"json mime only", &genai.GenerateContentConfig{ResponseMIMEType: "application/json"}, `{"type":"json_object"}`},
		{"free text", &genai.GenerateContentConfig{}, `null`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			url, sent := fakeAPI(t, reply(okText))
			if _, err := run(testModel(url), &model.LLMRequest{Contents: []*genai.Content{genai.NewContentFromText("x", genai.RoleUser)}, Config: tc.cfg}); err != nil {
				t.Fatal(err)
			}
			got, _ := json.Marshal(sent()[0]["response_format"])
			if string(got) != tc.want {
				t.Fatalf("response_format %s, want %s", got, tc.want)
			}
		})
	}
}

func TestImagesAndPDFs(t *testing.T) {
	url, sent := fakeAPI(t, reply(okText))
	_, err := run(testModel(url), &model.LLMRequest{Contents: []*genai.Content{{Role: genai.RoleUser, Parts: []*genai.Part{
		{InlineData: &genai.Blob{MIMEType: "image/png", Data: []byte("png")}}, {Text: "what is it"},
	}}}})
	if err != nil {
		t.Fatal(err)
	}
	msgs, _ := json.Marshal(sent()[0]["messages"])
	if !strings.Contains(string(msgs), `"image_url":{"url":"data:image/png;base64,cG5n"}`) || !strings.Contains(string(msgs), `"text":"what is it"`) {
		t.Fatalf("messages %s", msgs)
	}

	// A PDF cannot be sent: an error, and no request.
	_, err = run(testModel(url), &model.LLMRequest{Contents: []*genai.Content{{Role: genai.RoleUser, Parts: []*genai.Part{
		{InlineData: &genai.Blob{MIMEType: "application/pdf", Data: []byte("%PDF")}},
	}}}})
	if err == nil || !strings.Contains(err.Error(), "application/pdf") {
		t.Fatalf("error %v", err)
	}
	if n := len(sent()); n != 1 {
		t.Fatalf("%d requests", n)
	}
}

func TestRetries(t *testing.T) {
	for _, tc := range []struct {
		name     string
		replies  []func(http.ResponseWriter)
		wantErr  bool
		wantCode int
		requests int
	}{
		{"429 then ok", []func(http.ResponseWriter){status(429), reply(okText)}, false, 0, 2},
		{"503 twice then ok", []func(http.ResponseWriter){status(503), status(503), reply(okText)}, false, 0, 3},
		{"500 exhausts", []func(http.ResponseWriter){status(500), status(500), status(500)}, true, 500, 3},
		{"400 not retried", []func(http.ResponseWriter){status(400)}, true, 400, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			url, sent := fakeAPI(t, tc.replies...)
			_, err := run(testModel(url), &model.LLMRequest{Contents: []*genai.Content{genai.NewContentFromText("x", genai.RoleUser)}})
			if (err != nil) != tc.wantErr {
				t.Fatalf("error %v", err)
			}
			if err != nil {
				var se *StatusError
				if !errors.As(err, &se) || se.StatusCode != tc.wantCode {
					t.Fatalf("error %v", err)
				}
				if strings.Contains(err.Error(), "secret") {
					t.Fatal("the provider's error body must not reach the error (and logs)")
				}
			}
			if n := len(sent()); n != tc.requests {
				t.Fatalf("%d requests, want %d", n, tc.requests)
			}
		})
	}
}

func TestBudgetSpentOnReasoning(t *testing.T) {
	url, _ := fakeAPI(t, reply(`{"choices":[{"message":{"content":"<think>long</think>"},"finish_reason":"length"}],"usage":{}}`))
	_, err := run(testModel(url), &model.LLMRequest{Contents: []*genai.Content{genai.NewContentFromText("x", genai.RoleUser)}})
	if err == nil || !strings.Contains(err.Error(), "budget") {
		t.Fatalf("error %v", err)
	}
}

func TestToolCallResponse(t *testing.T) {
	url, _ := fakeAPI(t, reply(`{"choices":[{"message":{"content":"","tool_calls":[{"id":"","type":"function","function":{"name":"search","arguments":"{\"q\":\"x\"}"}}]},"finish_reason":"tool_calls"}]}`))
	resp, err := run(testModel(url), &model.LLMRequest{Contents: []*genai.Content{genai.NewContentFromText("x", genai.RoleUser)}})
	if err != nil {
		t.Fatal(err)
	}
	fc := resp.Content.Parts[0].FunctionCall
	if fc == nil || fc.Name != "search" || fc.Args["q"] != "x" || fc.ID != "call_0" {
		t.Fatalf("call %+v", fc)
	}
}

func TestContentFilterIsRefusal(t *testing.T) {
	url, _ := fakeAPI(t, reply(`{"choices":[{"message":{"content":"no"},"finish_reason":"content_filter"}]}`))
	resp, err := run(testModel(url), &model.LLMRequest{Contents: []*genai.Content{genai.NewContentFromText("x", genai.RoleUser)}})
	if err != nil || resp.FinishReason != genai.FinishReasonSafety {
		t.Fatalf("resp %+v err %v", resp, err)
	}
}

func TestBuilder(t *testing.T) {
	if m := Builder("key", "http://x/v1")("m1"); m.Name() != "m1" {
		t.Fatal(m.Name())
	}
}

func TestJSONCleanup(t *testing.T) {
	for _, tc := range []struct{ name, content, want string }{
		{"plain", `{"a":1}`, `{"a":1}`},
		{"think block", `<think>{"no":1}</think>{"a":1}`, `{"a":1}`},
		{"orphan closing think", `reasoning about {"no":1}...</think>` + "\n" + `{"a":1}`, `{"a":1}`},
		{"fence", "```json\n{\"a\":1}\n```", `{"a":1}`},
		{"prose and fence", "Here is the result:\n```\n{\"a\":1}\n```\nDone.", `{"a":1}`},
		{"prose around object", `Sure! {"a":{"b":2}} hope this helps`, `{"a":{"b":2}}`},
		{"no object", `sorry`, `sorry`},
		{"upper-case orphan closing think", `thinking {"no":1}</THINK>{"a":1}`, `{"a":1}`},
		// Regression: a quoted tag inside a valid JSON answer must not cut the answer.
		{"closing tag inside json string", `{"a":"see </think> here"}`, `{"a":"see </think> here"}`},
		{"opening tag inside json string", `{"a":"<think> x"}`, `{"a":"<think> x"}`},
		// Regression: an unterminated reasoning block yields no answer, not a draft from inside it.
		{"unterminated think", `<think>maybe {"guess":2}`, ``},
		{"answer then unterminated think", `{"a":1} <think>more {"guess":2}`, `{"a":1}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, _ := json.Marshal(tc.content)
			url, _ := fakeAPI(t, reply(`{"choices":[{"message":{"content":`+string(raw)+`},"finish_reason":"stop"}]}`))
			resp, err := run(testModel(url), &model.LLMRequest{Contents: []*genai.Content{genai.NewContentFromText("x", genai.RoleUser)},
				Config: &genai.GenerateContentConfig{ResponseMIMEType: "application/json", ResponseJsonSchema: map[string]any{"type": "object"}}})
			if err != nil {
				t.Fatal(err)
			}
			got := ""
			if len(resp.Content.Parts) > 0 {
				got = resp.Content.Parts[0].Text
			}
			if got != tc.want {
				t.Fatalf("text %q, want %q", got, tc.want)
			}
		})
	}
	// Free-text answers keep their prose (only reasoning is stripped).
	url, _ := fakeAPI(t, reply(`{"choices":[{"message":{"content":"Use {braces} here."},"finish_reason":"stop"}]}`))
	resp, err := run(testModel(url), &model.LLMRequest{Contents: []*genai.Content{genai.NewContentFromText("x", genai.RoleUser)}})
	if err != nil || resp.Content.Parts[0].Text != "Use {braces} here." {
		t.Fatalf("resp %+v err %v", resp, err)
	}
}

// An endpoint without constrained decoding rejects json_schema with 400: ask again with
// json_object and the schema in the system prompt.
func TestJSONSchemaDowngrade(t *testing.T) {
	url, sent := fakeAPI(t, status(http.StatusBadRequest), reply(`{"choices":[{"message":{"content":"{\"a\":1}"},"finish_reason":"stop"}]}`))
	resp, err := run(testModel(url), &model.LLMRequest{Contents: []*genai.Content{genai.NewContentFromText("x", genai.RoleUser)},
		Config: &genai.GenerateContentConfig{SystemInstruction: genai.NewContentFromText("extract", genai.RoleUser),
			ResponseJsonSchema: map[string]any{"type": "object", "required": []any{"a"}}}})
	if err != nil || resp.Content.Parts[0].Text != `{"a":1}` {
		t.Fatalf("resp %+v err %v", resp, err)
	}
	bodies := sent()
	if len(bodies) != 2 {
		t.Fatalf("%d requests", len(bodies))
	}
	rf, _ := json.Marshal(bodies[1]["response_format"])
	sys := bodies[1]["messages"].([]any)[0].(map[string]any)
	if string(rf) != `{"type":"json_object"}` || sys["role"] != "system" ||
		!strings.HasPrefix(sys["content"].(string), "extract\n\n") || !strings.Contains(sys["content"].(string), `"required":["a"]`) {
		t.Fatalf("downgraded request: format %s system %v", rf, sys)
	}
	// A 400 on a plain request is final.
	url, sent = fakeAPI(t, status(http.StatusBadRequest))
	if _, err := run(testModel(url), &model.LLMRequest{Contents: []*genai.Content{genai.NewContentFromText("x", genai.RoleUser)}}); err == nil || len(sent()) != 1 {
		t.Fatalf("err %v requests %d", err, len(sent()))
	}
}
