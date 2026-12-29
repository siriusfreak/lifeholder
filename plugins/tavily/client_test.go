package tavily

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/time/rate"
)

type fakeTavily struct {
	mu     sync.Mutex
	fail   []int
	paths  []string
	bodies []map[string]any
	srv    *httptest.Server
}

func newFake(t *testing.T, fail ...int) *fakeTavily {
	f := &fakeTavily{fail: fail}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tvly-key" {
			t.Errorf("auth %q", r.Header.Get("Authorization"))
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if _, ok := body["api_key"]; ok {
			t.Error("the key must not be in the body")
		}
		f.mu.Lock()
		f.paths = append(f.paths, r.URL.Path)
		f.bodies = append(f.bodies, body)
		var code int
		if len(f.fail) > 0 {
			code, f.fail = f.fail[0], f.fail[1:]
		}
		f.mu.Unlock()
		if code != 0 {
			http.Error(w, "query was: "+body["query"].(string), code)
			return
		}
		switch r.URL.Path {
		case "/search":
			_, _ = w.Write([]byte(`{"results":[{"title":"Elterngeld","url":"https://example.de/eg","content":"…","score":0.9}]}`))
		case "/extract":
			_, _ = w.Write([]byte(`{"results":[{"url":"https://a.de","raw_content":"# A"}],"failed_results":[{"url":"https://b.de","error":"timeout"}]}`))
		default:
			t.Errorf("path %s", r.URL.Path)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func client(f *fakeTavily, opts ...Option) *Client {
	return New("tvly-key", append([]Option{WithBaseURL(f.srv.URL), WithRetry(3, time.Millisecond),
		WithLimiter(rate.NewLimiter(rate.Inf, 1))}, opts...)...)
}

func TestSearch(t *testing.T) {
	f := newFake(t)
	res, err := client(f).Search(context.Background(), SearchRequest{Query: "Elterngeld Antrag Berlin"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0].URL != "https://example.de/eg" {
		t.Fatalf("results %+v", res)
	}
	b := f.bodies[0]
	if b["query"] != "Elterngeld Antrag Berlin" || b["search_depth"] != "basic" || b["max_results"] != float64(5) {
		t.Fatalf("body %v", b)
	}
	if _, err := client(f).Search(context.Background(), SearchRequest{}); err == nil {
		t.Fatal("empty query")
	}
}

func TestExtract(t *testing.T) {
	f := newFake(t)
	res, err := client(f).Extract(context.Background(), []string{"https://a.de", "https://b.de"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Results) != 1 || res.Results[0].RawContent != "# A" || len(res.Failed) != 1 || res.Failed[0] != "https://b.de" {
		t.Fatalf("response %+v", res)
	}
	if f.bodies[0]["format"] != "markdown" {
		t.Fatalf("body %v", f.bodies[0])
	}
	if _, err := client(f).Extract(context.Background(), nil); err == nil {
		t.Fatal("no urls")
	}
}

func TestRetries(t *testing.T) {
	for _, tc := range []struct {
		name     string
		fail     []int
		wantCode int
		requests int
	}{
		{"rate limited then ok", []int{429}, 0, 2},
		{"5xx exhausts", []int{502, 502, 502}, 502, 3},
		{"401 not retried", []int{401}, 401, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t, tc.fail...)
			_, err := client(f).Search(context.Background(), SearchRequest{Query: "private query"})
			if tc.wantCode == 0 {
				if err != nil {
					t.Fatal(err)
				}
			} else {
				var se *StatusError
				if !errors.As(err, &se) || se.StatusCode != tc.wantCode {
					t.Fatalf("error %v", err)
				}
				if strings.Contains(err.Error(), "private") {
					t.Fatal("the error must not echo the query")
				}
			}
			if len(f.paths) != tc.requests {
				t.Fatalf("%d requests, want %d", len(f.paths), tc.requests)
			}
		})
	}
}

func TestGuard(t *testing.T) {
	f := newFake(t)
	var seen []Op
	guard := GuardFunc(func(_ context.Context, op Op) error {
		seen = append(seen, op)
		if op.Kind == "extract" {
			return &ConfirmationRequiredError{Op: op}
		}
		return nil
	})
	c := client(f, WithGuard(guard))
	if _, err := c.Search(context.Background(), SearchRequest{Query: "ok"}); err != nil {
		t.Fatal(err)
	}
	_, err := c.Extract(context.Background(), []string{"https://evil.example/?iban=DE89"})
	var cre *ConfirmationRequiredError
	if !errors.As(err, &cre) || cre.Op.URLs[0] != "https://evil.example/?iban=DE89" {
		t.Fatalf("error %v", err)
	}
	if len(f.paths) != 1 {
		t.Fatalf("a call the guard stopped must not reach Tavily: %v", f.paths)
	}
	if len(seen) != 2 || seen[0].Query != "ok" {
		t.Fatalf("guard saw %+v", seen)
	}
}

func TestRateLimit(t *testing.T) {
	f := newFake(t)
	c := client(f, WithLimiter(rate.NewLimiter(rate.Every(50*time.Millisecond), 1)))
	start := time.Now()
	for range 3 {
		if _, err := c.Search(context.Background(), SearchRequest{Query: "q"}); err != nil {
			t.Fatal(err)
		}
	}
	if d := time.Since(start); d < 90*time.Millisecond {
		t.Fatalf("3 calls at 20/s took %v", d)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Search(ctx, SearchRequest{Query: "q"}); err == nil {
		t.Fatal("cancelled context")
	}
}
