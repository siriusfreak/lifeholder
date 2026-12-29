// Package dhl is the DHL carrier plugin (ADR 0001, roadmap X2): DHL and Deutsche Post parcels
// through the DHL Shipment Tracking - Unified API (developer.dhl.com; one free developer key covers
// DHL Paket, Express, eCommerce and Deutsche Post letters). It imports only lifeholder/sdk/**.
//
// It contributes one adapter to shipments' extension point (shipments.Adapter): the shipments
// module polls DHL and Deutsche Post through it, within the key's daily quota counted per
// household day, and every other carrier stays as it was. Without DHL_API_KEY (or its old name
// SHIPMENTS_DHL_API_KEY) the plugin is not configured: both carriers are read from mail and
// system_status shows shipments.dhl_api as not_configured.
//
// Only the tracking number, the language and the recipient's postcode leave the house: the
// postcode of the household's address (identity's settings, read in the parcel's scope), else
// DHL_RECIPIENT_POSTCODE (formerly SHIPMENTS_RECIPIENT_PLZ), sent so that DHL answers with places
// and the Packstation.
//
// It registers nothing by itself: a build profile links lifeholder/plugins/dhl/register.
package dhl

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
	"github.com/siriusfreak/lifeholder/sdk/ports/identity"
	"github.com/siriusfreak/lifeholder/sdk/ports/shipments"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

//go:generate go run lifeholder/cmd/lhgen unit .

// Def is the plugin's definition; lifeholder/plugins/dhl/register registers it.
func Def() plugin.Def { return plugin.Def{Manifest: Manifest, Build: build} }

// build makes the adapter from the plugin's configuration and contributes it for both carriers
// (they share the key, its interval and its quota).
func build(h plugin.Host) (module.Module, error) {
	cfg := h.Config()
	limit := DefaultDailyLimit
	if v := cfg.Get("DHL_DAILY_LIMIT"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 100_000 {
			return nil, fmt.Errorf("DHL_DAILY_LIMIT must be 1..100000")
		}
		limit = n
	}
	base, err := baseURL(h.Manifest(), cfg.Get("DHL_BASE_URL"))
	if err != nil {
		return nil, err
	}
	fallback := cfg.Get("DHL_RECIPIENT_POSTCODE")
	if fallback != "" && !postcodePattern.MatchString(fallback) {
		return nil, fmt.Errorf("DHL_RECIPIENT_POSTCODE must be a postcode (letters, digits, spaces and hyphens)")
	}
	c := New(Config{APIKey: cfg.Get("DHL_API_KEY"), BaseURL: base, DailyLimit: limit, HTTPClient: h.HTTPClient(30 * time.Second),
		Now: h.Clock().Now, Location: h.Location(), Logger: h.Logger(), RecipientPostalCode: fallback,
		Postcode: householdPostcode(h)})
	host.Contribute(h, shipments.Adapter{Service: shipments.AdapterService{Name: Service, Carrier: shipments.DHL},
		Carriers: []shipments.Carrier{c, c.ForDeutschePost()}})
	return &Module{carrier: c}, nil
}

// postcodePattern is a postcode as the household's address takes it.
var postcodePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 -]{0,15}$`)

// householdPostcode reads the postcode of the household of a call's scope (identity's settings,
// cached there): "" without a scope, without an address, or when the settings cannot be read.
func householdPostcode(h plugin.Host) func(context.Context) string {
	settings, ok := host.Use[identity.Settings](h)
	if !ok {
		return nil
	}
	return func(ctx context.Context) string {
		sc, ok := scope.From(ctx)
		if !ok {
			return ""
		}
		hh, err := settings.Settings(ctx, sc)
		if err != nil {
			h.Logger().WarnContext(ctx, "dhl: the household's address could not be read; no postcode sent", "error", err)
			return ""
		}
		return hh.Address.PostalCode
	}
}

// baseURL checks the API's address: an https URL on a host the manifest's egress lists (the host's
// clients would refuse any other when they dial).
func baseURL(m plugin.Manifest, raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || !m.EgressAllows(u.Hostname()) {
		return "", fmt.Errorf("%s_BASE_URL %q is not an https URL on a host of the egress (%v)", "DHL", raw, m.Egress)
	}
	return raw, nil
}

// Module is the plugin's module: it has no routes, jobs or tools of its own; its adapter is the
// shipments module's.
type Module struct {
	module.Base
	carrier *Carrier
}

// Carrier is the plugin's adapter (DHL; Deutsche Post is Carrier().ForDeutschePost()).
func (m *Module) Carrier() *Carrier { return m.carrier }

func (m *Module) Name() string                       { return Manifest.ID }
func (m *Module) Routes(*http.ServeMux, httpx.Chain) {}
