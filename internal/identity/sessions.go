package identity

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
)

// Sessions keeps the sign-in sessions of the app's own login (AUTH_MODE=login) in auth_sessions:
// httpx.SessionStore. The middleware asks before a scope exists, so every query runs as the
// system role. A lookup is cached for cacheTTL (the system pool is tiny and every request of a
// signed-in browser asks); a sign-out drops the entry at once in this process, other replicas
// keep serving the ended session for at most cacheTTL.
type Sessions struct {
	db       DB
	clock    clock.Clock
	cacheTTL time.Duration

	mu    sync.Mutex
	cache map[string]cachedSession
	// ended bars the sessions this process deleted from the cache for cacheTTL: a lookup that read
	// the row just before the delete committed (the SSE stream or a poll running next to the
	// sign-out) must not put the ended session back.
	ended map[string]time.Time
}

type cachedSession struct {
	s       httpx.Session
	expires time.Time
}

// touchEvery is how stale last_seen_at may get before a request writes it.
const touchEvery = 5 * time.Minute

var _ httpx.SessionStore = (*Sessions)(nil)

// NewSessions builds the store; cacheTTL 0 asks the database on every request.
func NewSessions(db DB, c clock.Clock, cacheTTL time.Duration) *Sessions {
	return &Sessions{db: db, clock: c, cacheTTL: cacheTTL, cache: map[string]cachedSession{}, ended: map[string]time.Time{}}
}

// CreateSession implements httpx.SessionStore; it also removes sessions that have expired.
func (s *Sessions) CreateSession(ctx context.Context, ns httpx.NewSession) error {
	if len(ns.IDHash) != 32 {
		return errors.New("identity: session id hash must be 32 bytes")
	}
	now := s.clock.Now()
	return s.db.AsSystem(ctx, "identity: create session", func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM auth_sessions WHERE expires_at <= $1`, now); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO auth_sessions (id_hash, user_id, expires_at, created_at, last_seen_at, id_token_sealed)
			VALUES ($1, $2, $3, $4, $4, $5)`, ns.IDHash, ns.UserID, ns.ExpiresAt, now, ns.IDToken)
		if err != nil {
			return fmt.Errorf("identity: create session: %w", err)
		}
		return nil
	})
}

// LookupSession implements httpx.SessionStore.
func (s *Sessions) LookupSession(ctx context.Context, idHash []byte) (httpx.Session, error) {
	now := s.clock.Now()
	if c, ok := s.cached(idHash, now); ok {
		return c, nil
	}
	var out httpx.Session
	err := s.db.AsSystem(ctx, "identity: session lookup", func(tx pgx.Tx) error {
		var lastSeen time.Time
		err := tx.QueryRow(ctx, `SELECT u.id, u.household_id, COALESCE(u.oidc_sub, ''), u.email, a.expires_at, a.last_seen_at
			FROM auth_sessions a JOIN users u ON u.id = a.user_id
			WHERE a.id_hash = $1 AND a.expires_at > $2`, idHash, now).
			Scan(&out.Scope.UserID, &out.Scope.HouseholdID, &out.Subject, &out.Email, &out.ExpiresAt, &lastSeen)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.ErrNoSession
		}
		if err != nil || now.Sub(lastSeen) < touchEvery {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE auth_sessions SET last_seen_at = $2 WHERE id_hash = $1`, idHash, now)
		return err
	})
	if err != nil {
		return httpx.Session{}, err
	}
	s.remember(idHash, out, now)
	return out, nil
}

// DeleteSession implements httpx.SessionStore.
func (s *Sessions) DeleteSession(ctx context.Context, idHash []byte) (httpx.Session, error) {
	s.forget(idHash)
	defer s.forget(idHash) // again once the delete has committed
	var out httpx.Session
	err := s.db.AsSystem(ctx, "identity: delete session", func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `DELETE FROM auth_sessions a USING users u
			WHERE a.id_hash = $1 AND u.id = a.user_id
			RETURNING u.id, u.household_id, COALESCE(u.oidc_sub, ''), u.email, a.expires_at, a.id_token_sealed`, idHash).
			Scan(&out.Scope.UserID, &out.Scope.HouseholdID, &out.Subject, &out.Email, &out.ExpiresAt, &out.IDToken)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.ErrNoSession
		}
		return err
	})
	return out, err
}

func (s *Sessions) cached(idHash []byte, now time.Time) (httpx.Session, bool) {
	if s.cacheTTL <= 0 {
		return httpx.Session{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.cache[string(idHash)]
	if !ok || !now.Before(e.expires) || !now.Before(e.s.ExpiresAt) || s.isEnded(idHash, now) {
		delete(s.cache, string(idHash))
		return httpx.Session{}, false
	}
	return e.s, true
}

func (s *Sessions) remember(idHash []byte, sess httpx.Session, now time.Time) {
	if s.cacheTTL <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.isEnded(idHash, now) {
		return
	}
	// Bounded: a flood of distinct live sessions cannot grow the map without end.
	if len(s.cache) >= maxCachedSessions {
		for k, e := range s.cache {
			if !now.Before(e.expires) {
				delete(s.cache, k)
			}
		}
		if len(s.cache) >= maxCachedSessions {
			clear(s.cache)
		}
	}
	s.cache[string(idHash)] = cachedSession{s: sess, expires: now.Add(s.cacheTTL)}
}

// maxCachedSessions bounds the lookup cache (a household has a handful of browsers).
const maxCachedSessions = 1024

// forget drops the cached entry and bars it from the cache for cacheTTL.
func (s *Sessions) forget(idHash []byte) {
	if s.cacheTTL <= 0 {
		return
	}
	now := s.clock.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.cache, string(idHash))
	if len(s.ended) >= maxCachedSessions {
		for k, until := range s.ended {
			if !now.Before(until) {
				delete(s.ended, k)
			}
		}
	}
	s.ended[string(idHash)] = now.Add(s.cacheTTL)
}

// isEnded reports whether this process deleted the session within cacheTTL; s.mu is held.
func (s *Sessions) isEnded(idHash []byte, now time.Time) bool {
	until, ok := s.ended[string(idHash)]
	if ok && !now.Before(until) {
		delete(s.ended, string(idHash))
		return false
	}
	return ok
}
