package embed

import (
	"cmp"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"time"
)

// Options tune one client of the embedding server: the index's backlog and the queries each have
// their own (search), the platform a default one.
type Options struct {
	// HTTPClient carries tracing and the caller's timeout; nil = the provider's own.
	HTTPClient *http.Client
	// Attempts per batch, and the first backoff between them (doubling); Attempts 0 = the
	// provider's default (and Backoff is ignored).
	Attempts int
	Backoff  time.Duration
	// BatchSize and BatchTokens bound one request (inputs, estimated tokens); 0 = the provider's
	// default.
	BatchSize, BatchTokens int
}

// ProviderSpec is an embedding server a binary knows, a compile-time plugin (plugins/tei): how to
// tell from the configuration whether it is set up and how to build a client. A provider plugin
// registers its spec from its init (RegisterProvider) next to plugin.Register; the composition
// root builds the first configured one of the enabled units before any unit is built.
type ProviderSpec struct {
	// ID names the provider (logs); Unit is the plugin that brings it, which must be enabled.
	ID, Unit string
	// Rank orders the registered providers (lower first, ties by ID): the first configured one is
	// used. There is no fallback to a second: vectors of two models cannot share an index.
	Rank int
	// Configured reports whether cfg sets the provider up (TEI: EMBED_URL).
	Configured func(cfg Config) bool
	// New builds a client for cfg's server; every answer is checked against cfg.Dim.
	New func(cfg Config, o Options) (Embedder, error)
}

var (
	providersMu sync.Mutex
	providers   []ProviderSpec
)

// RegisterProvider adds a provider plugin's spec. A spec without its id, unit, Configured or New,
// or a second spec with the same id, panics: a wiring bug of the plugin.
func RegisterProvider(p ProviderSpec) {
	if p.ID == "" || p.Unit == "" || p.Configured == nil || p.New == nil {
		panic(fmt.Sprintf("embed.RegisterProvider: provider %q (unit %q) needs an id, a unit, Configured and New", p.ID, p.Unit))
	}
	providersMu.Lock()
	defer providersMu.Unlock()
	for _, o := range providers {
		if o.ID == p.ID {
			panic(fmt.Sprintf("embed.RegisterProvider: provider %q registered twice, by units %s and %s", p.ID, o.Unit, p.Unit))
		}
	}
	providers = append(providers, p)
}

// RegisteredProviders are the registered providers by Rank, ties by ID.
func RegisteredProviders() []ProviderSpec {
	providersMu.Lock()
	defer providersMu.Unlock()
	out := slices.Clone(providers)
	slices.SortStableFunc(out, func(a, b ProviderSpec) int { return cmp.Or(cmp.Compare(a.Rank, b.Rank), cmp.Compare(a.ID, b.ID)) })
	return out
}

// StatusError is a non-2xx answer of the embedding server; the index tells an overloaded server
// (429) from a batch it rejects by its code. The body is not kept: it can echo input text.
type StatusError struct{ StatusCode int }

func (e *StatusError) Error() string { return fmt.Sprintf("embed: HTTP %d", e.StatusCode) }
