package llm

import (
	"context"
	"errors"
	"iter"
	"log/slog"
	"strings"
	"sync"
	"time"

	"google.golang.org/adk/model"
)

// Provider ids: the keys of the backend Registry and the provider label on metrics, the LLM log
// and derived values (emails.llm_provider, documents.extraction_provider, ...).
const (
	ProviderAnthropic    = "anthropic"
	ProviderOpenAICompat = "openai_compat"
)

// legacyProviders maps ids a backend carried before a rename to its id today: the
// OpenAI-compatible backend was "tokenfactory" (migrations/20270203190000_platform_llm_provider_ids.sql
// rewrote the stored labels).
var legacyProviders = map[string]string{"tokenfactory": ProviderOpenAICompat}

// CanonicalProvider is a stored or configured provider id under its current name; readers of
// provider labels and LLM_PRIMARY_PROVIDER go through it, so an old id still reads right.
func CanonicalProvider(id string) string {
	id = strings.ToLower(strings.TrimSpace(id))
	if c, ok := legacyProviders[id]; ok {
		return c
	}
	return id
}

// ErrNotConfigured is what every model answers when no LLM provider is configured: the app runs
// without one, and what needs a model says so instead of failing for another reason.
var ErrNotConfigured = errors.New("llm: no LLM provider is configured")

// Policy is what one call allows. The two backends are roles, not vendors: the primary
// (LLM_PRIMARY_PROVIDER) and the secondary, the other configured provider.
type Policy struct {
	// AllowFallback lets the request go to the secondary backend when the primary fails. §9.3:
	// off for private mail, document and tax extraction unless the user enabled it; on for
	// content that is already non-private or user-typed chat.
	AllowFallback bool
	// PreferFallback sends the request to the secondary backend FIRST, with the primary as its
	// stand-in. It has an effect only together with AllowFallback and a configured secondary
	// backend; otherwise the call routes exactly as without it. Used by mail triage to cut cost
	// (§9.3 note).
	PreferFallback bool
	// FallbackModel names the model wanted on the secondary backend; empty, or an id that backend
	// does not serve, = its default (OPENAI_COMPAT_MODEL for the OpenAI-compatible one).
	FallbackModel string
	// Task names the call in the per-member LLM log and picks the classes the task needs unmasked
	// (§9.62); the Extractor fills it from ExtractRequest.Task. Empty = TaskUnspecified.
	Task string
	// Keep lists classes this call must send unmasked on top of the task's own list (redact.go);
	// build it with KeepClasses. A bit set, so Policy stays comparable.
	Keep ClassSet
}

// Route is where Provider.Model sends a call.
type Route int

const (
	// RoutePrimaryOnly: the primary alone; its failure is final.
	RoutePrimaryOnly Route = iota
	// RoutePrimaryThenFallback: the primary first, the secondary when it cannot answer.
	RoutePrimaryThenFallback
	// RouteFallbackThenPrimary: the secondary first, the primary when it cannot answer.
	RouteFallbackThenPrimary
)

// RouteFor is the single routing decision: pol under whether a fallback backend is configured.
func RouteFor(pol Policy, fallbackConfigured bool) Route {
	switch {
	case !pol.AllowFallback || !fallbackConfigured:
		return RoutePrimaryOnly
	case pol.PreferFallback:
		return RouteFallbackThenPrimary
	default:
		return RoutePrimaryThenFallback
	}
}

// DefaultPreferredTimeout bounds one call to the preferred secondary backend, so a slow
// reasoning model leaves the job enough time for the primary to answer instead.
const DefaultPreferredTimeout = 90 * time.Second

// Builder makes a model for a model id; claude.Builder and openaicompat.Builder return one.
type Builder func(modelID string) model.LLM

// Backend is a named Builder: the name ends up as the provider label on metrics and on derived
// values (ProviderAnthropic, ProviderOpenAICompat).
type Backend struct {
	Name  string
	Build Builder
	// Serves reports whether the backend runs a model id as it is; nil = every id. The modules'
	// default model ids are Claude's, so a backend of another vendor runs DefaultModel for them.
	Serves func(modelID string) bool
	// DefaultModel is what the backend runs for an id it does not serve, and as the secondary
	// when the policy names no model of its own.
	DefaultModel string
}

// ModelFor is the first of ids the backend serves, else its DefaultModel (else the first id).
func (b Backend) ModelFor(ids ...string) string {
	first := ""
	for _, id := range ids {
		if id == "" {
			continue
		}
		if first == "" {
			first = id
		}
		if b.Serves == nil || b.Serves(id) {
			return id
		}
	}
	if b.DefaultModel != "" {
		return b.DefaultModel
	}
	return first
}

// Provider hands out models by id under a Policy. Every model it returns is metered, and the
// secondary backend is only wired in when the policy allows it.
type Provider struct {
	primary       Backend
	fallback      *Backend
	preferTimeout time.Duration
	budget        Budget
	rec           Recorder
	logger        *slog.Logger
	hooks         *hooks

	mu    sync.Mutex
	cache map[string]model.LLM
}

// ProviderOption configures a Provider.
type ProviderOption func(*Provider)

// WithFallbackBackend sets the secondary (stand-in) backend and its default model id.
func WithFallbackBackend(b Backend, modelID string) ProviderOption {
	return func(p *Provider) {
		if modelID == "" {
			modelID = b.DefaultModel
		}
		if b.Build != nil && modelID != "" {
			b.DefaultModel = modelID
			p.fallback = &b
		}
	}
}

