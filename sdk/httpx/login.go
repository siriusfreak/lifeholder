package httpx

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/oauth2"

	"github.com/siriusfreak/lifeholder/sdk/crypto"
)

// Paths of the app's own login (AUTH_MODE=login). The provider must know PublicOrigin +
// CallbackPath as a redirect URI (and PublicOrigin + "/" as a post-logout one).
const (
	LoginPath    = "/auth/login"
	CallbackPath = "/auth/callback"
	LogoutPath   = "/auth/logout"
)

// Sealer seals the login's cookies and the stored ID token (crypto.Sealer).
type Sealer interface {
	Seal(plaintext []byte, ad crypto.AD) (string, error)
	Open(sealed string, ad crypto.AD) ([]byte, error)
}

// LoginConfig configures the login.
type LoginConfig struct {
	Issuer string
	// ClientID is the app's client at the provider; ClientSecret is empty for a public client
	// (PKCE alone), otherwise sent as the provider's metadata prefers (Basic, else in the form).
	ClientID     string
	ClientSecret string
	Scopes       []string // must include openid
	// PublicOrigin is the app's origin (PUBLIC_ORIGIN); https, or http on loopback.
	PublicOrigin string
	SessionTTL   time.Duration // absolute, from sign-in
	// RequiredRole, NoRoleCheck and RolesClaim as for the bearer tokens (VerifierConfig). The
	// roles are read from the ID token and, when it has no such claim (Keycloak's default), from
	// the access token the same token response carried.
	RequiredRole string
	NoRoleCheck  bool
	RolesClaim   string
	Discovery    *Discovery   // the provider's endpoints
	Verifier     *JWTVerifier // its key set checks the ID token
	Sessions     SessionStore
	Users        UserResolver
	Sealer       Sealer
	HTTPClient   *http.Client // for the token endpoint
	Logger       *slog.Logger
	Now          func() time.Time
}

// Login signs people in with the provider (authorization code, PKCE S256, state, nonce) and keeps
// a server-side session: the cookie holds a random id sealed with the app's keys (a forged cookie
// is refused before the database is asked), the store only its hash.
type Login struct {
	cfg         LoginConfig
	secure      bool
	cookie      sessionCookie
	loginCookie string // prefix; + the first loginCookieKey characters of the state
}

const (
	// loginTTL bounds the time between /auth/login and the callback.
	loginTTL       = 10 * time.Minute
	loginCookieKey = 16
	maxReturnTo    = 1024
	// maxIDToken bounds the ID token the login seals and stores.
	maxIDToken = 16 << 10
)

// NewLogin checks cfg and builds the login.
func NewLogin(cfg LoginConfig) (*Login, error) {
	switch {
	case cfg.Issuer == "" || cfg.ClientID == "" || cfg.PublicOrigin == "":
		return nil, errors.New("httpx: login needs issuer, client id and public origin")
	case cfg.Discovery == nil || cfg.Verifier == nil || cfg.Sessions == nil || cfg.Users == nil || cfg.Sealer == nil:
		return nil, errors.New("httpx: login needs discovery, verifier, sessions, users and a sealer")
	case !slices.Contains(cfg.Scopes, "openid"):
		return nil, errors.New("httpx: login scopes must include openid")
	case cfg.SessionTTL <= 0:
		return nil, errors.New("httpx: login needs a session lifetime")
	case cfg.RequiredRole == "" && !cfg.NoRoleCheck:
		return nil, errors.New("httpx: login needs a required role (or NoRoleCheck)")
	}
	u, err := url.Parse(cfg.PublicOrigin)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, errors.New("httpx: login needs an http(s) public origin")
	}
	if cfg.RolesClaim == "" {
		cfg.RolesClaim = DefaultRolesClaim
	}
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: 10 * time.Second}
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	cfg.PublicOrigin = strings.TrimRight(cfg.PublicOrigin, "/")
	l := &Login{cfg: cfg, secure: u.Scheme == "https"}
	l.cookie = newSessionCookie(l.secure, loginSessionAD, cfg.Sealer, cfg.Sessions, cfg.Now)
	// __Host- as the session cookie's: a sibling app on the same site may set a __Secure- cookie
	// for the parent domain, so with that prefix it could plant the sealed login cookie of a
	// sign-in it started itself and then send the browser to the callback with its own code: the
	// browser would come back signed in to the sibling's account (login CSRF). A __Host- cookie
	// only this origin can set, and only with Path=/.
	l.loginCookie = "lifeholder_login_"
	if l.secure {
		l.loginCookie = "__Host-lifeholder_login_"
	}
	return l, nil
}

