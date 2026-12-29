package anthropic

import (
	"fmt"
	"slices"
	"strings"

	"github.com/anthropics/anthropic-sdk-go/v2/option"

	"github.com/siriusfreak/lifeholder/sdk/llm"
)

// DefaultModel is what the Anthropic backend runs for a model id that is not Claude's (a module
// configured with another provider's model, when Anthropic is the stand-in).
const DefaultModel = "claude-sonnet-5-5"

// DefaultEffort is LLM_EFFORT's default.
const DefaultEffort = "low"

// Spec is the Anthropic provider for the LLM registry: ANTHROPIC_API_KEY sets it up and LLM_EFFORT
// (one of Efforts, default DefaultEffort) tunes it. Claude ids (claude-*) are its own; its list
// prices are llm.DefaultPrices(), ANTHROPIC_PRICE_{IN,OUT}_USD_PER_MTOK price the models not listed.
//
// It is the first provider by rank: with LLM_PRIMARY_PROVIDER unset and both keys set, Claude is
// the primary and the OpenAI-compatible provider its stand-in. Its unit's manifest declares every
// key it reads; the root hands it a getenv that answers those only.
func Spec() llm.BackendSpec {
	return llm.BackendSpec{
		ID:        ProviderName,
		Unit:      Unit,
		Rank:      10,
		Check:     func(getenv func(string) string) error { _, err := EffortFrom(getenv); return err },
		Label:     "Anthropic",
		EnvPrefix: "ANTHROPIC",
		Setup:     "ANTHROPIC_API_KEY",
		Configured: func(getenv func(string) string) bool {
			return strings.TrimSpace(getenv("ANTHROPIC_API_KEY")) != ""
		},
		Owns:   func(id string) bool { return strings.HasPrefix(id, "claude-") },
		Prices: llm.DefaultPrices(),
		New: func(env llm.BackendEnv) (llm.Backend, error) {
			effort, err := EffortFrom(env.Getenv)
			if err != nil {
				return llm.Backend{}, err
			}
			opts := []Option{WithEffort(effort)}
			if env.HTTPClient != nil {
				opts = append(opts, WithRequestOptions(option.WithHTTPClient(env.HTTPClient)))
			}
			return llm.Backend{Name: ProviderName, Build: Builder(strings.TrimSpace(env.Getenv("ANTHROPIC_API_KEY")), opts...),
				DefaultModel: DefaultModel}, nil
		},
	}
}

// EffortFrom reads LLM_EFFORT (default DefaultEffort).
func EffortFrom(getenv func(string) string) (string, error) {
	effort := strings.TrimSpace(getenv("LLM_EFFORT"))
	if effort == "" {
		effort = DefaultEffort
	}
	if !slices.Contains(Efforts, effort) {
		return "", fmt.Errorf("LLM_EFFORT: must be one of %s", strings.Join(Efforts, ", "))
	}
	return effort, nil
}
