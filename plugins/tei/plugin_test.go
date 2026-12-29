package tei

import (
	"context"
	"net/http"
	"strconv"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/embed"
	"github.com/siriusfreak/lifeholder/sdk/plugintest"
)

func TestManifestIsTheUnitFile(t *testing.T) { plugintest.CheckUnitFile(t, ".", Def()) }

func TestNotConfigured(t *testing.T) {
	if b := plugintest.Build(t, Def(), plugintest.Options{}); b.Absent == nil || b.Module != nil {
		t.Fatalf("built without EMBED_URL: %+v", b)
	}
}

func TestBuilt(t *testing.T) {
	b := plugintest.Build(t, Def(), plugintest.Options{Env: map[string]string{"EMBED_URL": "http://embeddings:8080"}})
	if b.Module == nil || b.Module.Name() != Unit {
		t.Fatalf("not built: %+v", b)
	}
	if p := plugintest.ToolsProblems(b); len(p) != 0 {
		t.Fatal(p)
	}
	if _, err := plugintest.BuildErr(Def(), plugintest.Options{Env: map[string]string{"EMBED_URL": "embeddings:8080"}}); err == nil {
		t.Fatal("a URL without a scheme was built")
	}
}

// The provider is configured by the platform's EMBED_URL and builds a client with the given
// options: the index's (retries, small batches) and the queries' (one attempt).
func TestProvider(t *testing.T) {
	p := Provider()
	if p.Unit != Manifest.ID || p.Configured(embed.Config{}) || !p.Configured(embed.Config{URL: "http://e:8080"}) {
		t.Fatalf("provider %+v", p)
	}
	f := newFakeTEI(t, 4, 503)
	cfg := embed.Config{URL: f.srv.URL, Model: "BAAI/bge-m3", Dim: 4}
	e, err := p.New(cfg, embed.Options{HTTPClient: http.DefaultClient, Attempts: 2, BatchSize: 1})
	if err != nil {
		t.Fatal(err)
	}
	vs, err := e.EmbedDocuments(context.Background(), []string{"a", "bb"})
	if err != nil || len(vs) != 2 || e.Model() != "BAAI/bge-m3" || e.Dim() != 4 {
		t.Fatalf("%d vectors, %v", len(vs), err)
	}
	if len(f.batches) != 3 || len(f.batches[2]) != 1 {
		t.Fatalf("batches %v, want the 503 retried and one input each", f.batches)
	}
	one, err := p.New(cfg, embed.Options{Attempts: 1})
	if err != nil {
		t.Fatal(err)
	}
	f.fail = []int{503}
	if _, err := one.EmbedQuery(context.Background(), "q"); err == nil {
		t.Fatal("one attempt retried a 503")
	}
}

// The manifest's documented defaults are the ones the platform applies (embed.LoadConfig), so the
// startup report and the generated docs never disagree with what runs.
func TestManifestDefaultsAreThePlatforms(t *testing.T) {
	for key, want := range map[string]string{"EMBED_MODEL": embed.DefaultModel, "EMBED_DIM": strconv.Itoa(embed.SchemaDim)} {
		if k, ok := Manifest.ConfigKeyOf(key); !ok || k.Default != want {
			t.Errorf("%s: manifest default %q, platform %q", key, k.Default, want)
		}
	}
}