// RedirectURL is the redirect URI the provider sends the browser back to.
func (l *Login) RedirectURL() string { return l.cfg.PublicOrigin + CallbackPath }

// Mount registers /auth/login, /auth/callback and /auth/logout. They are outside the
// authenticated chain: they are how one gets in and out.
func (l *Login) Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET "+LoginPath, l.login)
	mux.HandleFunc("GET "+CallbackPath, l.callback)
	mux.HandleFunc("GET "+LogoutPath, l.logout)
}

// pending is the state of one sign-in between /auth/login and the callback, sealed into a cookie
// of that browser: the callback must come back to the browser that started it (state), with the
// ID token minted for this request (nonce), and only the holder of the cookie can redeem the code
// (PKCE verifier).
type pending struct {
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"`
	Return   string `json:"r"`
	Expires  int64  `json:"e"`
}

func pendingAD(state string) crypto.AD {
	return crypto.AD{Table: "auth_login", RowID: state, Purpose: "oidc_login"}
}

func idTokenAD(hash []byte, s Session) crypto.AD {
	return crypto.AD{Table: "auth_sessions", RowID: hex.EncodeToString(hash), OwnerID: s.Scope.UserID, Purpose: "id_token_hint"}
}

func randomToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func (l *Login) login(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	md, err := l.cfg.Discovery.Metadata(ctx)
	if err != nil {
		l.cfg.Logger.WarnContext(ctx, "login: provider metadata", "error", err)
		l.page(w, "The sign-in provider cannot be reached. Try again in a minute.", http.StatusServiceUnavailable, true)
		return
	}
	if md.AuthorizationEndpoint == "" || md.TokenEndpoint == "" || !md.supportsS256() {
		l.cfg.Logger.ErrorContext(ctx, "login: the provider offers no authorization code flow with PKCE S256")
		l.page(w, "The sign-in provider does not support this sign-in.", http.StatusServiceUnavailable, false)
		return
	}
	p := pending{State: randomToken(), Nonce: randomToken(), Verifier: oauth2.GenerateVerifier(),
		Return: safeReturn(r.URL.Query().Get("return_to")), Expires: l.cfg.Now().Add(loginTTL).Unix()}
	raw, _ := json.Marshal(p)
	sealed, err := l.cfg.Sealer.Seal(raw, pendingAD(p.State))
	if err != nil {
		l.cfg.Logger.ErrorContext(ctx, "login: seal", "error", err)
		l.page(w, "The sign-in could not start.", http.StatusInternalServerError, true)
		return
	}
	// One cookie per sign-in in progress: two tabs that both lost their session do not overwrite
	// each other's state. Path=/ as __Host- requires, gone after ten minutes or at the callback.
	http.SetCookie(w, &http.Cookie{Name: l.loginCookie + p.State[:loginCookieKey], Value: sealed, Path: "/",
		MaxAge: int(loginTTL / time.Second), HttpOnly: true, Secure: l.secure, SameSite: http.SameSiteLaxMode})
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, l.oauth(md).AuthCodeURL(p.State, oauth2.S256ChallengeOption(p.Verifier),
		oauth2.SetAuthURLParam("nonce", p.Nonce)), http.StatusFound)
}

