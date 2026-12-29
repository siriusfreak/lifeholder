package residencelaw

import (
	"slices"
	"sort"
	"strings"
	"unicode"
)

// Scripts are the transliterations of a document's own script into Latin letters, by which names
// on documents, in the register and in calendar entries are matched: a passport prints a name in
// its country's script beside the Latin line. Each registers itself (RegisterScript); the Cyrillic
// one is the optional ru add-on's (addon_ru.go).
var scripts []Script

// Script is a transliteration of one script into Latin letters, with the passport wording of the
// countries that write in it.
type Script struct {
	// Name names it ("cyrillic").
	Name string
	// Class is the regular-expression class of its letters (`\p{Cyrillic}`).
	Class string
	// Latin writes s in Latin letters (letters of other scripts unchanged).
	Latin func(s string) string
	// PassportWords, ExpiryLabels and GivenNamesLabels are a passport's own words for "passport",
	// "date of expiry" and "given names" in the countries that write in it.
	PassportWords    []string
	ExpiryLabels     []string
	GivenNamesLabels []string
}

// RegisterScript adds s (from an init).
func RegisterScript(s Script) { scripts = append(scripts, s) }

// Scripts are the registered scripts.
func Scripts() []Script { return slices.Clone(scripts) }

// Transliterate writes s in Latin letters by every registered script.
func Transliterate(s string) string {
	for _, sc := range scripts {
		s = sc.Latin(s)
	}
	return s
}

var umlauts = strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "ß", "ss", "é", "e", "è", "e")

// NameTokens are a name's lower-case Latin words of at least three letters, sorted.
func NameTokens(name string) []string {
	s := umlauts.Replace(strings.ToLower(Transliterate(name)))
	f := strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) })
	var out []string
	for _, w := range f {
		if len([]rune(w)) >= 3 && !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	sort.Strings(out)
	return out
}

// SameName says whether two names are one person: two common words, or the single word of the shorter.
func SameName(a, b string) bool {
	ta, tb := NameTokens(a), NameTokens(b)
	if len(ta) == 0 || len(tb) == 0 {
		return false
	}
	common := 0
	for _, w := range ta {
		if slices.Contains(tb, w) {
			common++
		}
	}
	return common >= 2 || (common == 1 && (len(ta) == 1 || len(tb) == 1))
}

// Truncate cuts s to n runes.
func Truncate(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n])
}
