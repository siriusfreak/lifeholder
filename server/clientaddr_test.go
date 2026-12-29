package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/siriusfreak/lifeholder/internal/mcp"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
)

// The composed app resolves the client address behind TRUSTED_PROXIES in front of every handler
// (httpx.ClientAddr in newMux): a stranger guessing MCP tokens through the proxy spends only the
// failed-auth bucket of its own address, not that of another client behind the same proxy. An https
// PUBLIC_ORIGIN adds Strict-Transport-Security to every response.
func TestAppClientAddressAndHSTS(t *testing.T) {
	e := newE2E(t, "TRUSTED_PROXIES", "127.0.0.1,::1", "PUBLIC_ORIGIN", "https://lifeholder.example.test")
	call := func(xff string) int {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, e.srv.URL+mcp.Path,
			strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Authorization", "Bearer lhmcp_not-a-token")
		req.Header.Set("X-Forwarded-For", xff)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.Header.Get("Strict-Transport-Security") != httpx.StrictTransportSecurity {
			t.Fatalf("HSTS = %q", res.Header.Get("Strict-Transport-Security"))
		}
		return res.StatusCode
	}
	failures := 0
	for code := call("198.51.100.1"); code != http.StatusTooManyRequests; code = call("198.51.100.1") {
		if code != http.StatusUnauthorized {
			t.Fatalf("failed authentication %d: %d", failures, code)
		}
		if failures++; failures > 100 {
			t.Fatal("failed authentications from one address are not limited")
		}
	}
	if failures == 0 {
		t.Fatal("limited before the first failure")
	}
	if code := call("198.51.100.2"); code != http.StatusUnauthorized {
		t.Fatalf("another client behind the proxy after the first one's burst: %d, want 401", code)
	}
}