// oauth is the code flow's client for the provider's endpoints.
func (l *Login) oauth(md ProviderMetadata) *oauth2.Config {
	style := oauth2.AuthStyleInParams // a public client sends only client_id
	if l.cfg.ClientSecret != "" {
		style = oauth2.AuthStyleInHeader // client_secret_basic, the default of OIDC Core §9
		if m := md.TokenEndpointAuthMethodsSupported; len(m) > 0 && !slices.Contains(m, "client_secret_basic") &&
			slices.Contains(m, "client_secret_post") {
			style = oauth2.AuthStyleInParams
		}
	}
	return &oauth2.Config{ClientID: l.cfg.ClientID, ClientSecret: l.cfg.ClientSecret, RedirectURL: l.RedirectURL(),
		Scopes: l.cfg.Scopes, Endpoint: oauth2.Endpoint{AuthURL: md.AuthorizationEndpoint, TokenURL: md.TokenEndpoint, AuthStyle: style}}
}

func (l *Login) callback(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	w.Header().Set("Cache-Control", "no-store")
	q := r.URL.Query()
	p, ok := l.takePending(w, r, q.Get("state"))
	if !ok {
		l.page(w, "This sign-in has expired or was started in another browser.", http.StatusBadRequest, true)
		return
	}
	if e := q.Get("error"); e != "" {
		// The code (access_denied, login_required, ...) only; error_description is the provider's
		// free text and is not echoed.
		l.cfg.Logger.InfoContext(ctx, "login: the provider refused", "error", errorCode(e))
		l.page(w, "The sign-in provider refused the sign-in ("+errorCode(e)+").", http.StatusForbidden, true)
		return
	}
	code := q.Get("code")
	if code == "" {
		l.page(w, "The sign-in provider sent no code.", http.StatusBadRequest, true)
		return
	}
	md, err := l.cfg.Discovery.Metadata(ctx)
	if err != nil {
		l.cfg.Logger.WarnContext(ctx, "login: provider metadata", "error", err)
		l.page(w, "The sign-in provider cannot be reached. Try again in a minute.", http.StatusServiceUnavailable, true)
		return
	}
	tok, err := l.oauth(md).Exchange(context.WithValue(ctx, oauth2.HTTPClient, l.cfg.HTTPClient), code,
		oauth2.VerifierOption(p.Verifier))
	if err != nil {
		l.cfg.Logger.WarnContext(ctx, "login: code exchange", "error", tokenError(err))
		l.page(w, "The sign-in could not be completed.", http.StatusBadGateway, true)
		return
	}
	rawID, _ := tok.Extra("id_token").(string)
	if rawID == "" || len(rawID) > maxIDToken {
		l.cfg.Logger.WarnContext(ctx, "login: the token response has no usable id_token")
		l.page(w, "The sign-in could not be completed.", http.StatusBadGateway, true)
		return
	}
	idClaims, err := l.verifyIDToken(ctx, rawID, p.Nonce)
	if err != nil {
		l.cfg.Logger.InfoContext(ctx, "login: id token rejected", "error", err)
		l.page(w, "The sign-in could not be verified.", http.StatusUnauthorized, true)
		return
	}
	if !l.cfg.NoRoleCheck && !slices.Contains(l.roles(ctx, idClaims, tok.AccessToken), l.cfg.RequiredRole) {
		l.page(w, "This account may not use lifeholder (a role is missing at the sign-in provider).", http.StatusForbidden, false)
		return
	}
	claims := claimsOf(idClaims)
	sc, err := l.cfg.Users.ResolveUser(ctx, claims)
	switch {
	case errors.Is(err, ErrUnknownUser), err == nil && !sc.Valid():
		l.page(w, "This account is not a member of the household.", http.StatusForbidden, false)
		return
	case err != nil:
		l.cfg.Logger.ErrorContext(ctx, "login: resolve user", "error", err)
		l.page(w, "The sign-in could not be completed.", http.StatusInternalServerError, true)
		return
	}
	err = l.cookie.issue(ctx, w, r, sc.UserID, l.cfg.SessionTTL, func(hash []byte) (string, error) {
		return l.cfg.Sealer.Seal([]byte(rawID), idTokenAD(hash, Session{Scope: sc}))
	})
	if err != nil {
		l.cfg.Logger.ErrorContext(ctx, "login: create session", "error", err)
		l.page(w, "The sign-in could not be completed.", http.StatusInternalServerError, true)
		return
	}
	l.cfg.Logger.InfoContext(ctx, "login: signed in", "user_id", sc.UserID)
	http.Redirect(w, r, p.Return, http.StatusSeeOther)
}

