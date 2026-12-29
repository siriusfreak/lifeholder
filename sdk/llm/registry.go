package llm

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

// BackendEnv is what a BackendSpec builds its backend from.
type BackendEnv struct {
	Getenv func(string) string
	// HTTPClient carries tracing and no timeout: the adapters bound each call themselves.
	HTTPClient *http.Client
}

// BackendSpec is one LLM provider a binary knows, a compile-time plugin: its id, how to tell from
// the environment whether it is set up, and how to build it. A provider plugin registers its spec
// from its init (RegisterBackend: plugins/anthropic, plugins/openaicompat); the composition root
// puts the registered specs of the enabled units into a Registry.
type BackendSpec struct {
	// ID is the registry key and the provider label (ProviderAnthropic, ProviderOpenAICompat).
	ID string
	// Unit is the plugin that brings the provider (its manifest id: "anthropic", "openaicompat"):
	// the provider runs only while that unit is enabled, and reads its settings through the unit's
	// declared configuration. Empty for a spec built outside a plugin (tests).
	Unit string
	// Rank orders the registered providers (RegisteredBackends: lower first, ties by ID), which
	// decides the primary when LLM_PRIMARY_PROVIDER is unset: the first configured one.
	Rank int
	// Check validates the provider's own settings even when it is not configured, so a typo
	// fails at start (Anthropic's LLM_EFFORT); nil = nothing to check.
	Check func(getenv func(string) string) error
	// Label names the provider for people (logs, settings).
	Label string
	// EnvPrefix starts the provider's flat-price variables, <EnvPrefix>_PRICE_IN_USD_PER_MTOK and
	// <EnvPrefix>_PRICE_OUT_USD_PER_MTOK, which price the models Prices does not list.
	EnvPrefix string
	// Setup names the variables that configure the provider, for error messages.
	Setup string
	// Configured reports whether getenv sets the provider up.
	Configured func(getenv func(string) string) bool
	// Owns reports the model ids that are this provider's own (Claude's for Anthropic). nil =
	// none in particular: a gateway that runs whatever id it is given, except an id another
	// registered provider owns, for which it runs its default model.
	Owns func(modelID string) bool
	// New builds the backend; called only when Configured.
	New func(env BackendEnv) (Backend, error)
	// Prices are the provider's list prices by model id (nil = none listed).
	Prices Pricing
}

// NoProvider is the LLM_PRIMARY_PROVIDER value that runs the app without any LLM even when a
// provider is configured.
const NoProvider = "none"

// Registry holds the LLM providers a binary knows, in registration order: with no
// LLM_PRIMARY_PROVIDER the first configured one is the primary.
type Registry struct {
	specs    []BackendSpec
	disabled map[string]string // id -> why the provider may not run (its unit is disabled)
}

