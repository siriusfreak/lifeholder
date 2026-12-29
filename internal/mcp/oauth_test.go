package mcp

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

const (
	testIssuer     = "https://kc.example.test/auth/realms/master"
	testOrigin     = "https://lh.example.test"
	testOAuthKID   = "k1"
	testOAuthAud   = "lifeholder-mcp"
	wantMetadata   = testOrigin + "/.well-known/oauth-protected-resource"
	wantResource   = testOrigin + "/mcp"
	subA, subB     = "kc-sub-a", "kc-sub-b"
	subUnboundUser = "kc-sub-stranger"
)

// testIdP is a realm's JWKS and a signer of its access tokens.
type testIdP struct {
	key *rsa.PrivateKey
	srv *httptest.Server
}

func newTestIdP(t *testing.T) *testIdP {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	b64 := base64.RawURLEncoding.EncodeToString
	jwks, _ := json.Marshal(map[string]any{"keys": []map[string]string{{"kty": "RSA", "kid": testOAuthKID, "use": "sig",
		"alg": "RS256", "n": b64(key.N.Bytes()), "e": b64(big.NewInt(int64(key.E)).Bytes())}}})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(jwks) }))
	t.Cleanup(srv.Close)
	return &testIdP{key: key, srv: srv}
}

// verifier is the web's verifier narrowed to the MCP client, as the composition root builds it.
func (p *testIdP) verifier(t *testing.T) *httpx.JWTVerifier {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	web, err := httpx.NewJWTVerifier(ctx, httpx.VerifierConfig{Issuer: testIssuer, Audience: "lifeholder",
		RequiredRole: "lifeholder", JWKSURL: p.srv.URL, HTTPClient: p.srv.Client(), Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	v, err := web.ForClient(testOAuthAud, "")
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func mcpClaims(sub string) jwt.MapClaims {
	now := time.Now()
	return jwt.MapClaims{"iss": testIssuer, "aud": []string{testOAuthAud}, "azp": testOAuthAud, "sub": sub,
		"iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(), "scope": "openid offline_access",
		"realm_access": map[string]any{"roles": []string{"offline_access", "lifeholder"}}}
}

func (p *testIdP) sign(t *testing.T, c jwt.MapClaims) string {
	t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, c)
	tok.Header["kid"] = testOAuthKID
	s, err := tok.SignedString(p.key)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// fakeMembers binds subA and subB.
type fakeMembers map[string]scope.Scope

func (f fakeMembers) ResolveSubject(_ context.Context, sub string) (scope.Scope, error) {
	if s, ok := f[sub]; ok {
		return s, nil
	}
	return scope.Scope{}, httpx.ErrUnknownUser
}

// fakeAccounts keeps one row per (member, client), created read-only on first use.
type fakeAccounts struct {
	mu      sync.Mutex
	rows    map[string]*Principal
	blocked map[uuid.UUID]bool
	created int
}

func (f *fakeAccounts) AuthenticateOAuth(_ context.Context, sc scope.Scope, clientID string) (Principal, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := sc.UserID.String() + "|" + clientID
	p, ok := f.rows[k]
	if !ok {
		p = &Principal{Scope: sc, TokenID: uuid.New()}
		f.rows[k] = p
		f.created++
	}
	if f.blocked[p.TokenID] {
		return Principal{}, ErrBlocked
	}
	return *p, nil
}

func (f *fakeAccounts) row(sc scope.Scope) *Principal {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.rows[sc.UserID.String()+"|"+testOAuthAud]
}

type oauthEnv struct {
	*env
	idp      *testIdP
	accounts *fakeAccounts
	mux      *http.ServeMux
}

func newOAuthEnv(t *testing.T) *oauthEnv {
	t.Helper()
	e := &env{props: &fakeProposals{}}
	hh := uuid.New()
	e.a = Principal{Scope: scope.Scope{UserID: uuid.New(), HouseholdID: hh}, TokenID: uuid.New()}
	e.b = Principal{Scope: scope.Scope{UserID: uuid.New(), HouseholdID: hh}, TokenID: uuid.New()}
	e.auth = &fakeAuth{tokens: map[string]Principal{"lhmcp_a": e.a}}
	idp := newTestIdP(t)
	acc := &fakeAccounts{rows: map[string]*Principal{}, blocked: map[uuid.UUID]bool{}}
	ep := NewEndpoint(e.auth, testTools(t, e.props), testPolicy, Limits{}, "test", discard).WithOps(testOps(t)).
		WithOAuth(OAuth{Verifier: idp.verifier(t), Members: fakeMembers{subA: e.a.Scope, subB: e.b.Scope},
			Issuer: testIssuer, PublicOrigin: testOrigin + "/", ClientID: testOAuthAud}, acc)
	mux := http.NewServeMux()
	mux.Handle(Path, ep)
	ep.MountMetadata(mux)
	e.srv = httptest.NewServer(mux)
	t.Cleanup(e.srv.Close)
	return &oauthEnv{env: e, idp: idp, accounts: acc, mux: mux}
}

func TestOAuthTokens(t *testing.T) {
	e := newOAuthEnv(t)
	with := func(sub string, mut func(jwt.MapClaims)) string {
		c := mcpClaims(sub)
		if mut != nil {
			mut(c)
		}
		return e.idp.sign(t, c)
	}
	tests := []struct {
		name  string
		token string
		want  int
	}{
		{"good token", with(subA, nil), 200},
		{"wrong audience (the web's)", with(subA, func(c jwt.MapClaims) { c["aud"] = []string{"lifeholder", "account"} }), 401},
		{"wrong azp", with(subA, func(c jwt.MapClaims) { c["azp"] = "lifeholder" }), 401},
		{"wrong issuer", with(subA, func(c jwt.MapClaims) { c["iss"] = "https://evil.example.test" }), 401},
		{"missing role", with(subA, func(c jwt.MapClaims) { c["realm_access"] = map[string]any{"roles": []string{"offline_access"}} }), 403},
		{"expired", with(subA, func(c jwt.MapClaims) { c["exp"] = time.Now().Add(-time.Hour).Unix() }), 401},
		{"not yet valid", with(subA, func(c jwt.MapClaims) { c["nbf"] = time.Now().Add(time.Hour).Unix() }), 401},
		{"unknown sub", with(subUnboundUser, nil), 403},
		{"not a JWT", "abc.def.ghi", 401},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resp := post(t, e.srv.URL+Path, "Bearer "+tc.token)
			if resp.StatusCode != tc.want {
				t.Fatalf("status %d, want %d", resp.StatusCode, tc.want)
			}
			if tc.want == 401 {
				h := resp.Header.Get("WWW-Authenticate")
				if !strings.Contains(h, `resource_metadata="`+wantMetadata+`"`) || !strings.Contains(h, `error="invalid_token"`) {
					t.Fatalf("WWW-Authenticate = %q", h)
				}
			}
		})
	}
	// Only the good token reached the accounts; strangers and bad tokens created nothing.
	if e.accounts.created != 1 || e.accounts.row(e.a.Scope) == nil {
		t.Fatalf("rows created = %d", e.accounts.created)
	}
}

func TestOAuthSessionServesTheMembersRow(t *testing.T) {
	e := newOAuthEnv(t)
	as, err := e.connect(t, e.idp.sign(t, mcpClaims(subA)))
	if err != nil {
		t.Fatal(err)
	}
	if out, isErr := call(t, as, "whoami", map[string]any{}); isErr || !strings.Contains(out, e.a.Scope.UserID.String()) {
		t.Fatalf("whoami = %s", out)
	}
	// Read-only on first use: no corrections or operator tools.
	tools := toolNames(t, as)
	if _, ok := tools["apply_changes"]; ok {
		t.Fatal("a new OAuth row is served the write tools")
	}
	rowA := e.accounts.row(e.a.Scope)
	// The audit and the caller carry the OAuth row as the token.
	e.auth.mu.Lock()
	calls := strings.Join(e.auth.calls, ",")
	e.auth.mu.Unlock()
	if !strings.Contains(calls, rowA.TokenID.String()[:4]+":whoami") {
		t.Fatalf("audit = %s", calls)
	}

	// The owner allows writes on the row: the next request is served them.
	e.accounts.mu.Lock()
	rowA.AllowWrite = true
	e.accounts.mu.Unlock()
	as2, err := e.connect(t, e.idp.sign(t, mcpClaims(subA)))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := toolNames(t, as2)["apply_changes"]; !ok {
		t.Fatal("allow_write on the OAuth row not served")
	}

	// The spouse signs in with the same client: a row of their own, their own scope, read-only.
	bs, err := e.connect(t, e.idp.sign(t, mcpClaims(subB)))
	if err != nil {
		t.Fatal(err)
	}
	if out, _ := call(t, bs, "whoami", map[string]any{}); !strings.Contains(out, e.b.Scope.UserID.String()) {
		t.Fatalf("B's whoami = %s", out)
	}
	rowB := e.accounts.row(e.b.Scope)
	if rowB == nil || rowB.TokenID == rowA.TokenID || rowB.AllowWrite {
		t.Fatalf("B's row = %+v, A's = %+v", rowB, rowA)
	}
	if _, ok := toolNames(t, bs)["apply_changes"]; ok {
		t.Fatal("A's allow_write leaked to B's row")
	}

	// Blocked by the owner: 403, not 401 (the client must not sign in again in a loop).
	e.accounts.mu.Lock()
	e.accounts.blocked[rowA.TokenID] = true
	e.accounts.mu.Unlock()
	if resp := post(t, e.srv.URL+Path, "Bearer "+e.idp.sign(t, mcpClaims(subA))); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("blocked: %d", resp.StatusCode)
	}

	// Personal tokens work alongside, unchanged.
	ps, err := e.connect(t, "lhmcp_a")
	if err != nil {
		t.Fatal(err)
	}
	if out, _ := call(t, ps, "whoami", map[string]any{}); !strings.Contains(out, e.a.Scope.UserID.String()) {
		t.Fatalf("personal whoami = %s", out)
	}
}

