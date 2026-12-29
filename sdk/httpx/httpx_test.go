package httpx

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/apicommon"
)

func TestWriteProblem(t *testing.T) {
	rr := httptest.NewRecorder()
	WriteProblem(rr, httptest.NewRequest(http.MethodGet, "/api/x?secret=1", nil), http.StatusNotFound, "not_found", "no such document")
	if rr.Code != 404 || rr.Header().Get("Content-Type") != ProblemContentType {
		t.Fatalf("code=%d ct=%s", rr.Code, rr.Header().Get("Content-Type"))
	}
	var p apicommon.Problem
	if err := json.Unmarshal(rr.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	if p.Status != 404 || p.Type != "about:blank" || p.Title != "Not Found" || *p.Code != "not_found" || *p.Instance != "/api/x" {
		t.Fatalf("problem = %+v", p)
	}
}

func TestDecodeJSON(t *testing.T) {
	type in struct {
		Name string `json:"name"`
	}
	tests := []struct {
		name, ct, body string
		wantErr        bool
	}{
		{"ok", "application/json; charset=utf-8", `{"name":"x"}`, false},
		{"unknown field", "application/json", `{"name":"x","admin":true}`, true},
		{"trailing", "application/json", `{"name":"x"}{}`, true},
		{"wrong type", "text/plain", `{"name":"x"}`, true},
		{"too big", "application/json", `{"name":"` + strings.Repeat("a", MaxJSONBody) + `"}`, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body))
			r.Header.Set("Content-Type", tc.ct)
			var v in
			err := DecodeJSON(httptest.NewRecorder(), r, &v)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v", err)
			}
			if err != nil && !errors.Is(err, ErrBadRequest) {
				t.Fatalf("not ErrBadRequest: %v", err)
			}
		})
	}
}

func TestChain(t *testing.T) {
	var order []string
	mw := func(name string) Middleware {
		return func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				order = append(order, name)
				next.ServeHTTP(w, r)
			})
		}
	}
	base := Chain{mw("a"), mw("b")}
	ext := base.Append(mw("c"))
	ext.ThenFunc(func(http.ResponseWriter, *http.Request) { order = append(order, "h") }).
		ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	if strings.Join(order, "") != "abch" || len(base) != 2 {
		t.Fatalf("order = %v, base = %d", order, len(base))
	}
}

