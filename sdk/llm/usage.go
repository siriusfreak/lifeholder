package llm

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"google.golang.org/adk/model"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Usage is the token count of one or more calls, split the way providers bill it. InputTokens
// excludes cached input: CacheReadTokens and CacheWriteTokens are billed at their own rates.
type Usage struct {
	InputTokens      int64 `json:"input_tokens"`
	OutputTokens     int64 `json:"output_tokens"`
	CacheReadTokens  int64 `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens int64 `json:"cache_write_tokens,omitempty"`
}

// Add returns the sum of two usages.
func (u Usage) Add(o Usage) Usage {
	return Usage{
		InputTokens:      u.InputTokens + o.InputTokens,
		OutputTokens:     u.OutputTokens + o.OutputTokens,
		CacheReadTokens:  u.CacheReadTokens + o.CacheReadTokens,
		CacheWriteTokens: u.CacheWriteTokens + o.CacheWriteTokens,
	}
}

// IsZero reports a usage with no tokens at all.
func (u Usage) IsZero() bool { return u == Usage{} }

// Price is a model's list price in USD per million tokens.
type Price struct {
	Input      float64
	Output     float64
	CacheRead  float64
	CacheWrite float64
}

// Cost is the estimated USD cost of u at this price.
func (p Price) Cost(u Usage) float64 {
	return (float64(u.InputTokens)*p.Input +
		float64(u.OutputTokens)*p.Output +
		float64(u.CacheReadTokens)*p.CacheRead +
		float64(u.CacheWriteTokens)*p.CacheWrite) / 1e6
}

// Pricing maps a model id to its price. Lookup falls back to the longest id that is a prefix of
// the asked one, so a dated or suffixed id still finds its family's price.
type Pricing map[string]Price

// DefaultPricing holds the Anthropic list prices the budget is estimated with (cache writes at the
// 5-minute rate, 1.25× input): the anthropic provider's own list (plugins/anthropic, Spec), which
// LLM_PRICES can override. Models of other providers are priced per provider (WithProviderPricing).
var DefaultPricing = Pricing{
	"claude-opus-5-5":   {Input: 4, Output: 20, CacheRead: 0.20, CacheWrite: 5},
	"claude-sonnet-5-5": {Input: 2, Output: 10, CacheRead: 0.10, CacheWrite: 2.5},
	// Haiku 5.5 bills $0.50/$2.50 past 100k prompt tokens; extraction prompts stay far below that,
	// so the cheaper tier is the estimate.
	"claude-haiku-5-5": {Input: 0.10, Output: 0.50, CacheRead: 0.01, CacheWrite: 0.125},
}

// Lookup returns the price for modelID and whether one is known.
func (p Pricing) Lookup(modelID string) (Price, bool) {
	if pr, ok := p[modelID]; ok {
		return pr, true
	}
	best := ""
	for id := range p {
		if strings.HasPrefix(modelID, id) && len(id) > len(best) {
			best = id
		}
	}
	if best == "" {
		return Price{}, false
	}
	return p[best], true
}

// Meter receives token counts and estimated cost per call. PromMeter exports them to Prometheus;
// tests use a recording fake.
type Meter interface {
	Observe(provider, modelID string, u Usage, costUSD float64)
}

// Recorder is what Metered reports each answered call to.
type Recorder interface {
	Record(ctx context.Context, provider, modelID string, u Usage)
}

// Budget is consulted before every LLM call. A nil error allows the call; ErrBudgetExceeded (or
// an error wrapping it) tells callers to snooze the job instead of failing it.
type Budget interface {
	Allow(ctx context.Context) error
}

// ErrBudgetExceeded is returned when the configured LLM spend limit is reached.
var ErrBudgetExceeded = errors.New("llm: budget exceeded")

// PromMeter exports LLM usage as Prometheus counters:
// lifeholder_llm_tokens_total{provider,model,kind} and lifeholder_llm_cost_usd_total{provider,model}.
type PromMeter struct {
	tokens *prometheus.CounterVec
	cost   *prometheus.CounterVec
}

// NewPromMeter registers the counters on reg.
func NewPromMeter(reg prometheus.Registerer) (*PromMeter, error) {
	m := &PromMeter{
		tokens: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "lifeholder_llm_tokens_total",
			Help: "LLM tokens by provider, model and kind (input, output, cache_read, cache_write).",
		}, []string{"provider", "model", "kind"}),
		cost: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "lifeholder_llm_cost_usd_total",
			Help: "Estimated LLM cost in USD by provider and model, from list prices.",
		}, []string{"provider", "model"}),
	}
	for _, c := range []prometheus.Collector{m.tokens, m.cost} {
		if err := reg.Register(c); err != nil {
			return nil, fmt.Errorf("register llm metrics: %w", err)
		}
	}
	return m, nil
}

// Observe adds one call's usage and cost.
func (m *PromMeter) Observe(provider, modelID string, u Usage, costUSD float64) {
	for kind, n := range map[string]int64{
		"input": u.InputTokens, "output": u.OutputTokens,
		"cache_read": u.CacheReadTokens, "cache_write": u.CacheWriteTokens,
	} {
		if n > 0 {
			m.tokens.WithLabelValues(provider, modelID, kind).Add(float64(n))
		}
	}
	if costUSD > 0 {
		m.cost.WithLabelValues(provider, modelID).Add(costUSD)
	}
}

// SpendStore keeps the running daily spend per household outside the process, so a restart or a
// crash loop does not reset the budget to zero (§9.2). Add returns the new total of the household's
// day, which also folds in what another replica spent. household uuid.Nil is the bucket of calls
// made without a scope (no household to charge).
type SpendStore interface {
	Spent(ctx context.Context, household uuid.UUID, day string) (float64, error)
	Add(ctx context.Context, household uuid.UUID, day string, usd float64) (float64, error)
}

// Accountant prices recorded usage, forwards it to a Meter and enforces a daily spend limit per
// household: the household of the call's scope (scope.From), so one household spending its budget
// does not stop another's. Calls without a scope share one more bucket with the same limit. It
// implements both Recorder and Budget.
//
// With a SpendStore the totals are persisted per household and day; the in-memory values are a
// cache that is refreshed on every Add and loaded when the day rolls over. If the store fails, the
// accountant keeps counting in memory (spending is never blocked by bookkeeping) and reports the
// error.
//
// The day itself is still installation-wide: it starts at midnight of the clock's zone
// (HOUSEHOLD_TZ), the same for every household.
type Accountant struct {
	meter    Meter
	prices   Pricing
	limitUSD float64
	now      func() time.Time
	store    SpendStore
	onErr    func(ctx context.Context, err error)
	// byProvider prices models of a provider that prices does not list by id.
	byProvider map[string]Price
	// providers price every model of a provider by its own list (WithProviderPricing); prices and
	// byProvider apply only to providers not in it.
	providers map[string]ProviderPricing

	mu  sync.Mutex
	day string
	// spent is today's spend per household (uuid.Nil: calls without a scope).
	spent map[uuid.UUID]*daySpend
}

// daySpend is one household's spend today; loaded once the store's total was read.
type daySpend struct {
	usd    float64
	loaded bool
}

// AccountantOption configures an Accountant.
type AccountantOption func(*Accountant)

// WithSpendStore persists the daily spend; onErr (may be nil) hears about store failures.
func WithSpendStore(s SpendStore, onErr func(ctx context.Context, err error)) AccountantOption {
	return func(a *Accountant) { a.store, a.onErr = s, onErr }
}

// WithProviderPrice prices every model of provider (e.g. ProviderOpenAICompat) that the Pricing
// does not list by id, so a model id chosen by configuration is still counted against the budget.
func WithProviderPrice(provider string, p Price) AccountantOption {
	return func(a *Accountant) {
		if a.byProvider == nil {
			a.byProvider = map[string]Price{}
		}
		a.byProvider[CanonicalProvider(provider)] = p
	}
}

// WithProviderPricing prices provider's calls by its own list (Registry.LoadPricing): a model id
// is looked up there only, so another provider's list never prices it (a Claude id served by an
// OpenAI-compatible gateway costs what that gateway charges).
func WithProviderPricing(provider string, p ProviderPricing) AccountantOption {
	return func(a *Accountant) {
		if a.providers == nil {
			a.providers = map[string]ProviderPricing{}
		}
		a.providers[CanonicalProvider(provider)] = p
	}
}

// NewAccountant builds an Accountant. dailyLimitUSD is per household and day (LLM_DAILY_BUDGET_USD);
// <= 0 disables the limit. now decides where a day starts: pass a clock in the households' time
// zone (HOUSEHOLD_TZ), or the budget day ends at UTC midnight.
func NewAccountant(meter Meter, prices Pricing, dailyLimitUSD float64, now func() time.Time, opts ...AccountantOption) *Accountant {
	if prices == nil {
		prices = DefaultPricing
	}
	if now == nil {
		now = time.Now
	}
	a := &Accountant{meter: meter, prices: prices, limitUSD: dailyLimitUSD, now: now, spent: map[uuid.UUID]*daySpend{}}
	for _, o := range opts {
		o(a)
	}
	return a
}

// Record prices u and adds it to today's total of the call's household and to the meter.
func (a *Accountant) Record(ctx context.Context, provider, modelID string, u Usage) {
	cost := a.price(provider, modelID).Cost(u)
	hh := householdOf(ctx)
	a.mu.Lock()
	d := a.today(ctx, hh)
	d.usd += cost
	if a.store != nil && cost > 0 {
		if total, err := a.store.Add(ctx, hh, a.day, cost); err != nil {
			a.report(ctx, err)
		} else {
			d.usd = max(d.usd, total)
		}
	}
	a.mu.Unlock()
	if a.meter != nil {
		a.meter.Observe(provider, modelID, u, cost)
	}
}

// price is modelID's price on provider.
func (a *Accountant) price(provider, modelID string) Price {
	provider = CanonicalProvider(provider)
	if pp, ok := a.providers[provider]; ok {
		return pp.Lookup(modelID)
	}
	if pr, ok := a.prices.Lookup(modelID); ok {
		return pr
	}
	return a.byProvider[provider]
}

// Allow fails with ErrBudgetExceeded once today's estimated spend of the call's household reached
// the limit.
func (a *Accountant) Allow(ctx context.Context) error {
	if a.limitUSD <= 0 {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if spent := a.today(ctx, householdOf(ctx)).usd; spent >= a.limitUSD {
		return fmt.Errorf("%w: spent $%.2f of $%.2f today", ErrBudgetExceeded, spent, a.limitUSD)
	}
	return nil
}

// SpentToday is today's estimated spend in USD of the household in ctx's scope (without a scope:
// of the calls made without one).
func (a *Accountant) SpentToday(ctx context.Context) float64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.today(ctx, householdOf(ctx)).usd
}

// today is hh's spend today: a new day forgets every household's, and with a store the first look
// at a household loads what it already spent today (in an earlier process or another replica). A
// failed load is retried on the next call. a.mu is held.
func (a *Accountant) today(ctx context.Context, hh uuid.UUID) *daySpend {
	if d := a.now().Format(time.DateOnly); d != a.day {
		a.day, a.spent = d, map[uuid.UUID]*daySpend{}
	}
	d := a.spent[hh]
	if d == nil {
		d = &daySpend{}
		a.spent[hh] = d
	}
	if a.store == nil || d.loaded {
		return d
	}
	spent, err := a.store.Spent(ctx, hh, a.day)
	if err != nil {
		a.report(ctx, err)
		return d
	}
	d.usd, d.loaded = max(d.usd, spent), true
	return d
}

// householdOf is the household a call is charged to: its scope's, uuid.Nil without one.
func householdOf(ctx context.Context) uuid.UUID {
	if s, ok := scope.From(ctx); ok {
		return s.HouseholdID
	}
	return uuid.Nil
}

func (a *Accountant) report(ctx context.Context, err error) {
	if a.onErr != nil {
		a.onErr(ctx, err)
	}
}

// Metadata keys the adapters set on model.LLMResponse.CustomMetadata.
const (
	metaProvider = "lifeholder_provider"
	metaUsage    = "lifeholder_usage"
)

// Annotate tags resp with the provider that produced it and its detailed usage. Adapters call it
// on every response they return.
func Annotate(resp *model.LLMResponse, provider string, u Usage) {
	if resp == nil {
		return
	}
	if resp.CustomMetadata == nil {
		resp.CustomMetadata = map[string]any{}
	}
	resp.CustomMetadata[metaProvider] = provider
	resp.CustomMetadata[metaUsage] = u
}

// ProviderOf is the provider an adapter recorded on resp, or "".
func ProviderOf(resp *model.LLMResponse) string {
	if resp == nil {
		return ""
	}
	s, _ := resp.CustomMetadata[metaProvider].(string)
	return s
}

// UsageOf is the detailed usage an adapter recorded on resp. Without one it is derived from the
// genai usage metadata, which cannot tell cache writes from plain input.
func UsageOf(resp *model.LLMResponse) Usage {
	if resp == nil {
		return Usage{}
	}
	if u, ok := resp.CustomMetadata[metaUsage].(Usage); ok {
		return u
	}
	md := resp.UsageMetadata
	if md == nil {
		return Usage{}
	}
	cached := int64(md.CachedContentTokenCount)
	return Usage{
		InputTokens:     max(int64(md.PromptTokenCount)-cached, 0),
		OutputTokens:    int64(md.CandidatesTokenCount) + int64(md.ThoughtsTokenCount),
		CacheReadTokens: cached,
	}
}
