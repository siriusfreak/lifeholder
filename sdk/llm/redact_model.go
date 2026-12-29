package llm

import (
	"context"
	"iter"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"time"

	"google.golang.org/adk/model"
	"google.golang.org/genai"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// TaskUnspecified names a call whose caller gave no task (Policy.Task and ExtractRequest.Task empty).
const TaskUnspecified = "unspecified"

// taskKeeps are the classes a task needs to see as they are, so the redaction layer sends them
// unmasked (§9.62). Everything else is masked for every task.
//
// document_extraction transcribes the document verbatim into full_text, which is the record
// later parsers read: GiroCode and payment matching the IBAN (§9.18, §9.51), the pension module
// the Versicherungsnummer (§9.43), permits the document numbers (§9.40), the Bescheid check the
// IdNr (§9.37). A placeholder the model failed to copy would corrupt that record for good, so
// those classes are kept; phone numbers and card numbers are still masked (nothing parses them).
// The key is the live task name (v3 since K8, which renders its enums from the household): a
// renamed task would silently mask them in the stored record, which the composition root's tests
// guard.
var taskKeeps = map[string][]Class{
	"document_extraction.v3": {ClassIBAN, ClassTaxID, ClassSocialSecurity, ClassIDDocument},
}

// TaskKeeps returns the classes task is sent unmasked (for the settings page's explanation).
func TaskKeeps() map[string][]Class {
	out := make(map[string][]Class, len(taskKeeps))
	for k, v := range taskKeeps {
		out[k] = append([]Class(nil), v...)
	}
	return out
}

// Kept reasons: why a detected identifier went out unmasked.
const (
	KeptByTask    = "task"    // the task needs the value (taskKeeps or Policy.Keep)
	KeptBySetting = "setting" // the member switched masking of the class off
)

// Kept is how many distinct values of a class went out unmasked, and why.
type Kept struct {
	N      int    `json:"n"`
	Reason string `json:"reason"`
}

// Redaction is what the redaction layer did to one request: distinct values masked per class,
// values kept per class, and files (PDFs, images) sent as they are because they cannot be masked.
type Redaction struct {
	Masked      map[Class]int  `json:"masked,omitempty"`
	Kept        map[Class]Kept `json:"kept,omitempty"`
	Attachments int            `json:"attachments,omitempty"`
}

// Outcome of one backend call.
const (
	OutcomeOK      = "ok"
	OutcomeError   = "error"
	OutcomeRefused = "refused"
)

// Call is one request sent to one backend, for the per-member log «which model saw what»
// (§9.62). It never carries prompt or answer content: task, prompt version, provider, model,
// timing, tokens and what was masked.
type Call struct {
	Scope scope.Scope
	Task  string
	// Prompt is the version of the prompt the caller rendered (internal/platform/prompts: the core
	// base prompt's hash, and the household's pack fragments' when there are any,
	// "3f2a9c1b+de.77ab01c2"); "" when the caller rendered none (WithPromptVersion).
	Prompt    string
	Provider  string
	Model     string
	StartedAt time.Time
	Duration  time.Duration
	Usage     Usage
	Outcome   string
	Redaction Redaction
}

// CallLog receives every call made under a member's scope. LogCall must not block for long and
// never fails the call; errors are the implementation's to report.
type CallLog interface {
	LogCall(ctx context.Context, c Call)
}

// RedactionPrefs tells which classes a member switched masking off for.
type RedactionPrefs interface {
	DisabledClasses(ctx context.Context, s scope.Scope) ([]Class, error)
}

// LocalityFunc tells the redaction layer the locality of the caller's household (its pack and
// content languages), which picks its recognisers (RecognizersFor). ok = false (no household, its
// settings unreadable) masks with every recogniser (DefaultRecognizers).
type LocalityFunc func(ctx context.Context, sc scope.Scope) (loc Locality, ok bool)

// hooks are the late-bound log and settings: the composition root builds the Provider before the
// module that stores them.
type hooks struct {
	mu       sync.RWMutex
	log      CallLog
	prefs    RedactionPrefs
	locality LocalityFunc
	logger   *slog.Logger
}

// get is the call log (with the prompt version of the request filled in, promptLog) and the
// members' switches.
func (h *hooks) get() (CallLog, RedactionPrefs) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.log == nil {
		return nil, h.prefs
	}
	return promptLog{h.log}, h.prefs
}

