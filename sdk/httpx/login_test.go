package httpx

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/crypto"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

const testOrigin = "https://app.example.test"

// memSessions is an httpx.SessionStore in memory that counts lookups.
type memSessions struct {
	mu      sync.Mutex
	m       map[string]memSession
	lookups int
}

type memSession struct {
	ns NewSession
	sc scope.Scope
}

func (s *memSessions) CreateSession(_ context.Context, ns NewSession) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[string]memSession{}
	}
	s.m[string(ns.IDHash)] = memSession{ns: ns, sc: scope.Scope{UserID: ns.UserID, HouseholdID: testHousehold}}
	return nil
}

func (s *memSessions) LookupSession(_ context.Context, h []byte) (Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lookups++
	e, ok := s.m[string(h)]
	if !ok {
		return Session{}, ErrNoSession
	}
	return Session{Scope: e.sc, Subject: "idp-sub-1", Email: "anna@example.test", ExpiresAt: e.ns.ExpiresAt}, nil
}

func (s *memSessions) DeleteSession(_ context.Context, h []byte) (Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.m[string(h)]
	if !ok {
		return Session{}, ErrNoSession
	}
	delete(s.m, string(h))
	return Session{Scope: e.sc, ExpiresAt: e.ns.ExpiresAt, IDToken: e.ns.IDToken}, nil
}

func (s *memSessions) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.m)
}

var testHousehold = uuid.New()

type loginHarness struct {
	t      *testing.T
	idp    *fakeIdP
	login  *Login
	mux    *http.ServeMux
	store  *memSessions
	users  *fakeResolver
	member scope.Scope
	now    time.Time
}

func newLoginHarness(t *testing.T, mut func(*LoginConfig)) *loginHarness {
	t.Helper()
	f := newFakeIdP(t)
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	sealer, err := crypto.NewSealer(map[string][]byte{"k1": key}, "k1")
	if err != nil {
		t.Fatal(err)
	}
	h := &loginHarness{t: t, idp: f, store: &memSessions{}, now: time.Now()}
	h.member = scope.Scope{UserID: uuid.New(), HouseholdID: testHousehold}
	h.users = &fakeResolver{scope: h.member}
	v := discoveryVerifier(t, f, nil)
	cfg := LoginConfig{Issuer: f.issuer(), ClientID: "lifeholder", Scopes: []string{"openid", "email", "profile"},
		PublicOrigin: testOrigin, SessionTTL: 12 * time.Hour, RequiredRole: "lifeholder",
		Discovery: v.keys.discovery, Verifier: v, Sessions: h.store, Users: h.users, Sealer: sealer,
		HTTPClient: f.srv.Client(), Logger: quietLogger(), Now: func() time.Time { return h.now }}
	if mut != nil {
		mut(&cfg)
	}
	h.login, err = NewLogin(cfg)
	if err != nil {
		t.Fatal(err)
	}
	h.mux = http.NewServeMux()
	h.login.Mount(h.mux)
	h.mux.Handle("GET /api/me", Authenticate(v, h.users, quietLogger(), WithSessions(h.login))(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s, ok := RequireScope(w, r)
			if ok {
				_, _ = w.Write([]byte(s.UserID.String()))
			}
		})))
	return h
}

func (h *loginHarness) serve(method, target string, header http.Header, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	h.t.Helper()
	r := httptest.NewRequest(method, target, nil)
	for k, v := range header {
		r.Header[k] = v
	}
	for _, c := range cookies {
		if c != nil {
			r.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value})
		}
	}
	rr := httptest.NewRecorder()
	h.mux.ServeHTTP(rr, r)
	return rr
}

func cookieNamed(rr *httptest.ResponseRecorder, prefix string) *http.Cookie {
	for _, c := range rr.Result().Cookies() {
		if strings.HasPrefix(c.Name, prefix) && c.MaxAge >= 0 && c.Value != "" {
			return c
		}
	}
	return nil
}

// start runs /auth/login and returns the authorization URL and the login cookie.
func (h *loginHarness) start(returnTo string) (*url.URL, *http.Cookie) {
	h.t.Helper()
	target := LoginPath
	if returnTo != "" {
		target += "?return_to=" + url.QueryEscape(returnTo)
	}
	rr := h.serve(http.MethodGet, target, nil)
	if rr.Code != http.StatusFound {
		h.t.Fatalf("login: %d %s", rr.Code, rr.Body.String())
	}
	u, err := url.Parse(rr.Header().Get("Location"))
	if err != nil {
		h.t.Fatal(err)
	}
	c := cookieNamed(rr, "__Host-lifeholder_login_")
	if c == nil {
		h.t.Fatalf("no login cookie: %v", rr.Result().Cookies())
	}
	return u, c
}

