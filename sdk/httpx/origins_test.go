package httpx

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOrigins(t *testing.T) {
	o := NewOrigins("https://Lifeholder.Example.test", "http://lifeholder.lan:8080", "", "https://lifeholder.example.test:443")
	if got := strings.Join(o.List(), " "); got != "https://lifeholder.example.test http://lifeholder.lan:8080" {
		t.Fatalf("list = %s", got)
	}
	for origin, want := range map[string]bool{
		"https://lifeholder.example.test":      true,
		"https://lifeholder.example.test:443":  true,
		"HTTPS://LIFEHOLDER.EXAMPLE.TEST":      true,
		"http://lifeholder.lan:8080":           true,
		"http://lifeholder.lan":                false,
		"http://lifeholder.example.test":       false,
		"https://other.example.test":           false,
		"https://lifeholder.example.test.evil": false,
		"null":                                 false,
		"":                                     false,
	} {
		if got := o.Allows(origin); got != want {
			t.Errorf("Allows(%q) = %v, want %v", origin, got, want)
		}
	}
	for raw, want := range map[string]string{
		"http://[::1]:80": "http://[::1]", "https://[2001:DB8::1]:8443": "https://[2001:db8::1]:8443", "http://x.test/": "http://x.test",
	} {
		if got, err := NormalizeOrigin(raw); err != nil || got != want {
			t.Errorf("NormalizeOrigin(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
	for _, bad := range []string{"lifeholder.example.test", "ftp://x.test", "https://x.test/app", "https://u@x.test", "https://x.test?a=1"} {
		if _, err := NormalizeOrigin(bad); err == nil {
			t.Errorf("NormalizeOrigin(%q) accepted", bad)
		}
	}
}

func TestCSRFForAllowedOrigins(t *testing.T) {
	h := CSRFFor(NewOrigins("https://lifeholder.example.test", "http://lifeholder.lan:8080"))(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	for origin, want := range map[string]int{
		"https://lifeholder.example.test": 204, "http://lifeholder.lan:8080": 204, "https://other.example.test": 403,
	} {
		r := httptest.NewRequest(http.MethodPost, "/api/x", strings.NewReader("{}"))
		r.Header.Set(CSRFHeader, "1")
		r.Header.Set("Origin", origin)
		r.Header.Set("Content-Type", "application/json")
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, r)
		if rr.Code != want {
			t.Errorf("origin %s: %d, want %d", origin, rr.Code, want)
		}
	}
}