// UseLocality makes the redaction layer mask each household's requests with the recognisers of
// its pack and content languages (ADR 0002 §5, ADR 0004 §3); without it, or when f cannot tell,
// every recogniser masks. It may be set after the Provider handed out models.
func (p *Provider) UseLocality(f LocalityFunc) {
	p.hooks.mu.Lock()
	defer p.hooks.mu.Unlock()
	p.hooks.locality = f
}

// recognizers is the set the request of ctx is masked with.
func (h *hooks) recognizers(ctx context.Context) *Recognizers {
	h.mu.RLock()
	f := h.locality
	h.mu.RUnlock()
	if f == nil {
		return DefaultRecognizers()
	}
	s, ok := scope.From(ctx)
	if !ok {
		return DefaultRecognizers()
	}
	loc, ok := f(ctx, s)
	if !ok {
		return DefaultRecognizers()
	}
	return RecognizersFor(loc)
}

// promptLog fills the prompt version the redaction layer noted for the request into each Call
// (the metered layer builds the Call from the note's task and redaction).
type promptLog struct{ next CallLog }

func (l promptLog) LogCall(ctx context.Context, c Call) {
	if n, ok := noteFrom(ctx); ok && c.Prompt == "" {
		c.Prompt = n.prompt
	}
	l.next.LogCall(ctx, c)
}

type promptKey struct{}

// WithPromptVersion carries the version of the prompt a caller rendered to the call log of the
// requests made with ctx (Call.Prompt); internal/platform/prompts' Rendered.Context sets it.
func WithPromptVersion(ctx context.Context, version string) context.Context {
	return context.WithValue(ctx, promptKey{}, version)
}

// PromptVersionFrom is the version WithPromptVersion carries, "" for none.
func PromptVersionFrom(ctx context.Context) string {
	v, _ := ctx.Value(promptKey{}).(string)
	return v
}

type noteKey struct{}

// note travels from the redaction layer to the metered layer of each backend in the context.
type note struct {
	task   string
	prompt string
	red    Redaction
}

func noteFrom(ctx context.Context) (note, bool) {
	n, ok := ctx.Value(noteKey{}).(note)
	return n, ok
}

// redacting masks identifiers in every request (system instruction, text parts, tool calls and
// tool results) and puts the originals back into the answers. It wraps the whole route, so the
// fallback backend sees the same masked request.
type redacting struct {
	next model.LLM
	pol  Policy
	h    *hooks
}

func (r *redacting) Name() string { return r.next.Name() }

// with is r around another model (the stand-in of a Fallback) under the same policy.
func (r *redacting) with(m model.LLM) model.LLM { return &redacting{next: m, pol: r.pol, h: r.h} }

func (r *redacting) GenerateContent(ctx context.Context, req *model.LLMRequest, stream bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		task := r.pol.Task
		if task == "" {
			task = TaskUnspecified
		}
		m := newMasker(r.reasons(ctx, task), r.h.recognizers(ctx))
		masked := m.request(req)
		ctx = context.WithValue(ctx, noteKey{}, note{task: task, prompt: PromptVersionFrom(ctx), red: m.redaction()})
		for resp, err := range r.next.GenerateContent(ctx, masked, stream) {
			if !yield(m.response(resp), err) {
				return
			}
		}
	}
}

// reasons maps each class that is NOT masked for this call to why.
func (r *redacting) reasons(ctx context.Context, task string) map[Class]string {
	out := map[Class]string{}
	if _, prefs := r.h.get(); prefs != nil {
		if s, ok := scope.From(ctx); ok {
			off, err := prefs.DisabledClasses(ctx, s)
			if err != nil {
				// Fail closed: without the settings everything is masked.
				r.h.logger.WarnContext(ctx, "llm redaction settings unavailable; masking every class", "error", err)
			}
			for _, c := range off {
				out[c] = KeptBySetting
			}
		}
	}
	for _, c := range append(append([]Class(nil), taskKeeps[task]...), r.pol.Keep.List()...) {
		out[c] = KeptByTask
	}
	return out
}

