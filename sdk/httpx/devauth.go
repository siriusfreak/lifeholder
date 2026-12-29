//go:build dev

package httpx

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
)

// DevAuthCompiled reports whether this binary contains the dev auth bypass.
const DevAuthCompiled = true

// DevAuth authenticates every request as a fixed seeded member, for `make run-dev` only. It is
// compiled only with -tags dev and refuses to start inside Kubernetes, next to real OIDC, or on a
// listen address other than loopback: every request is the member, so anyone who can reach the
// port (LAN, VPN) could otherwise download their documents.
func DevAuth(email, listenAddr string, users UserResolver, getenv func(string) string, logger *slog.Logger) (Middleware, error) {
	if !loopback(listenAddr) {
		return nil, fmt.Errorf("httpx: DEV_AUTH_USER needs a loopback HTTP_ADDR (127.0.0.1:port, [::1]:port or localhost:port), got %q", listenAddr)
	}
	if getenv("KUBERNETES_SERVICE_HOST") != "" {
		return nil, errors.New("httpx: DEV_AUTH_USER refused inside Kubernetes")
	}
	if getenv("OIDC_ISSUER") != "" {
		return nil, errors.New("httpx: DEV_AUTH_USER refused while OIDC_ISSUER is set")
	}
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return nil, errors.New("httpx: DEV_AUTH_USER is empty")
	}
	claims := Claims{Subject: "dev:" + email, Email: email, EmailVerified: true, Name: email, Roles: []string{"dev"}}
	logger.Warn("DEV AUTH ENABLED: every request is " + email)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			serveResolved(w, r, next, users, claims, logger)
		})
	}, nil
}

// loopback reports whether a listen address binds to loopback only. ":8080" and "0.0.0.0:8080"
// listen on every interface and are not loopback.
func loopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
