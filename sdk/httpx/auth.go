package httpx

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/MicahParks/keyfunc/v3"
	"github.com/golang-jwt/jwt/v5"

	"github.com/siriusfreak/lifeholder/sdk/observability"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Claims are the verified token facts the app uses. Identity binding (§9.4) needs Subject,
// Email and EmailVerified; nothing else from the token is trusted.
type Claims struct {
	Subject       string
	Email         string
	EmailVerified bool
	Name          string
	Roles         []string
}

// UserResolver maps verified claims to a household member. It is implemented by the identity
// module and injected here so httpx does not import it. It must bind by sub only after the first
// login with a verified, seeded email, and return ErrUnknownUser for anyone else.
type UserResolver interface {
	ResolveUser(ctx context.Context, c Claims) (scope.Scope, error)
}

// ErrUnknownUser is returned by resolvers for valid tokens of people who are not members.
var ErrUnknownUser = errors.New("httpx: not a household member")

// TokenVerifier turns a bearer token into Claims.
type TokenVerifier interface {
	Verify(ctx context.Context, token string) (Claims, error)
}

// ErrForbiddenRole means the token is valid but lacks the required role.
var ErrForbiddenRole = errors.New("httpx: required role missing")

// VerifierConfig configures JWT verification against an OpenID provider (Keycloak, Authentik,
// Zitadel, ...). The defaults are Keycloak's: realm roles under realm_access.roles.
type VerifierConfig struct {
	Issuer   string
	Audience string // must be in aud
	// ClientID is the app's client: a token that names its client (azp, or client_id as RFC 9068
	// access tokens do) must name this one; a token that names none is judged by aud alone.
	// Defaults to Audience.
	ClientID string
	// RequiredRole must be among the roles at RolesClaim. Empty only together with NoRoleCheck.
	RequiredRole string
	// NoRoleCheck accepts any valid token of the audience (OIDC_REQUIRED_ROLE=none): membership
	// is then HOUSEHOLD_MEMBERS alone.
	NoRoleCheck bool
	// RolesClaim is the claim with the roles: a top-level name ("roles", "groups") or a dotted
	// path ("realm_access.roles", the default).
	RolesClaim string
	// JWKSURL is the provider's key set; empty takes jwks_uri from Discovery.
	JWKSURL    string
	Discovery  *Discovery
	HTTPClient *http.Client
	Leeway     time.Duration
	Logger     *slog.Logger
}

// JWTVerifier verifies the provider's access tokens with a cached, auto-refreshed JWKS.
type JWTVerifier struct {
	cfg  VerifierConfig
	keys *jwks
	now  func() time.Time
}

// jwks is the provider's key set, shared by a verifier and its ForClient copies and the login's
// ID-token check. With a JWKS URL from discovery it is built on first use, so a provider that is
// down when the app starts does not stop it.
type jwks struct {
	ctx       context.Context // ends the refresh goroutine
	url       string
	discovery *Discovery
	client    *http.Client
	logger    *slog.Logger

	mu sync.Mutex
	kf keyfunc.Keyfunc
}

func (j *jwks) get(ctx context.Context) (keyfunc.Keyfunc, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.kf != nil {
		return j.kf, nil
	}
	u := j.url
	if u == "" {
		md, err := j.discovery.Metadata(ctx)
		if err != nil {
			return nil, err
		}
		u = md.JWKSURI
	}
	logger := j.logger
	// The initial fetch may fail (NoErrorReturnFirstHTTPReq is keyfunc's default): the keys then
	// arrive with the hourly refresh or the first unknown kid, as for a fixed URL.
	kf, err := keyfunc.NewDefaultOverrideCtx(j.ctx, []string{u}, keyfunc.Override{
		Client:      j.client,
		HTTPTimeout: 10 * time.Second,
		RefreshErrorHandlerFunc: func(string) func(context.Context, error) {
			return func(ctx context.Context, err error) {
				logger.WarnContext(ctx, "jwks refresh failed", "error", err)
			}
		},
	})
	if err != nil {
		return nil, fmt.Errorf("%w: jwks: %w", ErrProviderUnavailable, err)
	}
	j.kf = kf
	return kf, nil
}