func TestCSRF(t *testing.T) {
	const origin = "https://lifeholder.example.test"
	h := Chain{CSRF(origin, "/api/documents/upload")}.Then(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	tests := []struct {
		name    string
		method  string
		path    string
		headers map[string]string
		body    string
		want    int
	}{
		{"get passes", "GET", "/api/x", nil, "", 204},
		{"json ok", "POST", "/api/x", map[string]string{CSRFHeader: "1", "Origin": origin, "Content-Type": "application/json"}, "{}", 204},
		{"sec-fetch-site fallback", "POST", "/api/x", map[string]string{CSRFHeader: "1", "Sec-Fetch-Site": "same-origin", "Content-Type": "application/json"}, "{}", 204},
		{"bodiless approve", "POST", "/api/actions/1/approve", map[string]string{CSRFHeader: "1", "Origin": origin}, "", 204},
		{"missing header", "POST", "/api/x", map[string]string{"Origin": origin, "Content-Type": "application/json"}, "{}", 403},
		{"header not 1", "DELETE", "/api/x", map[string]string{CSRFHeader: "true", "Origin": origin}, "", 403},
		{"sibling app origin", "POST", "/api/x", map[string]string{CSRFHeader: "1", "Origin": "https://other.example.test", "Content-Type": "application/json"}, "{}", 403},
		{"no origin, cross-site fetch", "PUT", "/api/x", map[string]string{CSRFHeader: "1", "Sec-Fetch-Site": "same-site", "Content-Type": "application/json"}, "{}", 403},
		{"no origin info", "PATCH", "/api/x", map[string]string{CSRFHeader: "1", "Content-Type": "application/json"}, "{}", 403},
		{"form post", "POST", "/api/x", map[string]string{CSRFHeader: "1", "Origin": origin, "Content-Type": "application/x-www-form-urlencoded"}, "a=1", 415},
		{"text plain", "POST", "/api/x", map[string]string{CSRFHeader: "1", "Origin": origin, "Content-Type": "text/plain"}, "x", 415},
		{"multipart elsewhere", "POST", "/api/x", map[string]string{CSRFHeader: "1", "Origin": origin, "Content-Type": "multipart/form-data; boundary=x"}, "--x--", 415},
		{"multipart upload", "POST", "/api/documents/upload", map[string]string{CSRFHeader: "1", "Origin": origin, "Content-Type": "multipart/form-data; boundary=x"}, "--x--", 204},
		{"body without type", "POST", "/api/x", map[string]string{CSRFHeader: "1", "Origin": origin}, "x", 415},
		{"rpc json", "POST", "/lifeholder.tasks.v1.TasksService/ListTasks", map[string]string{CSRFHeader: "1", "Origin": origin, "Content-Type": "application/json"}, "{}", 204},
		{"rpc binary", "POST", "/lifeholder.tasks.v1.TasksService/ListTasks", map[string]string{CSRFHeader: "1", "Origin": origin, "Content-Type": "application/proto"}, "x", 204},
		{"rpc stream", "POST", "/lifeholder.agent.v1.ChatService/Chat", map[string]string{CSRFHeader: "1", "Origin": origin, "Content-Type": "application/connect+json"}, "x", 204},
		{"rpc grpc-web", "POST", "/lifeholder.tasks.v1.TasksService/ListTasks", map[string]string{CSRFHeader: "1", "Origin": origin, "Content-Type": "application/grpc-web+proto"}, "x", 204},
		{"rpc types outside rpc paths", "POST", "/api/x", map[string]string{CSRFHeader: "1", "Origin": origin, "Content-Type": "application/connect+json"}, "x", 415},
		{"rpc without header", "POST", "/lifeholder.tasks.v1.TasksService/ListTasks", map[string]string{"Origin": origin, "Content-Type": "application/proto"}, "x", 403},
		{"rpc cross-origin", "POST", "/lifeholder.tasks.v1.TasksService/ListTasks", map[string]string{CSRFHeader: "1", "Origin": "https://other.example.test", "Content-Type": "application/proto"}, "x", 403},
		{"rpc form post", "POST", "/lifeholder.tasks.v1.TasksService/ListTasks", map[string]string{CSRFHeader: "1", "Origin": origin, "Content-Type": "text/plain"}, "x", 415},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			if tc.body == "" {
				r.ContentLength = 0
			}
			for k, v := range tc.headers {
				r.Header.Set(k, v)
			}
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, r)
			if rr.Code != tc.want {
				t.Fatalf("code = %d, want %d (%s)", rr.Code, tc.want, rr.Body.String())
			}
		})
	}
}

func TestSSE(t *testing.T) {
	rr := httptest.NewRecorder()
	s, err := NewSSE(rr)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Send(Event{ID: "0193", Event: "notice", Data: map[string]string{"kind": "document.created"}, Retry: 3 * time.Second}); err != nil {
		t.Fatal(err)
	}
	if err := s.Send(Event{Data: "line1\nline2"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Send(Event{ID: "bad\nid"}); err == nil {
		t.Fatal("newline in id accepted")
	}
	want := "id: 0193\nevent: notice\nretry: 3000\ndata: {\"kind\":\"document.created\"}\n\ndata: line1\ndata: line2\n\n"
	if rr.Body.String() != want || rr.Header().Get("Content-Type") != "text/event-stream" || !rr.Flushed {
		t.Fatalf("body = %q", rr.Body.String())
	}
}

func TestSSEStreamHeartbeatAndClose(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s, err := NewSSE(w)
		if err != nil {
			t.Error(err)
			return
		}
		ch := make(chan Event, 1)
		ch <- Event{ID: LastEventID(r), Data: "hi"}
		go func() { time.Sleep(120 * time.Millisecond); close(ch) }()
		_ = s.Stream(r.Context(), 30*time.Millisecond, ch)
	}))
	defer srv.Close()
	req, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	req.Header.Set("Last-Event-ID", "42")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var lines []string
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	all := strings.Join(lines, "\n")
	if !strings.Contains(all, "id: 42\ndata: hi") || !strings.Contains(all, ": ping") {
		t.Fatalf("stream = %q", all)
	}
	r := httptest.NewRequest(http.MethodGet, "/?lastEventId=7", nil)
	if LastEventID(r) != "7" {
		t.Fatal("query fallback")
	}
}

