package track17

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/plugintest"
	"github.com/siriusfreak/lifeholder/sdk/ports/shipments"
)

func TestManifestIsTheUnitFile(t *testing.T) { plugintest.CheckUnitFile(t, ".", Def()) }

// api answers register and gettrackinfo from the fixtures and records the paths dialled.
type api struct {
	t     *testing.T
	paths []string
}

func (a *api) RoundTrip(r *http.Request) (*http.Response, error) {
	a.paths = append(a.paths, r.URL.Host+r.URL.Path)
	body := readFixture(a.t, "track17_register.json")
	if strings.HasSuffix(r.URL.Path, "/gettrackinfo") {
		body = readFixture(a.t, "track17_gettrackinfo.json")
	}
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

// TestPlugin builds the plugin alone with the old names: one fallback adapter with a carrier per
// listed one, dialling only the API's host.
func TestPlugin(t *testing.T) {
	a := &api{t: t}
	b := plugintest.Build(t, Def(), plugintest.Options{Env: map[string]string{"SHIPMENTS_17TRACK_API_KEY": "test-token"},
		Transport: a})
	adapters := host.All[shipments.Adapter](b.Graph)
	if len(adapters) != 1 || adapters[0].Service.Name != "17track" || !adapters[0].Fallback || adapters[0].UnusedReason == "" ||
		len(adapters[0].Carriers) != 2 || adapters[0].Carriers[0].ID() != shipments.DPD || adapters[0].Carriers[1].ID() != shipments.UPS {
		t.Fatalf("adapters = %+v", adapters)
	}
	st, _, err := adapters[0].Carriers[0].Track(context.Background(), "09999999999999")
	if err != nil || st.Code != shipments.StatusOutForDelivery {
		t.Fatalf("track: %+v %v", st, err)
	}
	if strings.Join(a.paths, " ") != "api.17track.net/track/v2.2/register api.17track.net/track/v2.2/gettrackinfo" {
		t.Errorf("calls = %v", a.paths)
	}
	plugintest.CheckEgress(t, b)
	plugintest.CheckTools(t, b, "testdata/tools.golden")

	b = plugintest.Build(t, Def(), plugintest.Options{Env: map[string]string{"TRACK17_API_KEY": "k", "TRACK17_CARRIERS": "gls, hermes"}})
	if got := b.Module.(*Module).Carriers(); len(got) != 2 || got[0] != shipments.GLS || got[1] != shipments.Hermes {
		t.Errorf("TRACK17_CARRIERS: %v", got)
	}
}

func TestNotConfigured(t *testing.T) {
	b := plugintest.Build(t, Def(), plugintest.Options{Env: map[string]string{"SHIPMENTS_17TRACK_CARRIERS": "dpd"}})
	if b.Absent == nil || b.Module != nil {
		t.Fatalf("built without a key: %+v", b)
	}
}

func TestConfigErrors(t *testing.T) {
	for _, env := range []map[string]string{
		{"TRACK17_API_KEY": "k", "TRACK17_CARRIERS": "dhl"},
		{"TRACK17_API_KEY": "k", "SHIPMENTS_17TRACK_CARRIERS": "dpd, deutsche_post"},
		{"TRACK17_API_KEY": "k", "TRACK17_CARRIERS": "dpd, nobody"},
		{"TRACK17_API_KEY": "k", "TRACK17_BASE_URL": "https://track.example.net"},
	} {
		if _, err := plugintest.BuildErr(Def(), plugintest.Options{Env: env}); err == nil {
			t.Errorf("%v starts", env)
		}
	}
}
