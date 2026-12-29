package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/mail"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/httpx"
)

// Config is the platform configuration. Module settings live in the modules' own loaders so this
// struct does not grow with every feature.
type Config struct {
	HTTPAddr        string
	MetricsAddr     string
	PublicOrigin    string // scheme://host[:port], no path; CSRF compares Origin against it
	LogLevel        slog.Level
	ShutdownTimeout time.Duration

	// AllowedOrigins are further browser origins of this installation (ALLOWED_ORIGINS, comma
	// separated, normalised): CSRF accepts them next to PublicOrigin. Links and OAuth redirects
	// keep using PublicOrigin alone.
	AllowedOrigins []string
	// TrustedProxies are the peers whose X-Forwarded-For names the client (TRUSTED_PROXIES,
	// default httpx.DefaultTrustedProxies: loopback and private ranges).
	TrustedProxies httpx.TrustedProxies

	DatabaseURL        string // lifeholder_app, RLS enforced
	MigrateDatabaseURL string // lifeholder_owner, runs River + goose migrations
	SystemDatabaseURL  string // lifeholder_system, BYPASSRLS, AsSystem only

	// AuthMode is how people sign in (AUTH_MODE): proxy (the default), login, dev or demo.
	AuthMode AuthMode
	OIDC     OIDC
	// ProxyLogoutURL is where the web's «Sign out» goes in proxy mode (AUTH_PROXY_LOGOUT_URL,
	// default /oauth2/logout, Envoy Gateway's OIDC filter; oauth2-proxy's is /oauth2/sign_out).
	ProxyLogoutURL string
	// DevAuthUser is honoured only by binaries built with -tags dev (httpx.DevAuth), and Load
	// rejects it together with OIDC_ISSUER so a dev flag cannot silently sit next to real auth.
	DevAuthUser string
	// Demo is LIFEHOLDER_DEMO=1: this installation is a sandbox with synthetic data. It goes only
	// together with AUTH_MODE=demo (each needs the other), unlocks LLM_PRIMARY_PROVIDER=fake and
	// `lifeholder seed-demo`.
	Demo bool
	// DemoMembers is LIFEHOLDER_DEMO_MEMBERS (1 to 3, default 2), demo mode only: the size of the
	// demo household when HOUSEHOLD_MEMBERS is unset, and seed-demo's default --members.
	DemoMembers int

	HouseholdMembers []string // lower-cased emails

	SealKeys      map[string][]byte // key id -> 32-byte AES key
	SealActiveKey string

	// BlobBackend is "s3" (any S3-compatible service: MinIO, AWS, ...; the default), "fs" (files
	// under BlobFSDir, for a single-node install) or "memory". Memory loses every file on restart;
	// the binary accepts it only when built with -tags dev (local runs and the end-to-end check).
	BlobBackend string
	S3          S3
	BlobFSDir   string // BLOB_FS_DIR, absolute; required with BLOB_BACKEND=fs
	BlobSeal    bool   // app-side envelope encryption of blobs (§9.5); on unless BLOB_SEAL=false

	OTel OTel

	LLMDailyBudgetUSD decimal.Decimal // per household and day; 0 = unlimited
}

// AuthMode is how people sign in.
type AuthMode string

const (
	// AuthProxy: a reverse proxy (Envoy Gateway, oauth2-proxy) signs people in with the OpenID
	// provider and forwards the access token as a Bearer; the app verifies it again. The default.
	AuthProxy AuthMode = "proxy"
	// AuthLogin: the app signs people in itself (authorization code + PKCE) and keeps a session
	// cookie; Bearer tokens (MCP, API clients) are accepted as in proxy mode.
	AuthLogin AuthMode = "login"
	// AuthDev: every request is DEV_AUTH_USER (binaries built with -tags dev only).
	AuthDev AuthMode = "dev"
	// AuthDemo: a sandbox with synthetic data. A sign-in page lists the household members and
	// signs in as the one picked, without a provider or a password; bearer tokens are refused.
	// Needs LIFEHOLDER_DEMO=1, invented member addresses (DemoDomain) and no OIDC_ISSUER.
	AuthDemo AuthMode = "demo"
)

// DemoAddresses are the members of the demo household, in order, when HOUSEHOLD_MEMBERS is unset
// (LIFEHOLDER_DEMO_MEMBERS of them): example.com is reserved for documentation (RFC 2606).
var DemoAddresses = []string{"anna@example.com", "boris@example.com", "clara@example.com"}

// MaxDemoMembers is the largest demo household seed-demo builds.
const MaxDemoMembers = 3

