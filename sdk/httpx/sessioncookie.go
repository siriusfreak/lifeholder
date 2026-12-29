package httpx

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/crypto"
)

// sessionCookie is the session cookie of the app's own sign-ins (AUTH_MODE=login and demo): a
// random id sealed with the app's keys (a forged cookie is refused before the database is asked),
// the store keeps only its SHA-256.
type sessionCookie struct {
	name   string
	secure bool
	ad     crypto.AD
	sealer Sealer
	store  SessionStore
	now    func() time.Time
}

// The sealed session id is bound to the sign-in that issued it. Both share the cookie name, the
// store and the keys, so without this a session anyone started at /auth/demo would still open the
// app once the same database and keys run AUTH_MODE=login (for up to OIDC_SESSION_TTL), and a login
// session would open a demo. Each mode opens only its own cookies; the other's are refused before
// the store is asked, as a forged one is.
var (
	// loginSessionAD is the login's (AUTH_MODE=login); unchanged, so live sessions survive.
	loginSessionAD = crypto.AD{Table: "auth_sessions", Purpose: "session_cookie"}
	// demoSessionAD is the demo's (AUTH_MODE=demo).
	demoSessionAD = crypto.AD{Table: "auth_sessions", Purpose: "demo_session_cookie"}
)

// newSessionCookie names the cookie for the origin's scheme. __Host- pins it to this origin
// (Secure, Path=/, no Domain): a sibling app on the same site cannot set or overwrite it. Plain
// http is loopback only (config). ad is loginSessionAD or demoSessionAD.
func newSessionCookie(secure bool, ad crypto.AD, sealer Sealer, store SessionStore, now func() time.Time) sessionCookie {
	name := "lifeholder_session"
	if secure {
		name = "__Host-lifeholder_session"
	}
	return sessionCookie{name: name, secure: secure, ad: ad, sealer: sealer, store: store, now: now}
}

// hash is the hash of the request's session id, when it carries a cookie this app sealed.
func (c sessionCookie) hash(r *http.Request) ([]byte, bool) {
	ck, err := r.Cookie(c.name)
	if err != nil || ck.Value == "" {
		return nil, false
	}
	id, err := c.sealer.Open(ck.Value, c.ad)
	if err != nil || len(id) != 32 {
		return nil, false
	}
	h := sha256.Sum256(id)
	return h[:], true
}

// authenticate implements SessionAuthenticator for the cookie.
func (c sessionCookie) authenticate(r *http.Request) (Session, bool, error) {
	if ck, err := r.Cookie(c.name); err != nil || ck.Value == "" {
		return Session{}, false, nil
	}
	hash, ok := c.hash(r)
	if !ok {
		return Session{}, true, ErrNoSession // not sealed by this app (or by a key it no longer has)
	}
	s, err := c.store.LookupSession(r.Context(), hash)
	if err == nil && !c.now().Before(s.ExpiresAt) {
		err = ErrNoSession
	}
	return s, true, err
}

// issue starts a session for user and sets its cookie. A new id on every sign-in: a session id
// someone planted before the sign-in is worthless, so the request's old session ends first.
// idToken, when set, seals what the session keeps for the sign-out (bound to the new id's hash).
func (c sessionCookie) issue(ctx context.Context, w http.ResponseWriter, r *http.Request, user uuid.UUID, ttl time.Duration,
	idToken func(hash []byte) (string, error)) error {
	if old, ok := c.hash(r); ok {
		_, _ = c.store.DeleteSession(ctx, old)
	}
	id := make([]byte, 32)
	_, _ = rand.Read(id)
	hash := sha256.Sum256(id)
	var sealedID string
	if idToken != nil {
		var err error
		if sealedID, err = idToken(hash[:]); err != nil {
			return err
		}
	}
	cookie, err := c.sealer.Seal(id, c.ad)
	if err != nil {
		return err
	}
	if err := c.store.CreateSession(ctx, NewSession{IDHash: hash[:], UserID: user, ExpiresAt: c.now().Add(ttl),
		IDToken: sealedID}); err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{Name: c.name, Value: cookie, Path: "/", MaxAge: int(ttl / time.Second), HttpOnly: true,
		Secure: c.secure, SameSite: http.SameSiteLaxMode})
	return nil
}

// end deletes the request's session (when it has one) and returns it.
func (c sessionCookie) end(ctx context.Context, r *http.Request) (Session, []byte, error) {
	hash, ok := c.hash(r)
	if !ok {
		return Session{}, nil, ErrNoSession
	}
	s, err := c.store.DeleteSession(ctx, hash)
	return s, hash, err
}

// clear removes the cookie from the browser.
func (c sessionCookie) clear(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: c.name, Value: "", Path: "/", MaxAge: -1, HttpOnly: true,
		Secure: c.secure, SameSite: http.SameSiteLaxMode})
}
