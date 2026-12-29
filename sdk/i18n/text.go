package i18n

// Text is one text in several locales; EN is required (the coverage test of archtest checks every
// literal, and RU too while Russian is maintained). A Text literal names its locales with the
// constants: i18n.Text{i18n.RU: "Срок", i18n.EN: "Deadline"}.
type Text map[Locale]string

// Pick returns t in loc along the fallback chain of loc (Chain): loc, its language, en. An entry
// that is present answers even when it is empty, so {ru, en} picks exactly as the helpers
// pick(locale, ru, en) did: ru for "ru", en for anything else. "" when t has none of the chain
// (a text without en).
func (t Text) Pick(loc Locale) string { return t.PickChain(Chain(loc)) }

// PickChain returns the entry of the first locale of chain that t has, "" for none. Pass a chain
// built by Chain, so it ends in en.
func (t Text) PickChain(chain []Locale) string {
	v, _ := pickFrom(t, chain)
	return v
}

// Has reports whether t has an entry for loc itself (no fallback).
func (t Text) Has(loc Locale) bool {
	_, ok := t[loc]
	return ok
}

// Variants is a value in several locales, the generic form of Text for a struct of texts (a
// finding's title and detail together). The codemod turns a struct type {ru, en T} into
// Variants[T].
type Variants[T any] map[Locale]T

// Pick returns v in loc along the fallback chain of loc, like Text.Pick; the zero T when v has none
// of the chain.
func (v Variants[T]) Pick(loc Locale) T { return v.PickChain(Chain(loc)) }

// PickChain returns the entry of the first locale of chain that v has, the zero T for none.
func (v Variants[T]) PickChain(chain []Locale) T {
	x, _ := pickFrom(v, chain)
	return x
}

func pickFrom[M ~map[Locale]T, T any](m M, chain []Locale) (T, bool) {
	for _, l := range chain {
		if x, ok := m[l]; ok {
			return x, true
		}
	}
	var zero T
	return zero, false
}