// authorize passes the authorization request to the fake provider, which signs in at once and
// answers with the redirect back to the app.
func (h *loginHarness) authorize(u *url.URL) *url.URL {
	h.t.Helper()
	client := *h.idp.srv.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Get(u.String())
	if err != nil {
		h.t.Fatal(err)
	}
	_ = resp.Body.Close()
	back, err := url.Parse(resp.Header.Get("Location"))
	if err != nil || resp.StatusCode != http.StatusFound {
		h.t.Fatalf("authorize: %d %v", resp.StatusCode, err)
	}
	return back
}

func (h *loginHarness) callback(back *url.URL, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	h.t.Helper()
	if !strings.HasPrefix(back.String(), testOrigin+CallbackPath) {
		h.t.Fatalf("redirect URI = %s", back)
	}
	return h.serve(http.MethodGet, back.RequestURI(), nil, cookies...)
}

// signIn runs the whole flow and returns the session cookie.
func (h *loginHarness) signIn() *http.Cookie {
	h.t.Helper()
	u, lc := h.start("/finance?tab=review")
	rr := h.callback(h.authorize(u), lc)
	if rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != "/finance?tab=review" {
		h.t.Fatalf("callback: %d %q %s", rr.Code, rr.Header().Get("Location"), rr.Body.String())
	}
	c := cookieNamed(rr, "__Host-lifeholder_session")
	if c == nil {
		h.t.Fatalf("no session cookie: %v", rr.Result().Cookies())
	}
	return c
}

func TestLoginFlow(t *testing.T) {
	h := newLoginHarness(t, nil)
	u, lc := h.start("/finance?tab=review")
	q := u.Query()
	if q.Get("response_type") != "code" || q.Get("client_id") != "lifeholder" || q.Get("redirect_uri") != testOrigin+CallbackPath ||
		q.Get("code_challenge_method") != "S256" || len(q.Get("code_challenge")) != 43 || len(q.Get("state")) < 40 ||
		len(q.Get("nonce")) < 40 || q.Get("scope") != "openid email profile" || q.Get("state") == q.Get("nonce") {
		t.Fatalf("authorization request = %v", q)
	}
	if !lc.HttpOnly || !lc.Secure || lc.SameSite != http.SameSiteLaxMode || lc.Path != "/" || lc.Domain != "" || lc.MaxAge != 600 {
		t.Fatalf("login cookie = %+v", lc)
	}
	if strings.Contains(lc.Value, q.Get("nonce")) || strings.Contains(lc.Value, q.Get("state")[loginCookieKey:]) {
		t.Fatal("the login cookie is not sealed")
	}
	back := h.authorize(u)
	rr := h.callback(back, lc)
	if rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != "/finance?tab=review" {
		t.Fatalf("callback: %d %q %s", rr.Code, rr.Header().Get("Location"), rr.Body.String())
	}
	sc := cookieNamed(rr, "__Host-lifeholder_session")
	if sc == nil || !sc.HttpOnly || !sc.Secure || sc.SameSite != http.SameSiteLaxMode || sc.Path != "/" ||
		sc.MaxAge != int((12*time.Hour).Seconds()) || sc.Domain != "" {
		t.Fatalf("session cookie = %+v", sc)
	}
	var cleared bool
	for _, c := range rr.Result().Cookies() {
		cleared = cleared || (c.Name == lc.Name && c.MaxAge < 0)
	}
	if !cleared {
		t.Fatal("the login cookie was not cleared")
	}
	if got := h.users.got; got.Subject != "idp-sub-1" || got.Email != "anna@example.test" || !got.EmailVerified || got.Name != "Anna" {
		t.Fatalf("claims to resolve = %+v", got)
	}
	if h.store.count() != 1 {
		t.Fatalf("sessions = %d", h.store.count())
	}
	// The session cookie authenticates the API.
	if rr := h.serve(http.MethodGet, "/api/me", nil, sc); rr.Code != 200 || rr.Body.String() != h.member.UserID.String() {
		t.Fatalf("api with session: %d %s", rr.Code, rr.Body.String())
	}
	// A code works once: replaying the callback, even with the login cookie the browser was told
	// to drop, does not sign in again.
	if rr := h.callback(back, lc); rr.Code == http.StatusSeeOther || h.store.count() != 1 {
		t.Fatalf("callback replayed: %d", rr.Code)
	}
}

