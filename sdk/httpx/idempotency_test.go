package httpx_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// countingHandler books one entry per call and answers 201 with its number.
type countingHandler struct {
	n      atomic.Int32
	status int
}

func (h *countingHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body)
	n := h.n.Add(1)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(h.status)
	_, _ = w.Write([]byte(`{"n":` + string(rune('0'+n)) + `}`))
}

func send(t *testing.T, h http.Handler, s *scope.Scope, path, key string) *httptest.ResponseRecorder {
	t.Helper()
	ctx := context.Background()
	if s != nil {
		ctx = scope.With(ctx, *s)
	}
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, path, strings.NewReader(`{"amount":"4.20"}`))
	if key != "" {
		req.Header.Set(httpx.IdempotencyHeader, key)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// Against the real table under RLS: a retry with the same key replays the first response (3 offline
// entries sent twice each book 3 times), another member's same key is theirs, a 5xx releases the key,
// and keys expire after a day.
func TestIdempotencyStore(t *testing.T) {
	d := dbtest.New(t)
	h := d.SeedHousehold(t)
	now := time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)
	store := &httpx.PGIdempotencyStore{DB: d, Now: func() time.Time { return now }}
	inner := &countingHandler{status: http.StatusCreated}
	mw := httpx.Idempotency(store, "/api/cash/entries", "/api/documents")(inner)

	for range 2 {
		for _, k := range []string{"entry-0001", "entry-0002", "entry-0003"} {
			rec := send(t, mw, &h.A, "/api/cash/entries", k)
			if rec.Code != http.StatusCreated {
				t.Fatalf("%s: %d %s", k, rec.Code, rec.Body)
			}
		}
	}
	if got := inner.n.Load(); got != 3 {
		t.Fatalf("3 entries sent twice booked %d times", got)
	}
	rec := send(t, mw, &h.A, "/api/cash/entries", "entry-0001")
	if rec.Header().Get(httpx.IdempotentReplayHeader) != "true" || rec.Body.String() != `{"n":1}` ||
		rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("replay: %v %q", rec.Header(), rec.Body)
	}
	// B's key of the same name is B's own.
	if rec := send(t, mw, &h.B, "/api/cash/entries", "entry-0001"); rec.Header().Get(httpx.IdempotentReplayHeader) != "" {
		t.Fatal("B got A's stored response")
	}
	// The key on another endpoint is refused.
	if rec := send(t, mw, &h.A, "/api/documents", "entry-0001"); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("reused key: %d", rec.Code)
	}
	// Without a key, on other paths and other methods nothing changes.
	before := inner.n.Load()
	send(t, mw, &h.A, "/api/cash/entries", "")
	send(t, mw, &h.A, "/api/cash/wallets", "entry-0001")
	if inner.n.Load() != before+2 {
		t.Fatal("pass-through")
	}
	if rec := send(t, mw, &h.A, "/api/cash/entries", "bad key!"); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad key: %d", rec.Code)
	}
	// A 5xx releases the key: the retry runs again.
	failing := &countingHandler{status: http.StatusBadGateway}
	fmw := httpx.Idempotency(store, "/api/documents")(failing)
	send(t, fmw, &h.A, "/api/documents", "upload-0001")
	send(t, fmw, &h.A, "/api/documents", "upload-0001")
	if failing.n.Load() != 2 {
		t.Fatalf("5xx retried %d times", failing.n.Load())
	}
	// A day later the key is forgotten.
	now = now.Add(25 * time.Hour)
	before = inner.n.Load()
	send(t, mw, &h.A, "/api/cash/entries", "entry-0002")
	if inner.n.Load() != before+1 {
		t.Fatal("expired key still replayed")
	}
	// A request still running answers 409 to the retry.
	var running atomic.Bool
	release := make(chan struct{})
	slow := httpx.Idempotency(store, "/api/documents")(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		running.Store(true)
		<-release
		w.WriteHeader(http.StatusCreated)
	}))
	done := make(chan struct{})
	go func() { send(t, slow, &h.A, "/api/documents", "upload-slow-1"); close(done) }()
	for !running.Load() {
		time.Sleep(5 * time.Millisecond)
	}
	if rec := send(t, slow, &h.A, "/api/documents", "upload-slow-1"); rec.Code != http.StatusConflict {
		t.Fatalf("concurrent retry: %d", rec.Code)
	}
	close(release)
	<-done

	// A claim whose request died without an answer (the server restarted mid-upload) answers 409
	// for a while, then is given up so the outbox's retry runs.
	if st, _, err := store.Claim(context.Background(), h.A, "upload-dead-1", "POST /api/documents"); err != nil ||
		st != httpx.IdemClaimed {
		t.Fatalf("claim: %v %v", st, err)
	}
	now = now.Add(5 * time.Minute)
	if rec := send(t, mw, &h.A, "/api/documents", "upload-dead-1"); rec.Code != http.StatusConflict {
		t.Fatalf("young claim: %d", rec.Code)
	}
	now = now.Add(6 * time.Minute)
	before = inner.n.Load()
	if rec := send(t, mw, &h.A, "/api/documents", "upload-dead-1"); rec.Code != http.StatusCreated || inner.n.Load() != before+1 {
		t.Fatalf("stale claim not given up: %d", rec.Code)
	}
	if rec := send(t, mw, &h.A, "/api/documents", "upload-dead-1"); rec.Header().Get(httpx.IdempotentReplayHeader) != "true" {
		t.Fatal("the retry's answer is not replayed")
	}
}