// masker holds one request's mapping: placeholder ↔ original.
type masker struct {
	recs     *Recognizers
	keep     map[Class]string
	key      map[Class]map[string]string // norm → placeholder key
	orig     map[string]string           // placeholder key → original text
	n        map[Class]int
	kept     map[Class]map[string]bool
	attached int
}

// newMasker masks with recs (nil: DefaultRecognizers) and keeps the classes of keep.
func newMasker(keep map[Class]string, recs *Recognizers) *masker {
	if recs == nil {
		recs = DefaultRecognizers()
	}
	return &masker{recs: recs, keep: keep, key: map[Class]map[string]string{}, orig: map[string]string{},
		n: map[Class]int{}, kept: map[Class]map[string]bool{}}
}

// text returns s with every identifier of an active class replaced by its placeholder.
func (m *masker) text(s string) string {
	spans := m.recs.spans(s)
	if len(spans) == 0 {
		return s
	}
	out := make([]byte, 0, len(s))
	last := 0
	for _, sp := range spans {
		if _, keep := m.keep[sp.class]; keep {
			if m.kept[sp.class] == nil {
				m.kept[sp.class] = map[string]bool{}
			}
			m.kept[sp.class][sp.norm] = true
			continue
		}
		out = append(out, s[last:sp.start]...)
		out = append(out, '[')
		out = append(out, m.placeholder(sp, s[sp.start:sp.end])...)
		out = append(out, ']')
		last = sp.end
	}
	return string(append(out, s[last:]...))
}

func (m *masker) placeholder(sp span, original string) string {
	if k, ok := m.key[sp.class][sp.norm]; ok {
		return k
	}
	m.n[sp.class]++
	tag := sp.class.placeholderTag()
	if sp.hint != "" {
		tag += "_" + sp.hint
	}
	k := tag + "_" + strconv.Itoa(m.n[sp.class])
	if m.key[sp.class] == nil {
		m.key[sp.class] = map[string]string{}
	}
	m.key[sp.class][sp.norm] = k
	// A value broken across lines or tabs comes back on one line: the answer may be JSON, where a
	// raw line break inside a string is invalid.
	m.orig[k] = collapseSpace(original)
	return k
}

func (m *masker) redaction() Redaction {
	r := Redaction{Attachments: m.attached}
	for c, n := range m.n {
		if r.Masked == nil {
			r.Masked = map[Class]int{}
		}
		r.Masked[c] = n
	}
	for c, vals := range m.kept {
		if r.Kept == nil {
			r.Kept = map[Class]Kept{}
		}
		r.Kept[c] = Kept{N: len(vals), Reason: m.keep[c]}
	}
	return r
}

// request is a copy of req with masked text; req itself is never changed (the extractor reuses
// its contents for the corrective retry).
func (m *masker) request(req *model.LLMRequest) *model.LLMRequest {
	if req == nil {
		return nil
	}
	out := *req
	if req.Config != nil && req.Config.SystemInstruction != nil {
		cfg := *req.Config
		cfg.SystemInstruction = m.content(req.Config.SystemInstruction, true)
		out.Config = &cfg
	}
	out.Contents = make([]*genai.Content, len(req.Contents))
	for i, c := range req.Contents {
		out.Contents[i] = m.content(c, true)
	}
	return &out
}

// content masks (or, with mask=false, unmasks) a copy of c.
func (m *masker) content(c *genai.Content, mask bool) *genai.Content {
	if c == nil {
		return nil
	}
	conv := m.text
	if !mask {
		conv = m.unmask
	}
	out := *c
	out.Parts = make([]*genai.Part, len(c.Parts))
	for i, p := range c.Parts {
		if p == nil {
			continue
		}
		cp := *p
		cp.Text = conv(p.Text)
		if p.FunctionCall != nil {
			fc := *p.FunctionCall
			fc.Args = convMap(p.FunctionCall.Args, conv)
			cp.FunctionCall = &fc
		}
		if p.FunctionResponse != nil {
			fr := *p.FunctionResponse
			fr.Response = convMap(p.FunctionResponse.Response, conv)
			cp.FunctionResponse = &fr
		}
		if mask && (p.InlineData != nil || p.FileData != nil) {
			m.attached++
		}
		out.Parts[i] = &cp
	}
	return &out
}

