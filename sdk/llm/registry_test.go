package llm

import (
	"context"
	"errors"
	"strings"
	"testing"

	"google.golang.org/adk/model"
)

func TestCanonicalProvider(t *testing.T) {
	for in, want := range map[string]string{
		"tokenfactory": ProviderOpenAICompat, " TokenFactory ": ProviderOpenAICompat,
		"openai_compat": ProviderOpenAICompat, "anthropic": ProviderAnthropic, "": "", "fake": "fake",
	} {
		if got := CanonicalProvider(in); got != want {
			t.Errorf("CanonicalProvider(%q) = %q, want %q", in, got, want)
		}
	}
}

// failingBuilder answers every call with an error naming the backend and the model it ran.
func failingBuilder(name string) Builder {
	return func(id string) model.LLM {
		return &fakeLLM{name: id, outs: []outcome{{err: errors.New(name + "/" + id)}}}
	}
}

func testSpec(id, setupVar string, owns func(string) bool, def string) BackendSpec {
	return BackendSpec{ID: id, EnvPrefix: strings.ToUpper(id), Setup: setupVar,
		Configured: func(getenv func(string) string) bool { return getenv(setupVar) != "" },
		Owns:       owns,
		New: func(env BackendEnv) (Backend, error) {
			return Backend{Build: failingBuilder(id), DefaultModel: def}, nil
		}}
}

func testRegistry(t *testing.T) *Registry {
	t.Helper()
	r, err := NewRegistry(
		testSpec(ProviderAnthropic, "ANTHROPIC_API_KEY", func(id string) bool { return strings.HasPrefix(id, "claude-") }, "claude-sonnet-5-5"),
		testSpec(ProviderOpenAICompat, "OPENAI_COMPAT_MODEL", nil, "example/model-1"))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRegistryRegister(t *testing.T) {
	r := testRegistry(t)
	for _, bad := range []BackendSpec{
		testSpec(ProviderAnthropic, "X", nil, ""), // twice
		testSpec("tokenfactory", "X", nil, ""),    // a legacy id
		testSpec("none", "X", nil, ""),
		testSpec("Upper", "X", nil, ""),
		{ID: "incomplete"},
	} {
		if err := r.Register(bad); err == nil {
			t.Errorf("Register(%q) accepted", bad.ID)
		}
	}
	if got := strings.Join(r.IDs(), ","); got != "anthropic,openai_compat" {
		t.Fatalf("ids = %s", got)
	}
	if s, ok := r.Lookup("tokenfactory"); !ok || s.ID != ProviderOpenAICompat {
		t.Fatalf("legacy lookup = %v %v", s.ID, ok)
	}
}

func TestRegistrySelect(t *testing.T) {
	r := testRegistry(t)
	env := func(kv ...string) func(string) string {
		m := map[string]string{}
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return func(k string) string { return m[k] }
	}
	name := func(s *BackendSpec) string {
		if s == nil {
			return "-"
		}
		return s.ID
	}
	both := []string{"ANTHROPIC_API_KEY", "k", "OPENAI_COMPAT_MODEL", "m"}
	for _, tc := range []struct {
		name    string
		env     func(string) string
		primary string
		want    string
		err     string
	}{
		{"none configured", env(), "", "-/-", ""},
		{"first configured", env(both...), "", "anthropic/openai_compat", ""},
		{"only the second", env("OPENAI_COMPAT_MODEL", "m"), "", "openai_compat/-", ""},
		{"chosen", env(both...), "openai_compat", "openai_compat/anthropic", ""},
		{"legacy id chosen", env(both...), " TokenFactory", "openai_compat/anthropic", ""},
		{"off", env(both...), "none", "-/-", ""},
		{"unknown", env(both...), "gemini", "", `unknown provider "gemini" (known: anthropic, openai_compat, or none)`},
		{"not configured", env("ANTHROPIC_API_KEY", "k"), "openai_compat", "", "set OPENAI_COMPAT_MODEL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sel, err := r.Select(tc.env, tc.primary)
			if tc.err != "" {
				if err == nil || !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("err = %v, want %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := name(sel.Primary) + "/" + name(sel.Secondary); got != tc.want {
				t.Fatalf("selection = %s, want %s", got, tc.want)
			}
		})
	}
}

// Each backend runs the ids it serves and its default for the others: the modules' Claude ids run
// as the OpenAI-compatible model when that is the primary, and the Claude stand-in runs the
// caller's Claude id, not the OpenAI-compatible override meant for the other backend.
func TestProviderRolesAndModels(t *testing.T) {
	r := testRegistry(t)
	build := func(id string) Backend {
		s, _ := r.Lookup(id)
		b, err := r.Build(s, BackendEnv{})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	anthropic, compat := build(ProviderAnthropic), build(ProviderOpenAICompat)
	if anthropic.Name != ProviderAnthropic || !anthropic.Serves("claude-haiku-5-5") || anthropic.Serves("example/x") {
		t.Fatal("anthropic serves the wrong ids")
	}
	if !compat.Serves("example/x") || compat.Serves("claude-haiku-5-5") {
		t.Fatal("a gateway must serve every id but the ones another provider owns")
	}
	for _, tc := range []struct {
		name      string
		primary   Backend
		secondary Backend
		model     string
		pol       Policy
		want      string
	}{
		{"compat primary, Claude id", compat, anthropic, "claude-haiku-5-5", Policy{}, "openai_compat/example/model-1"},
		{"compat primary, own id", compat, anthropic, "example/model-2", Policy{}, "openai_compat/example/model-2"},
		{"compat primary, Claude stand-in", compat, anthropic, "claude-haiku-5-5", Policy{AllowFallback: true, FallbackModel: "example/model-9"},
			"openai_compat/example/model-1\nanthropic/claude-haiku-5-5"},
		{"compat primary, stand-in for a foreign id", compat, anthropic, "example/model-2", Policy{AllowFallback: true},
			"openai_compat/example/model-2\nanthropic/claude-sonnet-5-5"},
		{"compat primary, the stand-in preferred", compat, anthropic, "claude-haiku-5-5", Policy{AllowFallback: true, PreferFallback: true},
			"anthropic/claude-haiku-5-5\nopenai_compat/example/model-1"},
		{"anthropic primary, compat stand-in (today)", anthropic, compat, "claude-haiku-5-5", Policy{AllowFallback: true, PreferFallback: true, FallbackModel: "example/model-9"},
			"openai_compat/example/model-9\nanthropic/claude-haiku-5-5"},
		{"anthropic primary, compat default", anthropic, compat, "claude-haiku-5-5", Policy{AllowFallback: true},
			"anthropic/claude-haiku-5-5\nopenai_compat/example/model-1"},
		{"anthropic primary, a foreign id", anthropic, compat, "example/model-2", Policy{}, "anthropic/claude-sonnet-5-5"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := NewProvider(tc.primary, WithFallbackBackend(tc.secondary, tc.secondary.DefaultModel))
			_, err := collectAll(t, p.Model(tc.model, tc.pol), context.Background())
			if err == nil || err.Error() != tc.want {
				t.Fatalf("asked %q, want %q", err, tc.want)
			}
		})
	}
	p := NewProvider(compat, WithFallbackBackend(anthropic, ""))
	if p.PrimaryName() != ProviderOpenAICompat || p.SecondaryName() != ProviderAnthropic || p.ResolveModel("claude-x") != "example/model-1" {
		t.Fatalf("names %q %q, resolve %q", p.PrimaryName(), p.SecondaryName(), p.ResolveModel("claude-x"))
	}
}

func TestProviderWithoutBackend(t *testing.T) {
	rec := &recorder{}
	p := NewProvider(Backend{}, WithRecorder(rec))
	if p.Configured() || p.PrimaryName() != "" || p.ResolveModel("claude-x") != "claude-x" {
		t.Fatal("a provider without a backend claims one")
	}
	if _, err := collectAll(t, p.Model("claude-sonnet-5-5", Policy{AllowFallback: true}), context.Background()); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("err = %v", err)
	}
	var nilProvider *Provider
	if nilProvider.Configured() || nilProvider.SecondaryName() != "" {
		t.Fatal("nil provider configured")
	}
	if len(rec.calls) != 0 {
		t.Fatalf("recorded %v", rec.calls)
	}
}