// TestLoginSecondSignInReplacesSession: signing in again ends the old session (no fixation).
func TestLoginSecondSignInReplacesSession(t *testing.T) {
	h := newLoginHarness(t, nil)
	first := h.signIn()
	u, lc := h.start("")
	rr := h.callback(h.authorize(u), lc, first)
	if rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != "/" {
		t.Fatalf("second sign-in: %d %q", rr.Code, rr.Header().Get("Location"))
	}
	if h.store.count() != 1 {
		t.Fatalf("sessions after a second sign-in = %d, want 1", h.store.count())
	}
	if rr := h.serve(http.MethodGet, "/api/me", nil, first); rr.Code != http.StatusUnauthorized {
		t.Fatalf("old session: %d", rr.Code)
	}
}

func TestLoginConfidentialClient(t *testing.T) {
	for _, methods := range [][]string{{"client_secret_basic"}, {"client_secret_post"}, nil} {
		t.Run(strings.Join(methods, ","), func(t *testing.T) {
			h := newLoginHarness(t, func(c *LoginConfig) { c.ClientSecret = "s3cret" })
			h.idp.secret = "s3cret"
			if methods != nil {
				h.idp.discovery = map[string]any{"token_endpoint_auth_methods_supported": methods}
			}
			h.signIn()
		})
	}
	// The wrong secret: the provider refuses the code.
	h := newLoginHarness(t, func(c *LoginConfig) { c.ClientSecret = "wrong" })
	h.idp.secret = "s3cret"
	u, lc := h.start("")
	if rr := h.callback(h.authorize(u), lc); rr.Code != http.StatusBadGateway {
		t.Fatalf("wrong secret: %d", rr.Code)
	}
	// A public client against a provider that wants a secret: refused as well.
	h = newLoginHarness(t, nil)
	h.idp.secret = "s3cret"
	u, lc = h.start("")
	if rr := h.callback(h.authorize(u), lc); rr.Code != http.StatusBadGateway {
		t.Fatalf("public client, secret wanted: %d", rr.Code)
	}
}

func TestLoginRejectsBadState(t *testing.T) {
	h := newLoginHarness(t, nil)
	u, lc := h.start("")
	back := h.authorize(u)

	// No login cookie (another browser).
	if rr := h.callback(back); rr.Code != http.StatusBadRequest {
		t.Fatalf("no cookie: %d", rr.Code)
	}
	// The cookie of another sign-in under this state's name: sealed for another state.
	u2, lc2 := h.start("")
	_ = u2
	swapped := &http.Cookie{Name: lc.Name, Value: lc2.Value}
	if rr := h.callback(back, swapped); rr.Code != http.StatusBadRequest {
		t.Fatalf("swapped cookie: %d", rr.Code)
	}
	// A state that names no sign-in.
	forged := *back
	q := forged.Query()
	q.Set("state", strings.Repeat("A", 43))
	forged.RawQuery = q.Encode()
	if rr := h.callback(&forged, lc); rr.Code != http.StatusBadRequest {
		t.Fatalf("forged state: %d", rr.Code)
	}
	// The same sealed cookie under a __Secure- name, which a sibling app on the same site could set
	// for the parent domain (planting a sign-in it started itself): not the login's cookie.
	planted := &http.Cookie{Name: strings.Replace(lc.Name, "__Host-", "__Secure-", 1), Value: lc.Value}
	if rr := h.callback(back, planted); rr.Code != http.StatusBadRequest {
		t.Fatalf("cookie under a __Secure- name: %d", rr.Code)
	}
	// Ten minutes later the sign-in has expired.
	u3, lc3 := h.start("")
	h.now = h.now.Add(11 * time.Minute)
	if rr := h.callback(h.authorize(u3), lc3); rr.Code != http.StatusBadRequest {
		t.Fatalf("expired sign-in: %d", rr.Code)
	}
	if h.store.count() != 0 {
		t.Fatal("a session was created")
	}
}

// TestLoginPKCEBindsTheCode: a code issued for one sign-in cannot be redeemed by another (its own
// verifier does not match the challenge the code was issued for).
func TestLoginPKCEBindsTheCode(t *testing.T) {
	h := newLoginHarness(t, nil)
	uA, lcA := h.start("")
	uB, _ := h.start("")
	backB := h.authorize(uB)
	// Callback with A's state and cookie but B's code.
	q := backB.Query()
	q.Set("state", uA.Query().Get("state"))
	backB.RawQuery = q.Encode()
	if rr := h.callback(backB, lcA); rr.Code != http.StatusBadGateway {
		t.Fatalf("code of another sign-in: %d", rr.Code)
	}
	if h.store.count() != 0 {
		t.Fatal("a session was created")
	}
}

