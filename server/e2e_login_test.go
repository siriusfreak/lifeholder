package server

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/httpx"
)

// loginIdP is an OpenID provider for AUTH_MODE=login: discovery, JWKS, an authorization endpoint
// that signs in whoever is set as next, a token endpoint that checks the confidential client's
// secret and PKCE, and an end_session_endpoint. As Keycloak does by default, the realm role is in
// the access token only, not in the ID token.
type loginIdP struct {
	srv *httptest.Server
	key *rsa.PrivateKey

	mu    sync.Mutex
	next  struct{ sub, email string }
	codes map[string]map[string]string
}

const (
	loginOrigin = "https://lifeholder.test"
	loginSecret = "e2e-client-secret"
)

func newLoginIdP(t *testing.T) *loginIdP {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &loginIdP{key: key, codes: map[string]map[string]string{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"issuer": f.srv.URL, "authorization_endpoint": f.srv.URL + "/auth",
			"token_endpoint": f.srv.URL + "/token", "jwks_uri": f.srv.URL + "/certs", "end_session_endpoint": f.srv.URL + "/logout",
			"code_challenge_methods_supported": []string{"S256"}, "token_endpoint_auth_methods_supported": []string{"client_secret_basic"}})
	})
	mux.HandleFunc("GET /certs", func(w http.ResponseWriter, _ *http.Request) {
		b64 := base64.RawURLEncoding.EncodeToString
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{"kty": "RSA", "kid": "k1", "use": "sig",
			"alg": "RS256", "n": b64(key.N.Bytes()), "e": b64(big.NewInt(int64(key.E)).Bytes())}}})
	})
	mux.HandleFunc("GET /auth", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		f.mu.Lock()
		code := rand.Text()
		f.codes[code] = map[string]string{"sub": f.next.sub, "email": f.next.email, "nonce": q.Get("nonce"),
			"challenge": q.Get("code_challenge"), "redirect_uri": q.Get("redirect_uri"), "client_id": q.Get("client_id")}
		f.mu.Unlock()
		http.Redirect(w, r, q.Get("redirect_uri")+"?code="+url.QueryEscape(code)+"&state="+url.QueryEscape(q.Get("state")), http.StatusFound)
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.mu.Lock()
		c, ok := f.codes[r.PostForm.Get("code")]
		delete(f.codes, r.PostForm.Get("code"))
		f.mu.Unlock()
		id, secret, _ := r.BasicAuth()
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if !ok || id != "lifeholder" || secret != loginSecret || c["redirect_uri"] != r.PostForm.Get("redirect_uri") ||
			base64.RawURLEncoding.EncodeToString(sum[:]) != c["challenge"] {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":"invalid_grant"}`)
			return
		}
		now := time.Now()
		idTok := f.sign(t, jwt.MapClaims{"iss": f.srv.URL, "aud": "lifeholder", "azp": "lifeholder", "sub": c["sub"],
			"email": c["email"], "email_verified": true, "name": "E2E", "nonce": c["nonce"], "iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix()})
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": f.access(t, c["sub"], c["email"]), "token_type": "Bearer",
			"expires_in": 300, "id_token": idTok})
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *loginIdP) sign(t testing.TB, claims jwt.MapClaims) string {
	t.Helper()
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	tok.Header["kid"] = "k1"
	s, err := tok.SignedString(f.key)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// access is a Keycloak-shaped access token of the app's client, with the realm role.
func (f *loginIdP) access(t testing.TB, sub, email string) string {
	now := time.Now()
	return f.sign(t, jwt.MapClaims{"iss": f.srv.URL, "aud": "lifeholder", "azp": "lifeholder", "sub": sub, "email": email,
		"email_verified": true, "iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(),
		"realm_access": map[string]any{"roles": []string{"lifeholder"}}})
}

// browser keeps cookies by hand (the app is served over http in the test, its origin is https) and
// never follows redirects.
type browser struct {
	t       *testing.T
	base    string
	cookies map[string]*http.Cookie
}

func (b *browser) get(target string, header ...string) *http.Response {
	b.t.Helper()
	return b.send(http.MethodGet, target, nil, header...)
}

func (b *browser) send(method, target string, body io.Reader, header ...string) *http.Response {
	b.t.Helper()
	if !strings.HasPrefix(target, "http") {
		target = b.base + target
	}
	req, err := http.NewRequest(method, target, body)
	if err != nil {
		b.t.Fatal(err)
	}
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	toApp := req.URL.Host == strings.TrimPrefix(b.base, "http://")
	if toApp {
		for _, c := range b.cookies {
			req.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value})
		}
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if toApp {
		for _, c := range resp.Cookies() {
			if c.MaxAge < 0 {
				delete(b.cookies, c.Name)
			} else {
				b.cookies[c.Name] = c
			}
		}
	}
	return resp
}