func TestLoadPricing(t *testing.T) {
	r, err := NewRegistry(
		BackendSpec{ID: ProviderAnthropic, EnvPrefix: "ANTHROPIC", Prices: Pricing{"claude-a": {Input: 1, Output: 2}},
			Configured: func(func(string) string) bool { return true }, New: func(BackendEnv) (Backend, error) { return Backend{}, nil }},
		BackendSpec{ID: ProviderOpenAICompat, EnvPrefix: "OPENAI_COMPAT",
			Configured: func(func(string) string) bool { return true }, New: func(BackendEnv) (Backend, error) { return Backend{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"OPENAI_COMPAT_PRICE_IN_USD_PER_MTOK": "0.2", "OPENAI_COMPAT_PRICE_OUT_USD_PER_MTOK": "0.6",
		"LLM_PRICES": " anthropic:claude-b=3/15/0.3/3.75 , tokenfactory:big=1/2/0.5 ,anthropic:*=9/9"}
	pp, err := r.LoadPricing(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	a, c := pp[ProviderAnthropic], pp[ProviderOpenAICompat]
	if a.Lookup("claude-a") != (Price{Input: 1, Output: 2}) || a.Lookup("claude-b") != (Price{Input: 3, Output: 15, CacheRead: 0.3, CacheWrite: 3.75}) ||
		a.Lookup("claude-z") != (Price{Input: 9, Output: 9, CacheRead: 9, CacheWrite: 9}) {
		t.Fatalf("anthropic = %+v", a)
	}
	if c.Lookup("big") != (Price{Input: 1, Output: 2, CacheRead: 0.5, CacheWrite: 1}) || c.Lookup("other") != (Price{Input: 0.2, Output: 0.6, CacheRead: 0.2, CacheWrite: 0.2}) {
		t.Fatalf("openai_compat = %+v", c)
	}
	// The spec's own list is not changed by an override.
	if _, ok := r.specs[0].Prices["claude-b"]; ok {
		t.Fatal("LLM_PRICES wrote into the spec's list")
	}
	for _, bad := range []string{"claude-a=1/2", "anthropic:=1/2", "anthropic:x=1", "anthropic:x=1/2/3/4/5", "anthropic:x=a/b", "anthropic:x=-1/2", "nobody:x=1/2"} {
		env["LLM_PRICES"] = bad
		if _, err := r.LoadPricing(func(k string) string { return env[k] }); err == nil || !strings.Contains(err.Error(), "LLM_PRICES") {
			t.Errorf("LLM_PRICES=%q: %v", bad, err)
		}
	}
	env["LLM_PRICES"], env["OPENAI_COMPAT_PRICE_IN_USD_PER_MTOK"] = "", "NaN"
	if _, err := r.LoadPricing(func(k string) string { return env[k] }); err == nil || !strings.Contains(err.Error(), "OPENAI_COMPAT_PRICE_IN_USD_PER_MTOK") {
		t.Errorf("NaN price: %v", err)
	}
}
