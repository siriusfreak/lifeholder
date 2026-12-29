package llm

import (
	"context"
	"errors"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"google.golang.org/adk/model"
	"google.golang.org/genai"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestPricingLookupAndCost(t *testing.T) {
	for _, tc := range []struct {
		model string
		u     Usage
		want  float64
		known bool
	}{
		{"claude-sonnet-5-5", Usage{InputTokens: 1_000_000, OutputTokens: 100_000}, 2 + 1, true},
		{"claude-opus-5-5", Usage{CacheReadTokens: 1_000_000, CacheWriteTokens: 1_000_000}, 0.20 + 5, true},
		{"claude-haiku-5-5-20261101", Usage{InputTokens: 2_000_000}, 0.20, true}, // prefix match
		{"zai-org/GLM-5.3", Usage{InputTokens: 1_000_000}, 0, false},
	} {
		t.Run(tc.model, func(t *testing.T) {
			p, ok := DefaultPricing.Lookup(tc.model)
			if ok != tc.known {
				t.Fatalf("known %v", ok)
			}
			if got := p.Cost(tc.u); math.Abs(got-tc.want) > 1e-9 {
				t.Fatalf("cost %v, want %v", got, tc.want)
			}
		})
	}
}

func TestUsageAdd(t *testing.T) {
	got := Usage{1, 2, 3, 4}.Add(Usage{10, 20, 30, 40})
	if got != (Usage{11, 22, 33, 44}) || got.IsZero() || !(Usage{}).IsZero() {
		t.Fatalf("%+v", got)
	}
}

type recordingMeter struct {
	mu    sync.Mutex
	calls []string
	cost  float64
}

func (m *recordingMeter) Observe(provider, modelID string, u Usage, cost float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, provider+"/"+modelID)
	m.cost += cost
}

func TestAccountantDailyBudget(t *testing.T) {
	now := time.Date(2026, 11, 19, 23, 0, 0, 0, time.UTC)
	meter := &recordingMeter{}
	a := NewAccountant(meter, nil, 1.0, func() time.Time { return now })
	ctx := context.Background()

	if err := a.Allow(ctx); err != nil {
		t.Fatalf("fresh budget: %v", err)
	}
	a.Record(ctx, "anthropic", "claude-sonnet-5-5", Usage{InputTokens: 250_000}) // $0.50
	if err := a.Allow(ctx); err != nil {
		t.Fatalf("half spent: %v", err)
	}
	a.Record(ctx, "anthropic", "claude-sonnet-5-5", Usage{OutputTokens: 50_000}) // $0.50
	if err := a.Allow(ctx); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("limit reached: %v", err)
	}
	if got := a.SpentToday(context.Background()); math.Abs(got-1.0) > 1e-9 {
		t.Fatalf("spent %v", got)
	}
	if len(meter.calls) != 2 || meter.calls[0] != "anthropic/claude-sonnet-5-5" || math.Abs(meter.cost-1.0) > 1e-9 {
		t.Fatalf("meter %+v", meter)
	}

	now = now.Add(2 * time.Hour) // the next day
	if err := a.Allow(ctx); err != nil {
		t.Fatalf("new day: %v", err)
	}

	unlimited := NewAccountant(nil, nil, 0, nil)
	unlimited.Record(ctx, "anthropic", "claude-opus-5-5", Usage{OutputTokens: 1e9})
	if err := unlimited.Allow(ctx); err != nil {
		t.Fatalf("no limit: %v", err)
	}
}

func TestPromMeter(t *testing.T) {
	reg := prometheus.NewRegistry()
	m, err := NewPromMeter(reg)
	if err != nil {
		t.Fatal(err)
	}
	m.Observe("anthropic", "claude-haiku-5-5", Usage{InputTokens: 10, OutputTokens: 5, CacheReadTokens: 2}, 0.25)
	m.Observe("anthropic", "claude-haiku-5-5", Usage{InputTokens: 1}, 0)
	want := `
# HELP lifeholder_llm_cost_usd_total Estimated LLM cost in USD by provider and model, from list prices.
# TYPE lifeholder_llm_cost_usd_total counter
lifeholder_llm_cost_usd_total{model="claude-haiku-5-5",provider="anthropic"} 0.25
# HELP lifeholder_llm_tokens_total LLM tokens by provider, model and kind (input, output, cache_read, cache_write).
# TYPE lifeholder_llm_tokens_total counter
lifeholder_llm_tokens_total{kind="cache_read",model="claude-haiku-5-5",provider="anthropic"} 2
lifeholder_llm_tokens_total{kind="input",model="claude-haiku-5-5",provider="anthropic"} 11
lifeholder_llm_tokens_total{kind="output",model="claude-haiku-5-5",provider="anthropic"} 5
`
	if err := testutil.GatherAndCompare(reg, strings.NewReader(want)); err != nil {
		t.Fatal(err)
	}
	if _, err := NewPromMeter(reg); err == nil {
		t.Fatal("registering twice must fail")
	}
}

