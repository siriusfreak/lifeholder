package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type fakeUseCases struct {
	sendErr  error
	frames   []Frame
	hold     chan struct{} // closes the frame stream only after this closes
	sent     string
	sess     Session
	views    []View
	err      error
	title    string
	sessions []Session
}

func (f *fakeUseCases) Available() bool        { return true }
func (f *fakeUseCases) ModelID() string        { return "claude-sonnet-5-5" }
func (f *fakeUseCases) WebSearchEnabled() bool { return true }
func (f *fakeUseCases) CreateSession(_ context.Context, _ scope.Scope, title string) (Session, error) {
	f.title = title
	return f.sess, f.err
}
func (f *fakeUseCases) ListSessions(context.Context, scope.Scope) ([]Session, error) {
	return f.sessions, f.err
}
func (f *fakeUseCases) RenameSession(_ context.Context, _ scope.Scope, _ uuid.UUID, title string) (Session, error) {
	f.title = title
	return f.sess, f.err
}
func (f *fakeUseCases) DeleteSession(context.Context, scope.Scope, uuid.UUID) error { return f.err }
func (f *fakeUseCases) Messages(context.Context, scope.Scope, uuid.UUID) (Session, []View, error) {
	return f.sess, f.views, f.err
}
func (f *fakeUseCases) Send(_ context.Context, _ scope.Scope, _ uuid.UUID, text string) (<-chan Frame, error) {
	f.sent = text
	if f.sendErr != nil {
		return nil, f.sendErr
	}
	ch := make(chan Frame, len(f.frames))
	go func() {
		defer close(ch)
		for _, fr := range f.frames {
			ch <- fr
		}
		if f.hold != nil {
			<-f.hold
		}
	}()
	return ch, nil
}

const origin = "https://lh.example.test"

var me = scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}

func withScope(s scope.Scope) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.Valid() {
				r = r.WithContext(scope.With(r.Context(), s))
			}
			next.ServeHTTP(w, r)
		})
	}
}

func newHTTP(uc UseCases, s scope.Scope, heartbeat time.Duration) http.Handler {
	mux := http.NewServeMux()
	Mount(mux, httpx.Chain{withScope(s), httpx.CSRF(origin)}, uc, discard, heartbeat)
	return mux
}

func post(path, body string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set(httpx.CSRFHeader, "1")
	r.Header.Set("Origin", origin)
	return r
}

type sseEvent struct {
	name string
	data string
}

// readSSE parses a text/event-stream body into events (comments are returned with name ":").
func readSSE(t *testing.T, body string) []sseEvent {
	t.Helper()
	var out []sseEvent
	var cur sseEvent
	sc := bufio.NewScanner(strings.NewReader(body))
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "":
			if cur.name != "" || cur.data != "" {
				out = append(out, cur)
			}
			cur = sseEvent{}
		case strings.HasPrefix(line, ": "):
			out = append(out, sseEvent{name: ":", data: strings.TrimPrefix(line, ": ")})
		case strings.HasPrefix(line, "event: "):
			cur.name = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			if cur.data != "" {
				cur.data += "\n"
			}
			cur.data += strings.TrimPrefix(line, "data: ")
		}
	}
	return out
}

