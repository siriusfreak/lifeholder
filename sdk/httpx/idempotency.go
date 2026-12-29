package httpx

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// IdempotencyHeader names the key a client sends with a POST it may retry (the phone's offline
// outbox, §9.59): a retry with the same key replays the first response instead of acting twice.
const IdempotencyHeader = "Idempotency-Key"

// IdempotentReplayHeader marks a replayed response.
const IdempotentReplayHeader = "Idempotent-Replayed"

// idempotencyTTL is how long a key is remembered; the outbox replays within hours, not days.
const idempotencyTTL = 24 * time.Hour

// staleClaim is when a claim without a response is given up: its request died with the process (a
// deploy, a crash) and never released it. Longer than any request can run (the server's read plus
// write timeouts), so a live first request is never taken over.
const staleClaim = 10 * time.Minute

// maxReplayBody bounds a stored response body (the table's CHECK); a larger 2xx is not replayable
// and its key is released (the endpoint's own deduplication still applies).
const maxReplayBody = 256 << 10

var rxIdempotencyKey = regexp.MustCompile(`^[A-Za-z0-9_.:-]{8,100}$`)

// IdemResponse is a stored response.
type IdemResponse struct {
	Status      int
	ContentType string
	Body        []byte
}

// IdemState is what Claim found for a key.
type IdemState int

// Claim outcomes.
const (
	// IdemClaimed: the key is new; the caller runs the request and then Completes or Releases it.
	IdemClaimed IdemState = iota
	// IdemDone: the stored response is to be replayed.
	IdemDone
	// IdemRunning: the first request with this key is still running.
	IdemRunning
	// IdemMismatch: the key was used for another endpoint.
	IdemMismatch
)

// IdempotencyStore remembers keys per caller (RLS: private to the owner).
type IdempotencyStore interface {
	Claim(ctx context.Context, s scope.Scope, key, fingerprint string) (IdemState, IdemResponse, error)
	Complete(ctx context.Context, s scope.Scope, key string, r IdemResponse) error
	Release(ctx context.Context, s scope.Scope, key string) error
}

// Idempotency replays POSTs carrying IdempotencyHeader on the given paths (exact match, e.g.
// "/api/cash/entries", "/api/documents"). It runs after authentication (the key is per caller) and
// is a no-op for requests without the header or on other paths, so clients that never send it see
// no change. A 5xx or a failed store write releases the key, so the retry runs again; a response
// that is not stored (too large) also releases it.
func Idempotency(store IdempotencyStore, paths ...string) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := r.Header.Get(IdempotencyHeader)
			if key == "" || r.Method != http.MethodPost || !slices.Contains(paths, r.URL.Path) || store == nil {
				next.ServeHTTP(w, r)
				return
			}
			sc, ok := scope.From(r.Context())
			if !ok {
				next.ServeHTTP(w, r)
				return
			}
			if !rxIdempotencyKey.MatchString(key) {
				WriteProblem(w, r, http.StatusBadRequest, "bad_idempotency_key", "Idempotency-Key: 8–100 of A-Z a-z 0-9 _ . : -")
				return
			}
			fp := r.Method + " " + r.URL.Path
			state, stored, err := store.Claim(r.Context(), sc, key, fp)
			if err != nil {
				WriteProblem(w, r, http.StatusServiceUnavailable, "idempotency_unavailable", "")
				return
			}
			switch state {
			case IdemDone:
				if stored.ContentType != "" {
					w.Header().Set("Content-Type", stored.ContentType)
				}
				w.Header().Set(IdempotentReplayHeader, "true")
				w.WriteHeader(stored.Status)
				_, _ = w.Write(stored.Body)
				return
			case IdemRunning:
				w.Header().Set("Retry-After", "2")
				WriteProblem(w, r, http.StatusConflict, "idempotency_in_progress", "the first request with this key is still running")
				return
			case IdemMismatch:
				WriteProblem(w, r, http.StatusUnprocessableEntity, "idempotency_key_reused", "the key was used for another request")
				return
			}
			rec := &recordingWriter{ResponseWriter: w, status: http.StatusOK}
			released := false
			release := func() {
				if !released {
					released = true
					// The request's context may be gone (client hung up): release on a fresh one.
					ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
					defer cancel()
					_ = store.Release(ctx, sc, key)
				}
			}
			defer func() {
				if p := recover(); p != nil {
					release()
					panic(p)
				}
			}()
			next.ServeHTTP(rec, r)
			// A 4xx after the client went away is most likely the handler failing to read the rest of
			// the body (a multipart upload cut between parts): nothing was stored and the client never
			// saw the answer, so the retry must run rather than replay the refusal. (A 2xx is kept even
			// then: the work is done, and the retry must not do it twice.)
			gone := r.Context().Err() != nil && rec.status >= 400 && rec.status < 500
			if rec.status >= 500 || rec.overflow || gone {
				release()
				return
			}
			ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
			defer cancel()
			if err := store.Complete(ctx, sc, key, IdemResponse{Status: rec.status,
				ContentType: rec.Header().Get("Content-Type"), Body: rec.buf.Bytes()}); err != nil {
				release()
			}
		})
	}
}