func TestUsageOfWithoutAnnotation(t *testing.T) {
	r := &model.LLMResponse{UsageMetadata: &genai.GenerateContentResponseUsageMetadata{
		PromptTokenCount: 100, CachedContentTokenCount: 30, CandidatesTokenCount: 5, ThoughtsTokenCount: 2}}
	if u := UsageOf(r); u != (Usage{InputTokens: 70, OutputTokens: 7, CacheReadTokens: 30}) {
		t.Fatalf("%+v", u)
	}
	if UsageOf(nil) != (Usage{}) || UsageOf(&model.LLMResponse{}) != (Usage{}) || ProviderOf(nil) != "" {
		t.Fatal("nil responses have no usage")
	}
	Annotate(r, "p", Usage{InputTokens: 1})
	if ProviderOf(r) != "p" || UsageOf(r) != (Usage{InputTokens: 1}) {
		t.Fatal("annotation wins")
	}
}

// memSpend is a SpendStore fake shared by "processes" to model a restart. days is keyed by day for
// calls without a scope and by "<household> <day>" for a household's.
type memSpend struct {
	mu   sync.Mutex
	days map[string]float64
	err  error
}

func spendKey(household uuid.UUID, day string) string {
	if household == uuid.Nil {
		return day
	}
	return household.String() + " " + day
}

func (m *memSpend) Spent(_ context.Context, household uuid.UUID, day string) (float64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.days[spendKey(household, day)], m.err
}

func (m *memSpend) Add(_ context.Context, household uuid.UUID, day string, usd float64) (float64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return 0, m.err
	}
	m.days[spendKey(household, day)] += usd
	return m.days[spendKey(household, day)], nil
}

// The budget is per household: one household at its limit does not stop another's calls, nor the
// calls without a scope, which have a bucket of their own; the store keeps them apart.
func TestAccountantBudgetPerHousehold(t *testing.T) {
	now := time.Date(2026, 11, 19, 12, 0, 0, 0, time.UTC)
	store := &memSpend{days: map[string]float64{}}
	a := NewAccountant(nil, nil, 1.0, func() time.Time { return now }, WithSpendStore(store, nil))
	hhA, hhB := uuid.New(), uuid.New()
	inA := scope.With(context.Background(), scope.Scope{UserID: uuid.New(), HouseholdID: hhA})
	alsoA := scope.With(context.Background(), scope.Scope{UserID: uuid.New(), HouseholdID: hhA})
	inB := scope.With(context.Background(), scope.Scope{UserID: uuid.New(), HouseholdID: hhB})
	unscoped := context.Background()

	a.Record(inA, "anthropic", "claude-sonnet-5-5", Usage{InputTokens: 500_000}) // $1.00
	if err := a.Allow(alsoA); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("the other member of A: %v", err)
	}
	if err := a.Allow(inB); err != nil {
		t.Fatalf("household B blocked by A's spend: %v", err)
	}
	if err := a.Allow(unscoped); err != nil {
		t.Fatalf("unscoped calls blocked by A's spend: %v", err)
	}
	if got := a.SpentToday(inB); got != 0 {
		t.Fatalf("B spent %v", got)
	}
	a.Record(inB, "anthropic", "claude-sonnet-5-5", Usage{InputTokens: 100_000})     // $0.20
	a.Record(unscoped, "anthropic", "claude-sonnet-5-5", Usage{InputTokens: 50_000}) // $0.10
	if math.Abs(store.days[hhA.String()+" 2026-11-19"]-1.0) > 1e-9 || math.Abs(store.days[hhB.String()+" 2026-11-19"]-0.2) > 1e-9 ||
		math.Abs(store.days["2026-11-19"]-0.1) > 1e-9 {
		t.Fatalf("stored = %v", store.days)
	}

	// Another replica sees each household's own total.
	other := NewAccountant(nil, nil, 1.0, func() time.Time { return now }, WithSpendStore(store, nil))
	if err := other.Allow(inA); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("replica: A %v", err)
	}
	if got := other.SpentToday(inB); math.Abs(got-0.2) > 1e-9 {
		t.Fatalf("replica: B spent %v", got)
	}

	now = now.Add(24 * time.Hour)
	if err := a.Allow(inA); err != nil {
		t.Fatalf("the next day: %v", err)
	}
}

