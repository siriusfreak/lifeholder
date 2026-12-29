// Package track17 is the 17TRACK carrier plugin (ADR 0001, roadmap X2): a multi-carrier tracking
// service for the carriers without a direct adapter (DPD and UPS by default). It imports only
// lifeholder/sdk/**.
//
// It contributes one fallback adapter to shipments' extension point (shipments.Adapter): one
// carrier per entry of TRACK17_CARRIERS (formerly SHIPMENTS_17TRACK_CARRIERS), each giving way to
// a direct adapter of the same carrier (a carrier plugin's, or an overlay's); when every one did,
// system_status shows shipments.17track_api as unused. Without TRACK17_API_KEY (formerly
// SHIPMENTS_17TRACK_API_KEY) the plugin is not configured. Only the tracking number and 17TRACK's
// carrier code leave the house.
//
// It registers nothing by itself: a build profile links lifeholder/plugins/track17/register.
package track17

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
	"github.com/siriusfreak/lifeholder/sdk/ports/shipments"
)

//go:generate go run lifeholder/cmd/lhgen unit .

// Def is the plugin's definition; lifeholder/plugins/track17/register registers it.
func Def() plugin.Def { return plugin.Def{Manifest: Manifest, Build: build} }

// unusedReason is system_status' reason while direct adapters cover every carrier of the list.
const unusedReason = "key set; every carrier in TRACK17_CARRIERS is covered by a direct adapter"

// build makes the client and one aggregated carrier per listed carrier, and contributes them.
func build(h plugin.Host) (module.Module, error) {
	cfg := h.Config()
	carriers, err := parseCarriers(cfg.Get("TRACK17_CARRIERS"))
	if err != nil {
		return nil, err
	}
	raw := cfg.Get("TRACK17_BASE_URL")
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || !h.Manifest().EgressAllows(u.Hostname()) {
		return nil, fmt.Errorf("TRACK17_BASE_URL %q is not an https URL on a host of the egress (%v)", raw, h.Manifest().Egress)
	}
	c := New(Config{APIKey: cfg.Get("TRACK17_API_KEY"), BaseURL: raw, HTTPClient: h.PublicHTTPClient(20 * time.Second),
		Now: h.Clock().Now, Logger: h.Logger()})
	a := shipments.Adapter{Service: shipments.AdapterService{Name: Service}, Fallback: true, UnusedReason: unusedReason}
	for _, id := range carriers {
		a.Carriers = append(a.Carriers, NewAggregatorCarrier(c, id, Codes[id]))
	}
	host.Contribute(h, a)
	return &Module{client: c, carriers: carriers}, nil
}

// parseCarriers reads TRACK17_CARRIERS: carrier ids separated by commas, never DHL's (DHL and
// Deutsche Post have their own plugin).
func parseCarriers(list string) ([]shipments.CarrierID, error) {
	var out []shipments.CarrierID
	for part := range strings.SplitSeq(list, ",") {
		id := shipments.CarrierID(strings.TrimSpace(part))
		if !id.Valid() || id == shipments.DHL || id == shipments.DeutschePost {
			return nil, fmt.Errorf("TRACK17_CARRIERS lists carriers other than dhl and deutsche_post (%q is not one)", id)
		}
		out = append(out, id)
	}
	return out, nil
}

// Module is the plugin's module: it has no routes, jobs or tools of its own; its adapter is the
// shipments module's.
type Module struct {
	module.Base
	client   *Client
	carriers []shipments.CarrierID
}

// Client is the plugin's 17TRACK client.
func (m *Module) Client() *Client { return m.client }

// Carriers are the carriers it was set for.
func (m *Module) Carriers() []shipments.CarrierID { return m.carriers }

func (m *Module) Name() string                       { return Manifest.ID }
func (m *Module) Routes(*http.ServeMux, httpx.Chain) {}
