package llm

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// The redaction layer's recognisers by origin (ADR 0002 §5, ADR 0004 §2-3):
//
//   - the core's (coreRecognizers): IBAN, payment cards, machine-readable zones and international
//     phone numbers, which are the same everywhere, and the English words of the label-driven ones
//     (coreLexicon);
//   - a country pack's (RegisterPack, from the pack's init like pack.Register): the national
//     identifiers with their check digits (the German Steuer-ID and Versicherungsnummer) and the
//     pack's words (German document labels, national phone shapes);
//   - a language's (RegisterLanguage; the core hands in data/lang/<tag>/redact.yaml with
//     RegisterLanguages when lifeholder/data/lang loads): the
//     words that language labels identifiers with, whatever the country (the Russian labels of
//     passports and tax numbers, ADR 0004 §3). A German household with Russian-speaking members
//     keeps them without a "Russian pack".
//
// A household's set is the core, its pack and its content languages (RecognizersFor, through
// Provider.UseLocality). Without a household, or when its settings cannot be read, every
// recogniser of every compiled pack and every language masks (DefaultRecognizers): the layer
// fails closed, as it does for the members' switches.

// Match is one identifier a recogniser found: its byte span in the text, the value without
// separators (equal values share one placeholder) and the non-identifying part the placeholder
// keeps (an IBAN's country).
type Match struct {
	Start, End int
	Norm, Hint string
}

// Recognizer finds the identifiers of one class in a text, reading the labels and shapes of the
// active lexicons from w.
type Recognizer interface {
	Class() Class
	Find(s string, w *Words) []Match
}

type recognizerFunc struct {
	class Class
	find  func(s string, w *Words) []Match
}

func (r recognizerFunc) Class() Class                    { return r.class }
func (r recognizerFunc) Find(s string, w *Words) []Match { return r.find(s, w) }

// NewRecognizer is a Recognizer of class c over find.
func NewRecognizer(c Class, find func(s string, w *Words) []Match) Recognizer {
	return recognizerFunc{class: c, find: find}
}

// Lexicon is what a pack or a language contributes to the label-driven recognisers: regular
// expressions (RE2, matched case-insensitively) of the words that label an identifier, and the
// shapes printed after such a label.
type Lexicon struct {
	// Labels name an identifier of the class, by class: tax_id (a label within 48 bytes before
	// the number), id_document (the label right before the serial) and phone (right before the
	// number).
	Labels map[Class][]string
	// NumberWords are the words between a document label and its serial ("Nr.", "number").
	NumberWords []string
	// DocumentValues are the shapes of a document serial after its label, besides the core's
	// letters and digits (6-10 of them).
	DocumentValues []string
	// PhoneNational are national phone numbers, masked after a phone label (an opening bracket
	// right before one is masked with it).
	PhoneNational []string
	// PhoneBracket are numbers with the area code in brackets, masked after a phone label.
	PhoneBracket []string
}

// patterns lists every pattern of l with what it is.
func (l Lexicon) patterns() map[string][]string {
	out := map[string][]string{"number words": l.NumberWords, "document values": l.DocumentValues,
		"national phone shapes": l.PhoneNational, "bracketed phone shapes": l.PhoneBracket}
	for c, ls := range l.Labels {
		out["labels of "+string(c)] = ls
	}
	return out
}

// Check reports a label of an unknown class and a pattern that does not compile.
func (l Lexicon) Check() error {
	var errs []error
	for c := range l.Labels {
		if !c.Valid() {
			errs = append(errs, fmt.Errorf("labels of an unknown class %q", c))
		}
	}
	for what, ps := range l.patterns() {
		for _, p := range ps {
			if p == "" {
				errs = append(errs, fmt.Errorf("%s: an empty pattern", what))
				continue
			}
			if _, err := regexp.Compile(p); err != nil {
				errs = append(errs, fmt.Errorf("%s: %q: %w", what, p, err))
			}
		}
	}
	return errors.Join(errs...)
}

