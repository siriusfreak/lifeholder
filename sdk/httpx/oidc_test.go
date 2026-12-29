package httpx

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func quietLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func discoveryVerifier(t *testing.T, f *fakeIdP, mut func(*VerifierConfig)) *JWTVerifier {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	cfg := VerifierConfig{Issuer: f.issuer(), Audience: "lifeholder", RequiredRole: "lifeholder",
		Discovery: NewDiscovery(f.issuer(), f.srv.Client()), HTTPClient: f.srv.Client(), Logger: quietLogger()}
	if mut != nil {
		mut(&cfg)
	}
	v, err := NewJWTVerifier(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// TestVerifierDiscovery: without OIDC_JWKS_URL the keys come from jwks_uri of the discovery
// document, fetched on the first token, so a provider that is down at start does not stop the app.
func TestVerifierDiscovery(t *testing.T) {
	f := newFakeIdP(t)
	f.setDown(true)
	v := discoveryVerifier(t, f, nil)
	tok := f.sign(f.accessClaims())
	if _, err := v.Verify(context.Background(), tok); !errors.Is(err, ErrProviderUnavailable) {
		t.Fatalf("provider down: %v, want ErrProviderUnavailable", err)
	}
	f.setDown(false)
	// The failure is not retried at once (discoveryRetry): move the clock past it.
	v.keys.discovery.now = func() time.Time { return time.Now().Add(time.Minute) }
	c, err := v.Verify(context.Background(), tok)
	if err != nil || c.Subject != "idp-sub-1" || c.Email != "anna@example.test" || !slices.Contains(c.Roles, "lifeholder") {
		t.Fatalf("after the provider came up: %+v, %v", c, err)
	}
	if f.jwksCount() == 0 {
		t.Fatal("jwks_uri was never fetched")
	}
}

func TestDiscoveryRejectsAnotherIssuer(t *testing.T) {
	f := newFakeIdP(t)
	f.discovery = map[string]any{"issuer": "https://evil.example.test"}
	d := NewDiscovery(f.issuer(), f.srv.Client())
	if _, err := d.Metadata(context.Background()); !errors.Is(err, ErrProviderUnavailable) {
		t.Fatalf("foreign issuer: %v", err)
	}
	f.discovery = map[string]any{"jwks_uri": nil}
	d = NewDiscovery(f.issuer(), f.srv.Client())
	if _, err := d.Metadata(context.Background()); err == nil {
		t.Fatal("document without jwks_uri accepted")
	}
	f.discovery = map[string]any{"jwks_uri": "file:///etc/passwd"}
	d = NewDiscovery(f.issuer(), f.srv.Client())
	if _, err := d.Metadata(context.Background()); err == nil {
		t.Fatal("non-http jwks_uri accepted")
	}
	// A trailing slash on the provider's issuer (Auth0) matches the configured one without it.
	f.discovery = map[string]any{"issuer": f.issuer() + "/"}
	d = NewDiscovery(f.issuer(), f.srv.Client())
	if _, err := d.Metadata(context.Background()); err != nil {
		t.Fatalf("issuer with a trailing slash: %v", err)
	}
}

// TestDiscoveryKeepsTheLastDocument: a refresh that fails keeps serving the cached document.
func TestDiscoveryKeepsTheLastDocument(t *testing.T) {
	f := newFakeIdP(t)
	d := NewDiscovery(f.issuer(), f.srv.Client())
	if _, err := d.Metadata(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.setDown(true)
	d.now = func() time.Time { return time.Now().Add(2 * discoveryTTL) }
	md, err := d.Metadata(context.Background())
	if err != nil || md.TokenEndpoint == "" {
		t.Fatalf("stale document: %+v, %v", md, err)
	}
}

// TestVerifierJWKSRotation: a token signed with a key published after the verifier started is
// accepted once the provider publishes it (refresh on unknown kid); a key that is not published
// stays refused.
func TestVerifierJWKSRotation(t *testing.T) {
	f := newFakeIdP(t)
	v := discoveryVerifier(t, f, nil)
	if _, err := v.Verify(context.Background(), f.sign(f.accessClaims())); err != nil {
		t.Fatalf("first key: %v", err)
	}
	f.rotate("k2")
	if _, err := v.Verify(context.Background(), f.sign(f.accessClaims())); err != nil {
		t.Fatalf("rotated key: %v", err)
	}
	stranger, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, f.accessClaims())
	tok.Header["kid"] = "k9"
	forged, err := tok.SignedString(stranger)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.Verify(context.Background(), forged); err == nil {
		t.Fatal("token of an unpublished key accepted")
	}
	// The same kid as a published key, signed by another key.
	tok.Header["kid"] = "k2"
	forged, _ = tok.SignedString(stranger)
	if _, err := v.Verify(context.Background(), forged); err == nil {
		t.Fatal("token with a published kid but another key accepted")
	}
}

func TestVerifierRolesClaim(t *testing.T) {
	f := newFakeIdP(t)
	tests := []struct {
		name       string
		rolesClaim string
		noRole     bool
		claims     func(jwt.MapClaims)
		wantErr    error // nil = ok; errAny = any error
	}{
		{"keycloak default", "", false, func(jwt.MapClaims) {}, nil},
		{"flat roles", "roles", false, func(c jwt.MapClaims) { delete(c, "realm_access"); c["roles"] = []string{"user", "lifeholder"} }, nil},
		{"groups", "groups", false, func(c jwt.MapClaims) { c["groups"] = []any{"lifeholder", 7} }, nil},
		{"space separated", "roles", false, func(c jwt.MapClaims) { c["roles"] = "user lifeholder" }, nil},
		{"object keys (zitadel)", "urn:zitadel:iam:org:project:roles", false, func(c jwt.MapClaims) {
			c["urn:zitadel:iam:org:project:roles"] = map[string]any{"lifeholder": map[string]any{"org": "x"}}
		}, nil},
		{"url-named claim", "https://example.test/roles", false, func(c jwt.MapClaims) { c["https://example.test/roles"] = []string{"lifeholder"} }, nil},
		{"nested path", "resource_access.lifeholder.roles", false, func(c jwt.MapClaims) {
			c["resource_access"] = map[string]any{"lifeholder": map[string]any{"roles": []string{"lifeholder"}}}
		}, nil},
		{"role elsewhere", "roles", false, func(jwt.MapClaims) {}, ErrForbiddenRole},
		{"claim missing", "groups", false, func(jwt.MapClaims) {}, ErrForbiddenRole},
		{"no role check", "groups", true, func(c jwt.MapClaims) { delete(c, "realm_access") }, nil},
		{"azp absent: aud decides", "", false, func(c jwt.MapClaims) { delete(c, "azp") }, nil},
		{"client_id (RFC 9068)", "", false, func(c jwt.MapClaims) { delete(c, "azp"); c["client_id"] = "lifeholder" }, nil},
		{"client_id of another client", "", false, func(c jwt.MapClaims) { delete(c, "azp"); c["client_id"] = "grafana" }, errAny},
		{"azp not a string", "", false, func(c jwt.MapClaims) { c["azp"] = 1 }, errAny},
		{"issuer with trailing slash", "", false, func(c jwt.MapClaims) { c["iss"] = f.issuer() + "/" }, nil},
		{"issuer prefix", "", false, func(c jwt.MapClaims) { c["iss"] = f.issuer() + "x" }, errAny},
		{"email_verified as a string", "", false, func(c jwt.MapClaims) { c["email_verified"] = "true" }, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			v := discoveryVerifier(t, f, func(c *VerifierConfig) {
				c.RolesClaim = tc.rolesClaim
				if tc.noRole {
					c.NoRoleCheck, c.RequiredRole = true, ""
				}
			})
			claims := f.accessClaims()
			tc.claims(claims)
			c, err := v.Verify(context.Background(), f.sign(claims))
			switch {
			case tc.wantErr == nil && err != nil:
				t.Fatalf("unexpected error: %v", err)
			case tc.wantErr == nil:
				if c.Subject != "idp-sub-1" || !c.EmailVerified {
					t.Fatalf("claims = %+v", c)
				}
			case tc.wantErr == errAny && err == nil:
				t.Fatal("token accepted")
			case tc.wantErr != errAny && !errors.Is(err, tc.wantErr):
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestNewJWTVerifierNeedsARoleOrNoRoleCheck(t *testing.T) {
	f := newFakeIdP(t)
	d := NewDiscovery(f.issuer(), f.srv.Client())
	if _, err := NewJWTVerifier(context.Background(), VerifierConfig{Issuer: f.issuer(), Audience: "lifeholder", Discovery: d}); err == nil {
		t.Fatal("verifier without a role and without NoRoleCheck")
	}
	if _, err := NewJWTVerifier(context.Background(), VerifierConfig{Issuer: "https://other.test", Audience: "lifeholder",
		RequiredRole: "x", Discovery: d}); err == nil {
		t.Fatal("discovery of another issuer accepted")
	}
}

// TestAuthenticateProviderDown: a provider that cannot be reached is a 503, not a 401 the SPA
// would answer with a login loop.
func TestAuthenticateProviderDown(t *testing.T) {
	f := newFakeIdP(t)
	f.setDown(true)
	v := discoveryVerifier(t, f, nil)
	h := Authenticate(v, &fakeResolver{scope: scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}}, quietLogger())(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) }))
	r := httptest.NewRequest(http.MethodGet, "/api/identity/me", nil)
	r.Header.Set("Authorization", "Bearer "+f.sign(f.accessClaims()))
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, r)
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("code = %d, want 503", rr.Code)
	}
}

// TestDiscoveryOutlivesAnAbortedRequest: the request that triggers the first fetch may be gone (the
// SPA moved on); the document still arrives, and the next request gets it instead of a cached
// failure.
func TestDiscoveryOutlivesAnAbortedRequest(t *testing.T) {
	f := newFakeIdP(t)
	d := NewDiscovery(f.issuer(), f.srv.Client())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := d.Metadata(ctx); err != nil {
		t.Fatalf("fetch for an aborted request: %v", err)
	}
	if md, err := d.Metadata(context.Background()); err != nil || md.JWKSURI == "" {
		t.Fatalf("next request: %+v, %v", md, err)
	}
}
