package llm

import (
	"cmp"
	"fmt"
	"slices"
	"sync"
)

// The providers' registrations (ADR 0001 §4: the platform needs something of a unit, so the unit
// registers a capability with it). A provider plugin calls RegisterBackend from its init next to
// plugin.Register; the composition root reads RegisteredBackends before any unit is built,
// because every unit's host hands out an extractor over the selected providers.

var (
	backendsMu sync.Mutex
	backends   []BackendSpec
)

// RegisterBackend adds a provider plugin's spec. A spec without its unit, id, Configured or New, or
// a second spec with the same id, panics: a wiring bug of the plugin.
func RegisterBackend(s BackendSpec) {
	switch {
	case s.Unit == "":
		panic(fmt.Sprintf("llm.RegisterBackend: provider %q names no unit", s.ID))
	case s.ID == "" || s.ID != CanonicalProvider(s.ID) || s.ID == NoProvider:
		panic(fmt.Sprintf("llm.RegisterBackend: invalid provider id %q (unit %s)", s.ID, s.Unit))
	case s.Configured == nil || s.New == nil:
		panic(fmt.Sprintf("llm.RegisterBackend: provider %q (unit %s) needs Configured and New", s.ID, s.Unit))
	}
	backendsMu.Lock()
	defer backendsMu.Unlock()
	for _, o := range backends {
		if o.ID == s.ID {
			panic(fmt.Sprintf("llm.RegisterBackend: provider %q registered twice, by units %s and %s", s.ID, o.Unit, s.Unit))
		}
	}
	backends = append(backends, s)
}

// RegisteredBackends are the registered providers by Rank, ties by ID.
func RegisteredBackends() []BackendSpec {
	backendsMu.Lock()
	defer backendsMu.Unlock()
	out := slices.Clone(backends)
	slices.SortStableFunc(out, func(a, b BackendSpec) int { return cmp.Or(cmp.Compare(a.Rank, b.Rank), cmp.Compare(a.ID, b.ID)) })
	return out
}

// DefaultAgentModel is LLM_MODEL_AGENT's default, the extractor's and the agent's model: a Claude
// id, as every module's default is; a provider that does not serve it runs its own default model.
const DefaultAgentModel = "claude-sonnet-5-5"

// DefaultPrices is DefaultPricing, the Anthropic list prices, for a provider plugin's spec (the
// SDK re-exports functions, not variables).
func DefaultPrices() Pricing { return DefaultPricing }
