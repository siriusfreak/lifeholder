package export

import (
	"fmt"
	"slices"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
)

// archive is the export's document catalogue: the archive's own words besides the README and the
// column labels (whose languages it keeps in step, readme_test). Its languages (Langs) are the
// languages an archive may be written in.
var archive = i18n.RegisterDocument("export", i18n.Messages{
	"cell.yes": {i18n.DE: "ja", i18n.EN: "yes", i18n.RU: "да"},
	"cell.no":  {i18n.DE: "nein", i18n.EN: "no", i18n.RU: "нет"},
})

// Langs are the archive languages (CSV headers, the README order), the default first: every archive
// carries a README in each.
var Langs = archiveLangs()

func archiveLangs() []string {
	out := []string{string(DefaultLang)}
	for _, l := range archive.Languages() {
		if l != DefaultLang {
			out = append(out, string(l))
		}
	}
	slices.Sort(out[1:])
	return out
}

// ParseLang returns an archive language as the canonical tag, DefaultLang for "", ErrInvalid
// (lang) for one the archive has no texts in.
func ParseLang(s string) (string, error) {
	if s == "" {
		return string(DefaultLang), nil
	}
	l, err := i18n.Parse(s)
	if err != nil || !archive.Has(l) {
		return "", fmt.Errorf("%w: lang", ErrInvalid)
	}
	return string(l), nil
}

// langChain is the fallback chain of an archive language: lang, its language, DefaultLang, en.
func langChain(lang string) []i18n.Locale { return i18n.Chain(i18n.Locale(lang), DefaultLang) }