func TestStreamFraming(t *testing.T) {
	sid := uuid.New()
	q := View{Message: Message{ID: uuid.New(), SessionID: sid, Seq: 1, Role: RoleUser, Content: "Сколько?", Status: StatusComplete}}
	ref := refs.Ref{Kind: "document", ID: uuid.New(), Title: "Rechnung", URL: "/documents?doc=1", Visibility: scope.Household}
	pid := uuid.New()
	answer := View{Message: Message{ID: uuid.New(), SessionID: sid, Seq: 2, Role: RoleAssistant,
		Content: "860 € [[document:" + ref.ID.String() + "]]\nвторая строка", Status: StatusComplete,
		ToolCalls: []ToolCall{{ID: "c1", Name: "search_records", Label: "Rechnung", OK: true}}},
		Refs: []refs.Ref{ref}, Proposals: []Proposal{{ProposalRef: ProposalRef{ID: pid, Summary: "Веб-поиск: «x»"},
			Kind: ActionWebSearch, Params: []byte(`{"query":"x"}`), Status: actions.StatusProposed}}}
	uc := &fakeUseCases{frames: []Frame{
		{Type: FrameUserMessage, View: &q},
		{Type: FrameToolCall, Tool: &ToolCall{ID: "c1", Name: "search_records", Label: "Rechnung"}},
		{Type: FrameToolResult, Tool: &ToolCall{ID: "c1", Name: "search_records", Label: "Rechnung", OK: true}},
		{Type: FrameDelta, Text: "860 €\nвторая строка"},
		{Type: FrameProposal, Proposal: &ProposalRef{ID: pid, Summary: "Веб-поиск: «x»"}},
		{Type: FrameDone, View: &answer},
	}}
	rec := httptest.NewRecorder()
	newHTTP(uc, me, time.Hour).ServeHTTP(rec, post("/api/agent/sessions/"+sid.String()+"/messages", `{"content":"Сколько?"}`))
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "text/event-stream" || uc.sent != "Сколько?" {
		t.Fatalf("status %d type %q sent %q: %s", rec.Code, rec.Header().Get("Content-Type"), uc.sent, rec.Body)
	}
	evs := readSSE(t, rec.Body.String())
	names := make([]string, len(evs))
	for i, e := range evs {
		names[i] = e.name
	}
	want := "user_message tool_call tool_result delta proposal done"
	if strings.Join(names, " ") != want {
		t.Fatalf("events %v", names)
	}
	var delta struct{ Text string }
	if err := json.Unmarshal([]byte(evs[3].data), &delta); err != nil || delta.Text != "860 €\nвторая строка" {
		t.Fatalf("delta %q: %v", evs[3].data, err)
	}
	var tool struct {
		ID, Name, Label string
		OK              bool `json:"ok"`
	}
	if err := json.Unmarshal([]byte(evs[2].data), &tool); err != nil || !tool.OK || tool.Label != "Rechnung" {
		t.Fatalf("tool %s", evs[2].data)
	}
	var prop struct{ ID, Summary, Status string }
	if err := json.Unmarshal([]byte(evs[4].data), &prop); err != nil || prop.ID != pid.String() || prop.Status != "proposed" {
		t.Fatalf("proposal %s", evs[4].data)
	}
	var done struct {
		Role      string
		Content   string
		Refs      []struct{ ID, Title, URL string }
		Proposals []struct {
			ID, Kind, Status string
			Params           map[string]any
		}
		ToolCalls []struct{ Name string } `json:"tool_calls"`
	}
	if err := json.Unmarshal([]byte(evs[5].data), &done); err != nil {
		t.Fatal(err)
	}
	if done.Role != "assistant" || !strings.Contains(done.Content, "вторая строка") || len(done.Refs) != 1 ||
		done.Refs[0].ID != ref.ID.String() || done.Proposals[0].Params["query"] != "x" || done.ToolCalls[0].Name != "search_records" {
		t.Fatalf("done %s", evs[5].data)
	}
}

func TestStreamHeartbeatAndErrors(t *testing.T) {
	sid := uuid.New().String()
	t.Run("heartbeat while a tool runs", func(t *testing.T) {
		hold := make(chan struct{})
		uc := &fakeUseCases{frames: []Frame{{Type: FrameDelta, Text: "a"}}, hold: hold}
		go func() { time.Sleep(60 * time.Millisecond); close(hold) }()
		rec := httptest.NewRecorder()
		newHTTP(uc, me, 10*time.Millisecond).ServeHTTP(rec, post("/api/agent/sessions/"+sid+"/messages", `{"content":"x"}`))
		if !strings.Contains(rec.Body.String(), ": ping\n\n") {
			t.Fatalf("no heartbeat: %q", rec.Body)
		}
	})
	tests := []struct {
		name   string
		scope  scope.Scope
		path   string
		body   string
		err    error
		status int
		code   string
	}{
		{"busy", me, "/api/agent/sessions/" + sid + "/messages", `{"content":"x"}`, ErrBusy, 409, "chat_busy"},
		{"no model", me, "/api/agent/sessions/" + sid + "/messages", `{"content":"x"}`, ErrUnavailable, 503, "llm_unavailable"},
		{"not found", me, "/api/agent/sessions/" + sid + "/messages", `{"content":"x"}`, ErrNotFound, 404, "not_found"},
		{"invalid", me, "/api/agent/sessions/" + sid + "/messages", `{"content":""}`, ErrInvalid, 400, "bad_request"},
		{"unknown field", me, "/api/agent/sessions/" + sid + "/messages", `{"text":"x"}`, nil, 400, "bad_request"},
		{"bad id", me, "/api/agent/sessions/nope/messages", `{"content":"x"}`, nil, 400, "bad_request"},
		{"unexpected", me, "/api/agent/sessions/" + sid + "/messages", `{"content":"x"}`, errors.New("db"), 500, "internal"},
		{"no scope", scope.Scope{}, "/api/agent/sessions/" + sid + "/messages", `{"content":"x"}`, nil, 401, "unauthenticated"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			newHTTP(&fakeUseCases{sendErr: tc.err}, tc.scope, time.Hour).ServeHTTP(rec, post(tc.path, tc.body))
			if rec.Code != tc.status || !strings.Contains(rec.Body.String(), `"code":"`+tc.code+`"`) {
				t.Fatalf("status %d body %s", rec.Code, rec.Body)
			}
		})
	}
	t.Run("csrf", func(t *testing.T) {
		r := post("/api/agent/sessions/"+sid+"/messages", `{"content":"x"}`)
		r.Header.Del(httpx.CSRFHeader)
		rec := httptest.NewRecorder()
		newHTTP(&fakeUseCases{}, me, time.Hour).ServeHTTP(rec, r)
		if rec.Code != 403 {
			t.Fatalf("status %d", rec.Code)
		}
	})
}

