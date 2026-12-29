package httpx_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/httpx"
)

func TestRequestAndResponseErrors(t *testing.T) {
	rec := httptest.NewRecorder()
	httpx.RequestError(rec, httptest.NewRequest("GET", "/api/x", nil), errors.New("bad param limit"))
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "bad param limit") || rec.Header().Get("Content-Type") != httpx.ProblemContentType {
		t.Errorf("request error: %d %s", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	httpx.RequestError(rec, httptest.NewRequest("POST", "/api/x", nil), &http.MaxBytesError{Limit: 1})
	if rec.Code != 413 {
		t.Errorf("max bytes: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	httpx.ResponseError(slog.New(slog.NewTextHandler(io.Discard, nil)))(rec, httptest.NewRequest("GET", "/api/x", nil), errors.New("secret detail"))
	if rec.Code != 500 || strings.Contains(rec.Body.String(), "secret") {
		t.Errorf("response error: %d %s", rec.Code, rec.Body)
	}
}

func TestGeneratedKeepsChainOrder(t *testing.T) {
	var order []string
	mw := func(name string) httpx.Middleware {
		return func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				order = append(order, name)
				next.ServeHTTP(w, r)
			})
		}
	}
	h := httpx.Chain{mw("auth"), mw("csrf")}.Generated()(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		order = append(order, "handler")
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
	if strings.Join(order, ",") != "auth,csrf,handler" {
		t.Fatalf("order = %v", order)
	}
}

func TestMaxBody(t *testing.T) {
	h := httpx.MaxBody(4)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.ReadAll(r.Body); err != nil {
			httpx.RequestError(w, r, err)
			return
		}
		w.WriteHeader(204)
	}))
	tests := []struct {
		name    string
		body    string
		chunked bool
		want    int
	}{
		{"small", "abc", false, 204},
		{"declared too large", "abcdef", false, 413},
		{"streamed too large", "abcdef", true, 413},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("POST", "/", strings.NewReader(tc.body))
			if tc.chunked {
				req.ContentLength = -1
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d", rec.Code, tc.want)
			}
		})
	}
}

func TestResponseErrorClientGone(t *testing.T) {
	gone := func() *http.Request {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		return httptest.NewRequest("GET", "/api/x", nil).WithContext(ctx)
	}
	expired := func() *http.Request {
		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		t.Cleanup(cancel)
		return httptest.NewRequest("GET", "/api/x", nil).WithContext(ctx)
	}
	live := func() *http.Request { return httptest.NewRequest("GET", "/api/x", nil) }
	tests := []struct {
		name   string
		req    *http.Request
		err    error
		status int
		level  string // the level of the single line logged
	}{
		{"client canceled", gone(), fmt.Errorf("list: %w", context.Canceled), httpx.StatusClientClosedRequest, "DEBUG"},
		{"request deadline", expired(), fmt.Errorf("query: %w", context.DeadlineExceeded), httpx.StatusClientClosedRequest, "DEBUG"},
		// The handler's own timeout: the request is still alive, so it is the server's failure.
		{"handler timeout", live(), fmt.Errorf("query: %w", context.DeadlineExceeded), 500, "ERROR"},
		{"canceled without disconnect", live(), context.Canceled, 500, "ERROR"},
		// The client left, but the handler failed for its own reason first.
		{"real error after disconnect", gone(), errors.New("db down"), 500, "ERROR"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
			rec := httptest.NewRecorder()
			httpx.ResponseError(logger)(rec, tt.req, tt.err)
			if rec.Code != tt.status {
				t.Errorf("status = %d, want %d", rec.Code, tt.status)
			}
			var line struct{ Level string }
			if err := json.Unmarshal(logs.Bytes(), &line); err != nil {
				t.Fatalf("log %q: %v", logs.String(), err)
			}
			if line.Level != tt.level || strings.Count(logs.String(), "\n") != 1 {
				t.Errorf("log = %s, want one %s line", logs.String(), tt.level)
			}
		})
	}
}
