package notify

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/siriusfreak/lifeholder/sdk/observability"
)

// The feed token must not reach any observability layer: not the access log, and not the
// server span's url.path, which otelhttp records when the span starts (before the handler).
func TestRedactFeedPathKeepsTokenOutOfTracesAndLogs(t *testing.T) {
	const secret = "SECRETTOKENxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx"
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))

	var seen string
	mux := http.NewServeMux()
	mux.Handle("GET /ics/{file}", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen, _ = r.Context().Value(feedFileKey{}).(string)
		// The real handler 404s here for a wrong suffix without touching the service.
		ICSHandler(&Service{}, logger).ServeHTTP(w, r)
	}))
	mux.HandleFunc("GET /other/{id}", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	h := RedactFeedPath(observability.HTTP(mux, logger, observability.NewHTTPMetrics(observability.NewRegistry()), tp))

	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ics/"+secret+".txt?x="+secret, nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("status %d", w.Code)
	}
	if seen != secret+".txt" {
		t.Fatalf("handler got file %q", seen)
	}
	if strings.Contains(logBuf.String(), "SECRETTOKEN") {
		t.Errorf("token in log: %s", logBuf.String())
	}
	spans := exp.GetSpans()
	if len(spans) == 0 {
		t.Fatal("no span")
	}
	for _, s := range spans {
		if strings.Contains(s.Name, "SECRETTOKEN") {
			t.Errorf("token in span name %q", s.Name)
		}
		for _, a := range s.Attributes {
			if strings.Contains(a.Value.Emit(), "SECRETTOKEN") {
				t.Errorf("token in span attribute %s=%s", a.Key, a.Value.Emit())
			}
		}
	}

	// Other paths pass through untouched.
	w = httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/other/42", nil))
	if w.Code != http.StatusNoContent || !strings.Contains(logBuf.String(), `"path":"/other/42"`) {
		t.Errorf("passthrough: %d %s", w.Code, logBuf.String())
	}
}
