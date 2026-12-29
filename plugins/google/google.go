// Package google is the Google accounts plugin (ADR 0001, roadmap X6): the OAuth 2.0 / OpenID
// Connect client mail links Google accounts with, as mail's identity provider (mail.AccountLink).
// It imports only lifeholder/sdk/**.
//
// Its Build reads the OAuth client (GOOGLE_CLIENT_ID, GOOGLE_CLIENT_SECRET, as before the move)
// and contributes the provider; mail reads it in Bind. Mail keeps everything with state: the
// linked accounts, the sealed refresh tokens (so linked accounts keep syncing across the move),
// the signed state and PKCE verifier, the re-auth flag and the redirect /api/google/callback,
// which every deployer registered with their OAuth client (ADR 0001 §9).
//
// It registers nothing by itself: a build profile links lifeholder/plugins/google/register.
package google

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/oauth2"

	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
	mail "github.com/siriusfreak/lifeholder/sdk/ports/mail"
)

//go:generate go run lifeholder/cmd/lhgen unit .

// Configuration keys (the manifest's).
const (
	KeyClientID     = "GOOGLE_CLIENT_ID"
	KeyClientSecret = "GOOGLE_CLIENT_SECRET"
	KeyAuthURL      = "GOOGLE_OAUTH_AUTH_URL"
	KeyTokenURL     = "GOOGLE_OAUTH_TOKEN_URL"
	KeyRevokeURL    = "GOOGLE_OAUTH_REVOKE_URL"
)

// Def is the plugin's definition; lifeholder/plugins/google/register registers it.
func Def() plugin.Def { return plugin.Def{Manifest: Manifest, Build: build} }

// clientTimeout bounds one call to the token or revocation endpoint.
const clientTimeout = 30 * time.Second

// build makes the provider from the configuration. The client id is the one required key, so the
// host never builds the plugin without it; the secret goes with it (as mail's configuration said
// before the move), and an endpoint off the declared egress stops the start rather than every link.
func build(h plugin.Host) (module.Module, error) {
	cfg := h.Config()
	secret := strings.TrimSpace(cfg.Get(KeyClientSecret))
	if secret == "" {
		return nil, fmt.Errorf("google: set both %s and %s, or neither", KeyClientID, KeyClientSecret)
	}
	auth, err := absURL(KeyAuthURL, cfg.Get(KeyAuthURL))
	if err != nil {
		return nil, err
	}
	var dialled [2]*url.URL
	for i, k := range []string{KeyTokenURL, KeyRevokeURL} {
		u, err := absURL(k, cfg.Get(k))
		if err != nil {
			return nil, err
		}
		if !Manifest.EgressAllows(u.Hostname()) {
			return nil, fmt.Errorf("google: %s: host %s is not in the plugin's egress (%v)", k, u.Hostname(), Manifest.Egress)
		}
		dialled[i] = u
	}
	p := New(Config{ClientID: strings.TrimSpace(cfg.Get(KeyClientID)), ClientSecret: secret, AuthURL: auth.String(),
		TokenURL: dialled[0].String(), RevokeURL: dialled[1].String(), HTTPClient: h.HTTPClient(clientTimeout),
		Now: h.Clock().Now})
	host.Contribute(h, mail.AccountLink{Provider: Manifest.ID, API: p})
	return &Module{provider: p}, nil
}

func absURL(key, v string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(v))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, fmt.Errorf("google: %s must be an absolute http(s) URL", key)
	}
	return u, nil
}

// Module is the plugin's module: it serves nothing itself (mail serves the Google settings, the
// connect route and the redirect).
type Module struct {
	module.Base
	provider *Provider
}

// Provider is the identity provider the plugin contributed.
func (m *Module) Provider() *Provider { return m.provider }

func (m *Module) Name() string                       { return Manifest.ID }
func (m *Module) Routes(*http.ServeMux, httpx.Chain) {}

var _ mail.AccountProvider = (*Provider)(nil)

