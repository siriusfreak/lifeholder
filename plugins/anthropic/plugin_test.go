package anthropic

import (
	"strings"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
	"github.com/siriusfreak/lifeholder/sdk/plugintest"
)

func TestManifestIsTheUnitFile(t *testing.T) { plugintest.CheckUnitFile(t, ".", Def()) }

func TestNotConfigured(t *testing.T) {
	if b := plugintest.Build(t, Def(), plugintest.Options{}); b.Absent == nil || b.Module != nil {
		t.Fatalf("built without ANTHROPIC_API_KEY: %+v", b)
	}
}

func TestBuilt(t *testing.T) {
	b := plugintest.Build(t, Def(), plugintest.Options{Env: map[string]string{"ANTHROPIC_API_KEY": "k"}})
	if b.Module == nil || b.Module.Name() != Unit {
		t.Fatalf("not built: %+v", b)
	}
	if p := plugintest.ToolsProblems(b); len(p) != 0 {
		t.Fatal(p)
	}
	if _, err := plugintest.BuildErr(Def(), plugintest.Options{Env: map[string]string{"ANTHROPIC_API_KEY": "k", "LLM_EFFORT": "extreme"}}); err == nil ||
		!strings.Contains(err.Error(), "LLM_EFFORT") {
		t.Fatalf("a bad effort: %v", err)
	}
}

// The spec reads only keys the manifest declares (the root hands it the unit's configuration,
// which panics on any other), keeps today's meaning of each, and belongs to this unit.
func TestSpecReadsTheDeclaredKeys(t *testing.T) {
	s := Spec()
	if s.Unit != Manifest.ID || s.ID != llm.ProviderAnthropic {
		t.Fatalf("spec %s of unit %s", s.ID, s.Unit)
	}
	env := func(kv map[string]string) func(string) string {
		return plugin.NewConfig(Manifest, func(k string) string { return kv[k] }).Get
	}
	if s.Configured(env(nil)) || !s.Configured(env(map[string]string{"ANTHROPIC_API_KEY": " k "})) {
		t.Fatal("configured by ANTHROPIC_API_KEY")
	}
	if err := s.Check(env(map[string]string{"LLM_EFFORT": "extreme"})); err == nil {
		t.Fatal("a bad LLM_EFFORT passed")
	}
	if err := s.Check(env(nil)); err != nil {
		t.Fatalf("the default effort: %v", err)
	}
	b, err := s.New(llm.BackendEnv{Getenv: env(map[string]string{"ANTHROPIC_API_KEY": "k", "LLM_EFFORT": "high"})})
	if err != nil || b.DefaultModel != DefaultModel || b.Build == nil {
		t.Fatalf("backend %+v, %v", b, err)
	}
	for _, k := range []string{"ANTHROPIC_PRICE_IN_USD_PER_MTOK", "ANTHROPIC_PRICE_OUT_USD_PER_MTOK"} {
		if _, ok := Manifest.ConfigKeyOf(k); !ok || !strings.HasPrefix(k, s.EnvPrefix+"_") {
			t.Errorf("price key %s not declared", k)
		}
	}
}

// LLM_EFFORT's manifest default is the one EffortFrom applies.
func TestManifestEffortDefault(t *testing.T) {
	if k, ok := Manifest.ConfigKeyOf("LLM_EFFORT"); !ok || k.Default != DefaultEffort {
		t.Fatalf("LLM_EFFORT: manifest default %q, code %q", k.Default, DefaultEffort)
	}
}
