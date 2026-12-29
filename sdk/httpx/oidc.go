package httpx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// ErrProviderUnavailable means the OpenID provider's metadata or keys could not be fetched: the
// request is not refused for what it carries, the provider is down (503, not 401).
var ErrProviderUnavailable = errors.New("httpx: OpenID provider unavailable")

// ProviderMetadata is the part of an OpenID provider's discovery document the app uses
// (OpenID Connect Discovery 1.0 §3, RP-Initiated Logout 1.0 §2.1).
type ProviderMetadata struct {
	Issuer                            string   `json:"issuer"`
	AuthorizationEndpoint             string   `json:"authorization_endpoint"`
	TokenEndpoint                     string   `json:"token_endpoint"`
	JWKSURI                           string   `json:"jwks_uri"`
	EndSessionEndpoint                string   `json:"end_session_endpoint"`
	CodeChallengeMethodsSupported     []string `json:"code_challenge_methods_supported"`
	TokenEndpointAuthMethodsSupported []string `json:"token_endpoint_auth_methods_supported"`
}

// Discovery fetches and caches <issuer>/.well-known/openid-configuration. A failed fetch is not
// cached beyond discoveryRetry, so a provider that starts after the app is picked up by the next
// request; a fetched document is reused for discoveryTTL and kept while a refresh fails.
type Discovery struct {
	issuer string
	url    string
	client *http.Client
	now    func() time.Time

	mu        sync.Mutex
	md        *ProviderMetadata
	fetchedAt time.Time
	failedAt  time.Time
	lastErr   error
}

const (
	discoveryTTL   = 24 * time.Hour
	discoveryRetry = 5 * time.Second
	// discoveryTimeout bounds one fetch, whatever the client's own timeout.
	discoveryTimeout = 10 * time.Second
	// maxDiscovery bounds the discovery document (Keycloak's is ~6 KB).
	maxDiscovery = 1 << 20
)

// NewDiscovery reads the metadata of issuer, exactly as tokens carry it in iss. client nil is a
// client with a 10 s timeout.
func NewDiscovery(issuer string, client *http.Client) *Discovery {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	return &Discovery{issuer: issuer, url: strings.TrimRight(issuer, "/") + "/.well-known/openid-configuration",
		client: client, now: time.Now}
}

// Issuer is the issuer the metadata must name.
func (d *Discovery) Issuer() string { return d.issuer }

// Metadata returns the provider's metadata; the error wraps ErrProviderUnavailable.
func (d *Discovery) Metadata(ctx context.Context) (ProviderMetadata, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	if d.md != nil && now.Sub(d.fetchedAt) < discoveryTTL {
		return *d.md, nil
	}
	if d.lastErr != nil && now.Sub(d.failedAt) < discoveryRetry {
		if d.md != nil {
			return *d.md, nil
		}
		return ProviderMetadata{}, d.lastErr
	}
	// Detached from the request: one that is aborted (a route change in the SPA, a closed tab) must
	// not make the failure everyone gets for discoveryRetry.
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), discoveryTimeout)
	md, err := d.fetch(fctx)
	cancel()
	if err != nil {
		d.lastErr, d.failedAt = fmt.Errorf("%w: discovery: %w", ErrProviderUnavailable, err), now
		if d.md != nil {
			return *d.md, nil
		}
		return ProviderMetadata{}, d.lastErr
	}
	d.md, d.fetchedAt, d.lastErr = &md, now, nil
	return md, nil
}

func (d *Discovery) fetch(ctx context.Context) (ProviderMetadata, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.url, nil)
	if err != nil {
		return ProviderMetadata{}, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := d.client.Do(req)
	if err != nil {
		return ProviderMetadata{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ProviderMetadata{}, fmt.Errorf("%s answered %d", d.url, resp.StatusCode)
	}
	var md ProviderMetadata
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxDiscovery)).Decode(&md); err != nil {
		return ProviderMetadata{}, fmt.Errorf("%s: %w", d.url, err)
	}
	// Discovery §4.3: the document must name exactly the issuer it was fetched for, or a provider
	// could vouch for another one's tokens.
	if !issuerMatches(md.Issuer, d.issuer) {
		return ProviderMetadata{}, fmt.Errorf("%s names issuer %q, want %q", d.url, md.Issuer, d.issuer)
	}
	// A resource server needs only the keys; the login checks that its endpoints are there.
	if md.JWKSURI == "" {
		return ProviderMetadata{}, fmt.Errorf("%s has no jwks_uri", d.url)
	}
	for _, e := range []struct{ name, v string }{{"jwks_uri", md.JWKSURI}, {"authorization_endpoint", md.AuthorizationEndpoint},
		{"token_endpoint", md.TokenEndpoint}, {"end_session_endpoint", md.EndSessionEndpoint}} {
		if e.v == "" {
			continue
		}
		if u, err := url.Parse(e.v); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return ProviderMetadata{}, fmt.Errorf("%s: %s is not an http(s) URL", d.url, e.name)
		}
	}
	return md, nil
}

// issuerMatches compares iss with the configured issuer, which config keeps without a trailing
// slash: providers whose issuer ends in one (Auth0) still match, and nothing else does.
func issuerMatches(got, want string) bool {
	return want != "" && (got == want || got == want+"/")
}

// supportsS256 reports whether the provider takes PKCE S256. A provider that does not list
// code_challenge_methods_supported may still accept it (the field is optional), so only a list
// without S256 is a refusal.
func (md ProviderMetadata) supportsS256() bool {
	return len(md.CodeChallengeMethodsSupported) == 0 || slices.Contains(md.CodeChallengeMethodsSupported, "S256")
}

// DefaultRolesClaim is where Keycloak puts realm roles.
const DefaultRolesClaim = "realm_access.roles"

// claimAt reads a claim by name or, when no top-level claim has that exact name, by a dotted path
// through nested objects ("realm_access.roles"). Names with dots (Auth0's URL-named custom claims)
// are found by the first rule.
func claimAt(claims map[string]any, path string) (any, bool) {
	if v, ok := claims[path]; ok {
		return v, true
	}
	var cur any = claims
	for part := range strings.SplitSeq(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		if cur, ok = m[part]; !ok {
			return nil, false
		}
	}
	return cur, true
}

// rolesOf reads a roles claim: a list of strings (Keycloak, groups), one space-separated string,
// or an object whose keys are the roles (Zitadel's project roles).
func rolesOf(v any) []string {
	switch t := v.(type) {
	case string:
		return strings.Fields(t)
	case []string:
		return t
	case []any:
		out := make([]string, 0, len(t))
		for _, e := range t {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case map[string]any:
		out := make([]string, 0, len(t))
		for k := range t {
			out = append(out, k)
		}
		slices.Sort(out)
		return out
	}
	return nil
}

// boolClaim reads a boolean claim that some providers send as a string (Cognito's "true").
func boolClaim(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case string:
		return strings.EqualFold(t, "true")
	}
	return false
}

func stringClaim(claims map[string]any, name string) string {
	s, _ := claims[name].(string)
	return s
}