// A refusal written after the client hung up (the body cut between multipart parts) is not stored:
// the retry runs again instead of replaying a 400 for good.
func TestIdempotencyClientGoneRefusal(t *testing.T) {
	d := dbtest.New(t)
	h := d.SeedHousehold(t)
	store := &httpx.PGIdempotencyStore{DB: d}
	var calls atomic.Int32
	mw := httpx.Idempotency(store, "/api/documents")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			if cancel, ok := r.Context().Value(cancelKey{}).(context.CancelFunc); ok {
				cancel() // the client hangs up mid-body
			}
			http.Error(w, "bad multipart", http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusCreated)
	}))
	ctx, cancel := context.WithCancel(scope.With(context.Background(), h.A))
	ctx = context.WithValue(ctx, cancelKey{}, cancel)
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/documents", strings.NewReader("--x"))
	req.Header.Set(httpx.IdempotencyHeader, "upload-cut-1")
	mw.ServeHTTP(httptest.NewRecorder(), req)
	if rec := send(t, mw, &h.A, "/api/documents", "upload-cut-1"); rec.Code != http.StatusCreated || calls.Load() != 2 {
		t.Fatalf("retry after a cut body: %d, %d calls", rec.Code, calls.Load())
	}
	// An ordinary refusal (client still there) is replayed.
	send(t, httpx.Idempotency(store, "/api/documents")(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "bad", http.StatusBadRequest)
	})), &h.A, "/api/documents", "upload-bad-1")
	if rec := send(t, mw, &h.A, "/api/documents", "upload-bad-1"); rec.Code != http.StatusBadRequest ||
		rec.Header().Get(httpx.IdempotentReplayHeader) != "true" {
		t.Fatalf("ordinary refusal: %d", rec.Code)
	}
}

type cancelKey struct{}

// Without a scope (an unauthenticated request never gets here, but the middleware must not store
// anything without an owner) the request passes through.
func TestIdempotencyWithoutScope(t *testing.T) {
	inner := &countingHandler{status: http.StatusCreated}
	mw := httpx.Idempotency(failingStore{}, "/api/cash/entries")(inner)
	send(t, mw, nil, "/api/cash/entries", "entry-0001")
	if inner.n.Load() != 1 {
		t.Fatal("no pass-through without scope")
	}
	s := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	if rec := send(t, mw, &s, "/api/cash/entries", "entry-0001"); rec.Code != http.StatusServiceUnavailable || inner.n.Load() != 1 {
		t.Fatalf("store down: %d", rec.Code)
	}
}

type failingStore struct{}

func (failingStore) Claim(context.Context, scope.Scope, string, string) (httpx.IdemState, httpx.IdemResponse, error) {
	return 0, httpx.IdemResponse{}, io.ErrUnexpectedEOF
}
func (failingStore) Complete(context.Context, scope.Scope, string, httpx.IdemResponse) error {
	return nil
}
func (failingStore) Release(context.Context, scope.Scope, string) error { return nil }
