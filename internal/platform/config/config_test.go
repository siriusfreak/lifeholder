package config

import (
	"encoding/base64"
	"log/slog"
	"strings"
	"testing"
	"time"
)

var key32 = base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))

func validEnv() map[string]string {
	return map[string]string{
		"DATABASE_URL":         "postgres://lifeholder_app:x@db:5432/lifeholder",
		"MIGRATE_DATABASE_URL": "postgres://lifeholder_owner:x@db:5432/lifeholder",
		"SYSTEM_DATABASE_URL":  "postgres://lifeholder_system:x@db:5432/lifeholder",
		"PUBLIC_ORIGIN":        "https://lifeholder.example.test/",
		"OIDC_ISSUER":          "https://kc.example.test/auth/realms/master/",
		"HOUSEHOLD_MEMBERS":    "A@example.test, b@example.test",
		"SEAL_KEYS":            "k1:" + key32 + ",k2:" + key32,
		"SEAL_ACTIVE_KEY":      "k2",
		"S3_ENDPOINT":          "minio:9000",
		"S3_BUCKET":            "lifeholder",
		"S3_ACCESS_KEY":        "ak",
		"S3_SECRET_KEY":        "sk",
	}
}

func getenv(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestLoadValid(t *testing.T) {
	c, err := Load(getenv(validEnv()))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.PublicOrigin != "https://lifeholder.example.test" {
		t.Errorf("PublicOrigin = %q", c.PublicOrigin)
	}
	// OIDC_JWKS_URL unset: discovery finds the keys (Keycloak's certs endpoint, the old default).
	if c.OIDC.Issuer != "https://kc.example.test/auth/realms/master" || c.OIDC.JWKSURL != "" ||
		c.OIDC.Audience != "lifeholder" || c.OIDC.ClientID != "lifeholder" || c.OIDC.RequiredRole != "lifeholder" ||
		c.OIDC.RolesClaim != "realm_access.roles" || c.AuthMode != AuthProxy || c.ProxyLogoutURL != "/oauth2/logout" ||
		c.OIDC.SessionTTL != 12*time.Hour || strings.Join(c.OIDC.Scopes, " ") != "openid email profile" ||
		c.OIDC.ProviderName != "kc.example.test" || c.OIDC.ClientSecret != "" {
		t.Errorf("OIDC = %+v, mode %q", c.OIDC, c.AuthMode)
	}
	if c.RedirectURL() != "https://lifeholder.example.test/auth/callback" {
		t.Errorf("RedirectURL = %q", c.RedirectURL())
	}
	if strings.Join(c.HouseholdMembers, ",") != "a@example.test,b@example.test" {
		t.Errorf("HouseholdMembers = %v", c.HouseholdMembers)
	}
	if len(c.SealKeys) != 2 || c.SealActiveKey != "k2" {
		t.Errorf("seal keys = %d, active %q", len(c.SealKeys), c.SealActiveKey)
	}
	if c.HTTPAddr != ":8080" || c.MetricsAddr != ":9090" || c.LogLevel != slog.LevelInfo || c.ShutdownTimeout != 90*time.Second {
		t.Errorf("defaults wrong: %+v", c)
	}
	if !c.BlobSeal || !c.S3.UseSSL || !c.S3.PathStyle || c.S3.Region != "us-east-1" {
		t.Errorf("S3 defaults wrong: %+v blobseal=%v", c.S3, c.BlobSeal)
	}
	if !c.LLMDailyBudgetUSD.IsZero() {
		t.Errorf("budget = %v", c.LLMDailyBudgetUSD)
	}
}

func TestLoadErrors(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(m map[string]string)
		wantErr string
	}{
		{"missing db", func(m map[string]string) { delete(m, "DATABASE_URL") }, "DATABASE_URL is required"},
		{"same role", func(m map[string]string) { m["MIGRATE_DATABASE_URL"] = m["DATABASE_URL"] }, "different roles"},
		{"bad scheme", func(m map[string]string) { m["SYSTEM_DATABASE_URL"] = "mysql://x" }, "SYSTEM_DATABASE_URL: must be a postgres"},
		{"origin path", func(m map[string]string) { m["PUBLIC_ORIGIN"] = "https://x.test/app" }, "PUBLIC_ORIGIN: must not have a path"},
		{"origin scheme", func(m map[string]string) { m["PUBLIC_ORIGIN"] = "x.test" }, "PUBLIC_ORIGIN: must be http"},
		{"no auth", func(m map[string]string) { delete(m, "OIDC_ISSUER") }, "OIDC_ISSUER is required"},
		{"dev with oidc", func(m map[string]string) { m["DEV_AUTH_USER"] = "a@example.test" }, "DEV_AUTH_USER must not be set together"},
		{"bad member", func(m map[string]string) { m["HOUSEHOLD_MEMBERS"] = "not-an-email" }, "invalid email"},
		{"dup member", func(m map[string]string) { m["HOUSEHOLD_MEMBERS"] = "a@x.test,A@x.test" }, "duplicate email"},
		{"short key", func(m map[string]string) { m["SEAL_KEYS"] = "k1:c2hvcnQ=" }, `key "k1" must be 32 bytes`},
		{"bad key id", func(m map[string]string) { m["SEAL_KEYS"] = "k.1:" + key32 }, "entries must be"},
		{"active missing", func(m map[string]string) { m["SEAL_ACTIVE_KEY"] = "k9" }, `"k9" is not in SEAL_KEYS`},
		{"s3 scheme", func(m map[string]string) { m["S3_ENDPOINT"] = "http://minio:9000" }, "without scheme"},
		{"bool", func(m map[string]string) { m["BLOB_SEAL"] = "maybe" }, "BLOB_SEAL: not a boolean"},
		{"blob backend", func(m map[string]string) { m["BLOB_BACKEND"] = "disk" }, "BLOB_BACKEND: must be s3, fs or memory"},
		{"fs dir missing", func(m map[string]string) { m["BLOB_BACKEND"] = "fs" }, "BLOB_FS_DIR is required"},
		{"fs dir relative", func(m map[string]string) { m["BLOB_BACKEND"], m["BLOB_FS_DIR"] = "fs", "data/blobs" }, "BLOB_FS_DIR: must be an absolute path"},
		{"budget", func(m map[string]string) { m["LLM_DAILY_BUDGET_USD"] = "-1" }, "LLM_DAILY_BUDGET_USD"},
		{"log level", func(m map[string]string) { m["LOG_LEVEL"] = "loud" }, "LOG_LEVEL"},
		{"duration", func(m map[string]string) { m["SHUTDOWN_TIMEOUT"] = "soon" }, "SHUTDOWN_TIMEOUT"},
		{"trusted proxies", func(m map[string]string) { m["TRUSTED_PROXIES"] = "10.0.0.0/8,proxy.lan" }, "TRUSTED_PROXIES"},
		{"allowed origin", func(m map[string]string) { m["ALLOWED_ORIGINS"] = "https://ok.test,https://x.test/app" }, "ALLOWED_ORIGINS"},
		{"auth mode", func(m map[string]string) { m["AUTH_MODE"] = "header" }, "AUTH_MODE: must be"},
		{"dev mode without user", func(m map[string]string) { delete(m, "OIDC_ISSUER"); m["AUTH_MODE"] = "dev" }, "AUTH_MODE=dev needs DEV_AUTH_USER"},
		{"dev user in login mode", func(m map[string]string) {
			delete(m, "OIDC_ISSUER")
			m["AUTH_MODE"], m["DEV_AUTH_USER"] = "login", "a@example.test"
		}, "DEV_AUTH_USER needs AUTH_MODE=dev"},
		{"login without issuer", func(m map[string]string) { delete(m, "OIDC_ISSUER"); m["AUTH_MODE"] = "login" }, "OIDC_ISSUER is required"},
		{"login over plain http", func(m map[string]string) {
			m["AUTH_MODE"], m["PUBLIC_ORIGIN"] = "login", "http://lifeholder.example.test"
		}, "PUBLIC_ORIGIN must be https"},
		{"roles claim", func(m map[string]string) { m["OIDC_ROLES_CLAIM"] = "realm_access." }, "OIDC_ROLES_CLAIM"},
		{"scopes", func(m map[string]string) { m["OIDC_SCOPES"] = "email profile" }, "OIDC_SCOPES: must include openid"},
		{"session ttl", func(m map[string]string) { m["OIDC_SESSION_TTL"] = "1m" }, "OIDC_SESSION_TTL"},
		{"jwks url", func(m map[string]string) { m["OIDC_JWKS_URL"] = "keycloak/certs" }, "OIDC_JWKS_URL"},
		{"proxy logout", func(m map[string]string) { m["AUTH_PROXY_LOGOUT_URL"] = "//evil.test/x" }, "AUTH_PROXY_LOGOUT_URL"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := validEnv()
			tc.mutate(m)
			_, err := Load(getenv(m))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want containing %q", err, tc.wantErr)
			}
			if strings.Contains(err.Error(), key32) {
				t.Fatal("error leaks key material")
			}
		})
	}
}

