package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/internal/platform/config"
	"github.com/siriusfreak/lifeholder/sdk/blob"
	"github.com/siriusfreak/lifeholder/sdk/crypto"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/llm"
)

func testSealer(t *testing.T) *crypto.Sealer {
	t.Helper()
	s, err := crypto.NewSealer(map[string][]byte{"k1": bytes.Repeat([]byte{7}, 32)}, "k1")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// BLOB_BACKEND=fs builds the filesystem store under BLOB_FS_DIR (sealed like S3) and checks it at
// start; the owner's s3 stays the default.
func TestNewBlobsFS(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "blobs")
	cfg := config.Config{BlobBackend: "fs", BlobFSDir: dir, BlobSeal: true}
	s, err := newBlobs(context.Background(), cfg, testSealer(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.(*blob.FS); !ok {
		t.Fatalf("store = %T, want *blob.FS", s)
	}
	obj, err := s.Put(context.Background(), strings.NewReader("Kontoauszug"), "application/pdf")
	if err != nil {
		t.Fatal(err)
	}
	rc, got, err := s.Get(context.Background(), obj.Key)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(rc)
	if string(b) != "Kontoauszug" || got.ContentType != "application/pdf" {
		t.Fatalf("got %q %+v", b, got)
	}
	name := obj.Key.String()
	raw, err := os.ReadFile(filepath.Join(dir, name[:2], name))
	if err != nil || bytes.Contains(raw, []byte("Kontoauszug")) {
		t.Fatalf("object at rest: %v (plaintext stored: %v)", err, bytes.Contains(raw, []byte("Kontoauszug")))
	}

	file := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := newBlobs(context.Background(), config.Config{BlobBackend: "fs", BlobFSDir: file}, nil, nil); err == nil {
		t.Error("a file accepted as BLOB_FS_DIR")
	}
	if !devBuild {
		if _, err := newBlobs(context.Background(), config.Config{BlobBackend: "memory"}, nil, nil); err == nil {
			t.Error("memory blobs accepted by a production build")
		}
	}
}

func envFunc(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func selected(c llmConfig) string {
	p, s := "-", "-"
	if c.selection.Primary != nil {
		p = c.selection.Primary.ID
	}
	if c.selection.Secondary != nil {
		s = c.selection.Secondary.ID
	}
	return p + "/" + s
}

// Any configured provider can be primary; Anthropic is the default when its key is set, the
// OpenAI-compatible one otherwise, and no provider at all is a valid configuration.
func TestLoadLLMConfigSelection(t *testing.T) {
	compat := map[string]string{"OPENAI_COMPAT_BASE_URL": "https://llm.example.com/v1", "OPENAI_COMPAT_MODEL": "example/model-1"}
	with := func(m map[string]string, kv ...string) map[string]string {
		out := map[string]string{}
		for k, v := range m {
			out[k] = v
		}
		for i := 0; i+1 < len(kv); i += 2 {
			out[kv[i]] = kv[i+1]
		}
		return out
	}
	for _, tc := range []struct {
		name string
		env  map[string]string
		want string
	}{
		{"nothing", nil, "-/-"},
		{"anthropic", map[string]string{"ANTHROPIC_API_KEY": "k"}, "anthropic/-"},
		{"both: anthropic first (today's deployment)", with(compat, "ANTHROPIC_API_KEY", "k"), "anthropic/openai_compat"},
		{"compat only", compat, "openai_compat/-"},
		{"compat without a key (local server)", with(compat, "OPENAI_COMPAT_API_KEY", ""), "openai_compat/-"},
		{"compat chosen", with(compat, "ANTHROPIC_API_KEY", "k", "LLM_PRIMARY_PROVIDER", "openai_compat"), "openai_compat/anthropic"},
		{"legacy id", with(compat, "ANTHROPIC_API_KEY", "k", "LLM_PRIMARY_PROVIDER", "tokenfactory"), "openai_compat/anthropic"},
		{"explicitly none", with(compat, "ANTHROPIC_API_KEY", "k", "LLM_PRIMARY_PROVIDER", "none"), "-/-"},
		{"half a compat setup", map[string]string{"OPENAI_COMPAT_BASE_URL": "https://llm.example.com/v1"}, "-/-"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := loadLLMConfig(envFunc(tc.env))
			if err != nil {
				t.Fatal(err)
			}
			if got := selected(c); got != tc.want {
				t.Fatalf("selection = %s, want %s", got, tc.want)
			}
			if c.agentModel != "claude-sonnet-5-5" {
				t.Fatalf("agent model = %q", c.agentModel)
			}
		})
	}
	for _, tc := range []struct {
		name string
		env  map[string]string
		want string
	}{
		{"unknown primary", map[string]string{"LLM_PRIMARY_PROVIDER": "gemini"}, `unknown provider "gemini"`},
		{"primary not configured", map[string]string{"LLM_PRIMARY_PROVIDER": "openai_compat", "ANTHROPIC_API_KEY": "k"}, "set OPENAI_COMPAT_BASE_URL"},
		{"bad effort", map[string]string{"LLM_EFFORT": "extreme"}, "LLM_EFFORT"},
		{"bad compat price", map[string]string{"OPENAI_COMPAT_PRICE_OUT_USD_PER_MTOK": "cheap"}, "OPENAI_COMPAT_PRICE_OUT_USD_PER_MTOK"},
		{"bad anthropic price", map[string]string{"ANTHROPIC_PRICE_IN_USD_PER_MTOK": "-1"}, "ANTHROPIC_PRICE_IN_USD_PER_MTOK"},
		{"bad price table", map[string]string{"LLM_PRICES": "anthropic:claude-x=1"}, "LLM_PRICES"},
		{"price of an unknown provider", map[string]string{"LLM_PRICES": "gemini:x=1/2"}, "unknown provider"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := loadLLMConfig(envFunc(tc.env)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want containing %q", err, tc.want)
			}
		})
	}
}

// Prices are per provider: Claude's list by default (overridable), OPENAI_COMPAT_PRICE_* for every
// OpenAI-compatible model, LLM_PRICES on top; a legacy provider label is priced as its provider.
func TestLLMPricing(t *testing.T) {
	c, err := loadLLMConfig(envFunc(map[string]string{
		"OPENAI_COMPAT_PRICE_IN_USD_PER_MTOK": "0.2", "OPENAI_COMPAT_PRICE_OUT_USD_PER_MTOK": " 0.6 ",
		"LLM_PRICES": "anthropic:claude-opus-5-5=5/25/0.5/6, openai_compat:big-model=1/3",
	}))
	if err != nil {
		t.Fatal(err)
	}
	acct := llm.NewAccountant(nil, nil, 0, nil, c.priceOptions()...)
	mtok := llm.Usage{InputTokens: 1_000_000, OutputTokens: 1_000_000}
	for _, tc := range []struct {
		provider, model string
		want            float64
	}{
		{"anthropic", "claude-sonnet-5-5", 12},      // Claude list price, unchanged
		{"anthropic", "claude-opus-5-5", 30},        // LLM_PRICES override
		{"anthropic", "claude-unknown-9", 0},        // not listed, no ANTHROPIC_PRICE_*
		{"openai_compat", "example/model-1", 0.8},   // OPENAI_COMPAT_PRICE_*
		{"openai_compat", "big-model", 4},           // LLM_PRICES
		{"openai_compat", "claude-sonnet-5-5", 0.8}, // a gateway's Claude id costs what the gateway charges
		{"tokenfactory", "example/model-1", 0.8},    // the old label
	} {
		before := acct.SpentToday(context.Background())
		acct.Record(context.Background(), tc.provider, tc.model, mtok)
		if got := acct.SpentToday(context.Background()) - before; fmt.Sprintf("%.4f", got) != fmt.Sprintf("%.4f", tc.want) {
			t.Errorf("%s/%s costs %.4f, want %.4f", tc.provider, tc.model, got, tc.want)
		}
	}
}

// compatServer is an OpenAI-compatible chat completions endpoint that answers with a JSON object
// and records the model and Authorization header of each request.
type compatServer struct {
	mu     sync.Mutex
	models []string
	auth   []string
	srv    *httptest.Server
}

func newCompatServer(t *testing.T, answer string) *compatServer {
	t.Helper()
	c := &compatServer{}
	c.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		c.mu.Lock()
		c.models, c.auth = append(c.models, req.Model), append(c.auth, r.Header.Get("Authorization"))
		c.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		body, _ := json.Marshal(map[string]any{"model": req.Model, "choices": []any{map[string]any{
			"message": map[string]any{"role": "assistant", "content": answer}, "finish_reason": "stop"}},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5}})
		_, _ = w.Write(body)
	}))
	t.Cleanup(c.srv.Close)
	return c
}

