package llm

import (
	"context"
	"errors"
	"iter"
	"sync"
	"testing"
	"time"

	"google.golang.org/adk/model"
	"google.golang.org/genai"
)

type recorder struct {
	mu    sync.Mutex
	calls []string
	total Usage
}

func (r *recorder) Record(_ context.Context, provider, modelID string, u Usage) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, provider+"/"+modelID)
	r.total = r.total.Add(u)
}

type budgetFunc func(context.Context) error

func (f budgetFunc) Allow(ctx context.Context) error { return f(ctx) }

func usageText(s string, u Usage) *model.LLMResponse {
	r := text(s)
	r.UsageMetadata = &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: int32(u.InputTokens), CandidatesTokenCount: int32(u.OutputTokens)}
	return r
}

func TestProviderPolicy(t *testing.T) {
	built := map[string]*fakeLLM{}
	backend := func(name string, outs ...outcome) Backend {
		return Backend{Name: name, Build: func(id string) model.LLM {
			f := &fakeLLM{name: id, outs: outs}
			built[name+"/"+id] = f
			return f
		}}
	}
	rec := &recorder{}
	p := NewProvider(
		backend("anthropic", outcome{err: errors.New("overloaded")}, outcome{err: errors.New("overloaded")}),
		WithFallbackBackend(backend("openai_compat", outcome{resp: usageText("fb", Usage{InputTokens: 3, OutputTokens: 1})}), "glm"),
		WithRecorder(rec),
	)

	// Private extraction: the primary's failure is final, the secondary is never asked.
	if _, err := collectAll(t, p.Model("claude-sonnet-5-5", Policy{}), context.Background()); err == nil {
		t.Fatal("no fallback allowed: the error must surface")
	}
	if f := built["openai_compat/glm"]; f != nil && f.calls() != 0 {
		t.Fatal("fallback called although the policy forbids it")
	}

	// Allowed: the fallback answers, and its usage is recorded under its provider.
	resps, err := collectAll(t, p.Model("claude-sonnet-5-5", Policy{AllowFallback: true}), context.Background())
	if err != nil {
		t.Fatal(err)
	}
	last := resps[len(resps)-1]
	if last.Content.Parts[0].Text != "fb" || ProviderOf(last) != "openai_compat" {
		t.Fatalf("response %+v provider %q", last, ProviderOf(last))
	}
	if len(rec.calls) != 1 || rec.calls[0] != "openai_compat/glm" || rec.total != (Usage{InputTokens: 3, OutputTokens: 1}) {
		t.Fatalf("recorded %+v", rec)
	}

	// Models are built once per backend and id.
	if p.route("claude-sonnet-5-5", Policy{}) != p.route("claude-sonnet-5-5", Policy{}) {
		t.Error("the primary model must be cached")
	}
}

func TestProviderWithoutFallbackBackend(t *testing.T) {
	p := NewProvider(Backend{Name: "anthropic", Build: func(id string) model.LLM { return &fakeLLM{name: id} }})
	if _, ok := p.route("m", Policy{AllowFallback: true}).(*Fallback); ok {
		t.Fatal("no fallback backend configured, no Fallback wrapper")
	}
}

func TestMeteredBudget(t *testing.T) {
	inner := &fakeLLM{name: "m", outs: []outcome{{resp: text("x")}}}
	stop := budgetFunc(func(context.Context) error { return ErrBudgetExceeded })
	if _, err := collectAll(t, Metered(inner, "anthropic", stop, nil), context.Background()); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("error %v", err)
	}
	if inner.calls() != 0 {
		t.Fatal("an exhausted budget must stop the call before it is made")
	}

	rec := &recorder{}
	inner = &fakeLLM{name: "m", outs: []outcome{{resp: usageText("x", Usage{InputTokens: 5, OutputTokens: 2})}}}
	resps, err := collectAll(t, Metered(inner, "anthropic", budgetFunc(func(context.Context) error { return nil }), rec), context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if ProviderOf(resps[0]) != "anthropic" || len(rec.calls) != 1 || rec.calls[0] != "anthropic/m" {
		t.Fatalf("provider %q recorded %+v", ProviderOf(resps[0]), rec.calls)
	}
}

