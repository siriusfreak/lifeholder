package server

import (
	"strings"
	"testing"

	"github.com/siriusfreak/lifeholder/internal/shipments"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
)

// The official build has no overlay: no plugin outside this module is registered, and
// system_status lists only the built-in carrier adapters. A distribution's tests of this package
// (its plugins linked in, ADR 0010 §1) cover their own carriers.
func TestPublicBuildHasNoOverlay(t *testing.T) {
	if ids := overlayPluginIDs(); len(ids) > 0 {
		t.Skipf("a distribution's build (plugins %v): its own tests cover them", ids)
	}
	if ext := overlay(); ext.name != "" {
		t.Fatalf("overlay = %+v", ext)
	}
	for _, d := range plugin.Registered() {
		if isOverlayPlugin(d) {
			t.Errorf("the public build registers %s from %s", d.Manifest.ID, d.Package())
		}
	}
	m, err := shipmentsWith(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, st := range m.CarrierStates() {
		names = append(names, st.Service)
	}
	if got := strings.Join(names, ","); got != "dhl,gls,17track" {
		t.Errorf("carrier services = %s", got)
	}
	// No direct adapter covers DPD in this build: 17TRACK tracks it.
	env := map[string]string{"SHIPMENTS_17TRACK_API_KEY": "k", "SHIPMENTS_17TRACK_CARRIERS": "dpd"}
	if st := shipmentsState(t, env, "17track"); st.State != shipments.GateEnabled {
		t.Errorf("17track = %+v", st)
	}
}
