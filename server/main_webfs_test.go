package server

import (
	"io"
	"net/http"
	"testing"
	"testing/fstest"
)

// TestWithWebFSServesTheDistributionsBundle: a distribution's own web build replaces the bundle
// embedded in internal/web, for the app's routes and for its files; the API stays the API.
func TestWithWebFSServesTheDistributionsBundle(t *testing.T) {
	dist := fstest.MapFS{
		"index.html":       {Data: []byte("<!doctype html><title>distribution</title>")},
		"assets/app-1.js":  {Data: []byte("console.log('distribution')")},
		"favicon-dist.svg": {Data: []byte("<svg/>")},
	}
	e := newE2EWith(t, []Option{withModelBuilder(fakeModelBuilder()), WithWebFS(dist)})
	get := func(path string) (int, string) {
		t.Helper()
		resp, err := http.Get(e.srv.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	for _, p := range []string{"/", "/finance/transactions"} {
		if code, body := get(p); code != 200 || body != string(dist["index.html"].Data) {
			t.Errorf("GET %s = %d %q, want the distribution's index.html", p, code, body)
		}
	}
	if code, body := get("/assets/app-1.js"); code != 200 || body != string(dist["assets/app-1.js"].Data) {
		t.Errorf("GET asset = %d %q, want the distribution's file", code, body)
	}
	if code, _ := get("/api/identity/me"); code != http.StatusUnauthorized {
		t.Errorf("GET /api/identity/me = %d, want 401 (the API, not the bundle)", code)
	}
}
