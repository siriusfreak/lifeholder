package observability

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus/testutil"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestLoggerAddsContextIDs(t *testing.T) {
	var buf bytes.Buffer
	logger := NewLogger(&buf, slog.LevelInfo)

	tp := sdktrace.NewTracerProvider()
	ctx, span := tp.Tracer("t").Start(context.Background(), "op")
	defer span.End()
	s := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	ctx = scope.With(ctx, s)
	ctx = WithRequestID(ctx, "req-12345678")

	logger.InfoContext(ctx, "hello", "k", "v")
	var rec map[string]any
	if err := json.Unmarshal(buf.Bytes(), &rec); err != nil {
		t.Fatalf("not JSON: %v: %s", err, buf.String())
	}
	if rec["trace_id"] != span.SpanContext().TraceID().String() || rec["span_id"] == nil {
		t.Errorf("trace ids missing: %v", rec)
	}
	if rec["user_id"] != s.UserID.String() || rec["request_id"] != "req-12345678" || rec["k"] != "v" {
		t.Errorf("attrs missing: %v", rec)
	}

	buf.Reset()
	logger.With("a", 1).WithGroup("g").Debug("hidden")
	if buf.Len() != 0 {
		t.Errorf("debug logged at info level: %s", buf.String())
	}
}

func TestHTTPMiddleware(t *testing.T) {
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	reg := NewRegistry()
	m := NewHTTPMetrics(reg)
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/items/{id}", func(w http.ResponseWriter, r *http.Request) {
		if RequestID(r.Context()) == "" {
			t.Error("request id not in handler context")
		}
		w.WriteHeader(http.StatusTeapot)
		_, _ = w.Write([]byte("ok"))
	})
	h := HTTP(mux, logger, m, tp)

	tests := []struct {
		name      string
		target    string
		reqID     string
		wantRoute string
		wantCode  int
		keepID    bool
	}{
		{"matched with gateway id", "/api/items/42?email=a@b.test&code=secret", "gw-abcdef123", "GET /api/items/{id}", 418, true},
		{"unmatched gets fresh id", "/nope", "bad id with spaces", "unmatched", 404, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			logBuf.Reset()
			req := httptest.NewRequest(http.MethodGet, tc.target, nil)
			req.Header.Set(RequestIDHeader, tc.reqID)
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)
			if rr.Code != tc.wantCode {
				t.Fatalf("code = %d", rr.Code)
			}
			gotID := rr.Header().Get(RequestIDHeader)
			if (gotID == tc.reqID) != tc.keepID || gotID == "" {
				t.Errorf("request id = %q", gotID)
			}
			logLine := logBuf.String()
			if strings.Contains(logLine, "secret") || strings.Contains(logLine, "a@b.test") || strings.Contains(logLine, "?") {
				t.Errorf("access log leaks query: %s", logLine)
			}
			var rec map[string]any
			if err := json.Unmarshal(logBuf.Bytes(), &rec); err != nil {
				t.Fatal(err)
			}
			if rec["route"] != tc.wantRoute || int(rec["status"].(float64)) != tc.wantCode {
				t.Errorf("log = %v", rec)
			}
		})
	}
	if got := testutil.ToFloat64(m.Requests.WithLabelValues("GET", "GET /api/items/{id}", "4xx")); got != 1 {
		t.Errorf("requests metric = %v", got)
	}
	if got := testutil.ToFloat64(m.InFlight); got != 0 {
		t.Errorf("in flight = %v", got)
	}
	if len(exp.GetSpans()) != 2 {
		t.Errorf("spans = %d", len(exp.GetSpans()))
	}
}

func TestMetricsHandlerAndConstructors(t *testing.T) {
	reg := NewRegistry()
	NewJobMetrics(reg).LoopCuts.Inc()
	NewLLMMetrics(reg).Tokens.WithLabelValues("anthropic", "claude-haiku-5-5", "input").Add(10)
	NewIngestMetrics(reg).Items.WithLabelValues("gmail", "ok").Inc()
	NewDBMetrics(reg).ObserveSystemTx("jobs: fan-out")
	rr := httptest.NewRecorder()
	MetricsHandler(reg).ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rr.Body.String()
	for _, want := range []string{"lifeholder_events_loop_cut_total 1", "lifeholder_llm_tokens_total", "lifeholder_ingest_items_total", `lifeholder_db_system_tx_total{reason="jobs: fan-out"} 1`, "go_goroutines"} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics output misses %q", want)
		}
	}
}