// merge appends o's words to l's, l's first.
func (l Lexicon) merge(o Lexicon) Lexicon {
	out := Lexicon{Labels: map[Class][]string{}}
	for _, src := range []Lexicon{l, o} {
		for c, ls := range src.Labels {
			out.Labels[c] = append(out.Labels[c], ls...)
		}
		out.NumberWords = append(out.NumberWords, src.NumberWords...)
		out.DocumentValues = append(out.DocumentValues, src.DocumentValues...)
		out.PhoneNational = append(out.PhoneNational, src.PhoneNational...)
		out.PhoneBracket = append(out.PhoneBracket, src.PhoneBracket...)
	}
	return out
}

// coreLexicon is the core's words: English, the reference language, and what no language owns.
var coreLexicon = Lexicon{
	Labels: map[Class][]string{
		ClassTaxID: {`tax\s?(?:id|identification)`, `\btin\b`},
		ClassIDDocument: {`document\s+(?:no\.?|number)`, `residence\s+permit(?:\s+(?:no\.?|number))?`,
			`id\s+card(?:\s+(?:no\.?|number))?`, `passport(?:[- ]?(?:no\.?|number))?`},
		ClassPhone: {`tel\.?`, `phone`, `mobile`, `fax`, `whatsapp`, `signal`, `☎`, `📞`},
	},
	NumberWords:  []string{`no`, `number`},
	PhoneBracket: []string{`\([0-9]{2,5}\) ?[0-9]{2,4}(?:[ .-]?[0-9]{2,4}){0,3}`},
}

// documentSerial is the core's shape of a document serial: letters and digits (C01X00T47).
const documentSerial = `[A-Z0-9]{6,10}`

// Words are the compiled labels and shapes of a recogniser set's lexicons, which its recognisers
// read. Every method answers nil (or false) when no lexicon gave the class any.
type Words struct {
	near, before  map[Class]*regexp.Regexp
	docLabels     *regexp.Regexp
	docValue      *regexp.Regexp
	phoneNational *regexp.Regexp
	phoneBracket  *regexp.Regexp
}

func alternation(ps []string) string {
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return strings.Join(out, "|")
}

// compileWords builds the Words of l, which Check has passed.
func compileWords(l Lexicon) *Words {
	w := &Words{near: map[Class]*regexp.Regexp{}, before: map[Class]*regexp.Regexp{}}
	for c, ls := range l.Labels {
		if len(ls) == 0 {
			continue
		}
		alt := alternation(ls)
		w.near[c] = regexp.MustCompile(`(?i)(` + alt + `)`)
		w.before[c] = regexp.MustCompile(`(?i)(` + alt + `)\s*[:.]?\s*(?:\(\s*)?$`)
	}
	if ls := l.Labels[ClassIDDocument]; len(ls) > 0 {
		w.docLabels = regexp.MustCompile(`(?i)` + alternation(ls))
	}
	words := ""
	if len(l.NumberWords) > 0 {
		words = `(?:(?i:` + alternation(l.NumberWords) + `)\.?[\s:#№.\-]*)?`
	}
	w.docValue = regexp.MustCompile(`^[\s:#№.\-]*` + words + `(` + alternation(append([]string{documentSerial}, l.DocumentValues...)) + `)\b`)
	if len(l.PhoneNational) > 0 {
		w.phoneNational = regexp.MustCompile(`(?:` + alternation(l.PhoneNational) + `)`)
	}
	if len(l.PhoneBracket) > 0 {
		w.phoneBracket = regexp.MustCompile(`(?:` + alternation(l.PhoneBracket) + `)`)
	}
	return w
}

// LabelNear reports whether a label of class c is within window bytes before start (a run of
// whitespace counts as one space).
func (w *Words) LabelNear(c Class, s string, start, window int) bool {
	return w != nil && labelBefore(s, start, window, w.near[c])
}

// LabelRightBefore reports whether a label of class c ends right before start, followed by at most
// a colon or dot and an opening bracket, within window bytes.
func (w *Words) LabelRightBefore(c Class, s string, start, window int) bool {
	return w != nil && labelBefore(s, start, window, w.before[c])
}

// DocumentLabels matches the document labels anywhere in a text; nil for none.
func (w *Words) DocumentLabels() *regexp.Regexp {
	if w == nil {
		return nil
	}
	return w.docLabels
}

