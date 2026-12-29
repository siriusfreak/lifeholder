// Package i18nfix is the fixture of lhcodemod i18n: every shape the rewrite converts, and the ones
// it must leave alone. Its test compares Render with render.golden, before the rewrite and after.
package i18nfix

import (
	"fmt"
	"strings"
)

const localeRU = "ru"

// pick is a helper of the usual form.
func pick(locale, ru, en string) string {
	if locale != "ru" {
		return en
	}
	return ru
}

// tr compares the other way, with the arguments in another order.
func tr(en, ru, loc string) string {
	if loc == localeRU {
		return ru
	}
	return en
}

// keep is also used as a value: its calls convert, the helper stays.
func keep(locale, ru, en string) string {
	if locale != "ru" {
		return en
	}
	return ru
}

var keepFn = keep

// side's one call reads its locale with side effects next to a call: left alone.
func side(locale, ru, en string) string {
	if locale != "ru" {
		return en
	}
	return ru
}

// tagged is also called from a file this build leaves out (build tags): its calls here convert, the
// helper stays.
func tagged(locale, ru, en string) string {
	if locale != "ru" {
		return en
	}
	return ru
}

// notPick returns ru by default: not the shape (Pick answers en for other locales).
func notPick(locale, ru, en string) string {
	if locale == "en" {
		return en
	}
	return ru
}

type text struct{ Title, Detail string }

// texts is a finding's title and detail in both languages.
type texts struct{ ru, en text }

var findings = map[string]texts{
	"a": {
		ru: text{"Срок {deadline}", "Подробно"},
		en: text{"Due {deadline}", "In detail"},
	},
	"b": {en: text{"B", "b"}, ru: text{"Б", "б"}},
}

var positional = texts{text{"П", "п"}, text{"P", "p"}}

type phrase struct{ ru, en string }

var phrases = []phrase{{ru: "раз", en: "once"}, {"два", "twice"}}

// partial leaves a field out in a literal: reads convert, the selection stays indexed.
type partial struct{ ru, en string }

var partials = map[string]partial{"x": {en: "only en"}}

// written has a field assigned: left alone (a map would share what the struct copied).
type written struct{ ru, en string }

// printed goes to fmt: left alone (fmt would print a map).
type printed struct{ ru, en string }

var calls int

func next() string {
	calls++
	return "ru"
}

// Render is every text in locale.
func Render(locale string, n int) []string {
	var out []string
	out = append(out, pick(locale, "Срок", "Deadline"))
	out = append(out, pick(locale,
		fmt.Sprintf("через %d дн.", n),
		fmt.Sprintf("in %d days", n)))
	out = append(out, tr("Hello", "Привет", locale))
	out = append(out, pick(locale, pick(locale, "вложенный", "nested"), "outer"))
	out = append(out, keep(locale, "держать", "keep"), keepFn(locale, "значение", "value"))
	out = append(out, side(next(), "побочный", fmt.Sprint("side")))
	out = append(out, notPick(locale, "по умолчанию", "default"))
	out = append(out, tagged(locale, "метка", "tag"))

	t := findings["a"]
	tx := t.ru
	if locale != localeRU {
		tx = t.en
	}
	out = append(out, tx.Title, tx.Detail)
	b := findings["b"].en
	out = append(out, b.Title, strings.ToUpper(findings["b"].ru.Detail))
	q := positional.en
	if locale == "ru" {
		q = positional.ru
	}
	out = append(out, q.Title)
	for _, ph := range phrases {
		w := ph.ru
		if locale != "ru" {
			w = ph.en
		}
		out = append(out, w)
	}
	pt := partials["x"]
	v := pt.ru
	if locale != "ru" {
		v = pt.en
	}
	out = append(out, "["+v+"]")

	out = append(out, map[bool]string{true: "your spouse", false: "супругу"}[locale != "ru"])
	out = append(out, map[bool]string{false: "ru first", true: "en second"}[locale != localeRU])
	out = append(out, map[bool]string{true: "one", false: "many"}[n == 1])
	// In the header of an if or a switch the literal goes in parentheses (the composite literal
	// ambiguity): without them the rewrite would not parse.
	if h := pick(locale, "заголовок", "header"); h != "" {
		out = append(out, h)
	}
	switch map[bool]string{true: "en", false: "ru"}[locale != "ru"] {
	case "ru":
		out = append(out, "switch ru")
	default:
		out = append(out, "switch en")
	}

	var wr written
	wr.ru = "р"
	wr.en = "w"
	out = append(out, wr.ru, wr.en)
	pr := printed{ru: "п", en: "p"}
	out = append(out, fmt.Sprint(pr), pr.en)
	return out
}
