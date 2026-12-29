package mcp

import (
	"cmp"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/mcp/v1/mcpv1connect"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
)

// Defaults for the per-token rate limit: an agent answering one question makes a handful of calls.
const (
	DefaultRatePerMinute = 60
	DefaultBurst         = 20
	// DefaultWritePerHour bounds the changing operator calls of one token (§9.67).
	DefaultWritePerHour = 60
)

// Config is the module's own configuration.
type Config struct {
	Limits  Limits
	Version string // reported to clients as the server version
	OAuth   OAuthConfig
}

// DefaultOAuthClient is the provider's client MCP clients sign in with (§9.70): its id (azp) and,
// through an audience mapper, the aud of its access tokens.
const DefaultOAuthClient = "lifeholder-mcp"

// OAuthConfig turns on the OAuth sign-in of MCP clients (§9.70). Issuer, role, roles claim and JWKS
// are the web's (OIDC_*); the client has its own audience and azp (MCP_OAUTH_AUDIENCE,
// MCP_OAUTH_CLIENT_ID).
type OAuthConfig struct {
	// Enabled is on unless MCP_OAUTH_ENABLED=false; without a provider (DEV_AUTH_USER) the
	// composition root leaves it off, unless it was asked for explicitly (Required), which fails.
	Enabled  bool
	Required bool   // MCP_OAUTH_ENABLED=true was set
	Audience string // must be in aud
	ClientID string // must equal azp
}

// LoadConfig reads MCP_RATE_PER_MINUTE (1..600, default 60), MCP_RATE_BURST (1..200, default 20),
// MCP_WRITE_PER_HOUR (1..1000, default 60), the member's limits over MCP and the assistant
// AGENT_RATE_PER_MINUTE (1..1200, default 120), AGENT_RATE_BURST (1..400, default 40) and
// AGENT_WRITE_PER_HOUR (1..2000, default 120), and MCP_OAUTH_ENABLED (default on with OIDC),
// MCP_OAUTH_AUDIENCE and MCP_OAUTH_CLIENT_ID (both default lifeholder-mcp).
func LoadConfig(getenv func(string) string) (Config, error) {
	cfg := Config{Limits: Limits{PerMinute: DefaultRatePerMinute, Burst: DefaultBurst, WritePerHour: DefaultWritePerHour,
		MemberPerMinute: agenttools.DefaultMemberPerMinute, MemberBurst: agenttools.DefaultMemberBurst,
		MemberWritesPerHour: agenttools.DefaultMemberWritesPerHour}}
	switch v := strings.ToLower(strings.TrimSpace(getenv("MCP_OAUTH_ENABLED"))); v {
	case "":
		cfg.OAuth.Enabled = true
	case "false", "0", "no":
	case "true", "1", "yes":
		cfg.OAuth.Enabled, cfg.OAuth.Required = true, true
	default:
		return Config{}, errors.New("mcp: MCP_OAUTH_ENABLED must be true or false")
	}
	cfg.OAuth.Audience = cmp.Or(strings.TrimSpace(getenv("MCP_OAUTH_AUDIENCE")), DefaultOAuthClient)
	cfg.OAuth.ClientID = cmp.Or(strings.TrimSpace(getenv("MCP_OAUTH_CLIENT_ID")), DefaultOAuthClient)
	for _, v := range []string{cfg.OAuth.Audience, cfg.OAuth.ClientID} {
		if len(v) > maxNameRunes || strings.ContainsAny(v, " \t\"\\") {
			return Config{}, fmt.Errorf("mcp: MCP_OAUTH_AUDIENCE and MCP_OAUTH_CLIENT_ID must be client ids of at most %d characters", maxNameRunes)
		}
	}
	for _, v := range []struct {
		env      string
		dst      *int
		min, max int
	}{{"MCP_RATE_PER_MINUTE", &cfg.Limits.PerMinute, 1, 600}, {"MCP_RATE_BURST", &cfg.Limits.Burst, 1, 200},
		{"MCP_WRITE_PER_HOUR", &cfg.Limits.WritePerHour, 1, 1000},
		{"AGENT_RATE_PER_MINUTE", &cfg.Limits.MemberPerMinute, 1, 1200}, {"AGENT_RATE_BURST", &cfg.Limits.MemberBurst, 1, 400},
		{"AGENT_WRITE_PER_HOUR", &cfg.Limits.MemberWritesPerHour, 1, 2000}} {
		s := strings.TrimSpace(getenv(v.env))
		if s == "" {
			continue
		}
		n, err := strconv.Atoi(s)
		if err != nil || n < v.min || n > v.max {
			return Config{}, fmt.Errorf("mcp: %s must be a number from %d to %d", v.env, v.min, v.max)
		}
		*v.dst = n
	}
	return cfg, nil
}