// With the OpenAI-compatible provider as the primary, the modules' Claude ids run as its model,
// the call is labelled openai_compat and priced by OPENAI_COMPAT_PRICE_*, and a server without a
// key gets no Authorization header.
func TestOpenAICompatPrimary(t *testing.T) {
	srv := newCompatServer(t, `{"total":3}`)
	env := map[string]string{"OPENAI_COMPAT_BASE_URL": srv.srv.URL + "/v1", "OPENAI_COMPAT_MODEL": "example/model-1",
		"OPENAI_COMPAT_PRICE_IN_USD_PER_MTOK": "1", "OPENAI_COMPAT_PRICE_OUT_USD_PER_MTOK": "2"}
	c, err := loadLLMConfig(envFunc(env))
	if err != nil {
		t.Fatal(err)
	}
	acct := llm.NewAccountant(nil, nil, 0, nil, c.priceOptions()...)
	p, err := newProvider(c, envFunc(env), acct, 0, discardLogger(), nil, http.DefaultClient, false)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Configured() || p.PrimaryName() != "openai_compat" || p.SecondaryName() != "" {
		t.Fatalf("provider = %v %q %q", p.Configured(), p.PrimaryName(), p.SecondaryName())
	}
	if got := p.ResolveModel("claude-haiku-5-5"); got != "example/model-1" {
		t.Fatalf("Claude id resolves to %q", got)
	}
	if got := p.ResolveModel("example/model-2"); got != "example/model-2" {
		t.Fatalf("own id resolves to %q", got)
	}
	ex := llm.NewExtractor(p, c.agentModel, discardLogger())
	out, err := ex.Extract(context.Background(), llm.ExtractRequest{Task: "test.v1", Instructions: "Read the total.",
		Text: "Summe 3 EUR", Model: "claude-haiku-5-5",
		Schema: json.RawMessage(`{"type":"object","properties":{"total":{"type":"number"}},"required":["total"],"additionalProperties":false}`)})
	if err != nil {
		t.Fatal(err)
	}
	if out.Provider != "openai_compat" || out.Model != "example/model-1" || string(out.JSON) != `{"total":3}` {
		t.Fatalf("extraction = %+v %s", out, out.JSON)
	}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	if len(srv.models) != 1 || srv.models[0] != "example/model-1" || srv.auth[0] != "" {
		t.Fatalf("server saw models %v, auth %q", srv.models, srv.auth)
	}
	if got := acct.SpentToday(context.Background()); fmt.Sprintf("%.6f", got) != "0.000020" {
		t.Fatalf("spent %.6f, want 0.000020 (10 in at $1 + 5 out at $2 per Mtok)", got)
	}
}