func TestOAuthChallengeAndMetadata(t *testing.T) {
	e := newOAuthEnv(t)
	resp := post(t, e.srv.URL+Path, "")
	h := resp.Header.Get("WWW-Authenticate")
	if resp.StatusCode != 401 || !strings.HasPrefix(h, "Bearer ") || !strings.Contains(h, `resource_metadata="`+wantMetadata+`"`) ||
		strings.Contains(h, "error=") {
		t.Fatalf("no token: %d %q", resp.StatusCode, h)
	}
	resp = post(t, e.srv.URL+Path, "Bearer lhmcp_wrong")
	if h := resp.Header.Get("WWW-Authenticate"); resp.StatusCode != 401 || !strings.Contains(h, `error="invalid_token"`) ||
		!strings.Contains(h, "resource_metadata=") {
		t.Fatalf("bad personal token: %d %q", resp.StatusCode, h)
	}
	for _, p := range []string{MetadataPath, MetadataPath + Path} {
		resp, err := http.Get(e.srv.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]any
		err = json.NewDecoder(resp.Body).Decode(&doc)
		_ = resp.Body.Close()
		if err != nil || resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") ||
			!strings.Contains(resp.Header.Get("Cache-Control"), "max-age") {
			t.Fatalf("%s: %d %v %v", p, resp.StatusCode, resp.Header, err)
		}
		b, _ := json.Marshal(doc)
		want := `{"authorization_servers":["` + testIssuer + `"],"bearer_methods_supported":["header"],"resource":"` + wantResource +
			`","resource_name":"lifeholder","scopes_supported":["openid","offline_access"]}`
		if string(b) != want {
			t.Fatalf("%s = %s\nwant %s", p, b, want)
		}
	}
}

