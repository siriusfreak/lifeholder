package httpx

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// fakeIdP is an OpenID provider for the tests: discovery, a JWKS whose keys can rotate, an
// authorization endpoint that remembers the request, and a token endpoint that checks the code,
// the PKCE verifier, the redirect URI and (for a confidential client) the client secret.
type fakeIdP struct {
	t   *testing.T
	srv *httptest.Server

	mu         sync.Mutex
	keys       map[string]*rsa.PrivateKey // kid -> key, all published
	signKID    string
	jwksHits   int
	discovery  map[string]any // overrides of the discovery document
	down       bool           // every endpoint answers 503
	secret     string         // client secret the token endpoint wants; "" = public client
	codes      map[string]authRequest
	idClaims   func(req authRequest) jwt.MapClaims // claims of the ID token issued for a code
	accessTok  func(req authRequest) string        // the access token issued for a code
	forge      func(c jwt.MapClaims) string        // signs the ID token instead of the published key
	tokenCalls int
}

type authRequest struct {
	clientID, redirectURI, challenge, method, nonce, state string
}

func newFakeIdP(t *testing.T) *fakeIdP {
	t.Helper()
	f := &fakeIdP{t: t, keys: map[string]*rsa.PrivateKey{}, codes: map[string]authRequest{}}
	f.rotate("k1")
	mux := http.NewServeMux()
	mux.HandleFunc("GET /realms/test/.well-known/openid-configuration", f.serveDiscovery)
	mux.HandleFunc("GET /jwks", f.serveJWKS)
	mux.HandleFunc("GET /authorize", f.serveAuthorize)
	mux.HandleFunc("POST /token", f.serveToken)
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		down := f.down
		f.mu.Unlock()
		if down {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeIdP) issuer() string { return f.srv.URL + "/realms/test" }

// rotate publishes a new key under kid and signs with it from now on; old keys stay published.
func (f *fakeIdP) rotate(kid string) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		f.t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys[kid], f.signKID = key, kid
}

func (f *fakeIdP) setDown(down bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.down = down
}

func (f *fakeIdP) serveDiscovery(w http.ResponseWriter, _ *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	doc := map[string]any{
		"issuer":                                f.issuer(),
		"authorization_endpoint":                f.srv.URL + "/authorize",
		"token_endpoint":                        f.srv.URL + "/token",
		"jwks_uri":                              f.srv.URL + "/jwks",
		"end_session_endpoint":                  f.srv.URL + "/logout",
		"code_challenge_methods_supported":      []string{"plain", "S256"},
		"token_endpoint_auth_methods_supported": []string{"client_secret_basic", "client_secret_post"},
	}
	for k, v := range f.discovery {
		if v == nil {
			delete(doc, k)
		} else {
			doc[k] = v
		}
	}
	_ = json.NewEncoder(w).Encode(doc)
}

func (f *fakeIdP) serveJWKS(w http.ResponseWriter, _ *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.jwksHits++
	b64 := base64.RawURLEncoding.EncodeToString
	keys := []map[string]string{}
	for kid, k := range f.keys {
		keys = append(keys, map[string]string{"kty": "RSA", "kid": kid, "use": "sig", "alg": "RS256",
			"n": b64(k.N.Bytes()), "e": b64(big.NewInt(int64(k.E)).Bytes())})
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"keys": keys})
}

// serveAuthorize logs the person in at once: it issues a code for the request and redirects back.
func (f *fakeIdP) serveAuthorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f.mu.Lock()
	code := "code-" + rand.Text()
	f.codes[code] = authRequest{clientID: q.Get("client_id"), redirectURI: q.Get("redirect_uri"),
		challenge: q.Get("code_challenge"), method: q.Get("code_challenge_method"), nonce: q.Get("nonce"), state: q.Get("state")}
	f.mu.Unlock()
	back, _ := url.Parse(q.Get("redirect_uri"))
	v := back.Query()
	v.Set("code", code)
	v.Set("state", q.Get("state"))
	back.RawQuery = v.Encode()
	http.Redirect(w, r, back.String(), http.StatusFound)
}

func (f *fakeIdP) serveToken(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	f.tokenCalls++
	req, ok := f.codes[r.PostForm.Get("code")]
	delete(f.codes, r.PostForm.Get("code")) // a code works once
	secret := f.secret
	f.mu.Unlock()
	fail := func(e string) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": e})
	}
	clientID, gotSecret, basic := r.BasicAuth()
	if basic {
		clientID, _ = url.QueryUnescape(clientID)
		gotSecret, _ = url.QueryUnescape(gotSecret)
	} else {
		clientID, gotSecret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}
	switch {
	case r.PostForm.Get("grant_type") != "authorization_code" || !ok:
		fail("invalid_grant")
		return
	case secret != "" && gotSecret != secret, clientID != req.clientID:
		fail("invalid_client")
		return
	case r.PostForm.Get("redirect_uri") != req.redirectURI:
		fail("invalid_grant")
		return
	}
	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	if req.method != "S256" || base64.RawURLEncoding.EncodeToString(sum[:]) != req.challenge {
		fail("invalid_grant") // PKCE
		return
	}
	claims := f.defaultIDClaims(req)
	if f.idClaims != nil {
		claims = f.idClaims(req)
	}
	access := "opaque-access-token"
	if f.accessTok != nil {
		access = f.accessTok(req)
	}
	idToken := f.sign(claims)
	if f.forge != nil {
		idToken = f.forge(claims)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"access_token": access, "token_type": "Bearer", "expires_in": 300,
		"id_token": idToken})
}

func (f *fakeIdP) defaultIDClaims(req authRequest) jwt.MapClaims {
	now := time.Now()
	return jwt.MapClaims{"iss": f.issuer(), "aud": req.clientID, "azp": req.clientID, "sub": "idp-sub-1",
		"email": "Anna@Example.test", "email_verified": true, "name": "Anna", "nonce": req.nonce,
		"iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(),
		"realm_access": map[string]any{"roles": []string{"lifeholder"}}}
}

// sign signs claims with the current key.
func (f *fakeIdP) sign(claims jwt.MapClaims) string {
	f.mu.Lock()
	key, kid := f.keys[f.signKID], f.signKID
	f.mu.Unlock()
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	tok.Header["kid"] = kid
	s, err := tok.SignedString(key)
	if err != nil {
		f.t.Fatal(err)
	}
	return s
}

// accessClaims are a Keycloak-shaped access token of the app's client.
func (f *fakeIdP) accessClaims() jwt.MapClaims {
	now := time.Now()
	return jwt.MapClaims{"iss": f.issuer(), "aud": "lifeholder", "azp": "lifeholder", "sub": "idp-sub-1",
		"email": "anna@example.test", "email_verified": true, "iat": now.Unix(), "exp": now.Add(5 * time.Minute).Unix(),
		"realm_access": map[string]any{"roles": []string{"lifeholder"}}}
}

func (f *fakeIdP) jwksCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.jwksHits
}
