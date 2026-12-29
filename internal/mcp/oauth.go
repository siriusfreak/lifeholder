package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// MetadataPath is the OAuth protected resource metadata (RFC 9728) of /mcp. Clients look it up at
// this path and at MetadataPath + Path; both are served.
const MetadataPath = "/.well-known/oauth-protected-resource"

// OAuthVerifier verifies an MCP client's access token from the OpenID provider: signature, iss,
// aud, azp, exp/nbf and the role (httpx.JWTVerifier.ForClient, the web's verifier with the MCP
// client's audience and azp).
type OAuthVerifier interface {
	Verify(ctx context.Context, token string) (httpx.Claims, error)
}

// Members maps a verified sub to the household member it is already bound to
// (identity.Service.ResolveSubject). It never binds: an unknown sub is httpx.ErrUnknownUser, so the
// first sign-in of a person stays the app's (§9.4).
type Members interface {
	ResolveSubject(ctx context.Context, sub string) (scope.Scope, error)
}

// OAuthAccounts resolves a member's row for one OAuth client (Service.AuthenticateOAuth).
type OAuthAccounts interface {
	AuthenticateOAuth(ctx context.Context, sc scope.Scope, clientID string) (Principal, error)
}

// OAuth is the sign-in of MCP clients with the OpenID provider (§9.70): /mcp accepts the client's access
// token besides personal tokens, and advertises the authorization server in its 401s and its
// protected resource metadata.
type OAuth struct {
	Verifier OAuthVerifier
	Members  Members
	// Issuer is the authorization server (the realm's issuer, exactly as in iss).
	Issuer string
	// PublicOrigin is the app's public origin (PUBLIC_ORIGIN, scheme://host), the base of the
	// resource and metadata URLs.
	PublicOrigin string
	// ClientID is the MCP client (azp); its row per member holds the permissions.
	ClientID string
}

func (o *OAuth) metadataURL() string { return o.PublicOrigin + MetadataPath }

func (o *OAuth) resource() string { return o.PublicOrigin + Path }

// Errors of the OAuth path that answer 403: the token is valid, the person may not use /mcp.
var (
	errRoleMissing = errors.New("mcp: realm role missing")
	errNotMember   = errors.New("mcp: not a bound household member")
)

// errProviderDown: the OpenID provider's keys could not be fetched, so the token was not checked at
// all (503). Not the client's failure, so it does not count against its address.
var errProviderDown = errors.New("mcp: the sign-in provider cannot be reached")

// maxJWT bounds what is parsed as a JWT (access tokens are a few KB).
const maxJWT = 16 << 10

// looksLikeJWT tells a compact JWS (header.payload.signature, base64url, a JSON header with alg)
// from anything else, before any key or database is touched. Personal tokens start with
// TokenPrefix and contain no dot.
func looksLikeJWT(s string) bool {
	if len(s) > maxJWT || strings.HasPrefix(s, TokenPrefix) {
		return false
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return false
	}
	for _, p := range parts {
		if p == "" || strings.Trim(p, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_") != "" {
			return false
		}
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return false
	}
	var h struct {
		Alg string `json:"alg"`
	}
	return json.Unmarshal(raw, &h) == nil && h.Alg != ""
}

// authenticateOAuth verifies an access token of the MCP client and resolves the member's
// row for it. Never logs the token.
func (e *Endpoint) authenticateOAuth(ctx context.Context, token string) (Principal, error) {
	claims, err := e.oauth.Verifier.Verify(ctx, token)
	if errors.Is(err, httpx.ErrForbiddenRole) {
		return Principal{}, errRoleMissing
	}
	if errors.Is(err, httpx.ErrProviderUnavailable) {
		e.logger.WarnContext(ctx, "mcp: oauth token not checked", "error", err)
		return Principal{}, errProviderDown
	}
	if err != nil {
		// The verifier's error names the failed check (expired, audience, signature), not the token.
		e.logger.InfoContext(ctx, "mcp: oauth token rejected", "error", err)
		return Principal{}, ErrUnauthorized
	}
	sc, err := e.oauth.Members.ResolveSubject(ctx, claims.Subject)
	if errors.Is(err, httpx.ErrUnknownUser) {
		return Principal{}, errNotMember
	}
	if err != nil {
		return Principal{}, err
	}
	return e.accounts.AuthenticateOAuth(ctx, sc, e.oauth.ClientID)
}

// WithOAuth lets MCP clients sign in with the OpenID provider (§9.70).
func (e *Endpoint) WithOAuth(o OAuth, accounts OAuthAccounts) *Endpoint {
	o.PublicOrigin = strings.TrimRight(o.PublicOrigin, "/")
	e.oauth, e.accounts = &o, accounts
	return e
}

// protectedResource is the RFC 9728 document.
type protectedResource struct {
	Resource               string   `json:"resource"`
	AuthorizationServers   []string `json:"authorization_servers"`
	BearerMethodsSupported []string `json:"bearer_methods_supported"`
	ScopesSupported        []string `json:"scopes_supported"`
	ResourceName           string   `json:"resource_name"`
}

// MetadataHandler serves the protected resource metadata: no auth, no personal data, cacheable.
func (e *Endpoint) MetadataHandler() http.Handler {
	o := e.oauth
	body, _ := json.Marshal(protectedResource{Resource: o.resource(), AuthorizationServers: []string{o.Issuer},
		BearerMethodsSupported: []string{"header"}, ScopesSupported: []string{"openid", "offline_access"},
		ResourceName: "lifeholder"})
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "public, max-age=3600")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		_, _ = w.Write(body)
	})
}

// MountMetadata registers the metadata at MetadataPath and MetadataPath + Path when OAuth is on.
func (e *Endpoint) MountMetadata(mux *http.ServeMux) {
	if e.oauth == nil {
		return
	}
	h := e.MetadataHandler()
	mux.Handle("GET "+MetadataPath, h)
	mux.Handle("GET "+MetadataPath+Path, h)
}