func TestTracerProvider(t *testing.T) {
	tp, shutdown, err := NewTracerProvider(context.Background(), TracingConfig{ServiceName: "lifeholder"})
	if err != nil {
		t.Fatal(err)
	}
	_, span := tp.Tracer("x").Start(context.Background(), "op")
	if span.SpanContext().IsValid() {
		t.Error("noop provider produced a real span")
	}
	if err := shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}

	tp, shutdown, err = NewTracerProvider(context.Background(), TracingConfig{Endpoint: "http://127.0.0.1:1", ServiceName: "lifeholder", Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	_, span = tp.Tracer("x").Start(context.Background(), "op")
	if !span.SpanContext().IsValid() {
		t.Error("sdk provider produced no span")
	}
	span.End()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_ = shutdown(ctx) // export to a closed port fails; only the call path matters here
}

func TestHTTPCorrelatesSpanUserAndNestedRoute(t *testing.T) {
	var logBuf bytes.Buffer
	logger := NewLogger(&logBuf, slog.LevelInfo)
	m := NewHTTPMetrics(NewRegistry())
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	user := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}

	// The module API lives on a nested mux behind auth, mounted under a prefix pattern.
	inner := http.NewServeMux()
	inner.HandleFunc("GET /api/items/{id}", func(w http.ResponseWriter, r *http.Request) {})
	outer := http.NewServeMux()
	outer.Handle("/api/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		SetUser(r.Context(), user) // what auth does
		r = r.WithContext(scope.With(r.Context(), user))
		inner.ServeHTTP(w, r)
		SetRoute(r.Context(), r.Pattern)
	}))
	HTTP(outer, logger, m, tp).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/items/7", nil))

	spans := exp.GetSpans()
	if len(spans) != 1 {
		t.Fatalf("spans = %d", len(spans))
	}
	sp := spans[0]
	if sp.Name != "GET /api/items/{id}" {
		t.Errorf("span name = %q", sp.Name)
	}
	route := ""
	for _, a := range sp.Attributes {
		if a.Key == "http.route" {
			route = a.Value.AsString()
		}
	}
	if route != "/api/items/{id}" {
		t.Errorf("http.route = %q", route)
	}
	var rec map[string]any
	if err := json.Unmarshal(logBuf.Bytes(), &rec); err != nil {
		t.Fatalf("not JSON: %v: %s", err, logBuf.String())
	}
	if rec["trace_id"] != sp.SpanContext.TraceID().String() || rec["user_id"] != user.UserID.String() {
		t.Errorf("access log lacks correlation ids: %v", rec)
	}
	if rec["route"] != "GET /api/items/{id}" {
		t.Errorf("route = %v", rec["route"])
	}
	if got := testutil.ToFloat64(m.Requests.WithLabelValues("GET", "GET /api/items/{id}", "2xx")); got != 1 {
		t.Errorf("requests metric by nested route = %v", got)
	}
}

// A handler that takes a secret out of its path (the invite page, share links) keeps it out of the
// span as well as the access log: otelhttp records url.path before the handler runs.
func TestHTTPSpanKeepsTheRedactedPath(t *testing.T) {
	var logBuf bytes.Buffer
	logger := NewLogger(&logBuf, slog.LevelInfo)
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	mux := http.NewServeMux()
	mux.HandleFunc("GET /invite/{token}", func(w http.ResponseWriter, r *http.Request) {
		r.URL.Path = strings.Replace(r.URL.Path, r.PathValue("token"), "{token}", 1)
		r.URL.RawPath = ""
	})
	HTTP(mux, logger, NewHTTPMetrics(NewRegistry()), tp).
		ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/invite/s3cret-token", nil))

	spans := exp.GetSpans()
	if len(spans) != 1 {
		t.Fatalf("spans = %d", len(spans))
	}
	path := ""
	for _, a := range spans[0].Attributes {
		if strings.Contains(a.Value.Emit(), "s3cret") {
			t.Errorf("span attribute %s = %q carries the token", a.Key, a.Value.Emit())
		}
		if a.Key == "url.path" {
			path = a.Value.AsString()
		}
	}
	if path != "/invite/{token}" {
		t.Errorf("url.path = %q", path)
	}
	if strings.Contains(logBuf.String(), "s3cret") {
		t.Errorf("access log carries the token: %s", logBuf.String())
	}
}

func TestHTTPClientTracesWithoutPropagating(t *testing.T) {
	var gotTraceparent string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotTraceparent = r.Header.Get("Traceparent")
	}))
	defer srv.Close()
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	ctx, parent := tp.Tracer("t").Start(context.Background(), "job")
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/track?number=00340434161094000501", nil)
	resp, err := HTTPClient(tp, 5*time.Second).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	parent.End()
	if gotTraceparent != "" {
		t.Errorf("trace context sent to a third party: %q", gotTraceparent)
	}
	var client sdktrace.ReadOnlySpan
	for _, s := range exp.GetSpans().Snapshots() {
		if s.SpanKind().String() == "client" {
			client = s
		}
	}
	if client == nil || client.Parent().SpanID() != parent.SpanContext().SpanID() {
		t.Fatalf("no client span under the caller's span")
	}
	if strings.Contains(client.Name(), "0034043") {
		t.Errorf("span name carries the path: %q", client.Name())
	}
	for _, a := range client.Attributes() {
		if a.Key == "url.full" && a.Value.AsString() != srv.URL {
			t.Errorf("url.full = %q, want scheme and host only", a.Value.AsString())
		}
	}
}

func TestHTTPClientRedactsCredentialsInURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	for _, u := range []string{
		srv.URL + "/SendRequest?t=FLEXTOKEN123&q=42&v=3", // IBKR token in the query
		srv.URL + "/sessions/SESSION-SECRET-ID",          // Enable Banking session in the path
	} {
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodDelete, u, nil)
		resp, err := HTTPClient(tp, 5*time.Second).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
	}
	spans := exp.GetSpans()
	if len(spans) != 2 {
		t.Fatalf("spans = %d", len(spans))
	}
	for _, s := range spans {
		found := false
		for _, a := range s.Attributes {
			v := a.Value.Emit()
			if strings.Contains(v, "FLEXTOKEN123") || strings.Contains(v, "SESSION-SECRET") {
				t.Errorf("%s = %q leaks a credential", a.Key, v)
			}
			if a.Key == "url.full" {
				found = true
			}
		}
		if !found {
			t.Error("url.full not recorded at all")
		}
	}
}