// The deployment of today: Claude primary with the OpenAI-compatible stand-in for policies that
// allow it, the stand-in on its own model.
func TestAnthropicPrimaryWithCompatSecondary(t *testing.T) {
	env := map[string]string{"ANTHROPIC_API_KEY": "k", "LLM_EFFORT": "low",
		"OPENAI_COMPAT_BASE_URL": "https://llm.example.com/v1", "OPENAI_COMPAT_MODEL": "example/model-1", "OPENAI_COMPAT_API_KEY": "x"}
	c, err := loadLLMConfig(envFunc(env))
	if err != nil {
		t.Fatal(err)
	}
	p, err := newProvider(c, envFunc(env), llm.NewAccountant(nil, nil, 0, nil), 0, discardLogger(), nil, http.DefaultClient, false)
	if err != nil {
		t.Fatal(err)
	}
	if p.PrimaryName() != "anthropic" || p.SecondaryName() != "openai_compat" || p.ResolveModel("claude-haiku-5-5") != "claude-haiku-5-5" {
		t.Fatalf("provider = %q %q %q", p.PrimaryName(), p.SecondaryName(), p.ResolveModel("claude-haiku-5-5"))
	}
	ex := llm.NewExtractor(p, c.agentModel, discardLogger())
	if d := (wireDeps{Provider: p, Extractor: ex}); d.OptionalExtractor() != ex {
		t.Fatal("optional extractor withheld although a provider is configured")
	}
	if !devBuild {
		if _, err := newProvider(c, envFunc(map[string]string{"LLM_FAKE": "true"}), llm.NewAccountant(nil, nil, 0, nil), 0,
			discardLogger(), nil, http.DefaultClient, false); err == nil {
			t.Error("LLM_FAKE accepted by a production build")
		}
	}
}

