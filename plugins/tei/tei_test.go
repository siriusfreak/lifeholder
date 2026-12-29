package tei

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/embed"
)

// fakeTEI serves /embed: vectors of dim whose first element is the input's length, so order can
// be checked. fail lists status codes to answer with before succeeding.
type fakeTEI struct {
	mu      sync.Mutex
	dim     int
	fail    []int
	batches [][]string
	srv     *httptest.Server
}

func newFakeTEI(t *testing.T, dim int, fail ...int) *fakeTEI {
	f := &fakeTEI{dim: dim, fail: fail}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/embed" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		var req struct {
			Inputs    []string `json:"inputs"`
			Truncate  bool     `json:"truncate"`
			Normalize bool     `json:"normalize"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !req.Truncate || !req.Normalize {
			t.Errorf("request %+v err %v", req, err)
		}
		f.mu.Lock()
		f.batches = append(f.batches, req.Inputs)
		var code int
		if len(f.fail) > 0 {
			code, f.fail = f.fail[0], f.fail[1:]
		}
		f.mu.Unlock()
		if code != 0 {
			http.Error(w, "input echoed: "+strings.Join(req.Inputs, ","), code)
			return
		}
		out := make([][]float32, len(req.Inputs))
		for i, s := range req.Inputs {
			out[i] = make([]float32, f.dim)
			out[i][0] = float32(len(s))
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func TestTEIBatchingAndOrder(t *testing.T) {
	f := newFakeTEI(t, 4)
	c := NewTEI(f.srv.URL, "BAAI/bge-m3", 4, WithBatchLimits(3, 100), WithRetry(1, 0))
	texts := []string{"a", "bb", "ccc", "dddd", strings.Repeat("x", 600), "e"}
	vs, err := c.EmbedDocuments(context.Background(), texts)
	if err != nil {
		t.Fatal(err)
	}
	for i, v := range vs {
		if int(v[0]) != len(texts[i]) {
			t.Fatalf("vector %d belongs to another input", i)
		}
	}
	// 3 by count, then the 600-byte text (~201 tokens) alone, then the rest.
	got := fmt.Sprint(lens(f.batches))
	if got != "[3 1 1 1]" {
		t.Fatalf("batches %s", got)
	}
	if c.Model() != "BAAI/bge-m3" || c.Dim() != 4 {
		t.Fatal("model/dim")
	}
	q, err := c.EmbedQuery(context.Background(), "hello")
	if err != nil || len(q) != 4 || q[0] != 5 {
		t.Fatalf("query %v %v", q, err)
	}
}

func lens(bs [][]string) []int {
	out := make([]int, len(bs))
	for i, b := range bs {
		out[i] = len(b)
	}
	return out
}

func TestTEIRetries(t *testing.T) {
	for _, tc := range []struct {
		name     string
		fail     []int
		wantErr  bool
		wantCode int
		requests int
	}{
		{"overloaded then ok", []int{429, 503}, false, 0, 3},
		{"exhausted", []int{500, 500, 500}, true, 500, 3},
		{"validation error not retried", []int{422}, true, 422, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeTEI(t, 2, tc.fail...)
			c := NewTEI(f.srv.URL, "m", 2, WithRetry(3, time.Millisecond))
			_, err := c.EmbedDocuments(context.Background(), []string{"private text"})
			if (err != nil) != tc.wantErr {
				t.Fatalf("error %v", err)
			}
			if err != nil {
				var se *embed.StatusError
				if !errors.As(err, &se) || se.StatusCode != tc.wantCode {
					t.Fatalf("error %v", err)
				}
				if strings.Contains(err.Error(), "private") {
					t.Fatal("the error must not carry input text")
				}
			}
			if len(f.batches) != tc.requests {
				t.Fatalf("%d requests, want %d", len(f.batches), tc.requests)
			}
		})
	}
}

func TestTEIDimensionMismatch(t *testing.T) {
	f := newFakeTEI(t, 3)
	_, err := NewTEI(f.srv.URL, "m", 1024).EmbedDocuments(context.Background(), []string{"x"})
	if err == nil || !strings.Contains(err.Error(), "3 dimensions") {
		t.Fatalf("error %v", err)
	}
}

func TestTEICancelled(t *testing.T) {
	f := newFakeTEI(t, 2, 503, 503, 503)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := NewTEI(f.srv.URL, "m", 2, WithRetry(3, time.Hour)).EmbedDocuments(ctx, []string{"x"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("error %v", err)
	}
}

func TestTEITransportErrorRetried(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := srv.URL
	srv.Close() // connection refused from now on
	_, err := NewTEI(url, "m", 2, WithRetry(2, time.Millisecond)).EmbedDocuments(context.Background(), []string{"x"})
	if err == nil || !strings.Contains(err.Error(), "2 attempts") {
		t.Fatalf("error %v", err)
	}
}
