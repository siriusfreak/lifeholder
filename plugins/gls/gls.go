// Package gls is the GLS carrier plugin (ADR 0001, roadmap X2): GLS parcels through GLS' official
// Track & Trace V1 API (GLS Developer Portal, Basic auth; a free account allows 500 calls a day).
// It imports only lifeholder/sdk/**.
//
// It contributes one adapter to shipments' extension point (shipments.Adapter). Without GLS_USER
// and GLS_PASSWORD (or their old names SHIPMENTS_GLS_USER and SHIPMENTS_GLS_PASSWORD) the plugin is
// not configured and GLS is read from mail; one of the two without the other stops the start. Only
// the tracking number leaves the house.
//
// It registers nothing by itself: a build profile links lifeholder/plugins/gls/register.
package gls

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
	"github.com/siriusfreak/lifeholder/sdk/ports/shipments"
)

//go:generate go run lifeholder/cmd/lhgen unit .

// Def is the plugin's definition; lifeholder/plugins/gls/register registers it.
func Def() plugin.Def { return plugin.Def{Manifest: Manifest, Build: build} }

// build makes the adapter from the credentials and contributes it.
func build(h plugin.Host) (module.Module, error) {
	cfg := h.Config()
	user, password := cfg.Get("GLS_USER"), cfg.Get("GLS_PASSWORD")
	switch {
	case user == "" && password == "":
		return nil, plugin.ErrNotConfigured
	case user == "" || password == "":
		return nil, errors.New("GLS_USER and GLS_PASSWORD go together")
	}
	raw := cfg.Get("GLS_BASE_URL")
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || !h.Manifest().EgressAllows(u.Hostname()) {
		return nil, fmt.Errorf("GLS_BASE_URL %q is not an https URL on a host of the egress (%v)", raw, h.Manifest().Egress)
	}
	c := New(Config{User: user, Password: password, BaseURL: raw, HTTPClient: h.PublicHTTPClient(20 * time.Second),
		Now: h.Clock().Now, Location: h.Location(), Logger: h.Logger()})
	host.Contribute(h, shipments.Adapter{Service: shipments.AdapterService{Name: Service, Carrier: shipments.GLS},
		Carriers: []shipments.Carrier{c}})
	return &Module{carrier: c}, nil
}

// Module is the plugin's module: it has no routes, jobs or tools of its own; its adapter is the
// shipments module's.
type Module struct {
	module.Base
	carrier *Carrier
}

// Carrier is the plugin's adapter.
func (m *Module) Carrier() *Carrier { return m.carrier }

func (m *Module) Name() string                       { return Manifest.ID }
func (m *Module) Routes(*http.ServeMux, httpx.Chain) {}