// NewJWTVerifier fetches the JWKS in the background (refreshed hourly and on unknown kid) until
// ctx ends. Without JWKSURL the URL comes from Discovery on the first token.
func NewJWTVerifier(ctx context.Context, cfg VerifierConfig) (*JWTVerifier, error) {
	if cfg.Issuer == "" || cfg.Audience == "" || (cfg.JWKSURL == "" && cfg.Discovery == nil) {
		return nil, errors.New("httpx: verifier needs issuer, audience and a JWKS URL or discovery")
	}
	if cfg.RequiredRole == "" && !cfg.NoRoleCheck {
		return nil, errors.New("httpx: verifier needs a required role (or NoRoleCheck)")
	}
	if cfg.Discovery != nil && cfg.Discovery.Issuer() != cfg.Issuer {
		return nil, errors.New("httpx: discovery is for another issuer")
	}
	if cfg.ClientID == "" {
		cfg.ClientID = cfg.Audience
	}
	if cfg.RolesClaim == "" {
		cfg.RolesClaim = DefaultRolesClaim
	}
	if cfg.Leeway == 0 {
		cfg.Leeway = 30 * time.Second
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	keys := &jwks{ctx: ctx, url: cfg.JWKSURL, discovery: cfg.Discovery, client: cfg.HTTPClient, logger: logger}
	if cfg.JWKSURL != "" {
		if _, err := keys.get(ctx); err != nil {
			return nil, err
		}
	}
	return &JWTVerifier{cfg: cfg, keys: keys, now: time.Now}, nil
}

// ForClient returns a verifier for another client of the same provider (the MCP OAuth client,
// §9.70): the same issuer, role, roles claim and JWKS cache, but its own audience and client.
// clientID defaults to audience.
func (v *JWTVerifier) ForClient(audience, clientID string) (*JWTVerifier, error) {
	if audience == "" {
		return nil, errors.New("httpx: verifier needs an audience")
	}
	if clientID == "" {
		clientID = audience
	}
	cfg := v.cfg
	cfg.Audience, cfg.ClientID = audience, clientID
	return &JWTVerifier{cfg: cfg, keys: v.keys, now: v.now}, nil
}

// Issuer is the iss every verified token carries.
func (v *JWTVerifier) Issuer() string { return v.cfg.Issuer }

// validMethods are the signatures accepted: never none or HMAC.
var validMethods = []string{"RS256", "RS384", "RS512", "PS256", "PS384", "PS512", "ES256", "ES384", "ES512"}

// Verify checks signature, iss, aud, the client (azp or client_id, when named), exp, iat and
// the role.
func (v *JWTVerifier) Verify(ctx context.Context, token string) (Claims, error) {
	kf, err := v.keys.get(ctx)
	if err != nil {
		return Claims{}, err
	}
	mc := jwt.MapClaims{}
	_, err = jwt.ParseWithClaims(token, mc, kf.KeyfuncCtx(ctx),
		jwt.WithValidMethods(validMethods),
		jwt.WithAudience(v.cfg.Audience),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
		jwt.WithLeeway(v.cfg.Leeway),
		jwt.WithTimeFunc(v.now),
	)
	if err != nil {
		return Claims{}, fmt.Errorf("httpx: invalid token: %w", err)
	}
	if !issuerMatches(stringClaim(mc, "iss"), v.cfg.Issuer) {
		return Claims{}, errors.New("httpx: invalid token: iss mismatch")
	}
	if err := checkClient(mc, v.cfg.ClientID); err != nil {
		return Claims{}, err
	}
	c := claimsOf(mc)
	if c.Subject == "" {
		return Claims{}, errors.New("httpx: invalid token: no sub")
	}
	if raw, ok := claimAt(mc, v.cfg.RolesClaim); ok {
		c.Roles = rolesOf(raw)
	}
	if !v.cfg.NoRoleCheck && !slices.Contains(c.Roles, v.cfg.RequiredRole) {
		return Claims{}, ErrForbiddenRole
	}
	return c, nil
}

// checkClient: a token that names the client it was issued to must name ours. Keycloak, Auth0
// and Authentik name it in azp, RFC 9068 access tokens (Authelia, Zitadel) in client_id.
func checkClient(mc jwt.MapClaims, clientID string) error {
	for _, name := range []string{"azp", "client_id"} {
		v, ok := mc[name]
		if !ok {
			continue
		}
		if s, _ := v.(string); s != clientID {
			return errors.New("httpx: invalid token: " + name + " mismatch")
		}
		return nil
	}
	return nil
}

// claimsOf reads the identity claims every provider uses the same way.
func claimsOf(mc jwt.MapClaims) Claims {
	return Claims{
		Subject:       stringClaim(mc, "sub"),
		Email:         strings.ToLower(strings.TrimSpace(stringClaim(mc, "email"))),
		EmailVerified: boolClaim(mc["email_verified"]),
		Name:          stringClaim(mc, "name"),
	}
}

type claimsKey struct{}

// ClaimsFrom returns the verified claims of the request.
func ClaimsFrom(ctx context.Context) (Claims, bool) {
	c, ok := ctx.Value(claimsKey{}).(Claims)
	return c, ok
}

// AuthOption adds a way in to Authenticate.
type AuthOption func(*authOptions)

type authOptions struct {
	sessions SessionAuthenticator
}

// WithSessions accepts the app's own session cookie (AUTH_MODE=login) on requests without a
// bearer token.
func WithSessions(s SessionAuthenticator) AuthOption {
	return func(o *authOptions) { o.sessions = s }
}

// Authenticate verifies the bearer token (the one a proxy forwards in proxy mode, MCP and API
// clients in every mode) or, WithSessions, the session cookie of the app's own login, and binds
// the household member's scope into the request context. A bearer token wins over the cookie.
// X-Auth-Request-* headers are never read: the private gateway does not strip spoofed ones.
// Failures are 401 (the SPA re-runs the sign-in), 403 or, when the provider is down, 503. Unsafe
// requests also pass CSRF further down the chain, whichever way they authenticated.
func Authenticate(v TokenVerifier, users UserResolver, logger *slog.Logger, opts ...AuthOption) Middleware {
	var o authOptions
	for _, opt := range opts {
		opt(&o)
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token, ok := bearer(r)
			if !ok {
				if o.sessions != nil {
					if s, found, err := o.sessions.AuthenticateSession(r); found {
						serveSession(w, r, next, s, err, logger)
						return
					}
				}
				WriteProblem(w, r, http.StatusUnauthorized, "unauthenticated", "missing bearer token")
				return
			}
			claims, err := v.Verify(r.Context(), token)
			if errors.Is(err, ErrForbiddenRole) {
				WriteProblem(w, r, http.StatusForbidden, "forbidden", "role missing")
				return
			}
			if errors.Is(err, ErrProviderUnavailable) {
				logger.WarnContext(r.Context(), "token not checked", "error", err)
				WriteProblem(w, r, http.StatusServiceUnavailable, "auth_unavailable", "the sign-in provider cannot be reached")
				return
			}
			if err != nil {
				logger.InfoContext(r.Context(), "token rejected", "error", err)
				WriteProblem(w, r, http.StatusUnauthorized, "unauthenticated", "invalid token")
				return
			}
			serveResolved(w, r, next, users, claims, logger)
		})
	}
}

