package search

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/platform/prompts"
	"github.com/siriusfreak/lifeholder/sdk/i18n"
	"github.com/siriusfreak/lifeholder/sdk/index"
	"github.com/siriusfreak/lifeholder/sdk/llm"
)

// Cross-language recall: full-text search cannot match «договор на квартиру» against a German
// "Mietvertrag" mail, and the vector side only covers passages already embedded. The query alone
// (never record content, never anything else about the user) goes to the same Claude model mail
// triage uses, which answers with keywords in each of the household's content languages (ADR 0009
// §1, §5; German, English and Russian until a household sets its own); they become one more
// full-text candidate list in the fusion. Any list may be empty: an answer with English keywords
// only is a complete expansion. The schema still names every list as required, as every
// structured-output schema here does (strict json_schema of OpenAI-compatible backends refuses a
// property that is not required).

// Expansion is a query's keywords per content language (code → keywords; any list may be
// empty). The order of the languages is the household's, which the methods take as langs.
type Expansion map[string][]string

// Expander turns a query into keywords in the archive's languages.
type Expander interface {
	// Expand returns the keywords of text in each of langs (normalized codes, see
	// index.NormalizeLanguages). user is who asks: the cache is per member, so one member's
	// searches never show up as the other's cache hits (not even as a faster answer).
	Expand(ctx context.Context, user uuid.UUID, langs []string, text string) (Expansion, error)
}

// Errors of an expansion.
var (
	// ErrExpansionUnavailable means the LLM could not be asked (budget exceeded, error, timeout or a
	// recent failure still cooling down). Search continues without expansion and says so.
	ErrExpansionUnavailable = errors.New("search: query expansion unavailable")
)

// Extractor is the part of llm.Extractor the expander uses.
type Extractor interface {
	Extract(ctx context.Context, req llm.ExtractRequest) (*llm.Extraction, error)
}

// ExpansionTask names the extraction in logs and metrics. Its schema is rendered from the
// household's languages; for German, English and Russian it is the one this task always had, and so
// is the instruction of a German household (expansionPrompt).
const ExpansionTask = "search_query_expansion.v1"

// DefaultExpansionModel is the cheap model mail triage also uses.
const DefaultExpansionModel = "claude-haiku-5-5"

var countWords = []string{"no", "one", "two", "three", "four", "five", "six", "seven", "eight"}

// expansionPrompt is search_query_expansion's base prompt (ADR 0004 §1): the household's country in
// {{place}}, which languages its records are in, and one line per content language with the slot
// hint.<code> saying what that language's keywords look like (any other language asks for "<Name>
// words"). The German pack's hint.de asks for German compound nouns; with it, a German household
// with the default content languages sends R1's instruction word for word.
var expansionPrompt = prompts.Register(prompts.Base{
	Task: "search_query_expansion",
	Text: map[string]string{"en": `You help search a household's personal archive{{place}}: e-mails, scanned letters and
documents, bank transactions. {{records}} The user's search query is given as input.
Return search keywords a matching record would literally contain, in {{count}}:
{{lines}}Translate the query and add close synonyms or the usual official term. Each keyword is one to three words, no punctuation,
no explanations. At most 4 keywords per language; most important first. Names, numbers and brands stay as they are.`},
	Slots: map[string]map[string]string{
		"hint." + index.LangDE: {"en": ""},
		"hint." + index.LangEN: {"en": "English words"},
		"hint." + index.LangRU: {"en": "Russian words (nominative case)"},
	},
	Vars: []string{"place", "records", "count", "lines"},
})

// expansionInstructions renders the instruction for h's household and langs (at least one): which
// languages the records are in, most of them in the first, and one line per language.
func expansionInstructions(h prompts.Household, langs []string) prompts.Rendered {
	names := make([]string, len(langs))
	for i, l := range langs {
		names[i] = index.Name(l)
	}
	var records string
	switch len(names) {
	case 1:
		records = fmt.Sprintf("The records are in %s.", names[0])
	case 2:
		records = fmt.Sprintf("Most records are %s, some %s.", names[0], names[1])
	default:
		records = fmt.Sprintf("Most records are %s, some %s or %s.", names[0], strings.Join(names[1:len(names)-1], ", "), names[len(names)-1])
	}
	count := strconv.Itoa(len(langs)) + " languages"
	switch {
	case len(langs) == 1:
		count = "one language"
	case len(langs) < len(countWords):
		count = countWords[len(langs)] + " languages"
	}
	var lines strings.Builder
	for i, l := range langs {
		hint := expansionPrompt.Slot(h, i18n.EN, "hint."+l)
		if hint == "" {
			hint = index.Name(l) + " words"
		}
		end := ";"
		if i == len(langs)-1 {
			end = "."
		}
		fmt.Fprintf(&lines, "- %q: %s%s\n", l, hint, end)
	}
	return expansionPrompt.Render(h, i18n.EN, map[string]string{"place": h.Place("en"), "records": records, "count": count,
		"lines": lines.String()})
}

