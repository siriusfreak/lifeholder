package i18n

import (
	"context"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shopspring/decimal"
	yaml "go.yaml.in/yaml/v3"
	"golang.org/x/text/feature/plural"
)

// Messages is a unit's keyed catalogue as written in Go: key → text. A key is lower-case words
// joined by dots or underscores ("page.valid_until"), every message has an en text. A plural
// message is a group of keys "<key>#<form>" with the CLDR forms (zero, one, two, few, many,
// other): #other is required and has en, and each locale has the forms its language uses (en: one,
// other; ru: one, few, many, other).
type Messages map[string]Text

// Bundle is a unit's catalogue (ADR 0009 §2).
type Bundle interface {
	// For returns the catalogue in loc, falling back along Chain(loc).
	For(loc Locale) Localizer
	// FromContext returns the catalogue in the caller's locale chain (WithLocale).
	FromContext(ctx context.Context) Localizer
}

// Localizer is a catalogue in one locale chain.
type Localizer interface {
	// T is the message key with its {name} placeholders filled from args. Values are written as
	// fmt.Print does; format money and dates first (Money, Date). An unknown placeholder stays
	// visible, so a missing argument is noticed; an unknown key answers the key.
	T(key string, args map[string]any) string
	// Plural is the plural message key for n: the CLDR form of n in the locale whose text is
	// used. args["n"] is n unless args sets it.
	Plural(key string, n int, args map[string]any) string
	// Money writes an amount in an ISO 4217 currency in the locale.
	Money(d decimal.Decimal, currency string) string
	// Date writes a date in the locale.
	Date(t time.Time, style Style) string
	// Locale is the locale asked for, the first of the chain.
	Locale() Locale
}

// Kind says whom a catalogue's texts are for.
type Kind int

const (
	// Interface texts are what a member reads in their own locale. Their coverage decides the
	// installation's locales (Registry.Locales).
	Interface Kind = iota
	// Document texts are for a third party (the share page, the export archive). Their languages
	// are the catalogue's own (Catalogue.Languages), never a member's UI locales.
	Document
)

func (k Kind) String() string {
	if k == Document {
		return "document"
	}
	return "interface"
}

// pluralForms are the CLDR plural form names, the key suffixes of a plural message.
var pluralForms = map[string]plural.Form{
	"zero": plural.Zero, "one": plural.One, "two": plural.Two, "few": plural.Few, "many": plural.Many,
	"other": plural.Other,
}

var (
	keyRe  = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,99}$`)
	unitRe = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,59}$`)
)

// Catalogue is a registered Messages: the texts of one unit, of one Kind, with the overlays added
// since. It implements Bundle; safe for concurrent use.
type Catalogue struct {
	unit string
	kind Kind
	reg  *Registry

	mu   sync.RWMutex
	msgs map[string]Text
	// keys are the message keys of the coverage: every plain key, and each plural group once
	// under its base key.
	keys []string
}

var _ Bundle = (*Catalogue)(nil)

func newCatalogue(unit string, kind Kind, m Messages, reg *Registry) (*Catalogue, error) {
	if !unitRe.MatchString(unit) {
		return nil, fmt.Errorf("i18n: unit %q must be lower-case letters, digits and . _ -", unit)
	}
	c := &Catalogue{unit: unit, kind: kind, reg: reg, msgs: map[string]Text{}}
	groups := map[string]bool{}
	for key, t := range m {
		base, form, isPlural := strings.Cut(key, "#")
		if !keyRe.MatchString(base) {
			return nil, fmt.Errorf("i18n: %s: key %q must be lower-case words joined by . _ -", unit, key)
		}
		if isPlural {
			if _, ok := pluralForms[form]; !ok {
				return nil, fmt.Errorf("i18n: %s: key %q: %q is not a CLDR plural form", unit, key, form)
			}
			groups[base] = true
		}
		// A plural form en does not use (ru's few, many) has no en text; every other message has.
		if !t.Has(Reference) && (!isPlural || form == "other") {
			return nil, fmt.Errorf("i18n: %s: key %q has no %s text", unit, key, Reference)
		}
		if len(t) == 0 {
			return nil, fmt.Errorf("i18n: %s: key %q has no text", unit, key)
		}
		cp := Text{}
		for l, s := range t {
			if p, err := Parse(string(l)); err != nil || p != l {
				return nil, fmt.Errorf("i18n: %s: key %q: %q is not a canonical locale", unit, key, l)
			}
			cp[l] = s
		}
		c.msgs[key] = cp
	}
	for base := range groups {
		if _, ok := c.msgs[base+"#other"]; !ok {
			return nil, fmt.Errorf("i18n: %s: plural message %q has no #other form", unit, base)
		}
		if _, ok := c.msgs[base]; ok {
			return nil, fmt.Errorf("i18n: %s: %q is both a message and a plural message", unit, base)
		}
	}
	for key := range c.msgs {
		base, form, isPlural := strings.Cut(key, "#")
		switch {
		case !isPlural:
			c.keys = append(c.keys, key)
		case form == "other":
			c.keys = append(c.keys, base)
		}
	}
	slices.Sort(c.keys)
	return c, nil
}

