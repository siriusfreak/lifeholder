package httpx

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Session is a sign-in session of the app's own login (AUTH_MODE=login).
type Session struct {
	Scope     scope.Scope
	Subject   string // the member's bound oidc_sub
	Email     string
	ExpiresAt time.Time
	// IDToken is the provider's ID token as the login sealed it; only DeleteSession returns it.
	IDToken string
}

// NewSession is a session the login just created.
type NewSession struct {
	IDHash    []byte // SHA-256 of the random id in the cookie
	UserID    uuid.UUID
	ExpiresAt time.Time
	IDToken   string // sealed
}

// ErrNoSession means the session does not exist or has expired.
var ErrNoSession = errors.New("httpx: no such session")

// SessionStore keeps the login's sessions by the hash of their id (identity.Sessions). Lookups
// run on every request of a signed-in browser, so implementations cache them briefly.
type SessionStore interface {
	CreateSession(ctx context.Context, s NewSession) error
	// LookupSession returns the live session, or ErrNoSession.
	LookupSession(ctx context.Context, idHash []byte) (Session, error)
	// DeleteSession ends the session and returns it (with IDToken), or ErrNoSession.
	DeleteSession(ctx context.Context, idHash []byte) (Session, error)
}

// SessionAuthenticator reads the session of a request (Login). found is false when the request
// carries no session cookie at all; with found, err is nil, ErrNoSession or a store failure.
type SessionAuthenticator interface {
	AuthenticateSession(r *http.Request) (s Session, found bool, err error)
}
