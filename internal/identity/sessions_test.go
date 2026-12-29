package identity

import (
	"context"
	"crypto/sha256"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *testClock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func idHash(s string) []byte {
	h := sha256.Sum256([]byte(s))
	return h[:]
}

func boundOwner(t *testing.T, svc *Service) scope.Scope {
	t.Helper()
	sc, err := svc.ResolveUser(context.Background(), httpx.Claims{Subject: "sub-owner", Email: owner, EmailVerified: true})
	if err != nil {
		t.Fatal(err)
	}
	return sc
}

func TestSessionsLifecycle(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	sc := boundOwner(t, newSeeded(t, d))
	clk := &testClock{t: time.Now().UTC().Truncate(time.Microsecond)}
	st := NewSessions(d, clk, 0) // no cache: every call reaches the database

	if _, err := st.LookupSession(ctx, idHash("nope")); !errors.Is(err, httpx.ErrNoSession) {
		t.Fatalf("unknown session: %v", err)
	}
	if err := st.CreateSession(ctx, httpx.NewSession{IDHash: []byte("short"), UserID: sc.UserID, ExpiresAt: clk.Now().Add(time.Hour)}); err == nil {
		t.Fatal("a short id hash was accepted")
	}
	exp := clk.Now().Add(12 * time.Hour)
	if err := st.CreateSession(ctx, httpx.NewSession{IDHash: idHash("a"), UserID: sc.UserID, ExpiresAt: exp, IDToken: "sealed-id-token"}); err != nil {
		t.Fatal(err)
	}
	got, err := st.LookupSession(ctx, idHash("a"))
	if err != nil || got.Scope != sc || got.Subject != "sub-owner" || got.Email != owner || !got.ExpiresAt.Equal(exp) || got.IDToken != "" {
		t.Fatalf("lookup = %+v, %v", got, err)
	}

	// last_seen_at moves only after touchEvery.
	lastSeen := func() time.Time {
		var ls time.Time
		if err := d.AsSystem(ctx, "test", func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT last_seen_at FROM auth_sessions WHERE id_hash = $1`, idHash("a")).Scan(&ls)
		}); err != nil {
			t.Fatal(err)
		}
		return ls
	}
	created := lastSeen()
	clk.add(time.Minute)
	if _, err := st.LookupSession(ctx, idHash("a")); err != nil || !lastSeen().Equal(created) {
		t.Fatalf("touched within a minute: %v", err)
	}
	clk.add(touchEvery)
	if _, err := st.LookupSession(ctx, idHash("a")); err != nil || !lastSeen().Equal(clk.Now()) {
		t.Fatalf("not touched after %v: %v %v", touchEvery, lastSeen(), err)
	}

	// Expired: gone for lookups, and removed by the next sign-in.
	clk.add(12 * time.Hour)
	if _, err := st.LookupSession(ctx, idHash("a")); !errors.Is(err, httpx.ErrNoSession) {
		t.Fatalf("expired session: %v", err)
	}
	if err := st.CreateSession(ctx, httpx.NewSession{IDHash: idHash("b"), UserID: sc.UserID, ExpiresAt: clk.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := d.AsSystem(ctx, "test", func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM auth_sessions`).Scan(&n)
	}); err != nil || n != 1 {
		t.Fatalf("sessions after pruning = %d, %v", n, err)
	}

	// Delete returns the stored ID token, once.
	if err := st.CreateSession(ctx, httpx.NewSession{IDHash: idHash("c"), UserID: sc.UserID, ExpiresAt: clk.Now().Add(time.Hour), IDToken: "tok"}); err != nil {
		t.Fatal(err)
	}
	del, err := st.DeleteSession(ctx, idHash("c"))
	if err != nil || del.IDToken != "tok" || del.Scope != sc {
		t.Fatalf("delete = %+v, %v", del, err)
	}
	if _, err := st.DeleteSession(ctx, idHash("c")); !errors.Is(err, httpx.ErrNoSession) {
		t.Fatalf("second delete: %v", err)
	}
	if _, err := st.LookupSession(ctx, idHash("c")); !errors.Is(err, httpx.ErrNoSession) {
		t.Fatalf("deleted session: %v", err)
	}
}

// TestSessionsCache: lookups are cached, a delete in this process drops the entry at once.
func TestSessionsCache(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	sc := boundOwner(t, newSeeded(t, d))
	clk := &testClock{t: time.Now().UTC()}
	st := NewSessions(d, clk, 30*time.Second)
	if err := st.CreateSession(ctx, httpx.NewSession{IDHash: idHash("a"), UserID: sc.UserID, ExpiresAt: clk.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.LookupSession(ctx, idHash("a")); err != nil {
		t.Fatal(err)
	}
	// Gone from the table behind the store's back: the cache still answers within its TTL ...
	if err := d.AsSystem(ctx, "test", func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `DELETE FROM auth_sessions`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.LookupSession(ctx, idHash("a")); err != nil {
		t.Fatalf("cached lookup: %v", err)
	}
	// ... and not after it.
	clk.add(31 * time.Second)
	if _, err := st.LookupSession(ctx, idHash("a")); !errors.Is(err, httpx.ErrNoSession) {
		t.Fatalf("after the cache TTL: %v", err)
	}
	// A delete through the store drops the cached entry.
	if err := st.CreateSession(ctx, httpx.NewSession{IDHash: idHash("b"), UserID: sc.UserID, ExpiresAt: clk.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.LookupSession(ctx, idHash("b")); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DeleteSession(ctx, idHash("b")); err != nil {
		t.Fatal(err)
	}
	if _, err := st.LookupSession(ctx, idHash("b")); !errors.Is(err, httpx.ErrNoSession) {
		t.Fatalf("lookup after delete: %v", err)
	}
	// A lookup that read the row just before the delete committed and caches it afterwards (the
	// SSE stream next to the sign-out) does not bring the ended session back.
	st.remember(idHash("b"), httpx.Session{Scope: sc, ExpiresAt: clk.Now().Add(time.Hour)}, clk.Now().Add(-time.Second))
	if _, err := st.LookupSession(ctx, idHash("b")); !errors.Is(err, httpx.ErrNoSession) {
		t.Fatalf("lookup after a late cache fill: %v", err)
	}
	// The cache never outlives the session itself.
	if err := st.CreateSession(ctx, httpx.NewSession{IDHash: idHash("c"), UserID: sc.UserID, ExpiresAt: clk.Now().Add(10 * time.Second)}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.LookupSession(ctx, idHash("c")); err != nil {
		t.Fatal(err)
	}
	clk.add(11 * time.Second)
	if _, err := st.LookupSession(ctx, idHash("c")); !errors.Is(err, httpx.ErrNoSession) {
		t.Fatalf("cached past its expiry: %v", err)
	}
}

// TestSessionsAreSystemOnly: the app role (every request's role, RLS on) cannot read or write the
// sessions table at all.
func TestSessionsAreSystemOnly(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	sc := boundOwner(t, newSeeded(t, d))
	st := NewSessions(d, &testClock{t: time.Now()}, 0)
	if err := st.CreateSession(ctx, httpx.NewSession{IDHash: idHash("a"), UserID: sc.UserID, ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`SELECT count(*) FROM auth_sessions`, `DELETE FROM auth_sessions`,
		`UPDATE auth_sessions SET expires_at = now() + interval '1 year'`} {
		err := d.InScope(ctx, sc, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, q)
			return err
		})
		if err == nil || !strings.Contains(err.Error(), "permission denied") {
			t.Errorf("app role %q: %v, want permission denied", q, err)
		}
	}
}
