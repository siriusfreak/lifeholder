package shipments

import (
	"strings"
	"testing"
	"time"
)

var berlin = func() *time.Location {
	l, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		panic(err)
	}
	return l
}()

// exampleCarrier is an optional adapter with a gate (system_status reads its State).
type exampleCarrier struct {
	fakeCarrier
	gate *Gate
}

func (e *exampleCarrier) State() GateState { return e.gate.State() }

// Every adapter shows in system_status in the carriers' order: the built-in ones and the optional
// services registered with the module, configured ones with their gate, the rest not_configured; an
// alternative way to a carrier only while configured, and then in place of the one it stands in for.
func TestCarrierStatesListEveryAdapter(t *testing.T) {
	names := func(st []GateState) string {
		var out []string
		for _, s := range st {
			out = append(out, s.Service+"="+s.State)
		}
		return strings.Join(out, ",")
	}
	if got := names(NewCarriers(nil).States()); got != "dhl=not_configured,gls=not_configured,17track=not_configured" {
		t.Errorf("nothing configured: %s", got)
	}
	extra := []AdapterService{{Name: "dpd_example", Carrier: DPD}, {Name: "gls_example", Carrier: GLS, AlternativeTo: "gls"}}
	if got := names(NewCarriers(nil).States(extra...)); got != "dhl=not_configured,dpd_example=not_configured,gls=not_configured,17track=not_configured" {
		t.Errorf("optional services off: %s", got)
	}
	opt := func(id CarrierID, service string) Carrier {
		return &exampleCarrier{fakeCarrier: fakeCarrier{id: id}, gate: NewGate(GateConfig{Service: service})}
	}
	cs := NewCarriers(nil, opt(DPD, "dpd_example"), opt(GLS, "gls_example"))
	if got := names(cs.States(extra...)); got != "dhl=not_configured,dpd_example=enabled,gls_example=enabled,17track=not_configured" {
		t.Errorf("optional adapters: %s", got)
	}
	cs = NewCarriers(opt(DHL, "dhl"), opt(GLS, "gls"))
	if got := names(cs.States(extra...)); got != "dhl=enabled,dpd_example=not_configured,gls=enabled,17track=not_configured" {
		t.Errorf("official: %s", got)
	}
	// An adapter of no listed service still shows, last.
	if got := names(NewCarriers(nil, opt(UPS, "ups_example")).States()); got != "dhl=not_configured,gls=not_configured,17track=not_configured,ups_example=enabled" {
		t.Errorf("unlisted: %s", got)
	}
}
