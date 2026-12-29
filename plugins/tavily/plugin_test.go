package tavily

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/plugin"
	"github.com/siriusfreak/lifeholder/sdk/plugintest"
	"github.com/siriusfreak/lifeholder/sdk/ports/agent"
)

func TestManifestIsTheUnitFile(t *testing.T) { plugintest.CheckUnitFile(t, ".", Def()) }

func TestNotConfigured(t *testing.T) {
	if b := plugintest.Build(t, Def(), plugintest.Options{}); b.Absent == nil || b.Module != nil {
		t.Fatalf("built without TAVILY_API_KEY: %+v", b)
	}
}

// tavilyAPI answers every search with one hit.
type tavilyAPI struct{ calls int }

func (a *tavilyAPI) RoundTrip(r *http.Request) (*http.Response, error) {
	a.calls++
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/json"}}, Request: r,
		Body: io.NopCloser(strings.NewReader(`{"results":[{"title":"§35a EStG","url":"https://www.gesetze-im-internet.de/estg/__35a.html","content":"text","score":0.9}]}`))}, nil
}

// The searcher of the agent's port, on the unit's egress-checked client: Tavily's API host is
// declared, any other host is refused before it is dialled.
func TestWebSearchOnTheDeclaredEgress(t *testing.T) {
	api := &tavilyAPI{}
	env := map[string]string{"TAVILY_API_KEY": "tvly-test"}
	b := plugintest.Build(t, Def(), plugintest.Options{Env: env, Transport: api})
	if b.Module == nil {
		t.Fatalf("not built: %+v", b)
	}
	if p := plugintest.ToolsProblems(b); len(p) != 0 {
		t.Fatal(p)
	}
	p := WebSearch()
	getenv := plugin.NewConfig(Manifest, func(k string) string { return env[k] }).Get
	if p.Unit != Manifest.ID || !p.Configured(getenv) || p.Configured(plugin.NewConfig(Manifest, func(string) string { return "" }).Get) {
		t.Fatalf("provider %+v", p)
	}
	s, err := p.New(getenv, b.Host.HTTPClient(10*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	hits, err := s.Search(context.Background(), agentRequest("Haushaltsnahe Dienstleistungen §35a", 5))
	if err != nil || len(hits) != 1 || hits[0].Title != "§35a EStG" || api.calls != 1 {
		t.Fatalf("hits %+v, %v, %d calls", hits, err, api.calls)
	}
	plugintest.CheckEgress(t, b)

	off := NewSearcher(New("tvly-test", WithBaseURL("https://search.example.net"), WithHTTPClient(b.Host.HTTPClient(time.Second)),
		WithRetry(1, 0)))
	if _, err := off.Search(context.Background(), agentRequest("x", 1)); err == nil || api.calls != 1 {
		t.Fatalf("an undeclared host was dialled: %v, %d calls", err, api.calls)
	}
	if err := plugintest.EgressProblem(b); err == nil || !strings.Contains(err.Error(), "search.example.net") {
		t.Fatalf("plugintest: %v", err)
	}
}

func agentRequest(q string, n int) agent.WebSearchRequest {
	return agent.WebSearchRequest{Query: q, MaxResults: n}
}