// Config is the provider's OAuth client and endpoints.
type Config struct {
	ClientID, ClientSecret       string
	AuthURL, TokenURL, RevokeURL string
	// HTTPClient performs the code exchange, refreshes and revocations.
	HTTPClient *http.Client
	Now        func() time.Time
}

// Provider implements mail.AccountProvider for Google.
type Provider struct {
	oauth     *oauth2.Config
	client    *http.Client
	revokeURL string
	now       func() time.Time
}

// New builds the provider.
func New(c Config) *Provider {
	if c.HTTPClient == nil {
		c.HTTPClient = &http.Client{Timeout: clientTimeout}
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	return &Provider{oauth: &oauth2.Config{ClientID: c.ClientID, ClientSecret: c.ClientSecret,
		Endpoint: oauth2.Endpoint{AuthURL: c.AuthURL, TokenURL: c.TokenURL, AuthStyle: oauth2.AuthStyleInParams}},
		client: c.HTTPClient, revokeURL: c.RevokeURL, now: c.Now}
}

func (p *Provider) ctx(ctx context.Context) context.Context {
	return context.WithValue(ctx, oauth2.HTTPClient, p.client)
}

// AuthCodeURL is the consent URL: offline access (a refresh token), the consent prompt (so Google
// returns a refresh token again on a re-link), include_granted_scopes for incremental
// authorisation (§9.6) and the PKCE S256 challenge of verifier.
func (p *Provider) AuthCodeURL(redirectURL, state, verifier string, scopes []string) string {
	c := *p.oauth
	c.RedirectURL, c.Scopes = redirectURL, scopes
	return c.AuthCodeURL(state, oauth2.AccessTypeOffline,
		oauth2.SetAuthURLParam("prompt", "consent"),
		oauth2.SetAuthURLParam("include_granted_scopes", "true"),
		oauth2.S256ChallengeOption(verifier))
}

// Exchange swaps the code (with the PKCE verifier) and reads the id_token, which names the Google
// account: issuer, audience, expiry and a verified email are checked (OpenID Connect Core
// §3.1.3.7 allows skipping the signature of a token received from the token endpoint over TLS).
func (p *Provider) Exchange(ctx context.Context, redirectURL, code, verifier string) (mail.Grant, error) {
	c := *p.oauth
	c.RedirectURL = redirectURL
	tok, err := c.Exchange(p.ctx(ctx), code, oauth2.VerifierOption(verifier))
	if err != nil {
		return mail.Grant{}, safe("google: code exchange failed", err)
	}
	rawID, _ := tok.Extra("id_token").(string)
	claims, err := parseIDToken(rawID, p.oauth.ClientID, p.now())
	if err != nil {
		return mail.Grant{}, err
	}
	scopes, _ := tok.Extra("scope").(string)
	return mail.Grant{Subject: claims.Sub, Email: claims.Email, Scopes: strings.Fields(scopes), RefreshToken: tok.RefreshToken}, nil
}

// TokenSource refreshes access tokens; Google's invalid_grant (the grant was revoked or expired)
// answers an error wrapping mail.ErrNeedsReauth.
func (p *Provider) TokenSource(refreshToken string) oauth2.TokenSource {
	return reauthSource{p.oauth.TokenSource(p.ctx(context.Background()), &oauth2.Token{RefreshToken: refreshToken})}
}

type reauthSource struct{ src oauth2.TokenSource }

func (s reauthSource) Token() (*oauth2.Token, error) {
	tok, err := s.src.Token()
	if err != nil {
		if re, ok := err.(*oauth2.RetrieveError); ok && re.ErrorCode == "invalid_grant" {
			return nil, fmt.Errorf("google: %w (invalid_grant)", mail.ErrNeedsReauth)
		}
		return nil, err
	}
	return tok, nil
}

// Revoke withdraws a grant at Google.
func (p *Provider) Revoke(ctx context.Context, token string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.revokeURL, strings.NewReader(url.Values{"token": {token}}.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := p.client.Do(req)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("google: revocation answered HTTP %d", resp.StatusCode)
	}
	return nil
}
