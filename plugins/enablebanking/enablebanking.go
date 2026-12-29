// Package enablebanking is the Enable Banking plugin (ADR 0001, roadmap X4): the client of the
// Enable Banking API (PSD2 account information, restricted production mode) as finance's bank
// provider. It imports only lifeholder/sdk/**.
//
// Its Build reads the application id and key (ENABLEBANKING_APP_ID, ENABLEBANKING_KEY_PATH, as
// before the move) and contributes a finance.BankLink; finance reads it in Bind and links banks,
// syncs the accounts and keeps the consents. The redirect stays finance's /api/bank/callback,
// which every deployer registered in the Enable Banking control panel (ADR 0001 §9).
//
// It registers nothing by itself: a build profile links lifeholder/plugins/enablebanking/register.
package enablebanking

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
	finance "github.com/siriusfreak/lifeholder/sdk/ports/finance"
)

//go:generate go run lifeholder/cmd/lhgen unit .

// Configuration keys (the manifest's).
const (
	KeyAppID   = "ENABLEBANKING_APP_ID"
	KeyKeyPath = "ENABLEBANKING_KEY_PATH"
	KeyBaseURL = "ENABLEBANKING_BASE_URL"
)

// Def is the plugin's definition; lifeholder/plugins/enablebanking/register registers it.
func Def() plugin.Def { return plugin.Def{Manifest: Manifest, Build: build} }

// clientTimeout bounds one API call (a page of transactions included).
const clientTimeout = 60 * time.Second

// build makes the client from the configuration. The application id is the one required key, so
// the host never builds the plugin without it; the key file goes with it, and a base URL off the
// declared egress stops the start rather than every call.
func build(h plugin.Host) (module.Module, error) {
	cfg := h.Config()
	keyPath := cfg.Get(KeyKeyPath)
	if keyPath == "" {
		return nil, fmt.Errorf("enablebanking: %s and %s go together", KeyAppID, KeyKeyPath)
	}
	base, err := url.Parse(cfg.Get(KeyBaseURL))
	if err != nil || (base.Scheme != "https" && base.Scheme != "http") || base.Host == "" {
		return nil, fmt.Errorf("enablebanking: %s must be an http(s) URL", KeyBaseURL)
	}
	if !Manifest.EgressAllows(base.Hostname()) {
		return nil, fmt.Errorf("enablebanking: %s: host %s is not in the plugin's egress (%v)", KeyBaseURL, base.Hostname(),
			Manifest.Egress)
	}
	pem, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, fmt.Errorf("enablebanking: %s: %w", KeyKeyPath, err)
	}
	key, err := ParsePrivateKey(pem)
	if err != nil {
		return nil, err
	}
	c, err := New(Config{AppID: cfg.Get(KeyAppID), Key: key, BaseURL: base.String(),
		HTTPClient: h.HTTPClient(clientTimeout), Now: h.Clock().Now})
	if err != nil {
		return nil, err
	}
	m := &Module{client: c}
	host.Contribute(h, finance.BankLink{Provider: Manifest.ID, API: c})
	return m, nil
}

// Module is the plugin's module: it serves nothing itself (finance serves the bank pages and the
// redirect).
type Module struct {
	module.Base
	client *Client
}

// Client is the API client the plugin contributed.
func (m *Module) Client() *Client { return m.client }

func (m *Module) Name() string                       { return Manifest.ID }
func (m *Module) Routes(*http.ServeMux, httpx.Chain) {}
