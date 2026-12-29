package residencelaw

import (
	"strings"
	"unicode"
)

// The Russian passport handling: the Cyrillic transliteration of names (ICAO 9303 style, as Russian
// passports print the Latin line) and a Russian passport's own words. Owner decision 14 (roadmap
// §13) puts it into an optional "ru" add-on unit, not into the German pack and not into the core.
// That unit does not exist yet; until it does, this file is the seam: it registers the script like
// any add-on would (RegisterScript), the German residence law reads passports with whatever
// scripts are registered, and moving the add-on out is deleting this file and registering the same
// Script from the unit. Without it a Russian passport is still read from its Latin and MRZ lines.
//
// Mind the order when it moves: the German parser (packs/de/regimes/permits) compiles its passport
// patterns from Scripts() at its package initialisation, so a script registered by a package Go
// initialises later is silently ignored. The unit must register before that package initialises
// (an import of the unit by the pack, or by this package), or the parser must build its patterns on
// first use instead.

var cyr = map[rune]string{'а': "a", 'б': "b", 'в': "v", 'г': "g", 'д': "d", 'е': "e", 'ё': "e", 'ж': "zh", 'з': "z",
	'и': "i", 'й': "i", 'к': "k", 'л': "l", 'м': "m", 'н': "n", 'о': "o", 'п': "p", 'р': "r", 'с': "s", 'т': "t",
	'у': "u", 'ф': "f", 'х': "kh", 'ц': "ts", 'ч': "ch", 'ш': "sh", 'щ': "shch", 'ъ': "", 'ы': "y", 'ь': "", 'э': "e",
	'ю': "iu", 'я': "ia"}

// translitCyrillic writes Cyrillic in Latin letters (ICAO 9303 style, as Russian passports do).
func translitCyrillic(s string) string {
	var b strings.Builder
	for _, r := range s {
		l := unicode.ToLower(r)
		if t, ok := cyr[l]; ok {
			if unicode.IsUpper(r) && t != "" {
				t = strings.ToUpper(t[:1]) + t[1:]
			}
			b.WriteString(t)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// AddonRU is the ru add-on's script.
var AddonRU = Script{Name: "cyrillic", Class: `\p{Cyrillic}`, Latin: translitCyrillic,
	PassportWords: []string{"паспорт"}, ExpiryLabels: []string{"Дата окончания срока действия"}, GivenNamesLabels: []string{"Имя"}}

func init() { RegisterScript(AddonRU) }
