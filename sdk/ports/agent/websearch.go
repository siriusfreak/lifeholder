package agent

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"slices"
	"sync"
)

// WebSearchRequest is one search that leaves the house: the exact query (the person approved it
// when the conversation had read private records) and how many hits to return.
type WebSearchRequest struct {
	Query      string
	MaxResults int
}

// WebSearchHit is one hit as the provider answers it. Its text is untrusted.
type WebSearchHit struct {
	Title   string
	URL     string
	Content string
}

// WebSearcher runs a web search.
type WebSearcher interface {
	Search(ctx context.Context, req WebSearchRequest) ([]WebSearchHit, error)
}

// WebSearchProvider is a web search service a binary knows, a compile-time plugin: how to tell
// from its unit's configuration whether it is set up, and how to build the searcher. A provider
// plugin registers it from its init (RegisterWebSearch) next to plugin.Register; the composition
// root builds the first configured one of the enabled units for the agent.
type WebSearchProvider struct {
	// ID names the provider (logs); Unit is the plugin that brings it, which must be enabled.
	ID, Unit string
	// Rank orders the registered providers (lower first, ties by ID): the first configured one is
	// the agent's.
	Rank int
	// Configured reports whether getenv (the unit's declared keys) sets the provider up.
	Configured func(getenv func(string) string) bool
	// New builds the searcher; client is traced, bounded and dials only the unit's declared egress.
	New func(getenv func(string) string, client *http.Client) (WebSearcher, error)
}

var (
	webSearchMu        sync.Mutex
	webSearchProviders []WebSearchProvider
)

// RegisterWebSearch adds a provider plugin's web search. A provider without its id, unit,
// Configured or New, or a second one with the same id, panics: a wiring bug of the plugin.
func RegisterWebSearch(p WebSearchProvider) {
	if p.ID == "" || p.Unit == "" || p.Configured == nil || p.New == nil {
		panic(fmt.Sprintf("agent.RegisterWebSearch: provider %q (unit %q) needs an id, a unit, Configured and New", p.ID, p.Unit))
	}
	webSearchMu.Lock()
	defer webSearchMu.Unlock()
	for _, o := range webSearchProviders {
		if o.ID == p.ID {
			panic(fmt.Sprintf("agent.RegisterWebSearch: provider %q registered twice, by units %s and %s", p.ID, o.Unit, p.Unit))
		}
	}
	webSearchProviders = append(webSearchProviders, p)
}

// RegisteredWebSearch are the registered web search providers by Rank, ties by ID.
func RegisteredWebSearch() []WebSearchProvider {
	webSearchMu.Lock()
	defer webSearchMu.Unlock()
	out := slices.Clone(webSearchProviders)
	slices.SortStableFunc(out, func(a, b WebSearchProvider) int { return cmp.Or(cmp.Compare(a.Rank, b.Rank), cmp.Compare(a.ID, b.ID)) })
	return out
}