func convMap(in map[string]any, conv func(string) string) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = convValue(v, conv)
	}
	return out
}

func convValue(v any, conv func(string) string) any {
	switch v := v.(type) {
	case string:
		return conv(v)
	case map[string]any:
		return convMap(v, conv)
	case []any:
		out := make([]any, len(v))
		for i, x := range v {
			out[i] = convValue(x, conv)
		}
		return out
	case []string:
		out := make([]string, len(v))
		for i, x := range v {
			out[i] = conv(x)
		}
		return out
	}
	return v
}

// placeholderRe matches a placeholder with its brackets, or without them when the model dropped
// them.
var placeholderRe = regexp.MustCompile(`\[((?:IBAN_[A-Z]{2}|TAX_ID|SV_NR|DOC_NO|CARD|PHONE)_[0-9]+)\]|\b((?:IBAN_[A-Z]{2}|TAX_ID|SV_NR|DOC_NO|CARD|PHONE)_[0-9]+)\b`)

// unmask puts the originals back; a placeholder this request never issued stays as it is.
func (m *masker) unmask(s string) string {
	if len(m.orig) == 0 || s == "" {
		return s
	}
	return placeholderRe.ReplaceAllStringFunc(s, func(match string) string {
		sub := placeholderRe.FindStringSubmatch(match)
		k := sub[1]
		if k == "" {
			k = sub[2]
		}
		if o, ok := m.orig[k]; ok {
			return o
		}
		return match
	})
}

// response is resp with the originals back in its text and tool calls (a copy; nil stays nil).
func (m *masker) response(resp *model.LLMResponse) *model.LLMResponse {
	if resp == nil || resp.Content == nil || len(m.orig) == 0 {
		return resp
	}
	out := *resp
	out.Content = m.content(resp.Content, false)
	return &out
}

// Placeholders returns the redaction of s as the layer would send it with every recogniser
// (DefaultRecognizers), the mapping back and what was done; for tests and the settings page's
// preview. keep lists the classes left as they are.
func Placeholders(s string, keep ...Class) (masked string, back func(string) string, red Redaction) {
	return PlaceholdersWith(nil, s, keep...)
}

// PlaceholdersWith is Placeholders with the recognisers recs (nil: DefaultRecognizers).
func PlaceholdersWith(recs *Recognizers, s string, keep ...Class) (masked string, back func(string) string, red Redaction) {
	k := map[Class]string{}
	for _, c := range keep {
		k[c] = KeptBySetting
	}
	m := newMasker(k, recs)
	masked = m.text(s)
	return masked, m.unmask, m.redaction()
}

// cloneRedaction copies r so a logged Call never shares maps with a running request.
func cloneRedaction(r Redaction) Redaction {
	return Redaction{Masked: maps.Clone(r.Masked), Kept: maps.Clone(r.Kept), Attachments: r.Attachments}
}

// Masker masks the identifiers of the chosen classes in many strings with one numbering, for text
// that leaves the process outside a model call (MCP tool results, AGENT-FIRST §3.5). Nothing comes
// back, so it keeps no way to unmask.
type Masker struct{ m *masker }

// NewMasker masks the classes in mask and keeps every other class, with every recogniser this
// binary has (DefaultRecognizers: the text has no household to narrow them by).
func NewMasker(mask ...Class) *Masker {
	keep := map[Class]string{}
	for _, c := range Classes {
		if !slices.Contains(mask, c) {
			keep[c] = KeptBySetting
		}
	}
	return &Masker{m: newMasker(keep, nil)}
}

// Text is s with every identifier of a masked class replaced by its placeholder ([IBAN_DE_1]).
func (m *Masker) Text(s string) string { return m.m.text(s) }

// Counts are the distinct values masked so far, per class.
func (m *Masker) Counts() map[Class]int { return maps.Clone(m.m.n) }
