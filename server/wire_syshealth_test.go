package server

import (
	"log/slog"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/trace/noop"

	"github.com/siriusfreak/lifeholder/internal/shipments"
	"github.com/siriusfreak/lifeholder/plugins/dhl"
	"github.com/siriusfreak/lifeholder/plugins/gls"
	"github.com/siriusfreak/lifeholder/plugins/track17"
	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
	"github.com/siriusfreak/lifeholder/sdk/plugintest"
)

// Carrier API states become system_status integrations: DHL without a key is not_configured, a
// quota shows what is left of today's.
func TestCarrierIntegrations(t *testing.T) {
	until := time.Date(2026, 11, 23, 9, 0, 0, 0, time.UTC)
	got := carrierIntegrations([]shipments.GateState{
		{Service: "dhl", State: shipments.GateNotConfigured},
		{Service: "hermes", State: shipments.GateDisabled, Until: &until, Reason: "answer is not JSON", QuotaUsed: 3, QuotaLimit: 100},
	})
	if len(got) != 2 || got[0].Key != "shipments.dhl_api" || got[0].State != "not_configured" || got[0].QuotaRemaining != nil {
		t.Fatalf("dhl = %+v", got)
	}
	if h := got[1]; h.Key != "shipments.hermes_api" || h.State != "disabled" || h.QuotaRemaining == nil || *h.QuotaRemaining != 97 ||
		h.Until == nil || h.Reason == "" {
		t.Fatalf("hermes = %+v", h)
	}
}

// A 17TRACK key whose carriers all have a direct adapter (here GLS' official API) shows as unused,
// not as not_configured. The old SHIPMENTS_* names reach the plugins as aliases.
func TestShipments17TrackUnused(t *testing.T) {
	env := map[string]string{"SHIPMENTS_17TRACK_API_KEY": "k", "SHIPMENTS_17TRACK_CARRIERS": "gls", "SHIPMENTS_GLS_USER": "u",
		"SHIPMENTS_GLS_PASSWORD": "p"}
	state := func() shipments.GateState {
		t.Helper()
		return shipmentsState(t, env, "17track")
	}
	if st := state(); st.State != shipments.GateUnused || st.Reason == "" {
		t.Errorf("covered: %+v", st)
	}
	env["TRACK17_CARRIERS"] = "gls,ups"
	if st := state(); st.State != shipments.GateEnabled {
		t.Errorf("ups left: %+v", st)
	}
	delete(env, "SHIPMENTS_17TRACK_API_KEY")
	if st := state(); st.State != shipments.GateNotConfigured {
		t.Errorf("no key: %+v", st)
	}
}

// carrierPlugins are this build's carrier plugins.
var carrierPlugins = []plugin.Def{dhl.Def(), gls.Def(), track17.Def()}

// shipmentsWith builds the shipments module from env and binds what the carrier plugins contribute
// from env (each built alone, as plugintest does) and the optional adapters extra.
func shipmentsWith(env map[string]string, extra []shipments.AdapterFactory) (*shipments.Module, error) {
	getenv := func(k string) string { return env[k] }
	m, err := newShipments(getenv, nil, nil, nil, time.Now, nil, slog.New(slog.DiscardHandler))
	if err != nil {
		return nil, err
	}
	var adapters []shipments.Adapter
	for _, d := range carrierPlugins {
		b, err := plugintest.BuildErr(d, plugintest.Options{Env: env})
		if err != nil {
			return nil, err
		}
		adapters = append(adapters, host.All[shipments.Adapter](b.Graph)...)
	}
	if err := bindCarriers(m, adapters, extra, getenv, noop.NewTracerProvider(), time.Now, time.UTC, slog.New(slog.DiscardHandler)); err != nil {
		return nil, err
	}
	return m, nil
}

// shipmentsState is the state of service in the shipments module built from env with this build's
// carrier plugins and no optional adapters (a distribution's are plugins, tested by the distribution).
func shipmentsState(t *testing.T, env map[string]string, service string) shipments.GateState {
	t.Helper()
	m, err := shipmentsWith(env, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range m.CarrierStates() {
		if st.Service == service {
			return st
		}
	}
	t.Fatalf("no %s state", service)
	return shipments.GateState{}
}

// An optional adapter that covers a carrier a plugin also does is not used: the official GLS API
// wins.
func TestShipmentsBuiltinAdapterWins(t *testing.T) {
	ext := []shipments.AdapterFactory{{Service: shipments.AdapterService{Name: "gls_example", Carrier: shipments.GLS, AlternativeTo: "gls"},
		New: func(shipments.AdapterEnv) (shipments.Carrier, error) {
			return shipments.NewMailOnly(shipments.GLS), nil
		}}}
	m, err := shipmentsWith(map[string]string{"GLS_USER": "u", "SHIPMENTS_GLS_PASSWORD": "p"}, ext)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, st := range m.CarrierStates() {
		names = append(names, st.Service+"="+st.State)
	}
	if got := strings.Join(names, ","); got != "dhl=not_configured,gls=enabled,17track=not_configured" {
		t.Errorf("states = %s", got)
	}
	// A carrier plugin's wrong value stops the start.
	if _, err := shipmentsWith(map[string]string{"SHIPMENTS_GLS_USER": "u"}, nil); err == nil {
		t.Error("GLS without its password starts")
	}
}
