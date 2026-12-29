package shipments

import (
	"errors"
	"strings"
	"testing"
)

// The carrier units' adapters reach the module in its bind (BindAdapters): direct adapters in the
// units' order, the overlay's optional ones only where no unit covers the carrier, an aggregator
// only for the carriers left, unused when none is.
func TestBindAdapters(t *testing.T) {
	gated := func(id CarrierID, service string) Carrier {
		return &exampleCarrier{fakeCarrier: fakeCarrier{id: id}, gate: NewGate(GateConfig{Service: service})}
	}
	states := func(m *Module) string {
		var out []string
		for _, s := range m.CarrierStates() {
			out = append(out, s.Service+"="+s.State)
		}
		return strings.Join(out, ",")
	}
	newModule := func(t *testing.T) *Module {
		t.Helper()
		m, err := NewModule(Config{}, Deps{DB: nopDB{}})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}

	m := newModule(t)
	if m.Service().Carriers().APITracked(DHL) || states(m) != "dhl=not_configured,gls=not_configured,17track=not_configured" {
		t.Fatalf("before the bind: %s", states(m))
	}
	dhl := gated(DHL, "dhl")
	agg := gated(DPD, "17track")
	optional := []AdapterFactory{
		{Service: AdapterService{Name: "dpd_example", Carrier: DPD}, New: func(env AdapterEnv) (Carrier, error) {
			if env.RecipientPLZ != "10115" || env.Getenv("SHIPMENTS_EXAMPLE") != "on" {
				return nil, nil
			}
			return gated(DPD, "dpd_example"), nil
		}},
		{Service: AdapterService{Name: "dhl_example", Carrier: DHL}, New: func(AdapterEnv) (Carrier, error) {
			return gated(DHL, "dhl_example"), nil
		}},
	}
	env := AdapterEnv{Getenv: func(k string) string { return map[string]string{"SHIPMENTS_EXAMPLE": "on"}[k] }}
	m.cfg.RecipientPLZ = "10115"
	adapters := []Adapter{
		{Service: AdapterService{Name: "dhl", Carrier: DHL}, Carriers: []Carrier{dhl, gated(DeutschePost, "dhl")}},
		{Service: AdapterService{Name: "17track"}, Carriers: []Carrier{agg, gated(UPS, "17track")}, Fallback: true,
			UnusedReason: "every carrier covered"},
	}
	if err := m.BindAdapters(adapters, optional, env); err != nil {
		t.Fatal(err)
	}
	cs := m.Service().Carriers()
	if cs.Get(DHL) != dhl || !cs.APITracked(DeutschePost) {
		t.Error("the unit's DHL adapter does not win over the overlay's")
	}
	if c, ok := cs.Get(DPD).(*exampleCarrier); !ok || c.gate.State().Service != "dpd_example" {
		t.Error("the overlay's direct DPD adapter does not win over the aggregator")
	}
	if !cs.APITracked(UPS) || cs.APITracked(GLS) {
		t.Error("the aggregator's carriers")
	}
	if got := states(m); got != "dhl=enabled,dhl_example=not_configured,dpd_example=enabled,gls=not_configured,17track=enabled" {
		t.Errorf("states = %s", got)
	}

	// An aggregator every carrier of which has a direct adapter is unused, with its reason.
	m = newModule(t)
	adapters[1].Carriers = []Carrier{gated(DHL, "17track")}
	if err := m.BindAdapters(adapters, nil, AdapterEnv{}); err != nil {
		t.Fatal(err)
	}
	if got := states(m); got != "dhl=enabled,gls=not_configured,17track=unused" {
		t.Errorf("states = %s", got)
	}

	// An overlay adapter's error stops the bind.
	boom := errors.New("bad switch")
	err := newModule(t).BindAdapters(nil, []AdapterFactory{{Service: AdapterService{Name: "x"},
		New: func(AdapterEnv) (Carrier, error) { return nil, boom }}}, AdapterEnv{Getenv: func(string) string { return "" }})
	if !errors.Is(err, boom) {
		t.Errorf("overlay error: %v", err)
	}
}