// DemoDomain reports whether an e-mail domain is reserved and cannot belong to a real person
// (RFC 2606, RFC 6761): example.com, example.net, example.org and their subdomains, and the
// .example, .test, .invalid and .localhost names. Demo mode signs anyone in as any member, so it
// accepts only such members: switched on by mistake next to a real household, it does not start.
func DemoDomain(domain string) bool {
	d := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(domain)), ".")
	for _, base := range []string{"example.com", "example.net", "example.org"} {
		if d == base || strings.HasSuffix(d, "."+base) {
			return true
		}
	}
	for _, tld := range []string{"example", "test", "invalid", "localhost"} {
		if d == tld || strings.HasSuffix(d, "."+tld) {
			return true
		}
	}
	return false
}

// OIDC settings: the OpenID provider whose access tokens the app verifies (every mode but dev and
// demo) and, in login mode, the client the app signs people in with.
type OIDC struct {
	Issuer       string
	Audience     string // required in aud
	ClientID     string // the app's client: azp/client_id when the token names one; defaults to Audience
	RequiredRole string // must be among the roles; "" = no role check (OIDC_REQUIRED_ROLE=none)
	RolesClaim   string // claim name or dotted path; default realm_access.roles (Keycloak)
	JWKSURL      string // "" = jwks_uri from <issuer>/.well-known/openid-configuration

	// Login mode only.
	ClientSecret string        // empty: a public client (PKCE alone)
	Scopes       []string      // OIDC_SCOPES, default openid email profile
	SessionTTL   time.Duration // OIDC_SESSION_TTL, default 12h, absolute from sign-in
	ProviderName string        // OIDC_PROVIDER_NAME, shown on the sign-in button; default the issuer's host
}

// RedirectURL is the login's redirect URI (register it at the provider).
func (c Config) RedirectURL() string { return c.PublicOrigin + "/auth/callback" }

// S3 settings for an S3-compatible object store.
type S3 struct {
	Endpoint  string // host:port, no scheme
	Bucket    string
	AccessKey string
	SecretKey string
	Region    string
	UseSSL    bool
	PathStyle bool
	CAFile    string // extra PEM roots, e.g. for a private CA's certificate
}

// OTel settings. Tracing exports only when Endpoint is set.
type OTel struct {
	Endpoint    string
	ServiceName string
}

// LogValue keeps secrets out of logs when the config is logged at startup.
func (c Config) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("http_addr", c.HTTPAddr),
		slog.String("metrics_addr", c.MetricsAddr),
		slog.String("public_origin", c.PublicOrigin),
		slog.Any("allowed_origins", c.AllowedOrigins),
		slog.String("trusted_proxies", c.TrustedProxies.String()),
		slog.String("log_level", c.LogLevel.String()),
		slog.String("auth_mode", string(c.AuthMode)),
		slog.String("oidc_issuer", c.OIDC.Issuer),
		slog.String("oidc_roles_claim", c.OIDC.RolesClaim),
		slog.Bool("oidc_client_secret", c.OIDC.ClientSecret != ""),
		slog.Bool("dev_auth", c.DevAuthUser != ""),
		slog.Bool("demo", c.Demo),
		slog.Int("household_members", len(c.HouseholdMembers)),
		slog.Int("seal_keys", len(c.SealKeys)),
		slog.String("seal_active_key", c.SealActiveKey),
		slog.String("blob_backend", c.BlobBackend),
		slog.String("s3_endpoint", c.S3.Endpoint),
		slog.String("s3_bucket", c.S3.Bucket),
		slog.String("blob_fs_dir", c.BlobFSDir),
		slog.Bool("blob_seal", c.BlobSeal),
		slog.Bool("otel_export", c.OTel.Endpoint != ""),
		slog.String("llm_daily_budget_usd", c.LLMDailyBudgetUSD.String()),
	)
}

// Origins are the browser origins CSRF accepts: PublicOrigin and AllowedOrigins.
func (c Config) Origins() httpx.Origins { return httpx.NewOrigins(c.PublicOrigin, c.AllowedOrigins...) }

var keyIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)