func TestLoadDevAuthAndOverrides(t *testing.T) {
	m := validEnv()
	delete(m, "OIDC_ISSUER")
	m["DEV_AUTH_USER"] = "a@example.test"
	m["BLOB_SEAL"] = "false"
	m["LOG_LEVEL"] = "debug"
	m["LLM_DAILY_BUDGET_USD"] = "7.50"
	m["OIDC_CLIENT_ID"] = "lh-client"
	c, err := Load(getenv(m))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.DevAuthUser != "a@example.test" || c.BlobSeal || c.LogLevel != slog.LevelDebug ||
		c.LLMDailyBudgetUSD.String() != "7.5" || c.OIDC.ClientID != "lh-client" || c.OIDC.JWKSURL != "" {
		t.Fatalf("unexpected config: %+v", c)
	}
}

// TestLoadAuthModes: the generic settings and every mode; the owner's proxy setup (all OIDC_* names
// as before) is TestLoadValid.
func TestLoadAuthModes(t *testing.T) {
	m := validEnv()
	m["AUTH_MODE"] = "Login"
	m["OIDC_CLIENT_SECRET"] = " s3cret "
	m["OIDC_ROLES_CLAIM"] = "groups"
	m["OIDC_REQUIRED_ROLE"] = "none"
	m["OIDC_SCOPES"] = "openid email"
	m["OIDC_SESSION_TTL"] = "8h"
	m["OIDC_PROVIDER_NAME"] = "Authentik"
	m["OIDC_JWKS_URL"] = "http://idp.internal/jwks"
	c, err := Load(getenv(m))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.AuthMode != AuthLogin || c.OIDC.ClientSecret != "s3cret" || c.OIDC.RolesClaim != "groups" || c.OIDC.RequiredRole != "" ||
		strings.Join(c.OIDC.Scopes, ",") != "openid,email" || c.OIDC.SessionTTL != 8*time.Hour ||
		c.OIDC.ProviderName != "Authentik" || c.OIDC.JWKSURL != "http://idp.internal/jwks" {
		t.Fatalf("login config = %+v", c.OIDC)
	}
	if strings.Contains(slog.Any("cfg", c).Value.Resolve().String(), "s3cret") {
		t.Fatal("LogValue leaks the client secret")
	}

	// Login over http is fine on loopback only.
	m["PUBLIC_ORIGIN"] = "http://localhost:8080"
	if _, err := Load(getenv(m)); err != nil {
		t.Fatalf("login on http://localhost: %v", err)
	}

	// Demo needs no provider, only LIFEHOLDER_DEMO=1 next to it.
	m = validEnv()
	delete(m, "OIDC_ISSUER")
	m["AUTH_MODE"] = "demo"
	m["LIFEHOLDER_DEMO"] = "1"
	if c, err := Load(getenv(m)); err != nil || c.AuthMode != AuthDemo || !c.Demo || c.DemoMembers != 2 {
		t.Fatalf("demo: %v %q", err, c.AuthMode)
	}

	// DEV_AUTH_USER alone is dev mode, as before AUTH_MODE existed; so is AUTH_MODE=dev.
	m = validEnv()
	delete(m, "OIDC_ISSUER")
	m["DEV_AUTH_USER"] = "a@example.test"
	for _, mode := range []string{"", "dev"} {
		m["AUTH_MODE"] = mode
		if c, err := Load(getenv(m)); err != nil || c.AuthMode != AuthDev {
			t.Fatalf("AUTH_MODE=%q with DEV_AUTH_USER: %v %q", mode, err, c.AuthMode)
		}
	}
}

