package server

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/plugins/anthropic"
	"github.com/siriusfreak/lifeholder/plugins/openaicompat"
	"github.com/siriusfreak/lifeholder/plugins/tavily"
	"github.com/siriusfreak/lifeholder/plugins/tei"
	"github.com/siriusfreak/lifeholder/sdk/embed"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/plugin"
)

// The official build links the four provider plugins of X3, each with its provider registered
// under its own unit.
func TestProviderPluginsAreLinked(t *testing.T) {
	ids := []string{}
	for _, d := range plugin.Registered() {
		ids = append(ids, d.Manifest.ID)
	}
	for _, id := range []string{anthropic.Unit, openaicompat.Unit, tavily.Unit, tei.Unit} {
		if !slices.Contains(ids, id) {
			t.Errorf("plugin %s is not registered (registered: %v)", id, ids)
		}
	}
	var llmUnits []string
	for _, s := range llm.RegisteredBackends() {
		llmUnits = append(llmUnits, s.ID+"@"+s.Unit)
	}
	if !slices.Equal(llmUnits, []string{"anthropic@anthropic", "openai_compat@openaicompat"}) {
		t.Errorf("LLM providers in rank order: %v", llmUnits)
	}
	if ps := embed.RegisteredProviders(); len(ps) != 1 || ps[0].Unit != tei.Unit {
		t.Errorf("embedding providers: %+v", ps)
	}
}

// A provider runs only while its unit runs: LIFEHOLDER_DISABLE=anthropic leaves the
// OpenAI-compatible provider as the primary, naming the disabled one is an error, and its settings
// are still checked.
func TestLLMProviderFollowsItsUnit(t *testing.T) {
	env := envFunc(map[string]string{"ANTHROPIC_API_KEY": "k", "OPENAI_COMPAT_BASE_URL": "https://llm.example.com/v1",
		"OPENAI_COMPAT_MODEL": "example/model-1"})
	off := newProviderUnits(plugin.Registered(), func(u string) bool { return u != anthropic.Unit })
	c, err := loadLLMConfigFor(env, off)
	if err != nil {
		t.Fatal(err)
	}
	if got := selected(c); got != "openai_compat/-" {
		t.Fatalf("selection with anthropic disabled = %s", got)
	}
	if !strings.Contains(c.setupHint(), "OPENAI_COMPAT_BASE_URL") || strings.Contains(c.setupHint(), "ANTHROPIC_API_KEY") {
		t.Fatalf("setup hint %q", c.setupHint())
	}
	withPrimary := func(k string) string {
		if k == "LLM_PRIMARY_PROVIDER" {
			return "anthropic"
		}
		return env(k)
	}
	if _, err := loadLLMConfigFor(withPrimary, off); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("the disabled primary: %v", err)
	}
	bad := envFunc(map[string]string{"LLM_EFFORT": "extreme"})
	if _, err := loadLLMConfigFor(bad, off); err == nil || !strings.Contains(err.Error(), "LLM_EFFORT") {
		t.Fatalf("LLM_EFFORT of a disabled provider: %v", err)
	}
	// A process that composes none of them (a test's plugins) runs without an LLM.
	none := newProviderUnits(nil, nil)
	if c, err := loadLLMConfigFor(env, none); err != nil || selected(c) != "-/-" {
		t.Fatalf("no provider units: %s, %v", selected(c), err)
	}
}

// roundTrip answers every request with 200 and counts them.
type roundTrip struct{ calls int }