// Without any provider the app still builds its LLM parts; every call says no provider is
// configured, and the jobs that needed one are cancelled with that reason.
func TestNoLLMProvider(t *testing.T) {
	c, err := loadLLMConfig(envFunc(nil))
	if err != nil {
		t.Fatal(err)
	}
	p, err := newProvider(c, envFunc(nil), llm.NewAccountant(nil, nil, 0, nil), 0, discardLogger(), nil, http.DefaultClient, false)
	if err != nil {
		t.Fatal(err)
	}
	if p.Configured() || p.PrimaryName() != "" {
		t.Fatalf("provider configured: %q", p.PrimaryName())
	}
	ex := llm.NewExtractor(p, c.agentModel, discardLogger())
	// The modules with a no-LLM path of their own get no extractor; mail and documents keep one.
	if d := (wireDeps{Provider: p, Extractor: ex}); d.OptionalExtractor() != nil {
		t.Fatal("optional extractor handed out without an LLM provider")
	}
	_, err = ex.Extract(context.Background(), llm.ExtractRequest{Task: "test.v1", Text: "x",
		Schema: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)})
	if !errors.Is(err, llm.ErrNotConfigured) {
		t.Fatalf("extract without provider: %v", err)
	}

	mw := &noLLMMiddleware{}
	job := &rivertype.JobRow{Kind: "mail.classify", Queue: "llm_live"}
	got := mw.Work(context.Background(), job, func(context.Context) error { return jobs.Safe("mail: classification failed", err) })
	var cancel *rivertype.JobCancelError
	if !errors.As(got, &cancel) || !strings.HasPrefix(jobs.Redact(got).Error(), "no LLM provider is configured") {
		t.Fatalf("job error = %v (%s)", got, jobs.Redact(got))
	}
	other := errors.New("boom")
	if got := mw.Work(context.Background(), job, func(context.Context) error { return other }); got != other {
		t.Fatalf("other error = %v", got)
	}
	if got := mw.Work(context.Background(), job, func(context.Context) error { return nil }); got != nil {
		t.Fatalf("success = %v", got)
	}
}

// The app starts with none of the optional providers (no LLM, no web search, no embeddings), with
// all of them on an OpenAI-compatible primary, and as deployed today (Claude primary with the
// OpenAI-compatible stand-in); the chat says what it can do in each.
func TestAppOptionalProviders(t *testing.T) {
	compat := newCompatServer(t, `{}`)
	compatEnv := []string{"OPENAI_COMPAT_BASE_URL", compat.srv.URL + "/v1", "OPENAI_COMPAT_MODEL", "example/model-1"}
	for _, tc := range []struct {
		name           string
		env            []string
		available, web bool
		embed          bool
		model          string
	}{
		{"none", nil, false, false, false, "claude-sonnet-5-5"},
		{"openai_compat primary, web search, embeddings",
			append([]string{"TAVILY_API_KEY", "tvly-test", "EMBED_URL", "http://127.0.0.1:9"}, compatEnv...),
			true, true, true, "example/model-1"},
		{"anthropic primary, openai_compat secondary", append([]string{"ANTHROPIC_API_KEY", "k"}, compatEnv...),
			true, false, false, "claude-sonnet-5-5"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newE2EWith(t, nil, tc.env...)
			if got := e.app.webSearch != nil; got != tc.web {
				t.Errorf("web search client = %v, want %v", got, tc.web)
			}
			if got := e.app.embedder != nil; got != tc.embed {
				t.Errorf("embedder = %v, want %v", got, tc.embed)
			}
			if err := e.app.start(e.ctx); err != nil {
				t.Fatal(err)
			}
			alice := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-anna", "anna@example.test")}
			var info struct {
				Available bool   `json:"available"`
				Model     string `json:"model"`
				WebSearch bool   `json:"web_search"`
			}
			alice.json("GET", "/api/agent/info", nil, "", 200, &info)
			if info.Available != tc.available || info.WebSearch != tc.web || info.Model != tc.model {
				t.Fatalf("agent info = %+v, want available %v, web search %v, model %q", info, tc.available, tc.web, tc.model)
			}
			if !tc.available {
				// Without a model the chat refuses a message clearly instead of failing on a call.
				var sess struct {
					ID string `json:"id"`
				}
				alice.json("POST", "/api/agent/sessions", strings.NewReader(`{}`), "application/json", 201, &sess)
				resp, body := alice.do("POST", "/api/agent/sessions/"+sess.ID+"/messages", strings.NewReader(`{"content":"Hallo"}`), "application/json")
				if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(body), "llm_unavailable") {
					t.Fatalf("message without a model = %d %s", resp.StatusCode, body)
				}
			}
		})
	}
}
