package hibob

import (
	"context"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/plugintest"
	"github.com/siriusfreak/lifeholder/sdk/ports/calendar"
	mail "github.com/siriusfreak/lifeholder/sdk/ports/mail/workday"
)

func TestManifestIsTheUnitFile(t *testing.T) { plugintest.CheckUnitFile(t, ".", Def()) }

// hibobAPI answers the plugin's own client (behind the egress check) for app.hibob.com.
type hibobAPI struct{ hosts []string }

func (a *hibobAPI) RoundTrip(r *http.Request) (*http.Response, error) {
	a.hosts = append(a.hosts, r.URL.Host)
	body, status := page("Holiday", "Vacation", "approved|28/09/2026"), http.StatusOK
	if !strings.HasSuffix(r.URL.Path, "/Holiday") {
		body, status = "", http.StatusNotFound
	}
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

// TestPlugin builds the plugin alone: one time-off source named hibob (feed hosts from
// HIBOB_FEED_HOSTS, hibob.com without it; the kit's feed and export readers; the time-off log
// through the plugin's client, which dials only app.hibob.com) and HiBob's mail rule; no tools.
func TestPlugin(t *testing.T) {
	for env, want := range map[string][]string{"": {"hibob.com"}, "hibob.com, hr.example.org": {"hibob.com", "hr.example.org"}} {
		api := &hibobAPI{}
		b := plugintest.Build(t, Def(), plugintest.Options{Env: map[string]string{"HIBOB_FEED_HOSTS": env}, Transport: api})
		srcs := host.All[calendar.TimeOffSource](b.Graph)
		if len(srcs) != 1 || srcs[0].Name != ID || srcs[0].Source != calendar.SourceHiBob || !slices.Equal(srcs[0].FeedHosts, want) ||
			srcs[0].ParseFeed == nil || srcs[0].ParseFile == nil || srcs[0].ReadAPI == nil {
			t.Fatalf("HIBOB_FEED_HOSTS %q: sources %+v", env, srcs)
		}
		if rules := host.All[mail.WorkdayRule](b.Graph); len(rules) != 1 || rules[0].Name != ID {
			t.Fatalf("rules %+v", rules)
		}
		if got := b.Module.(*Module).Reader().APIHosts(); !slices.Equal(got, []string{DefaultAPIHost}) {
			t.Errorf("API hosts %v", got)
		}
		h := http.Header{"Cookie": {"session=synthetic"}}
		got, err := srcs[0].ReadAPI(context.Background(), calendar.TimeOffCredentials{Provider: ID, Base: "https://app.hibob.com",
			Account: "42", Header: h}, time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC))
		if err != nil || len(got.Leaves) != 1 || !slices.Equal(api.hosts, []string{"app.hibob.com", "app.hibob.com"}) {
			t.Fatalf("read %+v %v, hosts %v", got, err, api.hosts)
		}
		plugintest.CheckEgress(t, b)
		plugintest.CheckTools(t, b, "testdata/tools.golden")
	}
}

// A HIBOB_API_HOSTS entry off the egress is refused by the plugin's client before it is dialled.
func TestAPIHostOffTheEgress(t *testing.T) {
	api := &hibobAPI{}
	b := plugintest.Build(t, Def(), plugintest.Options{Env: map[string]string{"HIBOB_API_HOSTS": "hr.example.org"}, Transport: api})
	src := host.All[calendar.TimeOffSource](b.Graph)[0]
	_, err := src.ReadAPI(context.Background(), calendar.TimeOffCredentials{Provider: ID, Base: "https://hr.example.org",
		Account: "42", Header: http.Header{}}, time.Now())
	if err == nil || len(api.hosts) != 0 {
		t.Fatalf("err %v, dialled %v", err, api.hosts)
	}
}