// NewRegistry registers specs in order.
func NewRegistry(specs ...BackendSpec) (*Registry, error) {
	r := &Registry{}
	for _, s := range specs {
		if err := r.Register(s); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// Register adds a provider. Ids are unique, lower case, and never a legacy id or NoProvider.
func (r *Registry) Register(s BackendSpec) error {
	switch {
	case s.ID == "" || s.ID != CanonicalProvider(s.ID) || s.ID == NoProvider:
		return fmt.Errorf("llm: invalid provider id %q", s.ID)
	case s.Configured == nil || s.New == nil:
		return fmt.Errorf("llm: provider %q needs Configured and New", s.ID)
	}
	if _, dup := r.Lookup(s.ID); dup {
		return fmt.Errorf("llm: provider %q registered twice", s.ID)
	}
	r.specs = append(r.specs, s)
	return nil
}

// Lookup finds a provider by id; legacy ids name the provider they became.
func (r *Registry) Lookup(id string) (BackendSpec, bool) {
	id = CanonicalProvider(id)
	for _, s := range r.specs {
		if s.ID == id {
			return s, true
		}
	}
	return BackendSpec{}, false
}

// IDs are the registered provider ids in order.
func (r *Registry) IDs() []string {
	out := make([]string, len(r.specs))
	for i, s := range r.specs {
		out[i] = s.ID
	}
	return out
}

// Disable keeps a registered provider known (its prices, LLM_PRICES entries and legacy ids still
// read) but never selects it: why says what turned it off (its unit disabled by
// LIFEHOLDER_DISABLE or the build profile). Naming it in LLM_PRIMARY_PROVIDER is an error.
func (r *Registry) Disable(id, why string) {
	if r.disabled == nil {
		r.disabled = map[string]string{}
	}
	r.disabled[CanonicalProvider(id)] = why
}

// Disabled is why provider id may not run ("" while it may).
func (r *Registry) Disabled(id string) string { return r.disabled[CanonicalProvider(id)] }

// Check runs every registered provider's Check over getenv, configured or not.
func (r *Registry) Check(getenv func(string) string) error {
	var errs []error
	for _, s := range r.specs {
		if s.Check != nil {
			errs = append(errs, s.Check(getenv))
		}
	}
	return errors.Join(errs...)
}

// Configured are the providers getenv sets up, in registration order; a disabled one is never
// among them.
func (r *Registry) Configured(getenv func(string) string) []BackendSpec {
	var out []BackendSpec
	for _, s := range r.specs {
		if r.Disabled(s.ID) == "" && s.Configured(getenv) {
			out = append(out, s)
		}
	}
	return out
}

// Selection is the primary and the secondary provider; either may be nil (no LLM, no stand-in).
type Selection struct {
	Primary, Secondary *BackendSpec
}

// Select picks the providers. primary (LLM_PRIMARY_PROVIDER) names the primary, which must be
// registered and configured; NoProvider turns the LLM off; empty takes the first configured
// provider. The secondary is the first other configured provider. Nothing configured is no error:
// the app runs without LLM features.
func (r *Registry) Select(getenv func(string) string, primary string) (Selection, error) {
	primary = CanonicalProvider(primary)
	if primary == NoProvider {
		return Selection{}, nil
	}
	configured := r.Configured(getenv)
	var sel Selection
	if primary == "" {
		if len(configured) == 0 {
			return Selection{}, nil
		}
		sel.Primary = &configured[0]
	} else {
		s, ok := r.Lookup(primary)
		if !ok {
			return Selection{}, fmt.Errorf("LLM_PRIMARY_PROVIDER: unknown provider %q (known: %s, or %s)",
				primary, strings.Join(r.IDs(), ", "), NoProvider)
		}
		if why := r.Disabled(s.ID); why != "" {
			return Selection{}, fmt.Errorf("LLM_PRIMARY_PROVIDER=%s, but the provider is off: %s", s.ID, why)
		}
		if !s.Configured(getenv) {
			return Selection{}, fmt.Errorf("LLM_PRIMARY_PROVIDER=%s, but the provider is not configured: set %s", s.ID, s.Setup)
		}
		sel.Primary = &s
	}
	for i := range configured {
		if configured[i].ID != sel.Primary.ID {
			sel.Secondary = &configured[i]
			break
		}
	}
	return sel, nil
}

// Build builds spec's backend. A backend that does not say which ids it serves serves the ids its
// spec owns, or (a gateway) every id no other registered provider owns.
func (r *Registry) Build(s BackendSpec, env BackendEnv) (Backend, error) {
	b, err := s.New(env)
	if err != nil {
		return Backend{}, fmt.Errorf("llm: %s: %w", s.ID, err)
	}
	if b.Build == nil {
		return Backend{}, fmt.Errorf("llm: %s: no model builder", s.ID)
	}
	if b.Name == "" {
		b.Name = s.ID
	}
	if b.Serves == nil {
		b.Serves = r.servesFor(s)
	}
	return b, nil
}

func (r *Registry) servesFor(s BackendSpec) func(string) bool {
	if s.Owns != nil {
		return s.Owns
	}
	var others []func(string) bool
	for _, o := range r.specs {
		if o.ID != s.ID && o.Owns != nil {
			others = append(others, o.Owns)
		}
	}
	return func(id string) bool {
		return !slices.ContainsFunc(others, func(owns func(string) bool) bool { return owns(id) })
	}
}

// ProviderPricing is one provider's prices: by model id (longest-prefix lookup, as Pricing) and
// a flat Other price for the models it does not list.
type ProviderPricing struct {
	Models Pricing
	Other  Price
}

// Lookup is modelID's price on this provider.
func (p ProviderPricing) Lookup(modelID string) Price {
	if pr, ok := p.Models.Lookup(modelID); ok {
		return pr
	}
	return p.Other
}

// LoadPricing reads every registered provider's prices: its list (BackendSpec.Prices), then the
// entries of LLM_PRICES over it, and <EnvPrefix>_PRICE_{IN,OUT}_USD_PER_MTOK for the models it does
// not list (default 0: unpriced calls do not count against the budget).
//
// LLM_PRICES is a comma-separated list of provider:model=in/out[/cache_read[/cache_write]] in USD
// per million tokens; model "*" sets the flat price; cache prices default to the input price.
// Example: "anthropic:claude-opus-5-5=4/20/0.2/5,openai_compat:*=0.2/0.6".
func (r *Registry) LoadPricing(getenv func(string) string) (map[string]ProviderPricing, error) {
	out := make(map[string]ProviderPricing, len(r.specs))
	var errs []error
	for _, s := range r.specs {
		pp := ProviderPricing{Models: Pricing{}}
		for id, pr := range s.Prices {
			pp.Models[id] = pr
		}
		if s.EnvPrefix != "" {
			in, err := envUSD(getenv, s.EnvPrefix+"_PRICE_IN_USD_PER_MTOK")
			errs = append(errs, err)
			outUSD, err := envUSD(getenv, s.EnvPrefix+"_PRICE_OUT_USD_PER_MTOK")
			errs = append(errs, err)
			// Cached input is billed like input unless the provider says otherwise.
			pp.Other = Price{Input: in, Output: outUSD, CacheRead: in, CacheWrite: in}
		}
		out[s.ID] = pp
	}
	for entry := range strings.SplitSeq(getenv("LLM_PRICES"), ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		id, pr, err := r.parsePriceEntry(entry)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		prov, model, _ := strings.Cut(id, ":")
		pp := out[prov]
		if model == "*" {
			pp.Other = pr
		} else {
			pp.Models[model] = pr
		}
		out[prov] = pp
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return out, nil
}

// parsePriceEntry reads provider:model=in/out[/cache_read[/cache_write]]; id is "provider:model"
// with the provider's canonical id.
func (r *Registry) parsePriceEntry(entry string) (string, Price, error) {
	bad := func(why string) (string, Price, error) {
		return "", Price{}, fmt.Errorf("LLM_PRICES: %q: %s (want provider:model=in/out[/cache_read[/cache_write]])", entry, why)
	}
	key, val, ok := strings.Cut(entry, "=")
	prov, model, ok2 := strings.Cut(strings.TrimSpace(key), ":")
	prov, model = strings.TrimSpace(prov), strings.TrimSpace(model)
	if !ok || !ok2 || model == "" {
		return bad("not provider:model=prices")
	}
	s, known := r.Lookup(prov)
	if !known {
		return bad("unknown provider")
	}
	parts := strings.Split(val, "/")
	if len(parts) < 2 || len(parts) > 4 {
		return bad("needs 2 to 4 prices")
	}
	nums := make([]float64, len(parts))
	for i, p := range parts {
		f, err := strconv.ParseFloat(strings.TrimSpace(p), 64)
		if err != nil || f < 0 || math.IsInf(f, 0) || math.IsNaN(f) {
			return bad("prices must be non-negative numbers")
		}
		nums[i] = f
	}
	pr := Price{Input: nums[0], Output: nums[1], CacheRead: nums[0], CacheWrite: nums[0]}
	if len(nums) > 2 {
		pr.CacheRead = nums[2]
	}
	if len(nums) > 3 {
		pr.CacheWrite = nums[3]
	}
	return s.ID + ":" + model, pr, nil
}

// envUSD reads a non-negative USD price, 0 when unset.
func envUSD(getenv func(string) string, k string) (float64, error) {
	v := strings.TrimSpace(getenv(k))
	if v == "" {
		return 0, nil
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || f < 0 || math.IsInf(f, 0) || math.IsNaN(f) {
		return 0, fmt.Errorf("%s: must be a non-negative number (USD per million tokens)", k)
	}
	return f, nil
}
