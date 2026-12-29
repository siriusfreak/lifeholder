package dhl

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/plugintest"
	"github.com/siriusfreak/lifeholder/sdk/ports/identity"
	"github.com/siriusfreak/lifeholder/sdk/ports/shipments"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestManifestIsTheUnitFile(t *testing.T) { plugintest.CheckUnitFile(t, ".", Def()) }

// api answers every call of the Unified API with a parcel out for delivery and records the query.
type api struct {
	mu      sync.Mutex
	queries []string
	hosts   []string
}

func (a *api) RoundTrip(r *http.Request) (*http.Response, error) {
	a.mu.Lock()
	a.queries = append(a.queries, r.URL.RawQuery)
	a.hosts = append(a.hosts, r.URL.Host)
	a.mu.Unlock()
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(dhlInTransit)), Request: r}, nil
}

// withSettings is the identity stub: every household lives at postcode.
func withSettings(postcode string) map[string]func(host.Host) {
	return map[string]func(host.Host){"identity": func(h host.Host) {
		host.Provide[identity.Settings](h, identity.FixedSettings{Country: "DE", Address: identity.Address{PostalCode: postcode}})
	}}
}

// TestPlugin builds the plugin alone with the old key name: it contributes one adapter for DHL and
// Deutsche Post, dials only the API's host, and sends the household's postcode, else the
// configured one.
func TestPlugin(t *testing.T) {
	a := &api{}
	b := plugintest.Build(t, Def(), plugintest.Options{Env: map[string]string{"SHIPMENTS_DHL_API_KEY": "k",
		"SHIPMENTS_RECIPIENT_PLZ": "10115"}, Required: withSettings("12345"), Transport: a})
	adapters := host.All[shipments.Adapter](b.Graph)
	if len(adapters) != 1 || adapters[0].Service.Name != "dhl" || adapters[0].Fallback || len(adapters[0].Carriers) != 2 ||
		adapters[0].Carriers[0].ID() != shipments.DHL || adapters[0].Carriers[1].ID() != shipments.DeutschePost {
		t.Fatalf("adapters = %+v", adapters)
	}
	sc := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	ctx := scope.With(context.Background(), sc)
	st, _, err := adapters[0].Carriers[1].Track(ctx, "00340434161094000501")
	if err != nil || st.Code != shipments.StatusOutForDelivery {
		t.Fatalf("track: %+v %v", st, err)
	}
	if len(a.queries) != 1 || !strings.Contains(a.queries[0], "recipientPostalCode=12345") || a.hosts[0] != "api-eu.dhl.com" {
		t.Errorf("calls = %v %v", a.queries, a.hosts)
	}
	if st := b.Module.(*Module).Carrier().State(); st.QuotaLimit != DefaultDailyLimit || st.QuotaUsed != 1 {
		t.Errorf("quota = %+v", st)
	}
	plugintest.CheckEgress(t, b)
	plugintest.CheckTools(t, b, "testdata/tools.golden")

	// A call without a household (no scope) sends the configured postcode.
	a = &api{}
	b = plugintest.Build(t, Def(), plugintest.Options{Env: map[string]string{"SHIPMENTS_DHL_API_KEY": "k",
		"SHIPMENTS_RECIPIENT_PLZ": "10115"}, Required: withSettings("12345"), Transport: a})
	if _, _, err := host.All[shipments.Adapter](b.Graph)[0].Carriers[0].Track(context.Background(), "00340434161094000501"); err != nil ||
		!strings.Contains(a.queries[0], "recipientPostalCode=10115") {
		t.Errorf("the configured postcode: %v %v", a.queries, err)
	}

	// Without an address and without the configured postcode nothing is sent.
	a = &api{}
	b = plugintest.Build(t, Def(), plugintest.Options{Env: map[string]string{"DHL_API_KEY": "k", "DHL_DAILY_LIMIT": "3"},
		Required: withSettings(""), Transport: a})
	c := host.All[shipments.Adapter](b.Graph)[0].Carriers[0]
	if _, _, err := c.Track(ctx, "00340434161094000501"); err != nil || strings.Contains(a.queries[0], "recipientPostalCode") {
		t.Errorf("without a postcode: %v %v", a.queries, err)
	}
	if st := b.Module.(*Module).Carrier().State(); st.QuotaLimit != 3 {
		t.Errorf("DHL_DAILY_LIMIT: %+v", st)
	}
}

func TestNotConfigured(t *testing.T) {
	b := plugintest.Build(t, Def(), plugintest.Options{Required: withSettings("")})
	if b.Absent == nil || b.Module != nil {
		t.Fatalf("built without a key: %+v", b)
	}
}

// A wrong value stops the start, naming its key; an address off the egress is refused before
// anything is dialled.
func TestConfigErrors(t *testing.T) {
	for _, env := range []map[string]string{
		{"DHL_API_KEY": "k", "DHL_DAILY_LIMIT": "0"},
		{"DHL_API_KEY": "k", "SHIPMENTS_DHL_DAILY_LIMIT": "many"},
		{"DHL_API_KEY": "k", "DHL_BASE_URL": "https://dhl.example.net"},
		{"DHL_API_KEY": "k", "SHIPMENTS_DHL_BASE_URL": "http://api-eu.dhl.com"},
		{"DHL_API_KEY": "k", "DHL_RECIPIENT_POSTCODE": "<12345>"},
	} {
		if _, err := plugintest.BuildErr(Def(), plugintest.Options{Env: env, Required: withSettings("")}); err == nil {
			t.Errorf("%v starts", env)
		}
	}
}
