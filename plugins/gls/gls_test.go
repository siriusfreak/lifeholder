package gls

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

// api answers Track & Trace from the fixture and records the hosts dialled.
type api struct {
	body  string
	hosts []string
}

func (a *api) RoundTrip(r *http.Request) (*http.Response, error) {
	a.hosts = append(a.hosts, r.URL.Host+r.URL.Path)
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(a.body)), Request: r}, nil
}

// TestPlugin builds the plugin alone with the old names: it contributes one GLS adapter that dials
// only the API's host.
func TestPlugin(t *testing.T) {
	a := &api{body: readFixture(t, "gls_tracking.json")}
	b := plugintest.Build(t, Def(), plugintest.Options{Env: map[string]string{"SHIPMENTS_GLS_USER": "u",
		"SHIPMENTS_GLS_PASSWORD": "p"}, Transport: a})
	adapters := host.All[shipments.Adapter](b.Graph)
	if len(adapters) != 1 || adapters[0].Service.Name != "gls" || adapters[0].Fallback || len(adapters[0].Carriers) != 1 ||
		adapters[0].Carriers[0].ID() != shipments.GLS {
		t.Fatalf("adapters = %+v", adapters)
	}
	st, _, err := adapters[0].Carriers[0].Track(context.Background(), "99999999990")
	if err != nil || st.Code != shipments.StatusDelivered {
		t.Fatalf("track: %+v %v", st, err)
	}
	if len(a.hosts) != 1 || a.hosts[0] != "api.gls-group.eu/public/v1/tracking/references/99999999990" {
		t.Errorf("calls = %v", a.hosts)
	}
	if st := b.Module.(*Module).Carrier().State(); st.Service != "gls" || st.QuotaLimit != DefaultDailyLimit {
		t.Errorf("state = %+v", st)
	}
	plugintest.CheckEgress(t, b)
	plugintest.CheckTools(t, b, "testdata/tools.golden")
}

func TestNotConfigured(t *testing.T) {
	b := plugintest.Build(t, Def(), plugintest.Options{})
	if b.Absent == nil || b.Module != nil {
		t.Fatalf("built without credentials: %+v", b)
	}
}

func TestConfigErrors(t *testing.T) {
	for _, env := range []map[string]string{
		{"GLS_USER": "u"},
		{"SHIPMENTS_GLS_PASSWORD": "p"},
		{"GLS_USER": "u", "GLS_PASSWORD": "p", "GLS_BASE_URL": "https://gls.example.net/v1"},
	} {
		if _, err := plugintest.BuildErr(Def(), plugintest.Options{Env: env}); err == nil {
			t.Errorf("%v starts", env)
		}
	}
}