// DocumentValue matches the serial right after a document label (its first group).
func (w *Words) DocumentValue() *regexp.Regexp {
	if w == nil {
		return compileWords(Lexicon{}).docValue
	}
	return w.docValue
}

// PhoneNational matches the national phone shapes; nil for none.
func (w *Words) PhoneNational() *regexp.Regexp {
	if w == nil {
		return nil
	}
	return w.phoneNational
}

// PhoneBracket matches the bracketed phone shapes; nil for none.
func (w *Words) PhoneBracket() *regexp.Regexp {
	if w == nil {
		return nil
	}
	return w.phoneBracket
}

// Recognizers is the set one request is masked with: recognisers by class, in Classes' order
// (core first, then the pack's), and the words of their lexicons.
type Recognizers struct {
	key     string
	byClass [][]Recognizer
	words   *Words
}

// Key names the set's origins: "core+de+ru", "all".
func (rs *Recognizers) Key() string { return rs.key }

func newRecognizers(key string, recs []Recognizer, lx Lexicon) *Recognizers {
	rs := &Recognizers{key: key, byClass: make([][]Recognizer, len(Classes)), words: compileWords(lx)}
	for _, r := range recs {
		if i := slices.Index(Classes, r.Class()); i >= 0 {
			rs.byClass[i] = append(rs.byClass[i], r)
		}
	}
	return rs
}

// Found is one identifier Find found.
type Found struct {
	Start, End int
	Class      Class
	Norm, Hint string
}

// Find finds every identifier of s with rs (nil: DefaultRecognizers), earlier classes first and
// without overlaps, in text order: what the redaction layer would mask (tests and corpora).
func Find(s string, rs *Recognizers) []Found {
	if rs == nil {
		rs = DefaultRecognizers()
	}
	var out []Found
	for _, sp := range rs.spans(s) {
		out = append(out, Found{Start: sp.start, End: sp.end, Class: sp.class, Norm: sp.norm, Hint: sp.hint})
	}
	return out
}

// Locality is what decides a household's recognisers: its country pack ("" for none) and its
// content languages (ADR 0009 §1).
type Locality struct {
	Pack      string
	Languages []string
}

// registry holds the packs' and languages' contributions of this binary.
var registry = struct {
	mu    sync.RWMutex
	packs map[string]packRecognizers
	langs map[string]Lexicon
	sets  map[string]*Recognizers
}{packs: map[string]packRecognizers{}, langs: map[string]Lexicon{}, sets: map[string]*Recognizers{}}

type packRecognizers struct {
	lexicon Lexicon
	recs    []Recognizer
}

var rePackID = regexp.MustCompile(`^[a-z]{2}$`)

// RegisterPack registers the recognisers and words of the country pack id (its init, as
// pack.Register: a pack's recognisers must mask before the pack is enabled, and in a process that
// never enables one, so the layer can fail closed). Only a household whose pack is id gets them
// (RecognizersFor), and DefaultRecognizers has every pack's. It panics on a malformed id, a
// second registration, a recogniser of an unknown class or a lexicon Check refuses.
func RegisterPack(id string, lx Lexicon, recs ...Recognizer) {
	if !rePackID.MatchString(id) {
		panic(fmt.Sprintf("llm.RegisterPack: pack id %q", id))
	}
	if err := lx.Check(); err != nil {
		panic(fmt.Sprintf("llm.RegisterPack(%s): %v", id, err))
	}
	for _, r := range recs {
		if r == nil || !r.Class().Valid() {
			panic(fmt.Sprintf("llm.RegisterPack(%s): a recogniser without a known class", id))
		}
	}
	registry.mu.Lock()
	defer registry.mu.Unlock()
	if _, dup := registry.packs[id]; dup {
		panic("llm.RegisterPack: pack " + id + " registered twice")
	}
	registry.packs[id] = packRecognizers{lexicon: lx, recs: slices.Clone(recs)}
	clear(registry.sets)
}

var reLangTag = regexp.MustCompile(`^[a-z]{2,3}$`)