func (r *roundTrip) RoundTrip(req *http.Request) (*http.Response, error) {
	r.calls++
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{}`)), Request: req}, nil
}

// The clients of a unit that declares egress (anthropic, tavily) dial only its hosts; the
// OpenAI-compatible and TEI servers are whatever their URL names and keep the platform's client.
func TestProviderClientsFollowTheEgress(t *testing.T) {
	units := newProviderUnits(plugin.Registered(), nil)
	rt := &roundTrip{}
	base := &http.Client{Transport: rt}
	for _, tc := range []struct {
		unit, url string
		ok        bool
	}{
		{anthropic.Unit, "https://api.anthropic.com/v1/messages", true},
		{anthropic.Unit, "https://proxy.example.net/v1/messages", false},
		{tavily.Unit, "https://api.tavily.com/search", true},
		{tavily.Unit, "https://203.0.113.9/search", false},
		{openaicompat.Unit, "http://10.0.0.5:8000/v1/chat/completions", true},
		{tei.Unit, "http://embeddings:8080/embed", true},
	} {
		before := rt.calls
		_, err := units.client(tc.unit, base).Get(tc.url)
		var eg *plugin.ErrEgress
		if got := err == nil && rt.calls == before+1; got != tc.ok || (!tc.ok && !errors.As(err, &eg)) {
			t.Errorf("%s -> %s: err %v, dialled %v, want allowed %v", tc.unit, tc.url, err, rt.calls > before, tc.ok)
		}
	}
}

// The embedder and the web search follow their units too.
func TestEmbedderAndWebSearchFollowTheirUnits(t *testing.T) {
	env := envFunc(map[string]string{"EMBED_URL": "http://127.0.0.1:9", "TAVILY_API_KEY": "tvly-test"})
	client := func(time.Duration) *http.Client { return &http.Client{} }
	logger := slog.New(slog.DiscardHandler)
	for _, tc := range []struct {
		name       string
		on         func(string) bool
		embed, web bool
	}{
		{"both on", nil, true, true},
		{"tei disabled", func(u string) bool { return u != tei.Unit }, false, true},
		{"tavily disabled", func(u string) bool { return u != tavily.Unit }, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			units := newProviderUnits(plugin.Registered(), tc.on)
			mk, err := embedderFactory(env, units, client, logger)
			if err != nil || (mk != nil) != tc.embed {
				t.Fatalf("embedder factory %v, %v", mk != nil, err)
			}
			if mk != nil {
				e, err := mk(embed.Options{})
				if err != nil || e.Model() != embed.DefaultModel || e.Dim() != embed.SchemaDim {
					t.Fatalf("embedder %v %v", e, err)
				}
			}
			ws, err := newWebSearch(env, units, &http.Client{}, logger)
			if err != nil || (ws != nil) != tc.web {
				t.Fatalf("web search %v, %v", ws != nil, err)
			}
		})
	}
	if _, err := embedderFactory(envFunc(map[string]string{"EMBED_DIM": "768"}), newProviderUnits(plugin.Registered(), nil), client, logger); err == nil {
		t.Fatal("EMBED_DIM 768 accepted")
	}
}

// As deployed (both LLM keys, EMBED_URL, TAVILY_API_KEY) the four plugins are enabled units of
// the startup report; LIFEHOLDER_DISABLE names one like any optional unit and takes its provider
// away.
func TestProviderPluginsInTheReport(t *testing.T) {
	compat := newCompatServer(t, `{}`)
	env := []string{"ANTHROPIC_API_KEY", "k", "OPENAI_COMPAT_BASE_URL", compat.srv.URL + "/v1", "OPENAI_COMPAT_MODEL", "example/model-1",
		"TAVILY_API_KEY", "tvly-test", "EMBED_URL", "http://127.0.0.1:9"}
	e := newE2EWith(t, nil, env...)
	rep := e.app.units.Load()
	for _, id := range []string{anthropic.Unit, openaicompat.Unit, tavily.Unit, tei.Unit} {
		if u := reportUnit(t, *rep, id); u.Status != unitEnabled || u.Kind != "plugin" {
			t.Errorf("report: %+v", u)
		}
	}
	if u := reportUnit(t, *rep, anthropic.Unit); !slices.Equal(u.Egress, []string{"api.anthropic.com"}) {
		t.Errorf("anthropic's egress %v", u.Egress)
	}
	if e.app.webSearch == nil || e.app.embedder == nil {
		t.Fatal("web search or embedder missing")
	}

	e = newE2EWith(t, nil, append(env, disableEnv, "tavily,tei")...)
	rep = e.app.units.Load()
	if u := reportUnit(t, *rep, tavily.Unit); u.Status != unitDisabled {
		t.Errorf("report: %+v", u)
	}
	if e.app.webSearch != nil || e.app.embedder != nil {
		t.Fatal("a disabled unit's provider runs")
	}

	e = newE2EWith(t, nil)
	rep = e.app.units.Load()
	if u := reportUnit(t, *rep, anthropic.Unit); u.Status != unitNotConfigured {
		t.Errorf("report without a key: %+v", u)
	}
}