// expansionSchema renders the answer's schema for langs: one required list per language.
func expansionSchema(langs []string) json.RawMessage {
	var b strings.Builder
	b.WriteString("{\n  \"type\": \"object\",\n  \"additionalProperties\": false,\n  \"required\": [")
	for i, l := range langs {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%q", l)
	}
	b.WriteString("],\n  \"properties\": {\n")
	for i, l := range langs {
		fmt.Fprintf(&b, "    %q: {\"type\": \"array\", \"maxItems\": %d, \"items\": {\"type\": \"string\", \"maxLength\": 60}}", l, maxTermsPerLang)
		if i < len(langs)-1 {
			b.WriteString(",")
		}
		b.WriteString("\n")
	}
	b.WriteString("  }\n}")
	return json.RawMessage(b.String())
}

// Expansion cache and cool-down defaults.
const (
	ExpansionTTL         = 24 * time.Hour
	expansionCacheSize   = 2000
	failureCooldown      = time.Minute
	budgetCooldown       = 10 * time.Minute
	DefaultExpandTimeout = 4 * time.Second
)

// LLMExpander asks the LLM, caching each member's normalized query for ExpansionTTL. After a failure
// it does not ask again for a while, so a typing user does not wait for a broken or over-budget LLM
// on every keystroke.
type LLMExpander struct {
	ex      Extractor
	model   string
	timeout time.Duration
	now     func() time.Time

	mu        sync.Mutex
	cache     map[cacheKey]cacheEntry
	inflight  map[cacheKey]*expandCall
	coolUntil time.Time
}

// cacheKey includes the language set: a household that changes its content languages never gets
// the keywords of the old set.
type cacheKey struct {
	user  uuid.UUID
	langs string // comma-joined, in order
	query string
}

type cacheEntry struct {
	exp Expansion
	at  time.Time
}

// NewLLMExpander builds an expander on ex with model (DefaultExpansionModel when empty); timeout
// bounds one LLM call (DefaultExpandTimeout when <= 0); now may be nil.
func NewLLMExpander(ex Extractor, model string, timeout time.Duration, now func() time.Time) *LLMExpander {
	if model == "" {
		model = DefaultExpansionModel
	}
	if timeout <= 0 {
		timeout = DefaultExpandTimeout
	}
	if now == nil {
		now = time.Now
	}
	return &LLMExpander{ex: ex, model: model, timeout: timeout, now: now, cache: map[cacheKey]cacheEntry{},
		inflight: map[cacheKey]*expandCall{}}
}