// Deps are the ports the module is built from.
type Deps struct {
	DB        DB
	Publisher events.Publisher
	// Tools is the agent tool registry, usually late-bound (it exists after module.NewSet).
	Tools Tools
	// Ops are the operator tools (agenttools.NewOpsRegistry), served with allow_write; optional.
	Ops    Tools
	Policy Policy
	// Sessions tracks the tokens' agent sessions (actions.Sessions); optional.
	Sessions agenttools.SessionTracker
	// Calls is the call journal every tool call goes into (actions.CallLog); optional.
	Calls agenttools.CallLog
	// Limiter keeps the call budgets (actions.RateLimiter); nil keeps them in this process.
	Limiter agenttools.Limiter
	Clock   clock.Clock
	Logger  *slog.Logger
}

// Module is the MCP bounded context: personal tokens and the /mcp endpoint.
type Module struct {
	module.Base
	limits   Limits
	svc      *Service
	endpoint *Endpoint
	tools    Tools
	ops      Tools
	policy   Policy
	logger   *slog.Logger
	oauthCfg OAuthConfig
	oauth    bool
}

var _ module.Module = (*Module)(nil)

// New wires the module (server/wire_mcp.go).
func New(cfg Config, d Deps) (*Module, error) {
	if d.DB == nil || d.Publisher == nil || d.Tools == nil || d.Logger == nil {
		return nil, errors.New("mcp: DB, Publisher, Tools and Logger are required")
	}
	svc := NewService(d.DB, d.Publisher, d.Clock)
	ep := NewEndpoint(svc, d.Tools, d.Policy, cfg.Limits, cfg.Version, d.Logger)
	if d.Ops != nil {
		ep.WithOps(d.Ops)
	}
	if d.Sessions != nil {
		ep.WithSessions(d.Sessions)
	}
	if d.Calls != nil {
		ep.WithCallLog(d.Calls)
	}
	if d.Limiter != nil {
		ep.WithLimiter(d.Limiter)
	}
	ep.WithMemberNames(svc.MemberNames)
	return &Module{limits: cfg.Limits, svc: svc, endpoint: ep, tools: d.Tools, ops: d.Ops, policy: d.Policy, logger: d.Logger, oauthCfg: cfg.OAuth}, nil
}

// OAuthConfig is what LoadConfig read about the OAuth sign-in; the composition root builds the
// verifier from it and calls EnableOAuth.
func (m *Module) OAuthConfig() OAuthConfig { return m.oauthCfg }

// EnableOAuth lets MCP clients sign in with the OpenID provider (§9.70); call it before the routes are
// mounted. o.ClientID defaults to the configured client.
func (m *Module) EnableOAuth(o OAuth) error {
	if o.Verifier == nil || o.Members == nil || o.Issuer == "" || o.PublicOrigin == "" {
		return errors.New("mcp: OAuth needs a verifier, members, the issuer and the public origin")
	}
	if o.ClientID == "" {
		o.ClientID = m.oauthCfg.ClientID
	}
	m.endpoint.WithOAuth(o, m.svc)
	m.oauth = true
	return nil
}

// OAuthEnabled reports whether EnableOAuth ran.
func (m *Module) OAuthEnabled() bool { return m.oauth }

// PublicRoutes mounts the protected resource metadata (RFC 9728) outside /api, without a session,
// when OAuth is on.
func (m *Module) PublicRoutes(mux *http.ServeMux) { m.endpoint.MountMetadata(mux) }

// Rates are the call limits the endpoint applies; the assistant applies the member's part too.
func (m *Module) Rates() agenttools.RateLimits { return m.limits.Rates() }

// Service returns the token use cases.
func (m *Module) Service() *Service { return m.svc }

// Name implements module.Module.
func (m *Module) Name() string { return "mcp" }

// Endpoint is the MCP handler the composition root mounts at Path, outside /api and its session
// chain: it authenticates with its own bearer tokens (no cookies, so no CSRF).
func (m *Module) Endpoint() http.Handler { return m.endpoint }

// Routes implements module.Module: the token API under /api.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) { Mount(mux, mw, m.restServer(), m.logger) }

// restServer is the token API's handlers, which the REST routes and the RPCs share.
func (m *Module) restServer() *Server {
	return NewServer(m.svc, m.tools, m.ops, m.policy).WithOAuthClient(func() string {
		if !m.oauth {
			return ""
		}
		return m.endpoint.oauth.ClientID
	})
}

// RPC implements module.Module: lifeholder.mcp.v1 over the REST handlers (rpc.go).
func (m *Module) RPC(s *rpc.Servers) {
	NewRPCServer(m.restServer()).Register(s.Public)
	s.LimitBody(mcpv1connect.TokenServiceName, maxBody) // as the REST routes
}

// EventKinds implements module.Module.
func (m *Module) EventKinds() []events.KindSpec { return KindSpecs() }
