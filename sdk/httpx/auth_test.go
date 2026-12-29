package httpx

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

const (
	testIssuer = "https://kc.example.test/auth/realms/master"
	testKID    = "test-key"
)

type jwksFixture struct {
	key    *rsa.PrivateKey
	server *httptest.Server
}

func newJWKS(t *testing.T) *jwksFixture {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	b64 := base64.RawURLEncoding.EncodeToString
	jwks := map[string]any{"keys": []map[string]string{{
		"kty": "RSA", "kid": testKID, "use": "sig", "alg": "RS256",
		"n": b64(key.N.Bytes()), "e": b64(big.NewInt(int64(key.E)).Bytes()),
	}}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(jwks)
	}))
	t.Cleanup(srv.Close)
	return &jwksFixture{key: key, server: srv}
}

func (f *jwksFixture) verifier(t *testing.T) *JWTVerifier {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	v, err := NewJWTVerifier(ctx, VerifierConfig{
		Issuer: testIssuer, Audience: "lifeholder", RequiredRole: "lifeholder",
		JWKSURL: f.server.URL, HTTPClient: f.server.Client(),
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func baseClaims() jwt.MapClaims {
	now := time.Now()
	return jwt.MapClaims{
		"iss": testIssuer, "aud": []string{"lifeholder", "account"}, "azp": "lifeholder",
		"sub": "kc-sub-1", "exp": now.Add(5 * time.Minute).Unix(), "iat": now.Unix(),
		"email": "Anna@Example.test", "email_verified": true,
		"realm_access": map[string]any{"roles": []string{"offline_access", "lifeholder"}},
	}
}

func (f *jwksFixture) sign(t *testing.T, method jwt.SigningMethod, claims jwt.MapClaims, kid string, key any) string {
	t.Helper()
	tok := jwt.NewWithClaims(method, claims)
	tok.Header["kid"] = kid
	if key == nil {
		key = f.key
	}
	s, err := tok.SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestJWTVerifier(t *testing.T) {
	f := newJWKS(t)
	v := f.verifier(t)
	otherKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	with := func(mut func(jwt.MapClaims)) jwt.MapClaims {
		c := baseClaims()
		mut(c)
		return c
	}
	tests := []struct {
		name    string
		token   func() string
		wantErr error // nil = ok; errAny = any error
	}{
		{"valid", func() string { return f.sign(t, jwt.SigningMethodRS256, baseClaims(), testKID, nil) }, nil},
		{"wrong issuer", func() string {
			return f.sign(t, jwt.SigningMethodRS256, with(func(c jwt.MapClaims) { c["iss"] = "https://evil.test" }), testKID, nil)
		}, errAny},
		{"wrong audience", func() string {
			return f.sign(t, jwt.SigningMethodRS256, with(func(c jwt.MapClaims) { c["aud"] = "account" }), testKID, nil)
		}, errAny},
		{"wrong azp", func() string {
			return f.sign(t, jwt.SigningMethodRS256, with(func(c jwt.MapClaims) { c["azp"] = "oauth2-proxy" }), testKID, nil)
		}, errAny},
		{"expired", func() string {
			return f.sign(t, jwt.SigningMethodRS256, with(func(c jwt.MapClaims) { c["exp"] = time.Now().Add(-time.Hour).Unix() }), testKID, nil)
		}, errAny},
		{"no exp", func() string {
			return f.sign(t, jwt.SigningMethodRS256, with(func(c jwt.MapClaims) { delete(c, "exp") }), testKID, nil)
		}, errAny},
		{"missing role", func() string {
			return f.sign(t, jwt.SigningMethodRS256, with(func(c jwt.MapClaims) {
				c["realm_access"] = map[string]any{"roles": []string{"audio-api"}}
			}), testKID, nil)
		}, ErrForbiddenRole},
		{"signed by other key", func() string { return f.sign(t, jwt.SigningMethodRS256, baseClaims(), testKID, otherKey) }, errAny},
		{"unknown kid", func() string { return f.sign(t, jwt.SigningMethodRS256, baseClaims(), "other", nil) }, errAny},
		{"hmac with public key confusion", func() string {
			return f.sign(t, jwt.SigningMethodHS256, baseClaims(), testKID, []byte("secret"))
		}, errAny},
		{"alg none", func() string {
			return f.sign(t, jwt.SigningMethodNone, baseClaims(), testKID, jwt.UnsafeAllowNoneSignatureType)
		}, errAny},
		{"garbage", func() string { return "not.a.jwt" }, errAny},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c, err := v.Verify(context.Background(), tc.token())
			switch {
			case tc.wantErr == nil && err != nil:
				t.Fatalf("unexpected error: %v", err)
			case tc.wantErr == nil:
				if c.Subject != "kc-sub-1" || c.Email != "anna@example.test" || !c.EmailVerified {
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

var errAny = errors.New("any")

type fakeResolver struct {
	scope scope.Scope
	err   error
	got   Claims
}

func (f *fakeResolver) ResolveUser(_ context.Context, c Claims) (scope.Scope, error) {
	f.got = c
	return f.scope, f.err
}

func TestAuthenticate(t *testing.T) {
	f := newJWKS(t)
	v := f.verifier(t)
	member := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	good := f.sign(t, jwt.SigningMethodRS256, baseClaims(), testKID, nil)
	noRole := baseClaims()
	noRole["realm_access"] = map[string]any{"roles": []string{}}
	tests := []struct {
		name     string
		header   map[string]string
		resolver *fakeResolver
		want     int
	}{
		{"member", map[string]string{"Authorization": "Bearer " + good}, &fakeResolver{scope: member}, 200},
		{"lowercase scheme", map[string]string{"Authorization": "bearer " + good}, &fakeResolver{scope: member}, 200},
		{"no token", nil, &fakeResolver{scope: member}, 401},
		{"spoofed gateway headers are ignored", map[string]string{"X-Auth-Request-User": "kc-sub-1", "X-Auth-Request-Email": "anna@example.test"}, &fakeResolver{scope: member}, 401},
		{"basic auth", map[string]string{"Authorization": "Basic Zm9vOmJhcg=="}, &fakeResolver{scope: member}, 401},
		{"bad token", map[string]string{"Authorization": "Bearer x.y.z"}, &fakeResolver{scope: member}, 401},
		{"no role", map[string]string{"Authorization": "Bearer " + f.sign(t, jwt.SigningMethodRS256, noRole, testKID, nil)}, &fakeResolver{scope: member}, 403},
		{"not a member", map[string]string{"Authorization": "Bearer " + good}, &fakeResolver{err: ErrUnknownUser}, 403},
		{"resolver fails", map[string]string{"Authorization": "Bearer " + good}, &fakeResolver{err: errors.New("db down")}, 500},
		{"resolver returns empty scope", map[string]string{"Authorization": "Bearer " + good}, &fakeResolver{}, 403},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := Authenticate(v, tc.resolver, slog.New(slog.NewTextHandler(io.Discard, nil)))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				s, ok := RequireScope(w, r)
				c, _ := ClaimsFrom(r.Context())
				if !ok || s != member || c.Subject != "kc-sub-1" {
					t.Errorf("scope=%v claims=%+v", s, c)
				}
				w.WriteHeader(200)
			}))
			r := httptest.NewRequest(http.MethodGet, "/api/me", nil)
			for k, val := range tc.header {
				r.Header.Set(k, val)
			}
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, r)
			if rr.Code != tc.want {
				t.Fatalf("code = %d, want %d: %s", rr.Code, tc.want, rr.Body.String())
			}
		})
	}
}

func TestRequireScopeFailsClosed(t *testing.T) {
	rr := httptest.NewRecorder()
	if _, ok := RequireScope(rr, httptest.NewRequest("GET", "/", nil)); ok || rr.Code != 401 {
		t.Fatalf("ok=%v code=%d", ok, rr.Code)
	}
}

func TestNewJWTVerifierValidates(t *testing.T) {
	if _, err := NewJWTVerifier(context.Background(), VerifierConfig{Issuer: testIssuer}); err == nil {
		t.Fatal("incomplete config accepted")
	}
}

// TestJWTVerifierForClient: the MCP client's verifier (§9.70) shares the JWKS and issuer but wants
// its own aud and azp, so a web token is not an MCP token and the other way round.
func TestJWTVerifierForClient(t *testing.T) {
	f := newJWKS(t)
	web := f.verifier(t)
	m, err := web.ForClient("lifeholder-mcp", "")
	if err != nil {
		t.Fatal(err)
	}
	if m.Issuer() != testIssuer {
		t.Fatalf("issuer = %q", m.Issuer())
	}
	mcpClaims := baseClaims()
	mcpClaims["aud"], mcpClaims["azp"] = []string{"lifeholder-mcp"}, "lifeholder-mcp"
	mcpTok := f.sign(t, jwt.SigningMethodRS256, mcpClaims, testKID, nil)
	webTok := f.sign(t, jwt.SigningMethodRS256, baseClaims(), testKID, nil)
	if _, err := m.Verify(context.Background(), mcpTok); err != nil {
		t.Fatalf("mcp token: %v", err)
	}
	if _, err := m.Verify(context.Background(), webTok); err == nil {
		t.Fatal("web token accepted by the MCP verifier")
	}
	if _, err := web.Verify(context.Background(), mcpTok); err == nil {
		t.Fatal("MCP token accepted by the web verifier")
	}
	future := baseClaims()
	future["aud"], future["azp"] = "lifeholder-mcp", "lifeholder-mcp"
	future["nbf"] = time.Now().Add(time.Hour).Unix()
	if _, err := m.Verify(context.Background(), f.sign(t, jwt.SigningMethodRS256, future, testKID, nil)); err == nil {
		t.Fatal("token before nbf accepted")
	}
	if _, err := web.ForClient("", "x"); err == nil {
		t.Fatal("empty audience accepted")
	}
}