func TestSessionsHTTP(t *testing.T) {
	now := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	sess := Session{ID: uuid.New(), Title: "Ремонт и §35a", CreatedAt: now, LastMessageAt: &now}
	tests := []struct {
		name   string
		req    *http.Request
		err    error
		status int
		check  func(t *testing.T, uc *fakeUseCases, body string)
	}{
		{"info", httptest.NewRequest("GET", "/api/agent/info", nil), nil, 200, func(t *testing.T, _ *fakeUseCases, body string) {
			if !strings.Contains(body, `"model":"claude-sonnet-5-5"`) || !strings.Contains(body, `"web_search":true`) {
				t.Fatal(body)
			}
		}},
		{"list", httptest.NewRequest("GET", "/api/agent/sessions", nil), nil, 200, func(t *testing.T, _ *fakeUseCases, body string) {
			if !strings.Contains(body, `"title":"Ремонт и §35a"`) {
				t.Fatal(body)
			}
		}},
		{"create", post("/api/agent/sessions", `{"title":"Налоги"}`), nil, 201, func(t *testing.T, uc *fakeUseCases, _ string) {
			if uc.title != "Налоги" {
				t.Fatal(uc.title)
			}
		}},
		{"create without body", post("/api/agent/sessions", ``), nil, 201, nil},
		{"rename", func() *http.Request {
			r := post("/api/agent/sessions/"+sess.ID.String(), `{"title":"Новое"}`)
			r.Method = http.MethodPatch
			return r
		}(), nil, 200, func(t *testing.T, uc *fakeUseCases, _ string) {
			if uc.title != "Новое" {
				t.Fatal(uc.title)
			}
		}},
		{"delete", func() *http.Request {
			r := post("/api/agent/sessions/"+sess.ID.String(), ``)
			r.Method = http.MethodDelete
			return r
		}(), nil, 204, nil},
		{"delete busy", func() *http.Request {
			r := post("/api/agent/sessions/"+sess.ID.String(), ``)
			r.Method = http.MethodDelete
			return r
		}(), ErrBusy, 409, nil},
		{"messages", httptest.NewRequest("GET", "/api/agent/sessions/"+sess.ID.String()+"/messages", nil), nil, 200,
			func(t *testing.T, _ *fakeUseCases, body string) {
				if !strings.Contains(body, `"status":"stopped"`) || !strings.Contains(body, `"error_code":"stopped"`) ||
					!strings.Contains(body, `"status":"unknown"`) {
					t.Fatal(body)
				}
			}},
		{"messages not found", httptest.NewRequest("GET", "/api/agent/sessions/"+sess.ID.String()+"/messages", nil), ErrNotFound, 404, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			uc := &fakeUseCases{sess: sess, sessions: []Session{sess}, err: tc.err, views: []View{{
				Message:   Message{ID: uuid.New(), Seq: 2, Role: RoleAssistant, Content: "Hel", Status: StatusStopped, ErrorCode: CodeStopped},
				Proposals: []Proposal{{ProposalRef: ProposalRef{ID: uuid.New()}}},
			}}}
			rec := httptest.NewRecorder()
			newHTTP(uc, me, time.Hour).ServeHTTP(rec, tc.req)
			if rec.Code != tc.status {
				t.Fatalf("status %d: %s", rec.Code, rec.Body)
			}
			if tc.check != nil {
				tc.check(t, uc, rec.Body.String())
			}
		})
	}
}