// Load reads and validates the configuration. getenv is os.Getenv in main and a map lookup in
// tests. All problems are reported together so a misconfigured pod shows every error at once.
func Load(getenv func(string) string) (Config, error) {
	var errs []error
	fail := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	str := func(k, def string) string {
		if v := strings.TrimSpace(getenv(k)); v != "" {
			return v
		}
		return def
	}
	required := func(k string) string {
		v := strings.TrimSpace(getenv(k))
		if v == "" {
			fail("%s is required", k)
		}
		return v
	}
	boolean := func(k string, def bool) bool {
		v := strings.TrimSpace(getenv(k))
		if v == "" {
			return def
		}
		b, err := strconv.ParseBool(v)
		if err != nil {
			fail("%s: not a boolean: %q", k, v)
			return def
		}
		return b
	}
	duration := func(k string, def time.Duration) time.Duration {
		v := strings.TrimSpace(getenv(k))
		if v == "" {
			return def
		}
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			fail("%s: not a positive duration: %q", k, v)
			return def
		}
		return d
	}

	c := Config{
		HTTPAddr:           str("HTTP_ADDR", ":8080"),
		MetricsAddr:        str("METRICS_ADDR", ":9090"),
		ShutdownTimeout:    duration("SHUTDOWN_TIMEOUT", 90*time.Second),
		DatabaseURL:        required("DATABASE_URL"),
		MigrateDatabaseURL: required("MIGRATE_DATABASE_URL"),
		SystemDatabaseURL:  required("SYSTEM_DATABASE_URL"),
		DevAuthUser:        str("DEV_AUTH_USER", ""),
		Demo:               boolean("LIFEHOLDER_DEMO", false),
		BlobSeal:           boolean("BLOB_SEAL", true),
		OTel: OTel{
			Endpoint:    str("OTEL_EXPORTER_OTLP_ENDPOINT", ""),
			ServiceName: str("OTEL_SERVICE_NAME", "lifeholder"),
		},
	}

	if err := c.LogLevel.UnmarshalText([]byte(str("LOG_LEVEL", "info"))); err != nil {
		fail("LOG_LEVEL: %v", err)
	}

	for _, k := range []string{"DATABASE_URL", "MIGRATE_DATABASE_URL", "SYSTEM_DATABASE_URL"} {
		if v := getenv(k); v != "" {
			if u, err := url.Parse(v); err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
				fail("%s: must be a postgres:// URL", k)
			}
		}
	}
	if c.DatabaseURL != "" && c.DatabaseURL == c.MigrateDatabaseURL {
		// The app role must not own the schema: an owner can disable RLS.
		fail("DATABASE_URL and MIGRATE_DATABASE_URL must use different roles")
	}

	c.PublicOrigin = required("PUBLIC_ORIGIN")
	if c.PublicOrigin != "" {
		u, err := url.Parse(c.PublicOrigin)
		switch {
		case err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "":
			fail("PUBLIC_ORIGIN: must be http(s)://host[:port]")
		case (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "":
			fail("PUBLIC_ORIGIN: must not have a path, query or fragment")
		default:
			c.PublicOrigin = u.Scheme + "://" + u.Host
		}
	}

	for raw := range strings.SplitSeq(str("ALLOWED_ORIGINS", ""), ",") {
		if raw = strings.TrimSpace(raw); raw == "" {
			continue
		}
		o, err := httpx.NormalizeOrigin(raw)
		if err != nil {
			fail("ALLOWED_ORIGINS: %q: %v", raw, err)
			continue
		}
		if !slices.Contains(c.AllowedOrigins, o) {
			c.AllowedOrigins = append(c.AllowedOrigins, o)
		}
	}
	if tp, err := httpx.ParseTrustedProxies(str("TRUSTED_PROXIES", httpx.DefaultTrustedProxies)); err != nil {
		fail("TRUSTED_PROXIES: %v", err)
	} else {
		c.TrustedProxies = tp
	}

	c.loadAuth(getenv, str, duration, fail)

	members := strings.TrimSpace(getenv("HOUSEHOLD_MEMBERS"))
	if c.AuthMode == AuthDemo {
		c.DemoMembers = 2
		if v := strings.TrimSpace(getenv("LIFEHOLDER_DEMO_MEMBERS")); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 || n > MaxDemoMembers {
				fail("LIFEHOLDER_DEMO_MEMBERS: 1 to %d", MaxDemoMembers)
			} else {
				c.DemoMembers = n
			}
		}
		if members == "" {
			members = strings.Join(DemoAddresses[:c.DemoMembers], ",")
		}
	}
	if members == "" {
		fail("HOUSEHOLD_MEMBERS is required")
	}
	for raw := range strings.SplitSeq(members, ",") {
		raw = strings.ToLower(strings.TrimSpace(raw))
		if raw == "" {
			continue
		}
		a, err := mail.ParseAddress(raw)
		if err != nil || a.Address != raw {
			fail("HOUSEHOLD_MEMBERS: invalid email %q", raw)
			continue
		}
		if slices.Contains(c.HouseholdMembers, raw) {
			fail("HOUSEHOLD_MEMBERS: duplicate email %q", raw)
			continue
		}
		c.HouseholdMembers = append(c.HouseholdMembers, raw)
	}

	if c.AuthMode == AuthDemo {
		for _, m := range c.HouseholdMembers {
			if _, domain, _ := strings.Cut(m, "@"); !DemoDomain(domain) {
				fail("AUTH_MODE=demo signs anyone in as any member: HOUSEHOLD_MEMBERS must be invented addresses " +
					"(example.com, example.org, example.net, or a .example or .test domain)")
				break
			}
		}
	}

	c.SealKeys, c.SealActiveKey = parseSealKeys(required("SEAL_KEYS"), required("SEAL_ACTIVE_KEY"), fail)

	c.BlobBackend = str("BLOB_BACKEND", "s3")
	switch c.BlobBackend {
	case "s3":
		c.S3 = S3{
			Endpoint:  required("S3_ENDPOINT"),
			Bucket:    required("S3_BUCKET"),
			AccessKey: required("S3_ACCESS_KEY"),
			SecretKey: required("S3_SECRET_KEY"),
			Region:    str("S3_REGION", "us-east-1"),
			UseSSL:    boolean("S3_USE_SSL", true),
			PathStyle: boolean("S3_PATH_STYLE", true),
			CAFile:    str("S3_CA_FILE", ""),
		}
		if strings.Contains(c.S3.Endpoint, "://") {
			fail("S3_ENDPOINT: host:port without scheme (use S3_USE_SSL)")
		}
	case "fs":
		c.BlobFSDir = required("BLOB_FS_DIR")
		if c.BlobFSDir != "" && !filepath.IsAbs(c.BlobFSDir) {
			fail("BLOB_FS_DIR: must be an absolute path")
		}
	case "memory":
	default:
		fail("BLOB_BACKEND: must be s3, fs or memory")
	}

	if v := str("LLM_DAILY_BUDGET_USD", "0"); v != "" {
		d, err := decimal.NewFromString(v)
		if err != nil || d.IsNegative() {
			fail("LLM_DAILY_BUDGET_USD: not a non-negative decimal: %q", v)
		} else {
			c.LLMDailyBudgetUSD = d
		}
	}

	if len(errs) > 0 {
		return Config{}, fmt.Errorf("config: %w", errors.Join(errs...))
	}
	return c, nil
}

