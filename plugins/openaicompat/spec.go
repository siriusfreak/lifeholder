package openaicompat

import (
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/llm"
)

// requestTimeout bounds one request: long reasoning generations have been observed past 130 s.
const requestTimeout = 300 * time.Second

// Spec is the OpenAI-compatible provider for the LLM registry. OPENAI_COMPAT_BASE_URL (the API
// root with /v1) and OPENAI_COMPAT_MODEL set it up; OPENAI_COMPAT_API_KEY is sent as a bearer
// token when set (a local server may need none). It owns no model ids: a Claude id the modules
// default to runs as OPENAI_COMPAT_MODEL. OPENAI_COMPAT_PRICE_{IN,OUT}_USD_PER_MTOK price its calls.
//
// It ranks after Anthropic: with LLM_PRIMARY_PROVIDER unset it is the primary only when Anthropic
// is not configured, else Anthropic's stand-in.
func Spec() llm.BackendSpec {
	return llm.BackendSpec{
		ID:        ProviderName,
		Unit:      Unit,
		Rank:      20,
		Label:     "OpenAI-compatible",
		EnvPrefix: "OPENAI_COMPAT",
		Setup:     "OPENAI_COMPAT_BASE_URL and OPENAI_COMPAT_MODEL (and OPENAI_COMPAT_API_KEY if the server needs one)",
		Configured: func(getenv func(string) string) bool {
			return strings.TrimSpace(getenv("OPENAI_COMPAT_BASE_URL")) != "" && strings.TrimSpace(getenv("OPENAI_COMPAT_MODEL")) != ""
		},
		New: func(env llm.BackendEnv) (llm.Backend, error) {
			base := strings.TrimSpace(env.Getenv("OPENAI_COMPAT_BASE_URL"))
			if u, err := url.Parse(base); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				return llm.Backend{}, errors.New("OPENAI_COMPAT_BASE_URL: must be an http(s) URL")
			}
			opts := []Option{}
			if env.HTTPClient != nil {
				c := *env.HTTPClient
				c.Timeout = requestTimeout
				opts = append(opts, WithHTTPClient(&c))
			}
			return llm.Backend{Name: ProviderName,
				Build:        Builder(strings.TrimSpace(env.Getenv("OPENAI_COMPAT_API_KEY")), base, opts...),
				DefaultModel: strings.TrimSpace(env.Getenv("OPENAI_COMPAT_MODEL"))}, nil
		},
	}
}