func TestLoginRejectsBadIDToken(t *testing.T) {
	stranger, _ := rsa.GenerateKey(rand.Reader, 2048)
	tests := []struct {
		name string
		mut  func(c jwt.MapClaims)
		sign func(f *fakeIdP, c jwt.MapClaims) string
	}{
		{"nonce of another sign-in", func(c jwt.MapClaims) { c["nonce"] = "other" }, nil},
		{"no nonce", func(c jwt.MapClaims) { delete(c, "nonce") }, nil},
		{"wrong audience", func(c jwt.MapClaims) { c["aud"] = "grafana" }, nil},
		{"several audiences, no azp", func(c jwt.MapClaims) { c["aud"] = []string{"lifeholder", "grafana"}; delete(c, "azp") }, nil},
		{"azp of another client", func(c jwt.MapClaims) { c["azp"] = "grafana" }, nil},
		{"wrong issuer", func(c jwt.MapClaims) { c["iss"] = "https://evil.example.test" }, nil},
		{"expired", func(c jwt.MapClaims) { c["exp"] = time.Now().Add(-time.Hour).Unix() }, nil},
		{"no sub", func(c jwt.MapClaims) { delete(c, "sub") }, nil},
		{"unknown key", func(jwt.MapClaims) {}, func(_ *fakeIdP, c jwt.MapClaims) string {
			tok := jwt.NewWithClaims(jwt.SigningMethodRS256, c)
			tok.Header["kid"] = "k9"
			s, _ := tok.SignedString(stranger)
			return s
		}},
		{"hmac", func(jwt.MapClaims) {}, func(_ *fakeIdP, c jwt.MapClaims) string {
			tok := jwt.NewWithClaims(jwt.SigningMethodHS256, c)
			tok.Header["kid"] = "k1"
			s, _ := tok.SignedString([]byte("client-secret"))
			return s
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := newLoginHarness(t, nil)
			h.idp.idClaims = func(req authRequest) jwt.MapClaims {
				c := h.idp.defaultIDClaims(req)
				tc.mut(c)
				return c
			}
			if tc.sign != nil {
				h.idp.forge = func(c jwt.MapClaims) string { return tc.sign(h.idp, c) }
			}
			u, lc := h.start("")
			if rr := h.callback(h.authorize(u), lc); rr.Code != http.StatusUnauthorized {
				t.Fatalf("code = %d, want 401: %s", rr.Code, rr.Body.String())
			}
			if h.store.count() != 0 {
				t.Fatal("a session was created")
			}
		})
	}
}

func TestLoginRoles(t *testing.T) {
	noRoles := func(h *loginHarness) func(req authRequest) jwt.MapClaims {
		return func(req authRequest) jwt.MapClaims {
			c := h.idp.defaultIDClaims(req)
			delete(c, "realm_access")
			return c
		}
	}
	// Keycloak's default: the roles are in the access token only.
	h := newLoginHarness(t, nil)
	h.idp.idClaims = noRoles(h)
	h.idp.accessTok = func(authRequest) string { return h.idp.sign(h.idp.accessClaims()) }
	h.signIn()

	// Neither token has the role: refused.
	h = newLoginHarness(t, nil)
	h.idp.idClaims = noRoles(h)
	u, lc := h.start("")
	if rr := h.callback(h.authorize(u), lc); rr.Code != http.StatusForbidden {
		t.Fatalf("no role, opaque access token: %d", rr.Code)
	}
	// An access token of another issuer does not count.
	h = newLoginHarness(t, nil)
	h.idp.idClaims = noRoles(h)
	h.idp.accessTok = func(authRequest) string {
		c := h.idp.accessClaims()
		c["iss"] = "https://evil.example.test"
		return h.idp.sign(c)
	}
	u, lc = h.start("")
	if rr := h.callback(h.authorize(u), lc); rr.Code != http.StatusForbidden {
		t.Fatalf("roles from another issuer's token: %d", rr.Code)
	}
	// The ID token has the claim but not the role: the access token is not asked.
	h = newLoginHarness(t, nil)
	h.idp.idClaims = func(req authRequest) jwt.MapClaims {
		c := h.idp.defaultIDClaims(req)
		c["realm_access"] = map[string]any{"roles": []string{"audio-api"}}
		return c
	}
	h.idp.accessTok = func(authRequest) string { return h.idp.sign(h.idp.accessClaims()) }
	u, lc = h.start("")
	if rr := h.callback(h.authorize(u), lc); rr.Code != http.StatusForbidden {
		t.Fatalf("role missing in the ID token: %d", rr.Code)
	}
	// A flat groups claim.
	h = newLoginHarness(t, func(c *LoginConfig) { c.RolesClaim = "groups" })
	h.idp.idClaims = func(req authRequest) jwt.MapClaims {
		c := noRoles(h)(req)
		c["groups"] = []string{"family", "lifeholder"}
		return c
	}
	h.signIn()
	// No role check at all (OIDC_REQUIRED_ROLE=none).
	h = newLoginHarness(t, func(c *LoginConfig) { c.NoRoleCheck, c.RequiredRole = true, "" })
	h.idp.idClaims = noRoles(h)
	h.signIn()
}

