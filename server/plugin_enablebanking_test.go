package server

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// The Enable Banking plugin in the official build (roadmap X4): the deployments' variable names
// turn it on, finance links banks through it, and the redirect stays /api/bank/callback.

// ebKeyFile writes an Enable Banking application key and answers its path.
func ebKeyFile(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "private-key.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o400); err != nil {
		t.Fatal(err)
	}
	return path
}

// bankStatus is GET /api/finance/bank/status's configured flag.
func bankStatus(t *testing.T, c client) bool {
	t.Helper()
	var st struct {
		Configured bool `json:"configured"`
	}
	c.json(http.MethodGet, "/api/finance/bank/status", nil, "", http.StatusOK, &st)
	return st.Configured
}

func TestEnableBankingPlugin(t *testing.T) {
	t.Run("configured", func(t *testing.T) {
		e := newE2EWith(t, []Option{withModelBuilder(fakeModelBuilder())},
			"ENABLEBANKING_APP_ID", "app-1", "ENABLEBANKING_KEY_PATH", ebKeyFile(t))
		anna := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-anna", "anna@example.test")}
		var rep unitReport
		anna.json(http.MethodGet, UnitsPath, nil, "", http.StatusOK, &rep)
		u := reportUnit(t, rep, "enablebanking")
		if u.Kind != "plugin" || u.Status != unitEnabled || !slices.Equal(u.Egress, []string{"api.enablebanking.com"}) ||
			u.Package != "github.com/siriusfreak/lifeholder/plugins/enablebanking/register" {
			t.Fatalf("the report's plugin: %+v", u)
		}
		if !bankStatus(t, anna) {
			t.Fatal("finance does not link banks through the plugin")
		}
		// The redirect is finance's, at the path the deployers registered: a forged state lands on
		// the accounts page with an error, as before the move.
		noRedirect := *http.DefaultClient
		noRedirect.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		req, _ := http.NewRequest(http.MethodGet, e.srv.URL+"/api/bank/callback?state=forged&code=x", nil)
		req.Header.Set("Authorization", "Bearer "+anna.token)
		resp, err := noRedirect.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode/100 != 3 || resp.Header.Get("Location") != "/money/accounts?link_error=invalid_state" {
			t.Fatalf("the callback: %d %q", resp.StatusCode, resp.Header.Get("Location"))
		}
	})
	t.Run("not configured", func(t *testing.T) {
		e := newE2EWith(t, []Option{withModelBuilder(fakeModelBuilder())})
		anna := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-anna", "anna@example.test")}
		var rep unitReport
		anna.json(http.MethodGet, UnitsPath, nil, "", http.StatusOK, &rep)
		if u := reportUnit(t, rep, "enablebanking"); u.Status != unitNotConfigured {
			t.Fatalf("the report's plugin: %+v", u)
		}
		if bankStatus(t, anna) {
			t.Fatal("bank linking is on without the plugin")
		}
	})
	// As finance's configuration before the move: the application id and the key go together.
	t.Run("app id without key", func(t *testing.T) {
		if err := startupError(t, withModelBuilder(fakeModelBuilder()), "ENABLEBANKING_APP_ID", "app-1"); err == nil {
			t.Fatal("an application id without its key started")
		}
	})
}