func TestOAuthOff(t *testing.T) {
	e := newEnv(t, Limits{})
	idp := newTestIdP(t)
	resp := post(t, e.srv.URL+Path, "Bearer "+idp.sign(t, mcpClaims(subA)))
	if h := resp.Header.Get("WWW-Authenticate"); resp.StatusCode != 401 || strings.Contains(h, "resource_metadata") {
		t.Fatalf("JWT with OAuth off: %d %q", resp.StatusCode, h)
	}
	mux := http.NewServeMux()
	NewEndpoint(e.auth, testTools(t, e.props), testPolicy, Limits{}, "test", discard).MountMetadata(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, MetadataPath, nil))
	if rec.Code != 404 {
		t.Fatalf("metadata with OAuth off: %d", rec.Code)
	}
}

func TestOAuthFailuresAreLimited(t *testing.T) {
	e := newOAuthEnv(t)
	bad := mcpClaims(subA)
	bad["aud"] = "account"
	tok := e.idp.sign(t, bad)
	for i := range failedAuthBurst {
		if resp := post(t, e.srv.URL+Path, "Bearer "+tok); resp.StatusCode != 401 {
			t.Fatalf("failure %d: %d", i, resp.StatusCode)
		}
	}
	if resp := post(t, e.srv.URL+Path, "Bearer "+e.idp.sign(t, mcpClaims(subUnboundUser))); resp.StatusCode != 429 {
		t.Fatalf("after the burst: %d", resp.StatusCode)
	}

	// A client the member blocked keeps a valid token: its 403s count too.
	e = newOAuthEnv(t)
	row, err := e.accounts.AuthenticateOAuth(t.Context(), e.a.Scope, testOAuthAud)
	if err != nil {
		t.Fatal(err)
	}
	e.accounts.mu.Lock()
	e.accounts.blocked[row.TokenID] = true
	e.accounts.mu.Unlock()
	tok = e.idp.sign(t, mcpClaims(subA))
	for i := range failedAuthBurst {
		if resp := post(t, e.srv.URL+Path, "Bearer "+tok); resp.StatusCode != http.StatusForbidden {
			t.Fatalf("blocked %d: %d", i, resp.StatusCode)
		}
	}
	if resp := post(t, e.srv.URL+Path, "Bearer "+tok); resp.StatusCode != 429 {
		t.Fatalf("after the blocked burst: %d", resp.StatusCode)
	}
}