func TestLoadMemoryBlobsNeedNoS3(t *testing.T) {
	m := validEnv()
	for _, k := range []string{"S3_ENDPOINT", "S3_BUCKET", "S3_ACCESS_KEY", "S3_SECRET_KEY"} {
		delete(m, k)
	}
	if _, err := Load(getenv(m)); err == nil {
		t.Fatal("s3 backend without S3 settings accepted")
	}
	m["BLOB_BACKEND"] = "memory"
	c, err := Load(getenv(m))
	if err != nil || c.BlobBackend != "memory" {
		t.Fatalf("memory backend: %v %q", err, c.BlobBackend)
	}
	m["BLOB_BACKEND"], m["BLOB_FS_DIR"] = "fs", "/var/lib/lifeholder/blobs"
	c, err = Load(getenv(m))
	if err != nil || c.BlobBackend != "fs" || c.BlobFSDir != "/var/lib/lifeholder/blobs" || c.S3 != (S3{}) {
		t.Fatalf("fs backend: %v %+v", err, c)
	}
}

func TestLogValueHidesSecrets(t *testing.T) {
	c, err := Load(getenv(validEnv()))
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	slog.New(slog.NewJSONHandler(&b, nil)).Info("cfg", "config", c)
	out := b.String()
	for _, secret := range []string{"lifeholder_app:x", "sk", key32, "a@example.test"} {
		if strings.Contains(out, `"`+secret+`"`) || strings.Contains(out, secret+"@") {
			t.Errorf("log contains %q: %s", secret, out)
		}
	}
	if !strings.Contains(out, `"seal_keys":2`) {
		t.Errorf("log misses summary: %s", out)
	}
}

