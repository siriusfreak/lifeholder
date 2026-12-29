package tavily

import (
	"context"
	"net/http"

	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
	"github.com/siriusfreak/lifeholder/sdk/ports/agent"
)

//go:generate go run lifeholder/cmd/lhgen unit .

// Unit is the plugin's id, its manifest's.
const Unit = "tavily"

// Def is the plugin's definition; lifeholder/plugins/tavily/register registers it with WebSearch.
//
// The unit holds no state: its module is what the startup report lists (enabled, or not
// configured without TAVILY_API_KEY), and LIFEHOLDER_DISABLE=tavily takes the agent's web search
// away. The searcher is built by the platform for the agent, from WebSearch.
func Def() plugin.Def {
	return plugin.Def{Manifest: Manifest, Build: func(plugin.Host) (module.Module, error) { return Module{}, nil }}
}

// Module is the plugin's module: no routes, jobs or tools of its own (web_search is the agent's).
type Module struct{ module.Base }

// Name implements module.Module.
func (Module) Name() string { return Unit }

// Routes implements module.Module: none.
func (Module) Routes(*http.ServeMux, httpx.Chain) {}

// WebSearch is Tavily for the agent's web search port: configured by TAVILY_API_KEY.
func WebSearch() agent.WebSearchProvider {
	return agent.WebSearchProvider{ID: Unit, Unit: Unit, Rank: 10,
		Configured: func(getenv func(string) string) bool { return getenv("TAVILY_API_KEY") != "" },
		New: func(getenv func(string) string, client *http.Client) (agent.WebSearcher, error) {
			return Searcher{c: New(getenv("TAVILY_API_KEY"), WithHTTPClient(client))}, nil
		}}
}

// Searcher is a Client as the agent's WebSearcher.
type Searcher struct{ c *Client }

// NewSearcher wraps c.
func NewSearcher(c *Client) Searcher { return Searcher{c: c} }

// Search implements agent.WebSearcher.
func (s Searcher) Search(ctx context.Context, req agent.WebSearchRequest) ([]agent.WebSearchHit, error) {
	rs, err := s.c.Search(ctx, SearchRequest{Query: req.Query, MaxResults: req.MaxResults})
	if err != nil {
		return nil, err
	}
	out := make([]agent.WebSearchHit, len(rs))
	for i, r := range rs {
		out[i] = agent.WebSearchHit{Title: r.Title, URL: r.URL, Content: r.Content}
	}
	return out, nil
}