// TestProviderRouting is the routing table: the secondary goes first only when the policy prefers
// it AND allows it AND a secondary backend is configured; anything missing means the primary alone
// (or the primary first, when only allowed).
func TestProviderRouting(t *testing.T) {
	failing := func(name string) Backend {
		return Backend{Name: name, Build: func(id string) model.LLM {
			return &fakeLLM{name: id, outs: []outcome{{err: errors.New(name + "/" + id)}}}
		}}
	}
	for _, tc := range []struct {
		name       string
		pol        Policy
		configured bool
		route      Route
		wantOrder  string // errors of the models asked, in order
	}{
		{"private", Policy{}, true, RoutePrimaryOnly, "anthropic/claude-haiku-5-5"},
		{"prefer without allow", Policy{PreferFallback: true}, true, RoutePrimaryOnly, "anthropic/claude-haiku-5-5"},
		{"allowed", Policy{AllowFallback: true}, true, RoutePrimaryThenFallback, "anthropic/claude-haiku-5-5\nopenai_compat/glm"},
		{"preferred", Policy{AllowFallback: true, PreferFallback: true}, true, RouteFallbackThenPrimary,
			"openai_compat/glm\nanthropic/claude-haiku-5-5"},
		{"preferred, model override", Policy{AllowFallback: true, PreferFallback: true, FallbackModel: "deepseek"}, true,
			RouteFallbackThenPrimary, "openai_compat/deepseek\nanthropic/claude-haiku-5-5"},
		{"allowed, model override", Policy{AllowFallback: true, FallbackModel: "deepseek"}, true,
			RoutePrimaryThenFallback, "anthropic/claude-haiku-5-5\nopenai_compat/deepseek"},
		{"preferred, not configured", Policy{AllowFallback: true, PreferFallback: true}, false, RoutePrimaryOnly,
			"anthropic/claude-haiku-5-5"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := RouteFor(tc.pol, tc.configured); got != tc.route {
				t.Fatalf("RouteFor = %v, want %v", got, tc.route)
			}
			var opts []ProviderOption
			if tc.configured {
				opts = append(opts, WithFallbackBackend(failing("openai_compat"), "glm"))
			}
			p := NewProvider(failing("anthropic"), opts...)
			_, err := collectAll(t, p.Model("claude-haiku-5-5", tc.pol), context.Background())
			if err == nil || err.Error() != tc.wantOrder {
				t.Fatalf("asked %q, want %q", err, tc.wantOrder)
			}
		})
	}
}

// A preferred secondary model that hangs is cut off so the primary still answers within the job.
func TestProviderPreferredTimeout(t *testing.T) {
	hang := Backend{Name: "openai_compat", Build: func(id string) model.LLM { return hangLLM(id) }}
	claude := Backend{Name: "anthropic", Build: func(id string) model.LLM {
		return &fakeLLM{name: id, outs: []outcome{{resp: text("claude")}}}
	}}
	p := NewProvider(claude, WithFallbackBackend(hang, "glm"), WithPreferredTimeout(20*time.Millisecond))
	resps, err := collectAll(t, p.Model("claude-haiku-5-5", Policy{AllowFallback: true, PreferFallback: true}), context.Background())
	if err != nil || resps[len(resps)-1].Content.Parts[0].Text != "claude" {
		t.Fatalf("resps %v err %v", resps, err)
	}
}

type hangLLM string

func (h hangLLM) Name() string { return string(h) }

func (h hangLLM) GenerateContent(ctx context.Context, _ *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		<-ctx.Done()
		yield(nil, ctx.Err())
	}
}