// takePending reads and clears the login cookie of state; ok only for a cookie this app sealed for
// exactly this state that has not expired.
func (l *Login) takePending(w http.ResponseWriter, r *http.Request, state string) (pending, bool) {
	if len(state) < loginCookieKey || len(state) > 128 {
		return pending{}, false
	}
	name := l.loginCookie + state[:loginCookieKey]
	c, err := r.Cookie(name)
	if err != nil {
		return pending{}, false
	}
	http.SetCookie(w, &http.Cookie{Name: name, Value: "", Path: "/", MaxAge: -1, HttpOnly: true,
		Secure: l.secure, SameSite: http.SameSiteLaxMode})
	raw, err := l.cfg.Sealer.Open(c.Value, pendingAD(state))
	if err != nil {
		return pending{}, false
	}
	var p pending
	if json.Unmarshal(raw, &p) != nil || subtle.ConstantTimeCompare([]byte(p.State), []byte(state)) != 1 ||
		l.cfg.Now().Unix() > p.Expires {
		return pending{}, false
	}
	return p, true
}

// verifyIDToken checks the ID token (OIDC Core §3.1.3.7): signature with the provider's keys,
// iss, aud contains our client, azp (required with several audiences) is our client, exp, iat,
// a sub, and the nonce of this sign-in.
func (l *Login) verifyIDToken(ctx context.Context, raw, nonce string) (jwt.MapClaims, error) {
	kf, err := l.cfg.Verifier.keys.get(ctx)
	if err != nil {
		return nil, err
	}
	mc := jwt.MapClaims{}
	if _, err := jwt.ParseWithClaims(raw, mc, kf.KeyfuncCtx(ctx), jwt.WithValidMethods(validMethods),
		jwt.WithAudience(l.cfg.ClientID), jwt.WithExpirationRequired(), jwt.WithIssuedAt(),
		jwt.WithLeeway(30*time.Second), jwt.WithTimeFunc(l.cfg.Now)); err != nil {
		return nil, fmt.Errorf("httpx: id token: %w", err)
	}
	if !issuerMatches(stringClaim(mc, "iss"), l.cfg.Issuer) {
		return nil, errors.New("httpx: id token: iss mismatch")
	}
	aud, _ := mc.GetAudience()
	azp, hasAZP := mc["azp"]
	if (len(aud) > 1 && !hasAZP) || (hasAZP && azp != l.cfg.ClientID) {
		return nil, errors.New("httpx: id token: azp mismatch")
	}
	if got := stringClaim(mc, "nonce"); subtle.ConstantTimeCompare([]byte(got), []byte(nonce)) != 1 {
		return nil, errors.New("httpx: id token: nonce mismatch")
	}
	if stringClaim(mc, "sub") == "" {
		return nil, errors.New("httpx: id token: no sub")
	}
	return mc, nil
}

// roles reads the roles claim from the ID token or, when it has none, from the access token of the
// same token response (Keycloak maps realm roles into the access token only, by default). The
// access token came straight from the token endpoint, so signature, issuer and expiry suffice: it
// may be meant for another audience.
func (l *Login) roles(ctx context.Context, idClaims jwt.MapClaims, access string) []string {
	if raw, ok := claimAt(idClaims, l.cfg.RolesClaim); ok {
		return rolesOf(raw)
	}
	if strings.Count(access, ".") != 2 {
		return nil // an opaque access token
	}
	kf, err := l.cfg.Verifier.keys.get(ctx)
	if err != nil {
		return nil
	}
	mc := jwt.MapClaims{}
	if _, err := jwt.ParseWithClaims(access, mc, kf.KeyfuncCtx(ctx), jwt.WithValidMethods(validMethods),
		jwt.WithExpirationRequired(), jwt.WithLeeway(30*time.Second), jwt.WithTimeFunc(l.cfg.Now)); err != nil ||
		!issuerMatches(stringClaim(mc, "iss"), l.cfg.Issuer) {
		return nil
	}
	if raw, ok := claimAt(mc, l.cfg.RolesClaim); ok {
		return rolesOf(raw)
	}
	return nil
}