// signIn runs /auth/login → provider → /auth/callback as person and returns the callback's answer.
func (b *browser) signIn(idp *loginIdP, sub, email, returnTo string) *http.Response {
	b.t.Helper()
	idp.mu.Lock()
	idp.next.sub, idp.next.email = sub, email
	idp.mu.Unlock()
	resp := b.get(httpx.LoginPath + "?return_to=" + url.QueryEscape(returnTo))
	if resp.StatusCode != http.StatusFound {
		b.t.Fatalf("login: %d", resp.StatusCode)
	}
	resp = b.get(resp.Header.Get("Location"))
	if resp.StatusCode != http.StatusFound {
		b.t.Fatalf("provider: %d", resp.StatusCode)
	}
	back, err := url.Parse(resp.Header.Get("Location"))
	if err != nil || !strings.HasPrefix(back.String(), loginOrigin+httpx.CallbackPath+"?") {
		b.t.Fatalf("redirect URI = %s", back)
	}
	return b.get(back.RequestURI())
}

// TestEndToEndLogin runs AUTH_MODE=login in the composed binary: the SPA's auth config, sign-in
// with a confidential client (PKCE, state, nonce; the role from the access token, as Keycloak puts
// it), first-login binding of oidc_sub through the verified email, the session cookie on the API
// with CSRF still enforced for unsafe requests, bearer tokens next to it, a stranger refused, and
// sign-out at the provider.
func TestEndToEndLogin(t *testing.T) {
	idp := newLoginIdP(t)
	e := newE2E(t, "AUTH_MODE", "login", "OIDC_ISSUER", idp.srv.URL, "OIDC_JWKS_URL", "", "PUBLIC_ORIGIN", loginOrigin,
		"OIDC_CLIENT_SECRET", loginSecret, "OIDC_PROVIDER_NAME", "Example ID")
	if err := e.app.start(e.ctx); err != nil {
		t.Fatal(err)
	}
	ctx := e.ctx
	anna := &browser{t: t, base: e.srv.URL, cookies: map[string]*http.Cookie{}}

	// The SPA learns the mode before anyone is signed in.
	resp, err := http.Get(e.srv.URL + httpx.AuthConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	var info httpx.AuthInfo
	err = json.NewDecoder(resp.Body).Decode(&info)
	_ = resp.Body.Close()
	if err != nil || resp.StatusCode != 200 || info != (httpx.AuthInfo{Mode: "login", LoginURL: "/auth/login", LogoutURL: "/auth/logout", ProviderName: "Example ID"}) {
		t.Fatalf("auth config: %d %+v %v", resp.StatusCode, info, err)
	}
	if r := anna.get("/api/identity/me"); r.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous: %d", r.StatusCode)
	}

	// A stranger (not in HOUSEHOLD_MEMBERS) gets no session.
	stranger := &browser{t: t, base: e.srv.URL, cookies: map[string]*http.Cookie{}}
	if r := stranger.signIn(idp, "sub-x", "x@example.test", "/"); r.StatusCode != http.StatusForbidden || len(stranger.cookies) != 0 {
		t.Fatalf("stranger: %d %v", r.StatusCode, stranger.cookies)
	}

	r := anna.signIn(idp, "sub-anna", "Anna@Example.test", "/tasks?view=open")
	if r.StatusCode != http.StatusSeeOther || r.Header.Get("Location") != "/tasks?view=open" {
		t.Fatalf("callback: %d %q", r.StatusCode, r.Header.Get("Location"))
	}
	sess := anna.cookies["__Host-lifeholder_session"]
	if sess == nil || !sess.HttpOnly || !sess.Secure || sess.SameSite != http.SameSiteLaxMode || sess.MaxAge != 12*3600 {
		t.Fatalf("session cookie = %+v (all: %v)", sess, anna.cookies)
	}
	var sub string
	if err := e.db.AsSystem(ctx, "test", func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT oidc_sub FROM users WHERE email = 'anna@example.test'`).Scan(&sub)
	}); err != nil || sub != "sub-anna" {
		t.Fatalf("bound sub = %q, %v", sub, err)
	}

	// The cookie is the session; unsafe requests still need the CSRF header and this origin.
	var me struct {
		Email string `json:"email"`
	}
	meReq := func(b *browser) int {
		req, _ := http.NewRequest(http.MethodGet, e.srv.URL+"/api/identity/me", nil)
		for _, c := range b.cookies {
			req.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value})
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		_ = json.NewDecoder(res.Body).Decode(&me)
		return res.StatusCode
	}
	if code := meReq(anna); code != 200 || me.Email != "anna@example.test" {
		t.Fatalf("me with the session: %d %+v", code, me)
	}
	task := `{"title":"login canary"}`
	if r := anna.send("POST", "/api/tasks", strings.NewReader(task), "Content-Type", "application/json",
		"Origin", loginOrigin); r.StatusCode != http.StatusForbidden {
		t.Fatalf("POST without the CSRF header: %d", r.StatusCode)
	}
	if r := anna.send("POST", "/api/tasks", strings.NewReader(task), "Content-Type", "application/json",
		"Origin", "https://sibling.lifeholder.test", httpx.CSRFHeader, "1"); r.StatusCode != http.StatusForbidden {
		t.Fatalf("POST from another origin: %d", r.StatusCode)
	}
	if r := anna.send("POST", "/api/tasks", strings.NewReader(task), "Content-Type", "text/plain",
		"Origin", loginOrigin, httpx.CSRFHeader, "1"); r.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("POST as a form would send it: %d", r.StatusCode)
	}
	if r := anna.send("POST", "/api/tasks", strings.NewReader(task), "Content-Type", "application/json",
		"Origin", loginOrigin, httpx.CSRFHeader, "1"); r.StatusCode != http.StatusCreated {
		t.Fatalf("POST from the app: %d", r.StatusCode)
	}

	// Bearer tokens (API clients, MCP) work next to the login, and bind the same way.
	boris := client{t: t, base: e.srv.URL, token: idp.access(t, "sub-boris", "boris@example.test")}
	if resp, _ := boris.do("GET", "/api/identity/me", nil, ""); resp.StatusCode != 200 {
		t.Fatalf("bearer in login mode: %d", resp.StatusCode)
	}
	if r, err := http.Get(e.srv.URL + "/.well-known/oauth-protected-resource"); err != nil || r.StatusCode != 200 {
		t.Fatalf("MCP OAuth metadata in login mode: %v %v", r, err)
	} else {
		_ = r.Body.Close()
	}

	// Sign-out ends the session here and at the provider.
	r = anna.get(httpx.LogoutPath, "Sec-Fetch-Site", "same-origin")
	end, err := url.Parse(r.Header.Get("Location"))
	if r.StatusCode != http.StatusSeeOther || err != nil || !strings.HasPrefix(end.String(), idp.srv.URL+"/logout?") ||
		end.Query().Get("post_logout_redirect_uri") != loginOrigin+"/" || end.Query().Get("id_token_hint") == "" {
		t.Fatalf("logout: %d %v", r.StatusCode, end)
	}
	if _, ok := anna.cookies["__Host-lifeholder_session"]; ok {
		t.Fatal("the session cookie was not cleared")
	}
	anna.cookies["__Host-lifeholder_session"] = sess // a copy kept from before
	if code := meReq(anna); code != http.StatusUnauthorized {
		t.Fatalf("session after sign-out: %d", code)
	}
	var left int
	if err := e.db.AsSystem(context.Background(), "test", func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM auth_sessions`).Scan(&left)
	}); err != nil || left != 0 {
		t.Fatalf("sessions left = %d, %v", left, err)
	}
}

// TestAuthConfigProxyMode: the owner's setup answers proxy with Envoy's logout path and no login
// URL (the SPA reloads and the proxy signs in).
func TestAuthConfigProxyMode(t *testing.T) {
	e := newE2E(t)
	resp, err := http.Get(e.srv.URL + httpx.AuthConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var info httpx.AuthInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil || info.Mode != "proxy" || info.LoginURL != "" ||
		info.LogoutURL != "/oauth2/logout" || info.ProviderName != "127.0.0.1" {
		t.Fatalf("proxy auth config = %+v, %v", info, err)
	}
	// No login routes in proxy mode: /auth/login is the SPA.
	r, err := http.Get(e.srv.URL + httpx.LoginPath)
	if err != nil {
		t.Fatal(err)
	}
	_ = r.Body.Close()
	if r.StatusCode != 200 || r.Request.URL.Path != httpx.LoginPath {
		t.Fatalf("/auth/login in proxy mode: %d %s", r.StatusCode, r.Request.URL)
	}
}