func TestLooksLikeJWT(t *testing.T) {
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	for s, want := range map[string]bool{
		hdr + ".eyJzdWIiOiJ4In0.c2ln":   true,
		"lhmcp_" + hdr + ".x.y":         false,
		hdr + ".eyJzdWIiOiJ4In0":        false,
		hdr + "..c2ln":                  false,
		hdr + ".a b.c2ln":               false,
		"e30.eyJzdWIiOiJ4In0.c2ln":      false, // header without alg
		"abc.def.ghi":                   false,
		hdr + ".x.y." + "z":             false,
		strings.Repeat("a", maxJWT+1):   false,
		"lhmcp_AAAAAAAAAAAAAAAAAAAAAAA": false,
	} {
		if got := looksLikeJWT(s); got != want {
			t.Errorf("looksLikeJWT(%.40q) = %v, want %v", s, got, want)
		}
	}
}

func TestLoadConfigOAuth(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	cfg, err := LoadConfig(env(nil))
	if err != nil || cfg.OAuth != (OAuthConfig{Enabled: true, Audience: DefaultOAuthClient, ClientID: DefaultOAuthClient}) {
		t.Fatalf("defaults = %+v, %v", cfg.OAuth, err)
	}
	cfg, err = LoadConfig(env(map[string]string{"MCP_OAUTH_ENABLED": "true", "MCP_OAUTH_AUDIENCE": "aud-x", "MCP_OAUTH_CLIENT_ID": "cli-x"}))
	if err != nil || cfg.OAuth != (OAuthConfig{Enabled: true, Required: true, Audience: "aud-x", ClientID: "cli-x"}) {
		t.Fatalf("set = %+v, %v", cfg.OAuth, err)
	}
	if cfg, err := LoadConfig(env(map[string]string{"MCP_OAUTH_ENABLED": "false"})); err != nil || cfg.OAuth.Enabled {
		t.Fatalf("off = %+v, %v", cfg.OAuth, err)
	}
	for _, bad := range []map[string]string{{"MCP_OAUTH_ENABLED": "maybe"}, {"MCP_OAUTH_CLIENT_ID": `a"b`},
		{"MCP_OAUTH_AUDIENCE": strings.Repeat("x", 81)}} {
		if _, err := LoadConfig(env(bad)); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
}

// downVerifier is a provider whose keys cannot be fetched (discovery or JWKS unreachable).
type downVerifier struct{}

func (downVerifier) Verify(context.Context, string) (httpx.Claims, error) {
	return httpx.Claims{}, httpx.ErrProviderUnavailable
}

// An unreachable provider is a 503 with Retry-After, and it never counts against the client's
// failed-authentication bucket: when the provider is back, the same client gets in at once.
func TestOAuthProviderDownIsNotAFailedSignIn(t *testing.T) {
	e := newOAuthEnv(t)
	ep := NewEndpoint(e.auth, testTools(t, e.props), testPolicy, Limits{}, "test", discard).WithOps(testOps(t)).
		WithOAuth(OAuth{Verifier: downVerifier{}, Members: fakeMembers{subA: e.a.Scope},
			Issuer: testIssuer, PublicOrigin: testOrigin, ClientID: testOAuthAud}, e.accounts)
	srv := httptest.NewServer(ep)
	t.Cleanup(srv.Close)
	token := e.idp.sign(t, mcpClaims(subA))
	for i := range failedAuthBurst + 5 {
		resp := post(t, srv.URL+Path, "Bearer "+token)
		if resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get("Retry-After") == "" {
			t.Fatalf("request %d with the provider down: %d %v", i, resp.StatusCode, resp.Header)
		}
	}
	if resp := post(t, srv.URL+Path, "Bearer lhmcp_a"); resp.StatusCode != http.StatusOK {
		t.Fatalf("a personal token after the outage: %d, want 200 (the outage was counted as failures)", resp.StatusCode)
	}
}
