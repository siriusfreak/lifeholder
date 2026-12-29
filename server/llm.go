package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
)

// providerUnits are the plugins that bring the platform's providers (X3: the LLM backends, the
// embedding server, the agent's web search). Those providers are built before any unit, because
// every unit's host hands out the extractor and search and finance take the embedder at their
// build, so the root asks the plan, not the graph, whether a provider's unit runs: a provider runs
// only while its unit is compiled in, composed and not disabled, and reads its settings through
// the unit's declared configuration (aliases, defaults; an undeclared key is a wiring panic).
type providerUnits struct {
	defs map[string]plugin.Def  // the plugins the process composes, by id
	on   func(unit string) bool // nil: every composed unit is on
}

// newProviderUnits are defs, on as the plan has them.
func newProviderUnits(defs []plugin.Def, on func(string) bool) providerUnits {
	u := providerUnits{defs: make(map[string]plugin.Def, len(defs)), on: on}
	for _, d := range defs {
		u.defs[d.Manifest.ID] = d
	}
	return u
}

// off says why unit's provider may not run ("" while it may).
func (u providerUnits) off(unit string) string {
	if _, ok := u.defs[unit]; !ok {
		return "its unit " + unit + " is not in this build"
	}
	if u.on != nil && !u.on(unit) {
		return "its unit " + unit + " is disabled (LIFEHOLDER_DISABLE or the build profile)"
	}
	return ""
}

// env is unit's configuration as a getenv: only the keys its manifest declares.
func (u providerUnits) env(unit string, getenv func(string) string) func(string) string {
	d, ok := u.defs[unit]
	if !ok {
		return getenv
	}
	return plugin.NewConfig(d.Manifest, getenv).Get
}

// client narrows client to unit's declared egress, when its manifest declares any (an
// OpenAI-compatible or TEI server is whatever its URL names, so those declare none and keep the
// platform's client).
func (u providerUnits) client(unit string, client *http.Client) *http.Client {
	d, ok := u.defs[unit]
	if !ok || len(d.Manifest.Egress) == 0 || client == nil {
		return client
	}
	return plugin.EgressClient(d.Manifest, client)
}

// llmRegistry is every LLM provider this binary registers (llm.RegisterBackend, from the provider
// plugins' register packages), in the order that picks the primary when LLM_PRIMARY_PROVIDER is
// unset (by rank: Anthropic when ANTHROPIC_API_KEY is set, else the OpenAI-compatible one). A
// provider whose unit does not run stays known (prices, LLM_PRICES) but is never selected.
func llmRegistry(units providerUnits) (*llm.Registry, error) {
	reg := &llm.Registry{}
	for _, s := range llm.RegisteredBackends() {
		unit := s.Unit
		configured, build, check := s.Configured, s.New, s.Check
		s.Configured = func(getenv func(string) string) bool { return configured(units.env(unit, getenv)) }
		s.New = func(env llm.BackendEnv) (llm.Backend, error) {
			env.Getenv, env.HTTPClient = units.env(unit, env.Getenv), units.client(unit, env.HTTPClient)
			return build(env)
		}
		if check != nil {
			s.Check = func(getenv func(string) string) error { return check(units.env(unit, getenv)) }
		}
		if err := reg.Register(s); err != nil {
			return nil, err
		}
		if why := units.off(unit); why != "" {
			reg.Disable(s.ID, why)
		}
	}
	return reg, nil
}

// llmConfig holds the LLM settings (module-level settings stay out of platform config).
type llmConfig struct {
	registry  *llm.Registry
	selection llm.Selection
	// pricing prices every registered provider for the daily budget (llm.Registry.LoadPricing:
	// the provider's list, LLM_PRICES, <PREFIX>_PRICE_{IN,OUT}_USD_PER_MTOK).
	pricing map[string]llm.ProviderPricing
	// agentModel is the Extractor's default model id (LLM_MODEL_AGENT, shared with the agent).
	agentModel string
	// fake is LLM_PRIMARY_PROVIDER=fake: the demo's scripted model, alone (demo mode only).
	fake bool
}

// fakeProvider is the LLM_PRIMARY_PROVIDER value of the demo's scripted model.
const fakeProvider = "fake"

// loadLLMConfig is loadLLMConfigFor with every registered plugin composed and on.
func loadLLMConfig(getenv func(string) string) (llmConfig, error) {
	return loadLLMConfigFor(getenv, newProviderUnits(plugin.Registered(), nil))
}

// loadLLMConfigFor reads LLM_PRIMARY_PROVIDER (a registry id, "none", "fake" for the demo's
// scripted model, or empty for the first configured provider), LLM_MODEL_AGENT, every provider's
// own settings (Anthropic's LLM_EFFORT is checked even without its key, so a typo fails at start)
// and the prices. No provider configured is no error.
func loadLLMConfigFor(getenv func(string) string, units providerUnits) (llmConfig, error) {
	reg, err := llmRegistry(units)
	if err != nil {
		return llmConfig{}, err
	}
	c := llmConfig{registry: reg, agentModel: envOr(getenv, "LLM_MODEL_AGENT", llm.DefaultAgentModel)}
	if err := reg.Check(getenv); err != nil {
		return c, err
	}
	if strings.EqualFold(strings.TrimSpace(getenv("LLM_PRIMARY_PROVIDER")), fakeProvider) {
		c.fake = true // no real provider next to it: the demo sends nothing anywhere
	} else if c.selection, err = reg.Select(getenv, getenv("LLM_PRIMARY_PROVIDER")); err != nil {
		return c, err
	}
	if c.pricing, err = reg.LoadPricing(getenv); err != nil {
		return c, err
	}
	return c, nil
}

