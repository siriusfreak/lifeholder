package google

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/plugintest"
	mail "github.com/siriusfreak/lifeholder/sdk/ports/mail"
)

func TestManifestIsTheUnitFile(t *testing.T) { plugintest.CheckUnitFile(t, ".", Def()) }

const clientID = "client-123.apps.googleusercontent.com"

var t0 = time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)

// fakeGoogle answers Google's token and revocation endpoints (the host's transport, behind the
// egress check) and records what it was asked.
type fakeGoogle struct {
	mu        sync.Mutex
	calls     []string
	forms     []url.Values
	revoked   map[string]bool
	idClaims  map[string]any
	refreshes int
}

func newFake() *fakeGoogle {
	return &fakeGoogle{revoked: map[string]bool{}, idClaims: map[string]any{"iss": "https://accounts.google.com", "aud": clientID,
		"sub": "sub-a", "email": "Owner@Example.com", "email_verified": true, "exp": t0.Add(time.Hour).Unix()}}
}

func idToken(claims map[string]any) string {
	enc := func(v any) string {
		b, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(b)
	}
	return enc(map[string]string{"alg": "RS256"}) + "." + enc(claims) + ".c2ln"
}

func reply(r *http.Request, status int, v any) *http.Response {
	b, _ := json.Marshal(v)
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(string(b))), Request: r}
}

func (f *fakeGoogle) RoundTrip(r *http.Request) (*http.Response, error) {
	body, _ := io.ReadAll(r.Body)
	form, _ := url.ParseQuery(string(body))
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Host+r.URL.Path)
	f.forms = append(f.forms, form)
	switch r.URL.Path {
	case "/revoke":
		f.revoked[form.Get("token")] = true
		return reply(r, http.StatusOK, map[string]any{}), nil
	case "/token":
	default:
		return reply(r, http.StatusNotFound, map[string]any{}), nil
	}
	switch form.Get("grant_type") {
	case "authorization_code":
		if form.Get("code") != "good-code" || form.Get("code_verifier") == "" || form.Get("client_secret") != "secret" {
			return reply(r, http.StatusBadRequest, map[string]string{"error": "invalid_grant"}), nil
		}
		return reply(r, http.StatusOK, map[string]any{"access_token": "at", "token_type": "Bearer", "expires_in": 3600,
			"refresh_token": "rt-a", "scope": "openid email https://www.googleapis.com/auth/gmail.modify",
			"id_token": idToken(f.idClaims)}), nil
	case "refresh_token":
		f.refreshes++
		if f.revoked[form.Get("refresh_token")] {
			return reply(r, http.StatusBadRequest, map[string]string{"error": "invalid_grant",
				"error_description": "Token has been expired or revoked."}), nil
		}
		return reply(r, http.StatusOK, map[string]any{"access_token": "at-refreshed", "token_type": "Bearer", "expires_in": 3600}), nil
	}
	return reply(r, http.StatusBadRequest, map[string]string{"error": "unsupported_grant_type"}), nil
}

func env() map[string]string {
	return map[string]string{KeyClientID: clientID, KeyClientSecret: "secret"}
}

// links are the account providers the built plugin contributed.
func links(b plugintest.Built) []mail.AccountLink {
	var out []mail.AccountLink
	for _, c := range host.Contributions[mail.AccountLink](b.Graph) {
		out = append(out, c.Value)
	}
	return out
}

// TestPlugin builds the plugin with the keys deployments set (unchanged names): it contributes one
// provider, which exchanges a code, refreshes, maps a revoked grant to ErrNeedsReauth and revokes,
// on Google's token endpoint only.
func TestPlugin(t *testing.T) {
	f := newFake()
	b := plugintest.Build(t, Def(), plugintest.Options{Env: env(), Transport: f, Now: func() time.Time { return t0 }})
	ls := links(b)
	if len(ls) != 1 || ls[0].Provider != "google" || ls[0].API != b.Module.(*Module).Provider() {
		t.Fatalf("contributions = %+v", ls)
	}
	p := ls[0].API
	ctx := context.Background()
	g, err := p.Exchange(ctx, "https://lh.example/api/google/callback", "good-code", "verifier-0123456789012345678901234567890123")
	if err != nil || g.Subject != "sub-a" || g.Email != "owner@example.com" || g.RefreshToken != "rt-a" ||
		!slices.Equal(g.Scopes, []string{"openid", "email", "https://www.googleapis.com/auth/gmail.modify"}) {
		t.Fatalf("grant = %+v %v", g, err)
	}
	if form := f.forms[0]; form.Get("redirect_uri") != "https://lh.example/api/google/callback" || form.Get("client_id") != clientID ||
		form.Get("code_verifier") == "" {
		t.Fatalf("exchange form = %v", form)
	}
	if _, err := p.Exchange(ctx, "https://lh.example/api/google/callback", "bad-code", "v"); err == nil ||
		strings.Contains(err.Error(), "invalid_grant") {
		t.Fatalf("refused code: %v (must be content-free)", err)
	}
	tok, err := p.TokenSource("rt-a").Token()
	if err != nil || tok.AccessToken != "at-refreshed" {
		t.Fatalf("refresh: %+v %v", tok, err)
	}
	if err := p.Revoke(ctx, "rt-a"); err != nil || !f.revoked["rt-a"] {
		t.Fatalf("revoke: %v %v", err, f.revoked)
	}
	if _, err := p.TokenSource("rt-a").Token(); !errors.Is(err, mail.ErrNeedsReauth) {
		t.Fatalf("revoked grant: %v", err)
	}
	for _, c := range f.calls {
		if !strings.HasPrefix(c, "POST oauth2.googleapis.com/") {
			t.Errorf("call %s off Google's token host", c)
		}
	}
	plugintest.CheckEgress(t, b)
	if p := plugintest.ToolsProblems(b); len(p) != 0 {
		t.Fatal(p)
	}
}

