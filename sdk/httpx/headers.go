package httpx

import (
	"net"
	"net/http"
	"net/url"
	"strings"
)

// ContentSecurityPolicy is the default policy of every response. The SPA loads its own hashed
// scripts and fonts only; React's style attributes need 'unsafe-inline' for styles (not scripts).
// frame-ancestors 'none' is the part that matters most: a reverse proxy may attach the session's
// credentials to every request (the bearer token from its own cookie), so any page framing
// lifeholder, a sibling app on the same domain included, could trick a click on "Approve".
const ContentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data: blob:; font-src 'self'; connect-src 'self'; object-src 'none'; " +
	"base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

// StrictTransportSecurity is sent when PUBLIC_ORIGIN is https (SecurityHeadersFor): a year, this
// host only. includeSubDomains is left out: other names under the same domain are not ours to pin.
const StrictTransportSecurity = "max-age=31536000"

// SecurityHeaders sets anti-framing and hardening headers on every response before the handler
// runs, so a handler with stricter needs (a downloaded user file gets a sandbox CSP) can override
// them.
func SecurityHeaders(next http.Handler) http.Handler { return securityHeaders(next, false) }

// SecurityHeadersFor is SecurityHeaders for an app served at publicOrigin: with an https origin
// on a real host name (not localhost or an address) it adds Strict-Transport-Security, so a
// browser that once reached the app never falls back to plain HTTP for it.
func SecurityHeadersFor(publicOrigin string) Middleware {
	hsts := hstsOrigin(publicOrigin)
	return func(next http.Handler) http.Handler { return securityHeaders(next, hsts) }
}

func securityHeaders(next http.Handler, hsts bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", ContentSecurityPolicy)
		h.Set("X-Frame-Options", "DENY") // for browsers that ignore frame-ancestors
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		if hsts {
			h.Set("Strict-Transport-Security", StrictTransportSecurity)
		}
		next.ServeHTTP(w, r)
	})
}

func hstsOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host != "" && host != "localhost" && !strings.HasSuffix(host, ".localhost") && net.ParseIP(host) == nil
}
