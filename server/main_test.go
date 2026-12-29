package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/llm"
)

func TestRunFailsOnBadConfig(t *testing.T) {
	var buf bytes.Buffer
	code := run(context.Background(), func(string) string { return "" }, &buf)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	var rec map[string]any
	if err := json.Unmarshal(buf.Bytes(), &rec); err != nil {
		t.Fatalf("log line is not JSON: %v (%q)", err, buf.String())
	}
	if rec["level"] != "ERROR" || rec["msg"] != "startup failed" {
		t.Errorf("log = %v", rec)
	}
}

type fixedBudget struct{ err error }

func (b fixedBudget) Allow(context.Context) error { return b.err }

func TestBudgetGate(t *testing.T) {
	now := time.Date(2026, 11, 20, 22, 30, 0, 0, time.UTC)
	tests := []struct {
		name     string
		err      error
		wantOver bool
		wantWait time.Duration
		wantErr  bool
	}{
		{"under budget", nil, false, 0, false},
		{"over budget snoozes to midnight", llm.ErrBudgetExceeded, true, 90 * time.Minute, false},
		{"wrapped", errors.Join(errors.New("x"), llm.ErrBudgetExceeded), true, 90 * time.Minute, false},
		{"other error", errors.New("broken"), false, 0, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			over, wait, err := budgetGate{budget: fixedBudget{tc.err}, now: func() time.Time { return now }}.Exceeded(context.Background())
			if over != tc.wantOver || wait != tc.wantWait || (err != nil) != tc.wantErr {
				t.Fatalf("got %v %v %v", over, wait, err)
			}
		})
	}
}

// The API server speaks h2c (HTTP/2 with prior knowledge, no TLS) next to HTTP/1.1, which native
// gRPC needs (ARCH-V2 §2.8).
func TestServerSpeaksH2C(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := newServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, r.Proto)
	}), slog.New(slog.DiscardHandler))
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	var h2c http.Protocols
	h2c.SetUnencryptedHTTP2(true)
	for name, c := range map[string]*http.Client{
		"HTTP/2.0": {Transport: &http.Transport{Protocols: &h2c}},
		"HTTP/1.1": {Transport: &http.Transport{}},
	} {
		r, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+ln.Addr().String()+"/", nil)
		res, err := c.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if string(b) != name {
			t.Errorf("served %s for a %s client", b, name)
		}
	}
}