func TestAccountantSurvivesRestart(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	// 23:30 UTC is already the next day in Berlin: the budget day follows the given clock.
	now := time.Date(2026, 11, 19, 23, 30, 0, 0, time.UTC).In(berlin)
	clock := func() time.Time { return now }
	store := &memSpend{days: map[string]float64{}}
	ctx := context.Background()

	first := NewAccountant(nil, nil, 1.0, clock, WithSpendStore(store, nil))
	first.Record(ctx, "anthropic", "claude-sonnet-5-5", Usage{InputTokens: 500_000}) // $1.00
	if store.days["2026-11-20"] != 1.0 {
		t.Fatalf("stored days = %v", store.days)
	}
	restarted := NewAccountant(nil, nil, 1.0, clock, WithSpendStore(store, nil))
	if err := restarted.Allow(ctx); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("restart reset the budget: %v", err)
	}

	// A broken store does not block spending; the error is reported and memory keeps counting.
	broken := &memSpend{days: map[string]float64{}, err: errors.New("db down")}
	var reported int
	a := NewAccountant(nil, nil, 1.0, clock, WithSpendStore(broken, func(context.Context, error) { reported++ }))
	if err := a.Allow(ctx); err != nil {
		t.Fatalf("store failure blocked the call: %v", err)
	}
	a.Record(ctx, "anthropic", "claude-sonnet-5-5", Usage{InputTokens: 500_000})
	if err := a.Allow(ctx); !errors.Is(err, ErrBudgetExceeded) || reported == 0 {
		t.Fatalf("in-memory fallback: %v reported=%d", err, reported)
	}
}

// OpenAI-compatible models are priced per backend, so whichever model id is configured is counted
// against the daily budget and reaches the meter under provider "openai_compat".
func TestAccountantProviderPrice(t *testing.T) {
	meter := &recordingMeter{}
	a := NewAccountant(meter, nil, 0, nil, WithProviderPrice("openai_compat", Price{Input: 0.15, Output: 0.6}))
	ctx := context.Background()
	a.Record(ctx, "openai_compat", "deepseek-ai/DeepSeek-V3.2", Usage{InputTokens: 1_000_000, OutputTokens: 1_000_000})
	if got := a.SpentToday(ctx); math.Abs(got-0.75) > 1e-9 {
		t.Fatalf("spent %v, want 0.75", got)
	}
	// A listed id keeps its own price; another provider's unknown model stays unpriced.
	a.Record(ctx, "anthropic", "claude-haiku-5-5", Usage{InputTokens: 1_000_000})
	a.Record(ctx, "other", "mystery", Usage{InputTokens: 1_000_000})
	if got := a.SpentToday(ctx); math.Abs(got-0.85) > 1e-9 {
		t.Fatalf("spent %v, want 0.85", got)
	}
	if meter.calls[0] != "openai_compat/deepseek-ai/DeepSeek-V3.2" {
		t.Fatalf("meter %v", meter.calls)
	}
	// A call labelled with the backend's old id is priced as the backend.
	a.Record(ctx, "tokenfactory", "deepseek-ai/DeepSeek-V3.2", Usage{InputTokens: 1_000_000})
	if got := a.SpentToday(ctx); math.Abs(got-1.0) > 1e-9 {
		t.Fatalf("spent %v, want 1.0", got)
	}
}

// With a provider's own list, its models are priced only by that list: a Claude id behind an
// OpenAI-compatible gateway costs the gateway's price, not Claude's.
func TestAccountantProviderPricing(t *testing.T) {
	a := NewAccountant(nil, nil, 0, nil,
		WithProviderPricing(ProviderAnthropic, ProviderPricing{Models: DefaultPricing}),
		WithProviderPricing(ProviderOpenAICompat, ProviderPricing{Models: Pricing{"big": {Input: 3}}, Other: Price{Input: 1}}))
	ctx := context.Background()
	for _, tc := range []struct {
		provider, model string
		want            float64
	}{
		{ProviderAnthropic, "claude-sonnet-5-5", 2},
		{ProviderOpenAICompat, "claude-sonnet-5-5", 1},
		{ProviderOpenAICompat, "big", 3},
		{"tokenfactory", "small", 1},
		{"fake", "claude-sonnet-5-5", 2}, // a provider without a list: the shared table
	} {
		before := a.SpentToday(ctx)
		a.Record(ctx, tc.provider, tc.model, Usage{InputTokens: 1_000_000})
		if got := a.SpentToday(ctx) - before; math.Abs(got-tc.want) > 1e-9 {
			t.Errorf("%s/%s: %v, want %v", tc.provider, tc.model, got, tc.want)
		}
	}
}