func TestLoadProxiesAndOrigins(t *testing.T) {
	c, err := Load(getenv(validEnv()))
	if err != nil {
		t.Fatal(err)
	}
	// Unset: loopback and private ranges; only PUBLIC_ORIGIN for CSRF.
	if c.TrustedProxies.String() != "127.0.0.0/8,::1/128,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,fc00::/7" || len(c.AllowedOrigins) != 0 {
		t.Errorf("defaults: proxies %s, origins %v", c.TrustedProxies, c.AllowedOrigins)
	}
	if got := c.Origins().List(); len(got) != 1 || got[0] != "https://lifeholder.example.test" {
		t.Errorf("origins = %v", got)
	}

	m := validEnv()
	m["TRUSTED_PROXIES"] = "2001:db8:1::/64, 198.51.100.4"
	m["ALLOWED_ORIGINS"] = "http://Lifeholder.LAN:8080, https://lifeholder.example.test, http://lifeholder.lan:8080"
	if c, err = Load(getenv(m)); err != nil {
		t.Fatal(err)
	}
	if c.TrustedProxies.String() != "2001:db8:1::/64,198.51.100.4/32" {
		t.Errorf("proxies = %s", c.TrustedProxies)
	}
	if strings.Join(c.AllowedOrigins, " ") != "http://lifeholder.lan:8080 https://lifeholder.example.test" {
		t.Errorf("allowed = %v", c.AllowedOrigins)
	}
	if got := strings.Join(c.Origins().List(), " "); got != "https://lifeholder.example.test http://lifeholder.lan:8080" {
		t.Errorf("origins = %s", got)
	}
	if !c.Origins().Allows("http://lifeholder.lan:8080") || c.Origins().Allows("http://lifeholder.lan") {
		t.Error("origins check")
	}

	m["TRUSTED_PROXIES"] = "none"
	if c, err = Load(getenv(m)); err != nil || c.TrustedProxies.String() != "none" {
		t.Errorf("none: %s, %v", c.TrustedProxies, err)
	}
}