// Unit is the name the catalogue was registered under.
func (c *Catalogue) Unit() string { return c.unit }

// Kind is whom the catalogue's texts are for.
func (c *Catalogue) Kind() Kind { return c.kind }

// Keys are the catalogue's messages (a plural message once, under its base key), sorted.
func (c *Catalogue) Keys() []string { return slices.Clone(c.keys) }

// Text is the text of key ("" and false for an unknown key); a plural message is key#form.
func (c *Catalogue) Text(key string) (Text, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	t, ok := c.msgs[key]
	return t, ok
}

// has reports whether the message key (a plural one by its #other form) has a text in loc.
func (c *Catalogue) has(key string, loc Locale) bool {
	if t, ok := c.msgs[key]; ok {
		return t.Has(loc)
	}
	return c.msgs[key+"#other"].Has(loc)
}

// Coverage is the share of the catalogue's messages that have a text in loc itself, 0 to 1.
func (c *Catalogue) Coverage(loc Locale) float64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if len(c.keys) == 0 {
		return 1
	}
	n := 0
	for _, k := range c.keys {
		if c.has(k, loc) {
			n++
		}
	}
	return float64(n) / float64(len(c.keys))
}

// Missing are the messages without a text in loc itself, sorted.
func (c *Catalogue) Missing(loc Locale) []string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	var out []string
	for _, k := range c.keys {
		if !c.has(k, loc) {
			out = append(out, k)
		}
	}
	return out
}

// locales are the locales any message of the catalogue has, sorted.
func (c *Catalogue) locales() []Locale {
	c.mu.RLock()
	defer c.mu.RUnlock()
	seen := map[Locale]bool{}
	for _, t := range c.msgs {
		for l := range t {
			seen[l] = true
		}
	}
	out := make([]Locale, 0, len(seen))
	for l := range seen {
		out = append(out, l)
	}
	slices.Sort(out)
	return out
}

// Languages are the locales the catalogue covers to the registry's minimum coverage, en first:
// the languages a document catalogue may be rendered in (a share link's lang, an export's).
func (c *Catalogue) Languages() []Locale {
	min := c.minCoverage()
	var out []Locale
	for _, l := range c.locales() {
		if l == Reference || c.Coverage(l) >= min {
			out = append(out, l)
		}
	}
	return sortReferenceFirst(out)
}

// Has reports whether the catalogue may be rendered in loc (Languages contains it).
func (c *Catalogue) Has(loc Locale) bool { return slices.Contains(c.Languages(), loc) }

func (c *Catalogue) minCoverage() float64 {
	if c.reg == nil {
		return DefaultMinCoverage
	}
	return c.reg.MinCoverage()
}