// WithPreferredTimeout bounds each call to the fallback backend when a policy prefers it
// (default DefaultPreferredTimeout; <= 0 leaves only the adapter's own timeout).
func WithPreferredTimeout(d time.Duration) ProviderOption {
	return func(p *Provider) { p.preferTimeout = d }
}

// WithBudget makes every call ask b first.
func WithBudget(b Budget) ProviderOption { return func(p *Provider) { p.budget = b } }

// WithRecorder sends every call's usage to r.
func WithRecorder(r Recorder) ProviderOption { return func(p *Provider) { p.rec = r } }

// WithLogger sets the logger for fallback warnings.
func WithLogger(l *slog.Logger) ProviderOption { return func(p *Provider) { p.logger = l } }

// UseCallLog sends every call made under a member's scope to l (the llmlog module, §9.62). It may
// be set after the Provider handed out models: they read it on each call.
func (p *Provider) UseCallLog(l CallLog) {
	p.hooks.mu.Lock()
	defer p.hooks.mu.Unlock()
	p.hooks.log = l
}

// UseRedactionPrefs makes the redaction layer honour each member's per-class switches (§9.62).
func (p *Provider) UseRedactionPrefs(r RedactionPrefs) {
	p.hooks.mu.Lock()
	defer p.hooks.mu.Unlock()
	p.hooks.prefs = r
}

// NewProvider builds a Provider over the primary backend. A primary without Build is no LLM at
// all: every model it hands out answers ErrNotConfigured (Configured reports false).
func NewProvider(primary Backend, opts ...ProviderOption) *Provider {
	p := &Provider{primary: primary, preferTimeout: DefaultPreferredTimeout, logger: slog.New(slog.DiscardHandler),
		cache: map[string]model.LLM{}}
	for _, o := range opts {
		o(p)
	}
	p.hooks = &hooks{logger: p.logger}
	return p
}

// Configured reports whether a primary backend exists, i.e. whether any LLM call can succeed.
func (p *Provider) Configured() bool { return p != nil && p.primary.Build != nil }

// PrimaryName is the primary backend's provider id ("" without one).
func (p *Provider) PrimaryName() string {
	if !p.Configured() {
		return ""
	}
	return p.primary.Name
}

// SecondaryName is the secondary backend's provider id ("" without one).
func (p *Provider) SecondaryName() string {
	if p == nil || p.fallback == nil {
		return ""
	}
	return p.fallback.Name
}

// ResolveModel is the model id a call for modelID runs on the primary backend.
func (p *Provider) ResolveModel(modelID string) string {
	if !p.Configured() {
		return modelID
	}
	return p.primary.ModelFor(modelID)
}

// Model returns modelID on the primary backend, with the secondary behind it only when pol
// allows; when pol prefers the secondary, the order is reversed (see RouteFor). modelID names the
// model the caller wants (the modules' defaults are Claude ids): each backend runs it when it
// serves it, else its own default; the secondary runs pol.FallbackModel when it serves that. The
// whole route sits behind the redaction layer (§9.62): every backend sees the same masked request.
func (p *Provider) Model(modelID string, pol Policy) model.LLM {
	return &redacting{next: p.route(modelID, pol), pol: pol, h: p.hooks}
}

func (p *Provider) route(modelID string, pol Policy) model.LLM {
	if !p.Configured() {
		return unconfigured{id: modelID}
	}
	primary := p.built(p.primary, p.primary.ModelFor(modelID))
	route := RouteFor(pol, p.fallback != nil)
	if route == RoutePrimaryOnly {
		return primary
	}
	// The caller's id goes to the secondary only when that backend says it serves it (the
	// primary is the one the modules' ids are written for); else pol.FallbackModel or its default.
	want := []string{pol.FallbackModel}
	if p.fallback.Serves != nil {
		want = append(want, modelID)
	}
	fallback := p.built(*p.fallback, p.fallback.ModelFor(want...))
	if route == RouteFallbackThenPrimary {
		return NewFallback(withTimeout(fallback, p.preferTimeout), primary, p.logger)
	}
	return NewFallback(primary, fallback, p.logger)
}

// timeoutLLM bounds every call of next. The deadline is internal: Fallback sees a deadline error
// while the caller's own context is still live, so it moves on to the stand-in.
type timeoutLLM struct {
	model.LLM
	d time.Duration
}

func withTimeout(m model.LLM, d time.Duration) model.LLM {
	if d <= 0 {
		return m
	}
	return &timeoutLLM{LLM: m, d: d}
}

func (t *timeoutLLM) GenerateContent(ctx context.Context, req *model.LLMRequest, stream bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		ctx, cancel := context.WithTimeout(ctx, t.d)
		defer cancel()
		for r, err := range t.LLM.GenerateContent(ctx, req, stream) {
			if !yield(r, err) {
				return
			}
		}
	}
}

// built caches one metered model per backend and id: adapters hold an HTTP client each.
func (p *Provider) built(b Backend, modelID string) model.LLM {
	key := b.Name + "\x00" + modelID
	p.mu.Lock()
	defer p.mu.Unlock()
	if m, ok := p.cache[key]; ok {
		return m
	}
	m := &metered{next: b.Build(modelID), provider: b.Name, budget: p.budget, rec: p.rec, hooks: p.hooks}
	p.cache[key] = m
	return m
}

// unconfigured is the model of a Provider without a backend: every call answers ErrNotConfigured.
type unconfigured struct{ id string }

func (u unconfigured) Name() string { return u.id }

func (u unconfigured) GenerateContent(context.Context, *model.LLMRequest, bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) { yield(nil, ErrNotConfigured) }
}
