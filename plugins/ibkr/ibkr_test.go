package ibkr

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/host"
	"github.com/siriusfreak/lifeholder/sdk/plugintest"
	invest "github.com/siriusfreak/lifeholder/sdk/ports/invest"
)

func TestManifestIsTheUnitFile(t *testing.T) { plugintest.CheckUnitFile(t, ".", Def()) }

// flexAPI answers every call with a Flex reference code and records the hosts and paths asked for.
type flexAPI struct {
	mu    sync.Mutex
	calls []string
}

func (a *flexAPI) RoundTrip(r *http.Request) (*http.Response, error) {
	a.mu.Lock()
	a.calls = append(a.calls, r.URL.Host+r.URL.Path)
	a.mu.Unlock()
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(
		`<FlexStatementResponse><Status>Fail</Status><ErrorCode>1012</ErrorCode></FlexStatementResponse>`)), Request: r}, nil
}

// sources are the broker sources the built plugin contributed.
func sources(b plugintest.Built) []invest.BrokerSource {
	var out []invest.BrokerSource
	for _, c := range host.Contributions[invest.BrokerSource](b.Graph) {
		out = append(out, c.Value)
	}
	return out
}

// TestPlugin builds the plugin without any configuration (always on): it contributes IBKR's
// feed, which reaches the Flex Web Service through the host's client on the declared host only,
// and registers the broker's keys.
func TestPlugin(t *testing.T) {
	a := &flexAPI{}
	b := plugintest.Build(t, Def(), plugintest.Options{Transport: a})
	srcs := sources(b)
	if len(srcs) != 1 || srcs[0].Broker != invest.BrokerIBKR || srcs[0].Feed != b.Module.(*Module).Client() ||
		srcs[0].Statement != nil {
		t.Fatalf("contributions = %+v", srcs)
	}
	_, err := srcs[0].Feed.Fetch(ctx, "123456789012345678901234", "987654", invest.FlexRange{})
	var fe *invest.FlexError
	if !errors.As(err, &fe) || !fe.TokenProblem() {
		t.Fatalf("err = %v", err)
	}
	if len(a.calls) != 1 || a.calls[0] != "ndcdyn.interactivebrokers.com/AccountManagement/FlexWebService/SendRequest" {
		t.Fatalf("calls = %v", a.calls)
	}
	v := b.Module.(*Module).Vocabulary()
	if len(v) != 4 || v[0].Set != invest.SetBroker || v[0].Key != "ibkr" || v[1].Key != "ibkr_flex" {
		t.Fatalf("vocabulary %+v", v)
	}
	plugintest.CheckEgress(t, b)
	plugintest.CheckTools(t, b, "testdata/tools.golden")
}

// TestFlexURL: the old name INVEST_IBKR_FLEX_URL keeps working, and a URL that is not https or
// off the egress stops the start, naming the key.
func TestFlexURL(t *testing.T) {
	for _, env := range []map[string]string{{"INVEST_IBKR_FLEX_URL": "https://gdcdyn.interactivebrokers.com/Flex"},
		{KeyFlexURL: "https://gdcdyn.interactivebrokers.com/Flex"}} {
		a := &flexAPI{}
		b := plugintest.Build(t, Def(), plugintest.Options{Env: env, Transport: a})
		if _, err := sources(b)[0].Feed.Fetch(ctx, "123456789012345678901234", "987654", invest.FlexRange{}); err == nil ||
			len(a.calls) != 1 || a.calls[0] != "gdcdyn.interactivebrokers.com/Flex/SendRequest" {
			t.Fatalf("%v: calls = %v (%v)", env, a.calls, err)
		}
	}
	for name, tc := range map[string]struct{ url, want string }{
		"plain http": {"http://ndcdyn.interactivebrokers.com/x", "https URL"},
		"off egress": {"https://proxy.example/flex", "egress"},
	} {
		for _, key := range []string{KeyFlexURL, "INVEST_IBKR_FLEX_URL"} {
			_, err := plugintest.BuildErr(Def(), plugintest.Options{Env: map[string]string{key: tc.url}})
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), KeyFlexURL) {
				t.Errorf("%s (%s): %v", name, key, err)
			}
		}
	}
}