// Overlay adds the texts of one locale to existing messages (step 2 of ADR 0009 §2: a unit's
// locales/<locale>.yaml). en stays in Go and cannot be overlaid; an unknown key is an error, so a
// renamed message does not keep a stale translation.
func (c *Catalogue) Overlay(loc Locale, texts map[string]string) error {
	if p, err := Parse(string(loc)); err != nil || p != loc {
		return fmt.Errorf("i18n: %s: overlay locale %q is not a canonical locale", c.unit, loc)
	}
	if loc == Reference {
		return fmt.Errorf("i18n: %s: the %s texts live in Go, not in an overlay", c.unit, Reference)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for key := range texts {
		if _, ok := c.msgs[key]; !ok {
			return fmt.Errorf("i18n: %s: overlay %s: unknown key %q", c.unit, loc, key)
		}
	}
	for key, s := range texts {
		t := Text{}
		for l, v := range c.msgs[key] {
			t[l] = v
		}
		t[loc] = s
		c.msgs[key] = t
	}
	return nil
}

// LoadOverlays reads every <locale>.yaml of dir in fsys (a flat map of key: text) as an Overlay.
func (c *Catalogue) LoadOverlays(fsys fs.FS, dir string) error {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return fmt.Errorf("i18n: %s: overlays: %w", c.unit, err)
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || path.Ext(name) != ".yaml" {
			continue
		}
		loc, err := Parse(strings.TrimSuffix(name, ".yaml"))
		if err != nil || string(loc) != strings.TrimSuffix(name, ".yaml") {
			return fmt.Errorf("i18n: %s: overlay file %s is not named <locale>.yaml", c.unit, name)
		}
		raw, err := fs.ReadFile(fsys, path.Join(dir, name))
		if err != nil {
			return fmt.Errorf("i18n: %s: overlay %s: %w", c.unit, name, err)
		}
		var texts map[string]string
		if err := yaml.Unmarshal(raw, &texts); err != nil {
			return fmt.Errorf("i18n: %s: overlay %s: %w", c.unit, name, err)
		}
		if err := c.Overlay(loc, texts); err != nil {
			return err
		}
	}
	return nil
}

// For implements Bundle.
func (c *Catalogue) For(loc Locale) Localizer { return localizer{c: c, chain: Chain(loc)} }

// FromContext implements Bundle.
func (c *Catalogue) FromContext(ctx context.Context) Localizer {
	return localizer{c: c, chain: ChainFrom(ctx)}
}

// ForChain returns the catalogue along a chain built by Chain (a document's language, then the
// pack's legal language).
func (c *Catalogue) ForChain(chain []Locale) Localizer {
	if len(chain) == 0 {
		chain = Chain()
	}
	return localizer{c: c, chain: chain}
}

type localizer struct {
	c     *Catalogue
	chain []Locale
}

func (l localizer) Locale() Locale { return l.chain[0] }

func (l localizer) T(key string, args map[string]any) string {
	l.c.mu.RLock()
	t, ok := l.c.msgs[key]
	l.c.mu.RUnlock()
	if !ok {
		return key
	}
	return Interpolate(t.PickChain(l.chain), args)
}

func (l localizer) Plural(key string, n int, args map[string]any) string {
	if _, ok := args["n"]; !ok {
		with := make(map[string]any, len(args)+1)
		for k, v := range args {
			with[k] = v
		}
		with["n"] = n
		args = with
	}
	l.c.mu.RLock()
	defer l.c.mu.RUnlock()
	for _, loc := range l.chain {
		forms := pluralFormNames(PluralForm(loc, n))
		for _, f := range forms {
			if t, ok := l.c.msgs[key+"#"+f]; ok {
				if s, ok := t[loc]; ok {
					return Interpolate(s, args)
				}
			}
		}
	}
	return key // not a plural message: every registered one has an en #other form
}

func (l localizer) Money(d decimal.Decimal, currency string) string {
	return Money(d, currency, l.Locale())
}

func (l localizer) Date(t time.Time, style Style) string { return Date(t, style, l.Locale()) }

// pluralFormNames are the key suffixes to try for a form: the form itself, then other.
func pluralFormNames(f plural.Form) []string {
	name := "other"
	for k, v := range pluralForms {
		if v == f {
			name = k
		}
	}
	if name == "other" {
		return []string{"other"}
	}
	return []string{name, "other"}
}

// PluralForm is the CLDR cardinal plural form of the integer n in loc's language ("few" for 3 in
// ru, "other" for 3 in en).
func PluralForm(loc Locale, n int) plural.Form {
	if n < 0 {
		n = -n
	}
	return plural.Cardinal.MatchPlural(loc.Tag(), n%10_000_000, 0, 0, 0, 0)
}

var placeholderRe = regexp.MustCompile(`\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// Interpolate replaces the {name} placeholders of s with args (fmt.Print form); an unknown one stays
// as it is, as in the web's interpolate.
func Interpolate(s string, args map[string]any) string {
	if len(args) == 0 || !strings.Contains(s, "{") {
		return s
	}
	return placeholderRe.ReplaceAllStringFunc(s, func(m string) string {
		v, ok := args[m[1:len(m)-1]]
		if !ok {
			return m
		}
		return fmt.Sprint(v)
	})
}
