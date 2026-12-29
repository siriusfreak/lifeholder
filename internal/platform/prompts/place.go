package prompts

import (
	"golang.org/x/text/language"
	"golang.org/x/text/language/display"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
	"github.com/siriusfreak/lifeholder/sdk/index"
)

// The household sentence's place ("a household of two adults in Germany"): the core renders it from
// the household's country code in the prompt's language, so no prompt names a country in its text.
// English names come from CLDR (golang.org/x/text); Russian needs the prepositional case, which
// CLDR has not, so the countries a household is likely to live in are listed (another one is named
// by its code).

// Place is " in <country>" in the prompt's locale (" in Germany", " in the Netherlands",
// " в Германии"), with its leading space; "" when the household's country is unknown.
func (h Household) Place(loc string) string {
	if p := In(h.Country, loc); p != "" {
		return " " + p
	}
	return ""
}

// In is "in <country>" in loc ("in Germany", "в Германии"); "" for no or an unknown code. A locale
// without a list of its own (any but ru) gets English.
func In(country, loc string) string {
	if country == "" {
		return ""
	}
	if i18n.Locale(loc).Language() == i18n.RU {
		return countryRU(country)
	}
	if name := CountryEN(country); name != "" {
		return "in " + name
	}
	return ""
}

// CountryEN is the English name of a country code ("Germany", "the Netherlands"); "" for none or an
// unknown code.
func CountryEN(code string) string {
	if code == "" {
		return ""
	}
	r, err := language.ParseRegion(code)
	if err != nil || !r.IsCountry() {
		return ""
	}
	name := display.English.Regions().Name(r)
	if name == "" || name == code {
		return ""
	}
	if theCountries[code] {
		return "the " + name
	}
	return name
}

// theCountries take the article in English ("in the Netherlands").
var theCountries = map[string]bool{"AE": true, "BS": true, "CF": true, "DO": true, "GB": true, "GM": true, "KM": true,
	"MV": true, "NL": true, "PH": true, "SC": true, "US": true}

// placesRU are «в» and the prepositional case of the countries whose households a prompt is likely
// to describe; another country is named by its code.
var placesRU = map[string]string{
	"AT": "в Австрии", "BE": "в Бельгии", "CH": "в Швейцарии", "CZ": "в Чехии", "DE": "в Германии", "DK": "в Дании",
	"ES": "в Испании", "FR": "во Франции", "GB": "в Великобритании", "IT": "в Италии", "LU": "в Люксембурге",
	"NL": "в Нидерландах", "PL": "в Польше", "PT": "в Португалии", "RU": "в России", "US": "в США",
}

func countryRU(code string) string {
	if p, ok := placesRU[code]; ok {
		return p
	}
	if CountryEN(code) == "" {
		return ""
	}
	return "в стране " + code
}

// LanguageEN is the English name of a language code ("German", "Russian"), the code itself when
// unknown: what a prompt asks the model to write in.
func LanguageEN(code string) string {
	if name := index.Name(code); name != code {
		return name
	}
	t, err := language.Parse(code)
	if err != nil {
		return code
	}
	if name := display.English.Languages().Name(t); name != "" {
		return name
	}
	return code
}
