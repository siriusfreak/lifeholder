package enablebanking

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/plugintest"
	finance "github.com/siriusfreak/lifeholder/sdk/ports/finance"
)

func TestManifestIsTheUnitFile(t *testing.T) { plugintest.CheckUnitFile(t, ".", Def()) }

// keyFile writes an application key and answers its path.
func keyFile(t *testing.T) string {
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

// api answers every call with the bank list and records the hosts and paths it was asked for.
type api struct {
	mu    sync.Mutex
	calls []string
}

func (a *api) RoundTrip(r *http.Request) (*http.Response, error) {
	a.mu.Lock()
	a.calls = append(a.calls, r.URL.Host+r.URL.Path)
	a.mu.Unlock()
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(`{"aspsps":[{"name":"Musterbank","country":"DE"}]}`)), Request: r}, nil
}

// links are the bank providers the built plugin contributed.
func links(b plugintest.Built) []finance.BankLink {
	var out []finance.BankLink
	for _, c := range host.Contributions[finance.BankLink](b.Graph) {
		out = append(out, c.Value)
	}
	return out
}

// TestPlugin builds the plugin with the keys the deployments set (unchanged names), and the
// provider it contributes reaches the API through the host's client on the declared host only.
func TestPlugin(t *testing.T) {
	a := &api{}
	b := plugintest.Build(t, Def(), plugintest.Options{Env: map[string]string{KeyAppID: "app-1", KeyKeyPath: keyFile(t)},
		Transport: a})
	ls := links(b)
	if len(ls) != 1 || ls[0].Provider != "enablebanking" || ls[0].API != b.Module.(*Module).Client() {
		t.Fatalf("contributions = %+v", ls)
	}
	banks, err := ls[0].API.ASPSPs(context.Background(), "DE")
	if err != nil || len(banks) != 1 || banks[0].Name != "Musterbank" {
		t.Fatalf("banks = %+v %v", banks, err)
	}
	if len(a.calls) != 1 || a.calls[0] != "api.enablebanking.com/aspsps" {
		t.Fatalf("calls = %v", a.calls)
	}
	plugintest.CheckEgress(t, b)
	if p := plugintest.ToolsProblems(b); len(p) != 0 {
		t.Fatal(p)
	}
}

// TestNotConfigured: without the application id the plugin is not configured (bank linking off,
// the start goes on), whatever else is set.
func TestNotConfigured(t *testing.T) {
	for _, env := range []map[string]string{nil, {KeyKeyPath: "/etc/lifeholder/enablebanking/private-key.pem"}} {
		b := plugintest.Build(t, Def(), plugintest.Options{Env: env})
		if b.Absent == nil || b.Module != nil || len(links(b)) != 0 {
			t.Fatalf("built with %v: %+v", env, b)
		}
	}
}

// TestBadConfiguration stops the start, as finance's configuration did before the move: an
// application id without its key, an unreadable key, a base URL that is no URL or off the egress.
func TestBadConfiguration(t *testing.T) {
	path := keyFile(t)
	garbage := filepath.Join(t.TempDir(), "garbage.pem")
	if err := os.WriteFile(garbage, []byte("not a key"), 0o400); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		env  map[string]string
		want string
	}{
		"no key":       {map[string]string{KeyAppID: "app"}, "go together"},
		"missing file": {map[string]string{KeyAppID: "app", KeyKeyPath: filepath.Join(t.TempDir(), "none")}, KeyKeyPath},
		"bad key":      {map[string]string{KeyAppID: "app", KeyKeyPath: garbage}, "private key"},
		"bad url":      {map[string]string{KeyAppID: "app", KeyKeyPath: path, KeyBaseURL: "ftp://x"}, "http(s) URL"},
		"off egress":   {map[string]string{KeyAppID: "app", KeyKeyPath: path, KeyBaseURL: "https://eb.example.org"}, "egress"},
	} {
		if _, err := plugintest.BuildErr(Def(), plugintest.Options{Env: tc.env}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