// RegisterLanguage registers the words of language tag (a language code without a country): the
// core does it for every data/lang/<tag>/redact.yaml (RegisterLanguages). It panics on a malformed tag, a second
// registration or a lexicon Check refuses.
func RegisterLanguage(tag string, lx Lexicon) {
	if !reLangTag.MatchString(tag) {
		panic(fmt.Sprintf("llm.RegisterLanguage: language %q", tag))
	}
	if err := lx.Check(); err != nil {
		panic(fmt.Sprintf("llm.RegisterLanguage(%s): %v", tag, err))
	}
	registry.mu.Lock()
	defer registry.mu.Unlock()
	if _, dup := registry.langs[tag]; dup {
		panic("llm.RegisterLanguage: language " + tag + " registered twice")
	}
	registry.langs[tag] = lx
	clear(registry.sets)
}

// RegisteredPacks lists the packs with recognisers, sorted.
func RegisteredPacks() []string {
	registry.mu.RLock()
	defer registry.mu.RUnlock()
	return slices.Sorted(maps.Keys(registry.packs))
}

// RegisteredLanguages lists the languages with words, sorted.
func RegisteredLanguages() []string {
	registry.mu.RLock()
	defer registry.mu.RUnlock()
	return slices.Sorted(maps.Keys(registry.langs))
}

// DefaultRecognizers is every recogniser and every word this binary has: the core's, every
// registered pack's (by id) and every registered language's (by tag). The layer masks with it when
// it cannot tell the household's locality.
func DefaultRecognizers() *Recognizers {
	registry.mu.RLock()
	packs, langs := slices.Sorted(maps.Keys(registry.packs)), slices.Sorted(maps.Keys(registry.langs))
	registry.mu.RUnlock()
	return recognizerSet("all", packs, langs)
}

// RecognizersFor is the set of a household of loc: the core's, its pack's (none for a pack without
// recognisers) and the words of its content languages that have any, in their order.
func RecognizersFor(loc Locality) *Recognizers {
	var packs []string
	if loc.Pack != "" {
		packs = []string{loc.Pack}
	}
	return recognizerSet("", packs, loc.Languages)
}

// recognizerSet builds (once, cached) the set of the packs and languages that are registered; key
// "" names it by its origins.
func recognizerSet(key string, packs, langs []string) *Recognizers {
	registry.mu.RLock()
	var usedPacks, usedLangs []string
	for _, p := range packs {
		if _, ok := registry.packs[p]; ok && !slices.Contains(usedPacks, p) {
			usedPacks = append(usedPacks, p)
		}
	}
	for _, l := range langs {
		if _, ok := registry.langs[l]; ok && !slices.Contains(usedLangs, l) {
			usedLangs = append(usedLangs, l)
		}
	}
	if key == "" {
		key = strings.Join(append(append([]string{"core"}, usedPacks...), usedLangs...), "+")
	}
	// The cache names the packs and the languages apart: a pack id and a language code can be the
	// same two letters (the pack nl, the language nl), and «core+nl» would name both sets.
	cacheKey := key + "|" + strings.Join(usedPacks, ",") + "|" + strings.Join(usedLangs, ",")
	if rs, ok := registry.sets[cacheKey]; ok {
		registry.mu.RUnlock()
		return rs
	}
	// The pack's words come first, then the core's, then the languages': a document label of the
	// pack wins over the core's at the same place (the German «Pass-Nr.» over «passport»).
	recs := slices.Clone(coreRecognizers)
	lx := Lexicon{}
	for _, p := range usedPacks {
		lx = lx.merge(registry.packs[p].lexicon)
		recs = append(recs, registry.packs[p].recs...)
	}
	lx = lx.merge(coreLexicon)
	for _, l := range usedLangs {
		lx = lx.merge(registry.langs[l])
	}
	registry.mu.RUnlock()
	rs := newRecognizers(key, recs, lx)
	registry.mu.Lock()
	if prev, ok := registry.sets[cacheKey]; ok {
		rs = prev
	} else {
		registry.sets[cacheKey] = rs
	}
	registry.mu.Unlock()
	return rs
}
