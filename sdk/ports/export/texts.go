package export

import (
	"github.com/siriusfreak/lifeholder/sdk/i18n"
)

// langChain is the fallback chain of an archive language: lang, its language, DefaultLang, en.
func langChain(lang string) []i18n.Locale { return i18n.Chain(i18n.Locale(lang), DefaultLang) }

// DefaultLang is the language of an archive that names none: its reader is often a Steuerberater
// in Germany (the pack's legal language, ADR 0009 §1).
const DefaultLang = i18n.DE