func TestSPA(t *testing.T) {
	dist := fstest.MapFS{
		"index.html":          {Data: []byte("<html>app</html>")},
		"assets/index-abc.js": {Data: []byte("console.log(1)")},
		"favicon.svg":         {Data: []byte("<svg/>")},
	}
	h := SPA(dist)
	tests := []struct {
		name, method, path string
		code               int
		cache, body        string
	}{
		{"root", "GET", "/", 200, "no-cache", "<html>app</html>"},
		{"client route", "GET", "/money/transactions", 200, "no-cache", "<html>app</html>"},
		{"hashed asset", "GET", "/assets/index-abc.js", 200, "public, max-age=31536000, immutable", "console.log(1)"},
		{"missing asset", "GET", "/assets/index-old.js", 404, "", ""},
		{"plain file", "GET", "/favicon.svg", 200, "no-cache", "<svg/>"},
		{"api 404", "GET", "/api/nope", 404, "no-store", "not_found"},
		{"traversal", "GET", "/../index.html", 200, "no-cache", "<html>app</html>"},
		{"post", "POST", "/", 405, "no-store", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, httptest.NewRequest(tc.method, tc.path, nil))
			if rr.Code != tc.code || rr.Header().Get("Cache-Control") != tc.cache || !strings.Contains(rr.Body.String(), tc.body) {
				t.Fatalf("code=%d cache=%q body=%q", rr.Code, rr.Header().Get("Cache-Control"), rr.Body.String())
			}
		})
	}
	rr := httptest.NewRecorder()
	SPA(fstest.MapFS{}).ServeHTTP(rr, httptest.NewRequest("GET", "/", nil))
	if rr.Code != 404 || !strings.Contains(rr.Body.String(), "ui_not_built") {
		t.Fatalf("no index: %d %s", rr.Code, rr.Body.String())
	}
}

func TestHealth(t *testing.T) {
	h := NewHealth("migrations")
	get := func(handler http.Handler) (int, string) {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, httptest.NewRequest("GET", "/", nil))
		return rr.Code, rr.Body.String()
	}
	if code, _ := get(h.Healthz()); code != 200 {
		t.Fatal("healthz")
	}
	if code, body := get(h.Readyz()); code != 503 || !strings.Contains(body, "migrations") {
		t.Fatalf("readyz before migrations: %d %s", code, body)
	}
	h.Set("migrations", true)
	h.Set("shutdown", true)
	if code, _ := get(h.Readyz()); code != 200 || !h.Ready() {
		t.Fatal("readyz after migrations")
	}
	h.Set("shutdown", false) // SIGTERM
	if code, body := get(h.Readyz()); code != 503 || !strings.Contains(body, "shutdown") {
		t.Fatalf("readyz during shutdown: %d %s", code, body)
	}
}

func TestDevAuthCompiledOut(t *testing.T) {
	if DevAuthCompiled {
		t.Skip("dev build")
	}
	if _, err := DevAuth("a@example.test", "127.0.0.1:8080", nil, func(string) string { return "" }, nil); err == nil {
		t.Fatal("dev auth available in a production build")
	}
	_ = context.Background()
}
