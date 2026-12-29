package openaicompat

import (
	"strings"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
	"github.com/siriusfreak/lifeholder/sdk/plugintest"
)

func TestManifestIsTheUnitFile(t *testing.T) { plugintest.CheckUnitFile(t, ".", Def()) }

func TestNotConfigured(t *testing.T) {
	for _, env := range []map[string]string{nil, {"OPENAI_COMPAT_BASE_URL": "https://llm.example.com/v1"}, {"OPENAI_COMPAT_MODEL": "m"}} {
		if b := plugintest.Build(t, Def(), plugintest.Options{Env: env}); b.Absent == nil || b.Module != nil {
			t.Fatalf("built with %v: %+v", env, b)
		}
	}
}

func TestBuilt(t *testing.T) {
	env := map[string]string{"OPENAI_COMPAT_BASE_URL": "https://llm.example.com/v1", "OPENAI_COMPAT_MODEL": "example/model-1"}
	b := plugintest.Build(t, Def(), plugintest.Options{Env: env})
	if b.Module == nil || b.Module.Name() != Unit {
		t.Fatalf("not built: %+v", b)
	}
	if p := plugintest.ToolsProblems(b); len(p) != 0 {
		t.Fatal(p)
	}
	env["OPENAI_COMPAT_BASE_URL"] = "llm.example.com"
	if _, err := plugintest.BuildErr(Def(), plugintest.Options{Env: env}); err == nil || !strings.Contains(err.Error(), "OPENAI_COMPAT_BASE_URL") {
		t.Fatalf("a URL without a scheme: %v", err)
	}
}

// The spec reads only keys the manifest declares and belongs to this unit; a local server needs
// no key.
func TestSpecReadsTheDeclaredKeys(t *testing.T) {
	s := Spec()
	if s.Unit != Manifest.ID || s.ID != llm.ProviderOpenAICompat || s.Rank <= 10 {
		t.Fatalf("spec %s of unit %s, rank %d (after Anthropic's)", s.ID, s.Unit, s.Rank)
	}
	env := func(kv map[string]string) func(string) string {
		return plugin.NewConfig(Manifest, func(k string) string { return kv[k] }).Get
	}
	set := map[string]string{"OPENAI_COMPAT_BASE_URL": "http://127.0.0.1:8000/v1", "OPENAI_COMPAT_MODEL": "local/model"}
	if s.Configured(env(nil)) || !s.Configured(env(set)) {
		t.Fatal("configured by OPENAI_COMPAT_BASE_URL and OPENAI_COMPAT_MODEL")
	}
	b, err := s.New(llm.BackendEnv{Getenv: env(set)})
	if err != nil || b.DefaultModel != "local/model" {
		t.Fatalf("backend %+v, %v", b, err)
	}
	for _, k := range []string{"OPENAI_COMPAT_API_KEY", s.EnvPrefix + "_PRICE_IN_USD_PER_MTOK", s.EnvPrefix + "_PRICE_OUT_USD_PER_MTOK"} {
		if _, ok := Manifest.ConfigKeyOf(k); !ok {
			t.Errorf("%s not declared", k)
		}
	}
}