// AuthenticateSession implements SessionAuthenticator.
func (l *Login) AuthenticateSession(r *http.Request) (Session, bool, error) {
	return l.cookie.authenticate(r)
}

// logout ends the session and, when the provider has an end_session_endpoint, its own session too
// (RP-Initiated Logout 1.0), coming back to the app's start page. Another site cannot sign people
// out: a navigation from it (Sec-Fetch-Site cross-site or same-site) only lands on the start page.
func (l *Login) logout(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	w.Header().Set("Cache-Control", "no-store")
	if site := r.Header.Get("Sec-Fetch-Site"); site == "cross-site" || site == "same-site" {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	var hint string
	if s, hash, err := l.cookie.end(ctx, r); hash != nil {
		switch {
		case err == nil && s.IDToken != "":
			if raw, err := l.cfg.Sealer.Open(s.IDToken, idTokenAD(hash, s)); err == nil {
				hint = string(raw)
			}
		case err != nil && !errors.Is(err, ErrNoSession):
			l.cfg.Logger.ErrorContext(ctx, "logout: delete session", "error", err)
		}
		if err == nil {
			l.cfg.Logger.InfoContext(ctx, "login: signed out", "user_id", s.Scope.UserID)
		}
	}
	l.cookie.clear(w)
	md, err := l.cfg.Discovery.Metadata(ctx)
	if err != nil || md.EndSessionEndpoint == "" {
		// The provider keeps its own session: the next sign-in may not ask for a password.
		l.page(w, "You are signed out of lifeholder.", http.StatusOK, true)
		return
	}
	u, err := url.Parse(md.EndSessionEndpoint)
	if err != nil {
		l.page(w, "You are signed out of lifeholder.", http.StatusOK, true)
		return
	}
	v := u.Query()
	v.Set("client_id", l.cfg.ClientID)
	v.Set("post_logout_redirect_uri", l.cfg.PublicOrigin+"/")
	if hint != "" {
		v.Set("id_token_hint", hint)
	}
	u.RawQuery = v.Encode()
	http.Redirect(w, r, u.String(), http.StatusSeeOther)
}

// page answers a browser navigation with a short message and, with again, a link to sign in anew.
// The message comes before the status so the API-code scanner (sdk/apperr) does not
// read page texts as problem codes.
func (l *Login) page(w http.ResponseWriter, msg string, status int, again bool) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	body := `<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width">` +
		`<title>lifeholder</title><main><p>` + html.EscapeString(msg) + `</p>`
	if again {
		body += `<p><a href="` + LoginPath + `">Sign in again</a></p>`
	}
	_, _ = w.Write([]byte(body + `</main></html>`))
}

// safeReturn keeps the page to come back to only when it is a path on this origin and not the login
// itself; anything else (another host, //host, a backslash browsers read as a slash) is "/". The
// login paths are judged after dot segments are resolved, decoded ones too ("/x/../auth/logout",
// "/%2e%2e/auth/login"), as http.Redirect and the browser resolve them.
func safeReturn(s string) string {
	if s == "" || len(s) > maxReturnTo || !strings.HasPrefix(s, "/") || strings.HasPrefix(s, "//") ||
		strings.ContainsAny(s, "\\\r\n\t") {
		return "/"
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "" || u.Host != "" || u.Opaque != "" {
		return "/"
	}
	if p := path.Clean(u.Path); p == "/auth" || strings.HasPrefix(p, "/auth/") {
		return "/"
	}
	return s
}

// errorCode keeps an OAuth error code to its alphabet (RFC 6749 §4.1.2.1) for logs and the page.
func errorCode(s string) string {
	if len(s) > 64 || strings.Trim(s, "abcdefghijklmnopqrstuvwxyz_") != "" {
		return "error"
	}
	return s
}

// tokenError names a failed exchange by the provider's error code, never its body.
func tokenError(err error) string {
	var re *oauth2.RetrieveError
	if errors.As(err, &re) {
		if re.ErrorCode != "" {
			return errorCode(re.ErrorCode)
		}
		if re.Response != nil {
			return fmt.Sprintf("status %d", re.Response.StatusCode)
		}
	}
	return err.Error()
}
