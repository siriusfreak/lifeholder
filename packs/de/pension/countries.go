package pension

import (
	"regexp"
	"strings"
)

// Regime is how periods insured in another country meet the German pension.
type Regime string

const (
	// RegimeEU: EU, EEA and Switzerland coordinate under Regulation (EC) 883/2004: periods count
	// together for the Wartezeiten (Zusammenrechnung), each country pays its own part.
	RegimeEU Regime = "eu"
	// RegimeUK: the EU–UK Trade and Cooperation Agreement's Protocol on Social Security Coordination
	// keeps the Zusammenrechnung for the United Kingdom.
	RegimeUK Regime = "uk"
	// RegimeAgreement: a bilateral Sozialversicherungsabkommen covering pensions (DRV list).
	RegimeAgreement Regime = "agreement"
	// RegimePosting: China's 2002 agreement covers postings only, no pension rights.
	RegimePosting Regime = "posting"
	// RegimeNone: no agreement; foreign periods do not count in Germany. Leaving for good, German
	// contributions may be refunded on application (§210 Abs. 1 Nr. 1, Abs. 2 SGB VI: not insured, no
	// right to voluntary insurance, 24 calendar months after the insurance ended; no Wartezeit
	// condition, that belongs to Nr. 2 and Abs. 1a). Only the share the person bore is refunded
	// (Abs. 3) and the refund ends the rights from the periods before it (Abs. 6).
	RegimeNone Regime = "none"
)

// euEEA are the EU member states, Iceland, Liechtenstein, Norway and Switzerland.
var euEEA = set("AT BE BG CY CZ DE DK EE ES FI FR GR HR HU IE IT LT LU LV MT NL PL PT RO SE SI SK IS LI NO CH")

// agreementStates are the states with a pension Sozialversicherungsabkommen as the Deutsche
// Rentenversicherung lists them (deutsche-rentenversicherung.de → Rente → Ausland →
// Sozialversicherungsabkommen, checked 2026-11-21): Albania, Australia, Bosnia and Herzegovina,
// Brazil, Chile, India, Israel, Japan, Canada (and Québec), Kosovo, Morocco, Moldova, Montenegro,
// North Macedonia, Philippines, Serbia, South Korea, Tunisia, Turkey, Uruguay, USA. Morocco,
// Tunisia and Turkey restrict who is covered.
var agreementStates = set("AL AU BA BR CL IN IL JP CA XK MA MD ME MK PH RS KR TN TR UY US")

func set(s string) map[string]bool {
	out := map[string]bool{}
	for _, c := range strings.Fields(s) {
		out[c] = true
	}
	return out
}

// RegimeOf classifies an ISO 3166-1 alpha-2 code ("XK" for Kosovo).
func RegimeOf(code string) Regime {
	switch c := strings.ToUpper(code); {
	case euEEA[c]:
		return RegimeEU
	case c == "GB":
		return RegimeUK
	case agreementStates[c]:
		return RegimeAgreement
	case c == "CN":
		return RegimePosting
	}
	return RegimeNone
}

// counts says whether the regime lets foreign periods count towards German Wartezeiten.
func (r Regime) counts() bool { return r == RegimeEU || r == RegimeUK || r == RegimeAgreement }

var isoCode = regexp.MustCompile(`^[A-Z]{2}$`)

// countryWords finds a country named in a Versicherungsverlauf row (German names as the DRV prints
// them); the rows of the agreement states, EU neighbours and the common countries of origin.
var countryWords = []struct {
	re   *regexp.Regexp
	code string
}{
	{regexp.MustCompile(`(?i)russ(land|ischen\s+föderation)`), "RU"},
	{regexp.MustCompile(`(?i)ukraine`), "UA"},
	{regexp.MustCompile(`(?i)kasachstan`), "KZ"},
	{regexp.MustCompile(`(?i)belarus|weißrussland`), "BY"},
	{regexp.MustCompile(`(?i)vereinigte[nm]?\s+staaten|\busa\b`), "US"},
	{regexp.MustCompile(`(?i)vereinigte[ns]?\s+königreich|großbritannien`), "GB"},
	{regexp.MustCompile(`(?i)türkei`), "TR"},
	{regexp.MustCompile(`(?i)polen`), "PL"},
	{regexp.MustCompile(`(?i)österreich`), "AT"},
	{regexp.MustCompile(`(?i)schweiz`), "CH"},
	{regexp.MustCompile(`(?i)frankreich`), "FR"},
	{regexp.MustCompile(`(?i)niederlande`), "NL"},
	{regexp.MustCompile(`(?i)spanien`), "ES"},
	{regexp.MustCompile(`(?i)italien`), "IT"},
	{regexp.MustCompile(`(?i)indien`), "IN"},
	{regexp.MustCompile(`(?i)israel`), "IL"},
	{regexp.MustCompile(`(?i)kanada`), "CA"},
	{regexp.MustCompile(`(?i)serbien`), "RS"},
	{regexp.MustCompile(`(?i)china`), "CN"},
	{regexp.MustCompile(`(?i)moldau|moldawien|moldova`), "MD"},
	{regexp.MustCompile(`(?i)georgien`), "GE"},
	{regexp.MustCompile(`(?i)armenien`), "AM"},
}

// countryIn returns the code of the first country a text names ("" when none).
func countryIn(s string) string {
	for _, w := range countryWords {
		if w.re.MatchString(s) {
			return w.code
		}
	}
	return ""
}