func TestLoginNotAMember(t *testing.T) {
	h := newLoginHarness(t, nil)
	h.users.err = ErrUnknownUser
	u, lc := h.start("")
	rr := h.callback(h.authorize(u), lc)
	if rr.Code != http.StatusForbidden || !strings.Contains(rr.Body.String(), "not a member") {
		t.Fatalf("stranger: %d %s", rr.Code, rr.Body.String())
	}
	if h.store.count() != 0 {
		t.Fatal("a session was created for a stranger")
	}
}

func TestLoginProviderError(t *testing.T) {
	h := newLoginHarness(t, nil)
	u, lc := h.start("")
	back := h.authorize(u)
	q := back.Query()
	q.Del("code")
	q.Set("error", "access_denied")
	q.Set("error_description", "<script>alert(1)</script>")
	back.RawQuery = q.Encode()
	rr := h.callback(back, lc)
	if rr.Code != http.StatusForbidden || !strings.Contains(rr.Body.String(), "access_denied") || strings.Contains(rr.Body.String(), "<script>") {
		t.Fatalf("provider error: %d %s", rr.Code, rr.Body.String())
	}
}

func TestLoginNeedsPKCE(t *testing.T) {
	h := newLoginHarness(t, nil)
	h.idp.discovery = map[string]any{"code_challenge_methods_supported": []string{"plain"}}
	if rr := h.serve(http.MethodGet, LoginPath, nil); rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("provider without S256: %d", rr.Code)
	}
}

func TestLoginProviderDown(t *testing.T) {
	h := newLoginHarness(t, nil)
	h.idp.setDown(true)
	if rr := h.serve(http.MethodGet, LoginPath, nil); rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("provider down: %d", rr.Code)
	}
}

func TestSessionCookie(t *testing.T) {
	h := newLoginHarness(t, nil)
	sc := h.signIn()
	lookups := h.store.lookups
	// A cookie this app did not seal never reaches the store.
	for _, v := range []string{"garbage", "v1:k1:AAAA:BBBB", sc.Value[:len(sc.Value)-2] + "xx"} {
		if rr := h.serve(http.MethodGet, "/api/me", nil, &http.Cookie{Name: sc.Name, Value: v}); rr.Code != http.StatusUnauthorized {
			t.Fatalf("forged cookie %q: %d", v, rr.Code)
		}
	}
	if h.store.lookups != lookups {
		t.Fatal("a forged cookie was looked up")
	}
	// A bearer token wins over the cookie.
	hdr := http.Header{"Authorization": {"Bearer x.y.z"}}
	if rr := h.serve(http.MethodGet, "/api/me", hdr, sc); rr.Code != http.StatusUnauthorized {
		t.Fatalf("bad bearer with a good cookie: %d", rr.Code)
	}
	// After the session's lifetime it is gone.
	h.now = h.now.Add(13 * time.Hour)
	if rr := h.serve(http.MethodGet, "/api/me", nil, sc); rr.Code != http.StatusUnauthorized {
		t.Fatalf("expired session: %d", rr.Code)
	}
}

