package i18n

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"golang.org/x/text/language"
)

// Locale is a BCP 47 tag: a language (ISO 639, two or three letters) and an optional region (ISO
// 3166-1 alpha-2), "en", "ru", "nl-BE". The database stores it as text with the shape of Shape.
type Locale string

// The locales the core ships texts for.
const (
	// EN is the reference locale: every text has it, every chain ends in it.
	EN Locale = "en"
	// RU is maintained: the coverage test requires it next to EN.
	RU Locale = "ru"
	// DE is the legal language of the German pack and the default of documents for German
	// recipients (share page, export archive).
	DE Locale = "de"
)

// Reference is the locale every text must have and every fallback chain ends in.
const Reference = EN

// Shape is the form of a stored locale (users.locale, households.locale_default,
// share_bundles.lang, export_runs.lang CHECKs).
const Shape = `^[a-z]{2,3}(-[A-Z]{2})?$`

// LanguageShape is the form of a language without a region (households.content_languages).
const LanguageShape = `^[a-z]{2,3}$`

var (
	shapeRe    = regexp.MustCompile(Shape)
	languageRe = regexp.MustCompile(LanguageShape)
)

// ErrLocale is the error class of Parse and ParseLanguage.
var ErrLocale = errors.New("i18n: not a locale")

// Parse returns s as a canonical locale: the language lower-cased, the region upper-cased, a
// deprecated language code replaced by its current one ("iw" is "he"). It refuses anything that
// is not a language with an optional country, or a language x/text does not know.
func Parse(s string) (Locale, error) {
	s = strings.TrimSpace(s)
	lang, region, hasRegion := strings.Cut(s, "-")
	lang = strings.ToLower(lang)
	if hasRegion {
		region = strings.ToUpper(region)
	}
	cand := lang
	if hasRegion {
		cand += "-" + region
	}
	if !shapeRe.MatchString(cand) {
		return "", fmt.Errorf("%w: %q must be a language code with an optional country (en, nl-BE)", ErrLocale, s)
	}
	base, err := language.ParseBase(lang)
	if err != nil || base.String() == "und" {
		return "", fmt.Errorf("%w: %q is not a language code", ErrLocale, s)
	}
	out := canonicalBase(base)
	if hasRegion {
		r, err := language.ParseRegion(region)
		if err != nil || !r.IsCountry() || r.Canonicalize().String() != region {
			return "", fmt.Errorf("%w: %q is not a country code", ErrLocale, region)
		}
		out += "-" + region
	}
	return Locale(out), nil
}

// MustParse is Parse for literals; it panics on an error.
func MustParse(s string) Locale {
	l, err := Parse(s)
	if err != nil {
		panic(err)
	}
	return l
}

// ParseLanguage returns s as a canonical language without a region ("de", "ru"): a content
// language of a household (ADR 0009 §1).
func ParseLanguage(s string) (Locale, error) {
	l, err := Parse(s)
	if err != nil {
		return "", err
	}
	if !languageRe.MatchString(string(l)) {
		return "", fmt.Errorf("%w: %q must be a language code without a country (de, ru)", ErrLocale, s)
	}
	return l, nil
}

// canonicalBase is the current code of a language ("iw" → "he").
func canonicalBase(b language.Base) string {
	t, err := language.Compose(b)
	if err != nil {
		return b.String()
	}
	cb, _ := language.Deprecated.Canonicalize(t)
	if base, conf := cb.Base(); conf != language.No {
		return base.String()
	}
	return b.String()
}

// Valid reports whether l has the stored shape. It says nothing about whether texts exist for it;
// Registry.Supports does.
func (l Locale) Valid() bool { return shapeRe.MatchString(string(l)) }

// Language is l without its region: "nl" for "nl-BE", l itself when it has none.
func (l Locale) Language() Locale {
	if lang, _, ok := strings.Cut(string(l), "-"); ok {
		return Locale(lang)
	}
	return l
}

// Tag is l as an x/text language tag (language.Und for an invalid l).
func (l Locale) Tag() language.Tag {
	t, err := language.Parse(string(l))
	if err != nil {
		return language.Und
	}
	return t
}

// String implements fmt.Stringer.
func (l Locale) String() string { return string(l) }

// Chain is the fallback chain of ADR 0009 §1 over the locales in order: each one, then its
// language, then the reference locale en; empty entries are skipped and repeats dropped. The
// caller passes the user's locale and then the household's locale_default, or a document's
// language and then the pack's legal language.
func Chain(locales ...Locale) []Locale {
	out := make([]Locale, 0, 2*len(locales)+1)
	add := func(l Locale) {
		if l == "" {
			return
		}
		for _, x := range out {
			if x == l {
				return
			}
		}
		out = append(out, l)
	}
	for _, l := range locales {
		add(l)
		add(l.Language())
	}
	add(Reference)
	return out
}