// normalizeQuery is the cache key: lower case, single spaces.
func normalizeQuery(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

// Expand implements Expander. The LLM call runs detached from the caller: a palette that gives
// up (the next keystroke cancels the request) does not throw away an answer that is already being
// paid for; it is cached for the next identical query, and identical queries in flight share
// one call.
func (e *LLMExpander) Expand(ctx context.Context, user uuid.UUID, langs []string, text string) (Expansion, error) {
	langs = index.NormalizeLanguages(langs)
	key := cacheKey{user: user, langs: strings.Join(langs, ","), query: normalizeQuery(text)}
	now := e.now()
	e.mu.Lock()
	if c, ok := e.cache[key]; ok && now.Sub(c.at) < ExpansionTTL {
		e.mu.Unlock()
		return c.exp, nil
	}
	c, ok := e.inflight[key]
	if !ok {
		if now.Before(e.coolUntil) {
			e.mu.Unlock()
			return nil, ErrExpansionUnavailable
		}
		c = &expandCall{done: make(chan struct{})}
		e.inflight[key] = c
		go e.run(context.WithoutCancel(ctx), key, langs, c)
	}
	e.mu.Unlock()
	select {
	case <-c.done:
		return c.exp, c.err
	case <-ctx.Done():
		return nil, fmt.Errorf("%w: %w", ErrExpansionUnavailable, ctx.Err())
	}
}

// expandCall is one LLM call in flight; exp and err are set before done is closed.
type expandCall struct {
	done chan struct{}
	exp  Expansion
	err  error
}

// run asks the LLM for key in langs (bounded by the expander's timeout only), caches the answer or
// starts the cool-down, and completes c.
func (e *LLMExpander) run(ctx context.Context, key cacheKey, langs []string, c *expandCall) {
	ctx, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()
	prompt := expansionInstructions(prompts.FromContext(ctx), langs)
	out, err := e.ex.Extract(prompt.Context(ctx), llm.ExtractRequest{
		Task: ExpansionTask, Instructions: prompt.Text, Text: key.query,
		Schema: expansionSchema(langs), Model: e.model,
		// Claude only (§9.3): the query is typed by the user and may name private matters.
		Policy: llm.Policy{AllowFallback: false},
	})
	var exp Expansion
	if err == nil {
		err = json.Unmarshal(out.JSON, &exp)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.inflight, key)
	if err != nil {
		cool := failureCooldown
		if errors.Is(err, llm.ErrBudgetExceeded) {
			cool = budgetCooldown
		}
		e.coolUntil = e.now().Add(cool)
		c.err = fmt.Errorf("%w: %w", ErrExpansionUnavailable, err)
		close(c.done)
		return
	}
	c.exp = exp.clean(langs)
	now := e.now()
	if len(e.cache) >= expansionCacheSize {
		e.evictLocked(now)
	}
	e.cache[key] = cacheEntry{exp: c.exp, at: now}
	close(c.done)
}

// evictLocked drops expired entries, and the oldest half when that is not enough.
func (e *LLMExpander) evictLocked(now time.Time) {
	for k, c := range e.cache {
		if now.Sub(c.at) >= ExpansionTTL {
			delete(e.cache, k)
		}
	}
	if len(e.cache) < expansionCacheSize {
		return
	}
	ages := make([]time.Time, 0, len(e.cache))
	for _, c := range e.cache {
		ages = append(ages, c.at)
	}
	slices.SortFunc(ages, time.Time.Compare)
	cutoff := ages[len(ages)/2] // the median age: anything not younger goes
	for k, c := range e.cache {
		if !c.at.After(cutoff) {
			delete(e.cache, k)
		}
	}
}

// Limits of a cleaned expansion.
const (
	maxTermsPerLang = 4
	maxTermRunes    = 40
	maxTermWords    = 3
	prefixMinRunes  = 5
)

// clean keeps the lists of langs only, and in them keywords made of letters and digits only
// (anything else becomes a space), at most maxTermWords words and maxTermRunes runes, lower case,
// deduplicated across languages (the earlier language keeps a keyword), at most maxTermsPerLang
// per language. Every language of langs has a list, empty or not, so the answer is never nil.
func (x Expansion) clean(langs []string) Expansion {
	seen := map[string]bool{}
	out := make(Expansion, len(langs))
	for _, l := range langs {
		var kept []string
		for _, t := range x[l] {
			t = sanitizeTerm(t)
			if t == "" || seen[t] {
				continue
			}
			seen[t] = true
			kept = append(kept, t)
			if len(kept) == maxTermsPerLang {
				break
			}
		}
		out[l] = kept
	}
	return out
}

func sanitizeTerm(t string) string {
	words := strings.FieldsFunc(strings.ToLower(t), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	if len(words) > maxTermWords {
		words = words[:maxTermWords]
	}
	s := strings.Join(words, " ")
	if utf8.RuneCountInString(s) > maxTermRunes {
		return ""
	}
	return s
}

// Empty reports whether the expansion has no keyword.
func (x Expansion) Empty() bool {
	for _, l := range x {
		if len(l) > 0 {
			return false
		}
	}
	return true
}

// All returns every keyword, language by language in the order of langs.
func (x Expansion) All(langs []string) []string {
	var out []string
	for _, l := range langs {
		out = append(out, x[l]...)
	}
	return out
}

// expandedTerm is one keyword with the text-search configuration of its language.
type expandedTerm struct {
	Text   string
	Config string // a name of index's language table ("simple" for a language without one): part of the SQL text
	Prefix bool   // a single long word, also matched as a prefix
}

// terms turns the (cleaned) expansion into full-text terms, language by language in the order of
// langs.
func (x Expansion) terms(langs []string) []expandedTerm {
	var out []expandedTerm
	for _, l := range langs {
		cfg := index.FTSConfig(l)
		for _, t := range x[l] {
			t = sanitizeTerm(t)
			if t == "" {
				continue
			}
			out = append(out, expandedTerm{Text: t, Config: cfg,
				Prefix: !strings.Contains(t, " ") && utf8.RuneCountInString(t) >= prefixMinRunes})
		}
	}
	return out
}

// worthExpanding: a query with fewer than three letters (a tracking number, an amount, an IBAN) is
// searched as typed.
func worthExpanding(text string) bool {
	n := 0
	for _, r := range text {
		if unicode.IsLetter(r) {
			n++
		}
	}
	return n >= 3
}