func TestLoadDemo(t *testing.T) {
	demo := func() map[string]string {
		m := validEnv()
		delete(m, "OIDC_ISSUER")
		delete(m, "HOUSEHOLD_MEMBERS")
		m["AUTH_MODE"] = "demo"
		m["LIFEHOLDER_DEMO"] = "1"
		m["PUBLIC_ORIGIN"] = "http://localhost:8088"
		return m
	}
	// Without HOUSEHOLD_MEMBERS the demo household is the first LIFEHOLDER_DEMO_MEMBERS invented people.
	c, err := Load(getenv(demo()))
	if err != nil || strings.Join(c.HouseholdMembers, ",") != "anna@example.com,boris@example.com" || c.DemoMembers != 2 {
		t.Fatalf("demo defaults: %v %v %d", err, c.HouseholdMembers, c.DemoMembers)
	}
	if !strings.Contains(slog.Any("cfg", c).Value.Resolve().String(), "demo=true") {
		t.Errorf("the start-up log does not say demo")
	}
	for n, want := range map[string]string{"1": "anna@example.com", "3": "anna@example.com,boris@example.com,clara@example.com"} {
		m := demo()
		m["LIFEHOLDER_DEMO_MEMBERS"] = n
		if c, err := Load(getenv(m)); err != nil || strings.Join(c.HouseholdMembers, ",") != want {
			t.Errorf("LIFEHOLDER_DEMO_MEMBERS=%s: %v %v", n, err, c.HouseholdMembers)
		}
	}
	m := demo()
	m["HOUSEHOLD_MEMBERS"] = "x@demo.example,y@family.test"
	if c, err := Load(getenv(m)); err != nil || len(c.HouseholdMembers) != 2 {
		t.Errorf("own invented members: %v %v", err, c.HouseholdMembers)
	}

	for name, tc := range map[string]struct {
		set  map[string]string
		drop string
		want string
	}{
		"demo without LIFEHOLDER_DEMO":  {drop: "LIFEHOLDER_DEMO", want: "LIFEHOLDER_DEMO=1"},
		"LIFEHOLDER_DEMO=0":             {set: map[string]string{"LIFEHOLDER_DEMO": "0"}, want: "LIFEHOLDER_DEMO=1"},
		"LIFEHOLDER_DEMO in proxy mode": {set: map[string]string{"AUTH_MODE": "proxy", "OIDC_ISSUER": "https://kc.example.test"}, want: "needs AUTH_MODE=demo"},
		"LIFEHOLDER_DEMO by default":    {drop: "AUTH_MODE", set: map[string]string{"OIDC_ISSUER": "https://kc.example.test"}, want: "needs AUTH_MODE=demo"},
		"next to a provider":            {set: map[string]string{"OIDC_ISSUER": "https://kc.example.test"}, want: "OIDC_ISSUER"},
		"next to dev auth":              {set: map[string]string{"DEV_AUTH_USER": "anna@example.com"}, want: "DEV_AUTH_USER"},
		"a real member":                 {set: map[string]string{"HOUSEHOLD_MEMBERS": "anna@example.com,boris@gmail.com"}, want: "invented addresses"},
		"a look-alike domain":           {set: map[string]string{"HOUSEHOLD_MEMBERS": "anna@notexample.com"}, want: "invented addresses"},
		"too many demo members":         {set: map[string]string{"LIFEHOLDER_DEMO_MEMBERS": "4"}, want: "LIFEHOLDER_DEMO_MEMBERS"},
		"no demo members":               {set: map[string]string{"LIFEHOLDER_DEMO_MEMBERS": "0"}, want: "LIFEHOLDER_DEMO_MEMBERS"},
		"plain http on a LAN address":   {set: map[string]string{"PUBLIC_ORIGIN": "http://192.168.1.20:8088"}, want: "PUBLIC_ORIGIN must be https"},
	} {
		m := demo()
		delete(m, tc.drop)
		for k, v := range tc.set {
			m[k] = v
		}
		if _, err := Load(getenv(m)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
	// Outside demo mode HOUSEHOLD_MEMBERS stays required and LIFEHOLDER_DEMO_MEMBERS means nothing.
	m = validEnv()
	delete(m, "HOUSEHOLD_MEMBERS")
	m["LIFEHOLDER_DEMO_MEMBERS"] = "2"
	if _, err := Load(getenv(m)); err == nil || !strings.Contains(err.Error(), "HOUSEHOLD_MEMBERS is required") {
		t.Errorf("proxy mode without members: %v", err)
	}
}

func TestDemoDomain(t *testing.T) {
	for d, want := range map[string]bool{
		"example.com": true, "EXAMPLE.org": true, "example.net.": true, "mail.example.com": true, "family.test": true,
		"demo.example": true, "x.invalid": true, "localhost": true,
		"gmail.com": false, "notexample.com": false, "example.com.evil.de": false, "test.de": false, "": false,
	} {
		if got := DemoDomain(d); got != want {
			t.Errorf("DemoDomain(%q) = %v", d, got)
		}
	}
}