// priceOptions price each provider's calls by its own list.
func (c llmConfig) priceOptions() []llm.AccountantOption {
	ids := make([]string, 0, len(c.pricing))
	for id := range c.pricing {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	out := make([]llm.AccountantOption, 0, len(ids))
	for _, id := range ids {
		out = append(out, llm.WithProviderPricing(id, c.pricing[id]))
	}
	return out
}

// newProvider builds the LLM provider: the selected primary and secondary backend, or none at all
// (every model then answers llm.ErrNotConfigured, the chat says no model is configured and LLM
// jobs are cancelled with that reason). client carries tracing (no timeout: the SDKs and the
// adapters bound each call themselves). The fake models (tests, LLM_FAKE in a dev build, the
// demo's LLM_PRIMARY_PROVIDER=fake) run alone.
func newProvider(c llmConfig, getenv func(string) string, acct *llm.Accountant, budgetUSD float64, logger *slog.Logger,
	override llm.Builder, client *http.Client, demo bool) (*llm.Provider, error) {
	opts := []llm.ProviderOption{llm.WithBudget(acct), llm.WithRecorder(acct), llm.WithLogger(logger)}
	switch fake, ok := fakeLLM(getenv); {
	case override != nil:
		return llm.NewProvider(llm.Backend{Name: "fake", Build: override}, opts...), nil
	case ok:
		logger.Warn("LLM_FAKE: every LLM call answers with a canned extraction")
		return llm.NewProvider(llm.Backend{Name: "fake", Build: fake}, opts...), nil
	case getenv("LLM_FAKE") != "":
		return nil, errors.New("LLM_FAKE needs a binary built with -tags dev")
	case c.fake && !demo:
		return nil, errors.New("LLM_PRIMARY_PROVIDER=fake is the demo's scripted model: it needs AUTH_MODE=demo and LIFEHOLDER_DEMO=1")
	case c.fake:
		logger.Warn("llm: LLM_PRIMARY_PROVIDER=fake: the demo's scripted model answers every call; no model is connected")
		return llm.NewProvider(llm.Backend{Name: "fake", Build: demoModelBuilder()}, opts...), nil
	case c.selection.Primary == nil:
		why := "no LLM provider configured" + c.setupHint()
		if llm.CanonicalProvider(getenv("LLM_PRIMARY_PROVIDER")) == llm.NoProvider {
			why = "LLM_PRIMARY_PROVIDER=" + llm.NoProvider
		}
		logger.Warn("llm: " + why + "; extraction, mail triage and the assistant are off")
		return llm.NewProvider(llm.Backend{}, opts...), nil
	}
	env := llm.BackendEnv{Getenv: getenv, HTTPClient: client}
	primary, err := c.registry.Build(*c.selection.Primary, env)
	if err != nil {
		return nil, err
	}
	c.logBackend(logger, "primary", *c.selection.Primary, primary, budgetUSD)
	if s := c.selection.Secondary; s != nil {
		secondary, err := c.registry.Build(*s, env)
		if err != nil {
			return nil, err
		}
		c.logBackend(logger, "secondary", *s, secondary, budgetUSD)
		opts = append(opts, llm.WithFallbackBackend(secondary, secondary.DefaultModel))
	}
	return llm.NewProvider(primary, opts...), nil
}

// setupHint names what configures each provider that may run: " (set A, or B)", "" for none.
func (c llmConfig) setupHint() string {
	var setups []string
	for _, id := range c.registry.IDs() {
		if s, ok := c.registry.Lookup(id); ok && c.registry.Disabled(id) == "" && s.Setup != "" {
			setups = append(setups, s.Setup)
		}
	}
	if len(setups) == 0 {
		return ""
	}
	return " (set " + strings.Join(setups, ", or ") + ")"
}

// logBackend states a backend's role, default model and flat price at start; with a budget, it
// warns when the backend's calls would count nothing against it.
func (c llmConfig) logBackend(logger *slog.Logger, role string, s llm.BackendSpec, b llm.Backend, budgetUSD float64) {
	pp := c.pricing[s.ID]
	logger.Info("llm: "+role+" provider", "provider", s.ID, "label", s.Label, "default_model", b.DefaultModel,
		"listed_models", len(pp.Models), "other_input_usd_per_mtok", pp.Other.Input, "other_output_usd_per_mtok", pp.Other.Output)
	if budgetUSD > 0 && len(pp.Models) == 0 && pp.Other == (llm.Price{}) && s.EnvPrefix != "" {
		logger.Warn("llm: LLM_DAILY_BUDGET_USD is set but this provider's calls are unpriced and do not count against it",
			"provider", s.ID, "set", s.EnvPrefix+"_PRICE_IN_USD_PER_MTOK and "+s.EnvPrefix+"_PRICE_OUT_USD_PER_MTOK, or LLM_PRICES")
	}
}

// noLLMMiddleware cancels a job whose work needed a model while none is configured: a visible
// «no LLM provider is configured» in source health instead of retries that cannot succeed. The
// job can be retried there once a provider is set up. Jobs that need no model run as usual.
type noLLMMiddleware struct{ river.MiddlewareDefaults }

func (*noLLMMiddleware) Work(ctx context.Context, job *rivertype.JobRow, doInner func(context.Context) error) error {
	err := doInner(ctx)
	if err != nil && errors.Is(err, llm.ErrNotConfigured) {
		var cancel *rivertype.JobCancelError
		if errors.As(err, &cancel) {
			return err
		}
		return river.JobCancel(jobs.Safe("no LLM provider is configured", err))
	}
	return err
}