// serveSession serves a request that carried a session cookie: the session's member, or 401 when
// the session is gone (expired, signed out, forged).
func serveSession(w http.ResponseWriter, r *http.Request, next http.Handler, s Session, err error, logger *slog.Logger) {
	switch {
	case errors.Is(err, ErrNoSession):
		WriteProblem(w, r, http.StatusUnauthorized, "unauthenticated", "session expired")
	case err != nil:
		logger.ErrorContext(r.Context(), "session lookup", "error", err)
		WriteProblem(w, r, http.StatusInternalServerError, "internal", "")
	case !s.Scope.Valid():
		WriteProblem(w, r, http.StatusForbidden, "not_a_member", "")
	default:
		serveScope(w, r, next, s.Scope, Claims{Subject: s.Subject, Email: s.Email, EmailVerified: true})
	}
}

func serveResolved(w http.ResponseWriter, r *http.Request, next http.Handler, users UserResolver, claims Claims, logger *slog.Logger) {
	s, err := users.ResolveUser(r.Context(), claims)
	switch {
	case errors.Is(err, ErrUnknownUser):
		WriteProblem(w, r, http.StatusForbidden, "not_a_member", "this account is not a household member")
		return
	case err != nil:
		logger.ErrorContext(r.Context(), "resolve user", "error", err)
		WriteProblem(w, r, http.StatusInternalServerError, "internal", "")
		return
	case !s.Valid():
		WriteProblem(w, r, http.StatusForbidden, "not_a_member", "")
		return
	}
	serveScope(w, r, next, s, claims)
}

func serveScope(w http.ResponseWriter, r *http.Request, next http.Handler, s scope.Scope, claims Claims) {
	observability.SetUser(r.Context(), s)
	ctx := context.WithValue(scope.With(r.Context(), s), claimsKey{}, claims)
	next.ServeHTTP(w, r.WithContext(ctx))
}

func bearer(r *http.Request) (string, bool) {
	h := r.Header.Get("Authorization")
	scheme, token, ok := strings.Cut(h, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || strings.TrimSpace(token) == "" {
		return "", false
	}
	return strings.TrimSpace(token), true
}

// RequireScope is for handlers mounted behind Authenticate; it fails closed when the scope is
// missing (a route accidentally registered without the auth chain).
func RequireScope(w http.ResponseWriter, r *http.Request) (scope.Scope, bool) {
	s, ok := scope.From(r.Context())
	if !ok {
		WriteProblem(w, r, http.StatusUnauthorized, "unauthenticated", "")
	}
	return s, ok
}
