package httpx

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSecurityHeaders(t *testing.T) {
	tests := []struct {
		name    string
		handler http.HandlerFunc
		wantCSP string
	}{
		{"default", func(w http.ResponseWriter, r *http.Request) {}, ContentSecurityPolicy},
		{"handler overrides CSP", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
		}, "sandbox; default-src 'none'"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rr := httptest.NewRecorder()
			SecurityHeaders(tc.handler).ServeHTTP(rr, httptest.NewRequest("GET", "/", nil))
			h := rr.Header()
			if h.Get("X-Frame-Options") != "DENY" || h.Get("X-Content-Type-Options") != "nosniff" {
				t.Errorf("headers = %v", h)
			}
			if got := h.Get("Content-Security-Policy"); got != tc.wantCSP {
				t.Errorf("CSP = %q, want %q", got, tc.wantCSP)
			}
		})
	}
	if !strings.Contains(ContentSecurityPolicy, "frame-ancestors 'none'") {
		t.Error("default CSP allows framing")
	}
}

func TestSecurityHeadersForHSTS(t *testing.T) {
	for origin, want := range map[string]string{
		"https://lifeholder.example.test": StrictTransportSecurity,
		"http://lifeholder.example.test":  "",
		"https://localhost:8443":          "",
		"https://app.localhost":           "",
		"https://192.0.2.10":              "",
		"https://[2001:db8::1]":           "",
	} {
		rr := httptest.NewRecorder()
		SecurityHeadersFor(origin)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})).
			ServeHTTP(rr, httptest.NewRequest("GET", "/", nil))
		if got := rr.Header().Get("Strict-Transport-Security"); got != want {
			t.Errorf("%s: HSTS = %q, want %q", origin, got, want)
		}
		if rr.Header().Get("Content-Security-Policy") != ContentSecurityPolicy {
			t.Errorf("%s: CSP missing", origin)
		}
	}
	rr := httptest.NewRecorder()
	SecurityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})).ServeHTTP(rr, httptest.NewRequest("GET", "/", nil))
	if rr.Header().Get("Strict-Transport-Security") != "" {
		t.Error("SecurityHeaders without an origin sends HSTS")
	}
}