// recordingWriter passes the response through and keeps a copy of it (up to maxReplayBody).
type recordingWriter struct {
	http.ResponseWriter
	status   int
	wrote    bool
	buf      bytes.Buffer
	overflow bool
}

func (w *recordingWriter) WriteHeader(code int) {
	if !w.wrote {
		w.status, w.wrote = code, true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *recordingWriter) Write(p []byte) (int, error) {
	w.wrote = true
	if !w.overflow {
		if w.buf.Len()+len(p) > maxReplayBody {
			w.overflow = true
			w.buf.Reset()
		} else {
			w.buf.Write(p)
		}
	}
	return w.ResponseWriter.Write(p)
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (w *recordingWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// IdempotencyDB runs fn in the caller's scope (platform/db).
type IdempotencyDB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
}

// PGIdempotencyStore keeps the keys in http_idempotency_keys (private to the caller under RLS).
type PGIdempotencyStore struct {
	DB  IdempotencyDB
	Now func() time.Time
}

var _ IdempotencyStore = (*PGIdempotencyStore)(nil)

func (p *PGIdempotencyStore) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

// Claim implements IdempotencyStore. Expired keys of the caller, and claims whose request died
// without a response (staleClaim), are dropped first.
func (p *PGIdempotencyStore) Claim(ctx context.Context, s scope.Scope, key, fingerprint string) (IdemState, IdemResponse, error) {
	var state IdemState
	var resp IdemResponse
	now := p.now()
	err := p.DB.InScope(ctx, s, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM http_idempotency_keys WHERE owner_id = $1
			AND (created_at < $2 OR (status IS NULL AND created_at < $3))`,
			s.UserID, now.Add(-idempotencyTTL), now.Add(-staleClaim)); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `INSERT INTO http_idempotency_keys (owner_id, household_id, key, fingerprint, created_at)
			VALUES ($1, $2, $3, $4, $5) ON CONFLICT (owner_id, key) DO NOTHING`, s.UserID, s.HouseholdID, key,
			truncateFP(fingerprint), now)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 1 {
			state = IdemClaimed
			return nil
		}
		var fp string
		var status *int16
		if err := tx.QueryRow(ctx, `SELECT fingerprint, status, content_type, coalesce(body, ''::bytea)
			FROM http_idempotency_keys WHERE owner_id = $1 AND key = $2`, s.UserID, key).
			Scan(&fp, &status, &resp.ContentType, &resp.Body); err != nil {
			return err
		}
		switch {
		case fp != truncateFP(fingerprint):
			state = IdemMismatch
		case status == nil:
			state = IdemRunning
		default:
			state, resp.Status = IdemDone, int(*status)
		}
		return nil
	})
	return state, resp, err
}

// Complete implements IdempotencyStore.
func (p *PGIdempotencyStore) Complete(ctx context.Context, s scope.Scope, key string, r IdemResponse) error {
	if len(r.Body) > maxReplayBody {
		return errors.New("httpx: response too large to replay")
	}
	return p.DB.InScope(ctx, s, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE http_idempotency_keys SET status = $3, content_type = $4, body = $5
			WHERE owner_id = $1 AND key = $2`, s.UserID, key, r.Status, truncateFP(r.ContentType), r.Body)
		return err
	})
}

// Release implements IdempotencyStore.
func (p *PGIdempotencyStore) Release(ctx context.Context, s scope.Scope, key string) error {
	return p.DB.InScope(ctx, s, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM http_idempotency_keys WHERE owner_id = $1 AND key = $2 AND status IS NULL`,
			s.UserID, key)
		return err
	})
}

func truncateFP(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 200 {
		return s[:200]
	}
	return s
}