// loadAuth reads AUTH_MODE and the OIDC_* settings. Every name the proxy mode used keeps its
// meaning; OIDC_JWKS_URL unset now means discovery, which finds Keycloak's certs endpoint as the
// old default did.
func (c *Config) loadAuth(getenv func(string) string, str func(k, def string) string,
	duration func(k string, def time.Duration) time.Duration, fail func(string, ...any)) {
	c.OIDC = OIDC{
		Issuer:       strings.TrimRight(str("OIDC_ISSUER", ""), "/"),
		Audience:     str("OIDC_AUDIENCE", "lifeholder"),
		RequiredRole: str("OIDC_REQUIRED_ROLE", "lifeholder"),
		RolesClaim:   str("OIDC_ROLES_CLAIM", "realm_access.roles"),
		JWKSURL:      str("OIDC_JWKS_URL", ""),
		ClientSecret: strings.TrimSpace(getenv("OIDC_CLIENT_SECRET")),
		SessionTTL:   duration("OIDC_SESSION_TTL", 12*time.Hour),
	}
	c.OIDC.ClientID = str("OIDC_CLIENT_ID", c.OIDC.Audience)
	if strings.EqualFold(c.OIDC.RequiredRole, "none") {
		c.OIDC.RequiredRole = ""
	}
	if strings.ContainsAny(c.OIDC.RolesClaim, " \t") || strings.HasPrefix(c.OIDC.RolesClaim, ".") || strings.HasSuffix(c.OIDC.RolesClaim, ".") {
		fail("OIDC_ROLES_CLAIM: a claim name or a dotted path such as realm_access.roles")
	}
	c.OIDC.Scopes = strings.Fields(str("OIDC_SCOPES", "openid email profile"))
	if !slices.Contains(c.OIDC.Scopes, "openid") {
		fail("OIDC_SCOPES: must include openid")
	}
	if c.OIDC.SessionTTL < 5*time.Minute || c.OIDC.SessionTTL > 30*24*time.Hour {
		fail("OIDC_SESSION_TTL: from 5m to 720h")
	}
	if c.OIDC.JWKSURL != "" && !httpURL(c.OIDC.JWKSURL) {
		fail("OIDC_JWKS_URL: must be an http(s) URL")
	}
	c.ProxyLogoutURL = str("AUTH_PROXY_LOGOUT_URL", "/oauth2/logout")
	if local := strings.HasPrefix(c.ProxyLogoutURL, "/") && !strings.HasPrefix(c.ProxyLogoutURL, "//"); !local && !httpURL(c.ProxyLogoutURL) {
		fail("AUTH_PROXY_LOGOUT_URL: a path on this origin or an http(s) URL")
	}

	switch mode := AuthMode(strings.ToLower(str("AUTH_MODE", ""))); mode {
	case "":
		c.AuthMode = AuthProxy
		if c.DevAuthUser != "" {
			c.AuthMode = AuthDev
		}
	case AuthProxy, AuthLogin, AuthDev, AuthDemo:
		c.AuthMode = mode
	default:
		fail("AUTH_MODE: must be proxy, login, dev or demo")
		return
	}
	switch {
	case c.AuthMode == AuthDev && c.DevAuthUser == "":
		fail("AUTH_MODE=dev needs DEV_AUTH_USER")
	case c.AuthMode != AuthDev && c.DevAuthUser != "" && c.OIDC.Issuer != "":
		fail("DEV_AUTH_USER must not be set together with OIDC_ISSUER")
	case c.AuthMode != AuthDev && c.DevAuthUser != "":
		fail("DEV_AUTH_USER needs AUTH_MODE=dev (or no AUTH_MODE)")
	case c.AuthMode == AuthDev && c.OIDC.Issuer != "":
		fail("DEV_AUTH_USER must not be set together with OIDC_ISSUER")
	case (c.AuthMode == AuthProxy || c.AuthMode == AuthLogin) && c.OIDC.Issuer == "":
		fail("OIDC_ISSUER is required")
	case c.AuthMode == AuthDemo && !c.Demo:
		fail("AUTH_MODE=demo signs anyone in without a password: set LIFEHOLDER_DEMO=1 as well, for a sandbox with synthetic data only")
	case c.AuthMode != AuthDemo && c.Demo:
		fail("LIFEHOLDER_DEMO=1 needs AUTH_MODE=demo")
	case c.AuthMode == AuthDemo && c.OIDC.Issuer != "":
		// No provider's tokens next to a sign-in without a password: a demo is no way into an
		// installation whose people sign in for real.
		fail("AUTH_MODE=demo must not be set together with OIDC_ISSUER")
	}
	if c.OIDC.Issuer != "" {
		if !httpURL(c.OIDC.Issuer) {
			fail("OIDC_ISSUER: must be an http(s) URL")
		} else if u, err := url.Parse(c.OIDC.Issuer); err == nil {
			c.OIDC.ProviderName = str("OIDC_PROVIDER_NAME", u.Hostname())
		}
	}
	if (c.AuthMode == AuthLogin || c.AuthMode == AuthDemo) && c.PublicOrigin != "" {
		// The session cookie is Secure; a browser keeps a Secure cookie over plain http only for
		// loopback, so any other http origin could never sign in.
		if u, err := url.Parse(c.PublicOrigin); err == nil && u.Scheme != "https" && !loopbackHost(u.Hostname()) {
			fail("AUTH_MODE=%s: PUBLIC_ORIGIN must be https (or http://localhost)", c.AuthMode)
		}
	}
}