// TestNotConfigured: without the client id the plugin is not configured (linking off, the start
// goes on), whatever else is set.
func TestNotConfigured(t *testing.T) {
	for _, e := range []map[string]string{nil, {KeyTokenURL: "https://oauth2.googleapis.com/token"}} {
		b := plugintest.Build(t, Def(), plugintest.Options{Env: e})
		if b.Absent == nil || b.Module != nil || len(links(b)) != 0 {
			t.Fatalf("built with %v: %+v", e, b)
		}
	}
}

// TestBadConfiguration stops the start, as mail's configuration did before the move.
func TestBadConfiguration(t *testing.T) {
	for name, tc := range map[string]struct {
		env  map[string]string
		want string
	}{
		"id without secret": {map[string]string{KeyClientID: clientID}, "set both"},
		"relative token":    {map[string]string{KeyClientID: clientID, KeyClientSecret: "s", KeyTokenURL: "/token"}, KeyTokenURL},
		"token off egress":  {map[string]string{KeyClientID: clientID, KeyClientSecret: "s", KeyTokenURL: "https://google.example/token"}, "egress"},
		"revoke off egress": {map[string]string{KeyClientID: clientID, KeyClientSecret: "s", KeyRevokeURL: "https://google.example/r"}, "egress"},
		"auth not a URL":    {map[string]string{KeyClientID: clientID, KeyClientSecret: "s", KeyAuthURL: "accounts"}, KeyAuthURL},
	} {
		if _, err := plugintest.BuildErr(Def(), plugintest.Options{Env: tc.env}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAuthCodeURL(t *testing.T) {
	p := New(Config{ClientID: clientID, ClientSecret: "s", AuthURL: "https://accounts.google.com/o/oauth2/auth",
		TokenURL: "https://oauth2.googleapis.com/token"})
	scopes := []string{"openid", "email", "https://www.googleapis.com/auth/gmail.modify"}
	u, err := url.Parse(p.AuthCodeURL("https://lh.example/api/google/callback", "st", "verifier-0123456789012345678901234567890123", scopes))
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if u.Host != "accounts.google.com" || !slices.Equal(strings.Fields(q.Get("scope")), scopes) {
		t.Errorf("url %s", u)
	}
	for k, want := range map[string]string{"access_type": "offline", "prompt": "consent", "include_granted_scopes": "true",
		"state": "st", "code_challenge_method": "S256", "redirect_uri": "https://lh.example/api/google/callback",
		"client_id": clientID} {
		if q.Get(k) != want {
			t.Errorf("%s = %q, want %q", k, q.Get(k), want)
		}
	}
	if q.Get("code_challenge") == "" || q.Has("client_secret") {
		t.Errorf("challenge %q, secret in URL %v", q.Get("code_challenge"), q.Has("client_secret"))
	}
}

func TestParseIDToken(t *testing.T) {
	now := time.Now()
	valid := map[string]any{"iss": "https://accounts.google.com", "aud": clientID, "sub": "1", "email": "Me@Example.com",
		"email_verified": true, "exp": now.Add(time.Hour).Unix()}
	with := func(k string, v any) map[string]any {
		c := map[string]any{}
		for kk, vv := range valid {
			c[kk] = vv
		}
		c[k] = v
		return c
	}
	c, err := parseIDToken(idToken(valid), clientID, now)
	if err != nil || c.Email != "me@example.com" || c.Sub != "1" {
		t.Fatalf("valid token: %+v %v", c, err)
	}
	for name, raw := range map[string]string{
		"other audience":   idToken(with("aud", "someone-else")),
		"other issuer":     idToken(with("iss", "https://evil.example")),
		"unverified email": idToken(with("email_verified", false)),
		"expired":          idToken(with("exp", now.Add(-time.Minute).Unix())),
		"no subject":       idToken(with("sub", "")),
		"not a jwt":        "abc",
		"empty":            "",
	} {
		if _, err := parseIDToken(raw, clientID, now); !errors.Is(err, mail.ErrBadIDToken) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}