func TestLogout(t *testing.T) {
	h := newLoginHarness(t, nil)
	sc := h.signIn()

	// Another site cannot sign people out.
	for _, site := range []string{"cross-site", "same-site"} {
		rr := h.serve(http.MethodGet, LogoutPath, http.Header{"Sec-Fetch-Site": {site}}, sc)
		if rr.Code != http.StatusSeeOther || rr.Header().Get("Location") != "/" {
			t.Fatalf("logout from %s: %d %q", site, rr.Code, rr.Header().Get("Location"))
		}
	}
	if rr := h.serve(http.MethodGet, "/api/me", nil, sc); rr.Code != 200 {
		t.Fatalf("session after a refused logout: %d", rr.Code)
	}

	rr := h.serve(http.MethodGet, LogoutPath, http.Header{"Sec-Fetch-Site": {"same-origin"}}, sc)
	if rr.Code != http.StatusSeeOther {
		t.Fatalf("logout: %d %s", rr.Code, rr.Body.String())
	}
	end, err := url.Parse(rr.Header().Get("Location"))
	if err != nil || end.Path != "/logout" || end.Query().Get("client_id") != "lifeholder" ||
		end.Query().Get("post_logout_redirect_uri") != testOrigin+"/" || strings.Count(end.Query().Get("id_token_hint"), ".") != 2 {
		t.Fatalf("end session redirect = %v", end)
	}
	var cleared bool
	for _, c := range rr.Result().Cookies() {
		cleared = cleared || (c.Name == sc.Name && c.MaxAge < 0)
	}
	if !cleared || h.store.count() != 0 {
		t.Fatalf("cookie cleared %v, sessions %d", cleared, h.store.count())
	}
	if rr := h.serve(http.MethodGet, "/api/me", nil, sc); rr.Code != http.StatusUnauthorized {
		t.Fatalf("session after logout: %d", rr.Code)
	}

	// A provider without end_session_endpoint: the app's own page.
	h = newLoginHarness(t, nil)
	h.idp.discovery = map[string]any{"end_session_endpoint": nil}
	sc = h.signIn()
	rr = h.serve(http.MethodGet, LogoutPath, nil, sc)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "signed out") || h.store.count() != 0 {
		t.Fatalf("logout without end_session: %d %s", rr.Code, rr.Body.String())
	}
}

func TestSafeReturn(t *testing.T) {
	for in, want := range map[string]string{
		"":                                     "/",
		"/finance?tab=review#x":                "/finance?tab=review#x",
		"//evil.test/x":                        "/",
		"/\\evil.test":                         "/",
		"https://evil.test/":                   "/",
		"evil.test":                            "/",
		"/auth/login":                          "/",
		"/auth/callback?code=1":                "/",
		"/x/../auth/logout":                    "/",
		"/%2e%2e/auth/login":                   "/",
		"/./auth/callback":                     "/",
		"/auth":                                "/",
		"/authors/x":                           "/authors/x",
		"/ok\r\nSet-Cookie: x=1":               "/",
		"/" + strings.Repeat("a", maxReturnTo): "/",
	} {
		if got := safeReturn(in); got != want {
			t.Errorf("safeReturn(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNewLoginValidates(t *testing.T) {
	h := newLoginHarness(t, nil)
	cfg := h.login.cfg
	for name, mut := range map[string]func(*LoginConfig){
		"no openid":   func(c *LoginConfig) { c.Scopes = []string{"email"} },
		"no sessions": func(c *LoginConfig) { c.Sessions = nil },
		"no role":     func(c *LoginConfig) { c.RequiredRole = "" },
		"no ttl":      func(c *LoginConfig) { c.SessionTTL = 0 },
		"bad origin":  func(c *LoginConfig) { c.PublicOrigin = "app.example.test" },
	} {
		c := cfg
		mut(&c)
		if _, err := NewLogin(c); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// Plain http (loopback, config allows nothing else): cookies without the Secure prefixes.
	c := cfg
	c.PublicOrigin = "http://localhost:8080"
	l, err := NewLogin(c)
	if err != nil || l.secure || l.cookie.name != "lifeholder_session" {
		t.Fatalf("http login: %v %+v", err, l)
	}
}

func TestAuthConfigHandler(t *testing.T) {
	rr := httptest.NewRecorder()
	AuthConfigHandler(AuthInfo{Mode: "login", LoginURL: LoginPath, LogoutURL: LogoutPath, ProviderName: "Example ID"}).
		ServeHTTP(rr, httptest.NewRequest(http.MethodGet, AuthConfigPath, nil))
	var got map[string]string
	if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil || rr.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%v %v", err, rr.Header())
	}
	if got["mode"] != "login" || got["login_url"] != "/auth/login" || got["logout_url"] != "/auth/logout" || got["provider_name"] != "Example ID" {
		t.Fatalf("auth config = %v", got)
	}
}