// httpURL reports whether s is an absolute http(s) URL with a host.
func httpURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != ""
}

// loopbackHost reports whether host is localhost or a loopback address.
func loopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// parseSealKeys parses SEAL_KEYS=id:base64,id2:base64. Error messages never include key material.
func parseSealKeys(rawKeys, active string, fail func(string, ...any)) (map[string][]byte, string) {
	keys := map[string][]byte{}
	if rawKeys == "" {
		return keys, active
	}
	for entry := range strings.SplitSeq(rawKeys, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		id, b64, ok := strings.Cut(entry, ":")
		if !ok || !keyIDPattern.MatchString(id) {
			fail("SEAL_KEYS: entries must be <id>:<base64>, id of [A-Za-z0-9_-]")
			continue
		}
		key, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			key, err = base64.RawURLEncoding.DecodeString(b64)
		}
		if err != nil || len(key) != 32 {
			fail("SEAL_KEYS: key %q must be 32 bytes of base64", id)
			continue
		}
		if _, dup := keys[id]; dup {
			fail("SEAL_KEYS: duplicate key id %q", id)
			continue
		}
		keys[id] = key
	}
	if active != "" {
		if _, ok := keys[active]; !ok {
			fail("SEAL_ACTIVE_KEY: %q is not in SEAL_KEYS", active)
		}
	}
	return keys, active
}
