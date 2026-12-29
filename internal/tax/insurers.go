package tax

import (
	"regexp"
	"slices"
)

// Insurer directory (spec §5.2). The purchase register uses it to route insurer bookings, mail and
// documents away from purchases (§1.1 step 5); the insurance register builds on the same table.
// Patterns run over normMerchant output (tokens joined by '-').

var (
	insurerPatterns = []*regexp.Regexp{
		tokens(gkvKassen),
		tokens(legalInsurers),
		tokens(travelInsurers),
		tokens(digitalInsurers),
		tokens(`ergo|ergo-vorsorge|lebensversicherung`),
		tokens(`applecare|xcover|cover-genius|wertgarantie`),
		tokens(propertyInsurers),
		regexp.MustCompile(`(?:^|[._-])adac-(?:versicherung|autoversicherung|reiseversicherung)`),
		regexp.MustCompile(`versicherung|krankenkasse|krankenversicherung`),
	}
	// insurerNegatives are never insurance (union and club fees go to purchases).
	insurerNegatives = []*regexp.Regexp{
		tokens(`tk-maxx|rundfunkbeitrag|beitragsservice`),
		regexp.MustCompile(`(?:^|[._-])adac-e\.?v`),
		regexp.MustCompile(`fitness.*beitrag|mitgliedsbeitrag`),
	}
)

// isInsurer reports whether any of the texts (merchant, issuer, booking name or purpose) names an
// insurer.
func isInsurer(texts ...string) bool {
	matched := false
	for _, t := range texts {
		n := normMerchant(t)
		if n == unknownMerchantNorm {
			continue
		}
		for _, neg := range insurerNegatives {
			if neg.MatchString(n) {
				return false
			}
		}
		for _, p := range insurerPatterns {
			if p.MatchString(n) {
				matched = true
			}
		}
	}
	return matched
}

// insurerEntry maps an insurer to its default type, or unknown with the likely candidates.
type insurerEntry struct {
	pattern    *regexp.Regexp
	typ        string
	candidates []string
}

var genericCandidates = []string{InsHaftpflicht, InsHausrat, InsKfz, InsUnfall, InsRechtsschutz, InsRisikoLV, InsBU, InsKVZusatz}

// insurerDirectory is spec §5.2, first match wins (over normMerchant output).
var insurerDirectory = []insurerEntry{
	{tokens(legalInsurers), InsRechtsschutz, nil},
	{regexp.MustCompile(`(?:^|[._-])adac-reise`), InsReise, []string{InsReise, InsReiseKV}},
	{regexp.MustCompile(`(?:^|[._-])adac-`), InsKfz, []string{InsKfz, InsReise, InsUnfall}},
	{tokens(digitalInsurers), InsUnknown,
		[]string{InsHaftpflicht, InsHausrat, InsKVZusatz, InsPKVBasis, InsRechtsschutz, InsReiseKV}},
	{tokens(gkvKassen), InsGKVStatutory, []string{InsGKVStatutory, InsGKVVoluntary}},
	{regexp.MustCompile(`ergo-vorsorge|lebensversicherung`), InsRisikoLV,
		[]string{InsRisikoLV, InsKapitalLVAlt, InsRenteAltKapital, InsRenteAlt, InsKapitalLVNeu}},
	{tokens(`applecare|aig|xcover|cover-genius|wertgarantie`), InsGeraete, nil},
	{regexp.MustCompile(`(?:^|[._-])(?:` + travelInsurers + `|hansemerkur-reise)(?:[._-]|$)`), InsReiseKV,
		[]string{InsReiseKV, InsReise, InsPKVBasis}},
	{tokens(propertyInsurers + `|hansemerkur|ergo`), InsUnknown, genericCandidates},
}

// The insurer families of the directory, as normMerchant tokens.
const (
	// gkvKassen are statutory health insurers (Krankenkassen).
	gkvKassen = `techniker-krankenkasse|tk-krankenkasse|aok|barmer|dak|dak-gesundheit|ikk|ikk-classic|bkk|knappschaft|hkk|` +
		`kkh|hek|viactiv|mobil-krankenkasse|audi-bkk|sbk|big-direkt|bahn-bkk|novitas|pronova`
	// legalInsurers sell mostly legal-expenses cover (Rechtsschutz).
	legalInsurers = `roland|roland-rechtsschutz|arag|advocard|auxilia|oerag|das-rechtsschutz|deurag|adam-riese`
	// travelInsurers sell mostly travel health cover.
	travelInsurers = `dr\.?-?walter|wuerzburger|lifecard|europ-assistance|europaeische-reiseversicherung|care-concept`
	// digitalInsurers are app-based insurers and brokers selling several kinds of policy.
	digitalInsurers = `feather|feather-insurance|getsafe|wefox|hiscox|ottonova|neodigital|coya|nexible|dfv|helden-de`
	// propertyInsurers are general insurers; the policy's name or texts decide its type.
	propertyInsurers = `allianz|huk|huk-coburg|huk24|debeka|axa|generali|r-v|signal-iduna|lvm|devk|gothaer|wgv|vhv|` +
		`zurich|helvetia|baloise|concordia|itzehoer|provinzial|sv-versicherung|wuerttembergische|nuernberger|` +
		`barmenia|continentale|hallesche|dkv|alte-leipziger|volkswohl-bund|swiss-life|cosmosdirekt|verti|da-direkt|` +
		`ammerlaender|haftpflichtkasse|interrisk|degenia|rhion|janitos|vgh|bavariadirekt`
)

// typeKeywords type a policy from its name or invoice texts (folded), first match wins.
var typeKeywords = []struct {
	pattern *regexp.Regexp
	typ     string
}{
	{regexp.MustCompile(`berufshaftpflicht|vermoegensschaden`), InsBerufsHP},
	{regexp.MustCompile(`tierhalter|hundehaftpflicht|pferdehaftpflicht`), InsTierhalterHP},
	{regexp.MustCompile(`haus.?und.?grund|grundbesitzer`), InsHausGrundHP},
	{regexp.MustCompile(`\bkfz|autoversicherung|kasko|kraftfahrt|schutzbrief`), InsKfz},
	{regexp.MustCompile(`haftpflicht`), InsHaftpflicht},
	{regexp.MustCompile(`hausrat`), InsHausrat},
	{regexp.MustCompile(`wohngebaeude`), InsWohngebaeude},
	{regexp.MustCompile(`rechtsschutz`), InsRechtsschutz},
	{regexp.MustCompile(`berufsunfaehig|erwerbsunfaehig|\bbu\b`), InsBU},
	{regexp.MustCompile(`unfall`), InsUnfall},
	{regexp.MustCompile(`pflege.?zusatz|pflegetagegeld`), InsPflegeZusatz},
	{regexp.MustCompile(`auslandskranken|reisekranken|expat`), InsReiseKV},
	{regexp.MustCompile(`reiseruecktritt|reiseabbruch`), InsReise},
	{regexp.MustCompile(`zahnzusatz|zahn|krankenzusatz|zusatzversicherung|stationaer|brille`), InsKVZusatz},
	{regexp.MustCompile(`risikoleben`), InsRisikoLV},
	{regexp.MustCompile(`basisrente|ruerup`), InsRuerup},
	{regexp.MustCompile(`riester`), InsRiester},
	{regexp.MustCompile(`handyversicherung|geraeteversicherung|elektronikversicherung|applecare`), InsGeraete},
	{regexp.MustCompile(`direktversicherung|pensionskasse|betriebliche.?altersvorsorge`), InsBAV},
}

// detectInsuranceType types a policy from its insurer (directory) and names or texts (keywords):
// a keyword wins over the insurer's default, except for a statutory Kasse (its debits are GKV).
func detectInsuranceType(insurer string, texts ...string) (typ string, candidates []string) {
	norm := normMerchant(insurer)
	typ = InsUnknown
	for _, e := range insurerDirectory {
		if e.pattern.MatchString(norm) {
			typ, candidates = e.typ, e.candidates
			break
		}
	}
	if typ == InsGKVStatutory {
		return typ, candidates
	}
	for _, t := range append([]string{insurer}, texts...) {
		f := fold(t)
		for _, k := range typeKeywords {
			if k.pattern.MatchString(f) {
				if k.typ != typ && len(candidates) > 0 && !slices.Contains(candidates, k.typ) {
					candidates = append([]string{k.typ}, candidates...)
				}
				return k.typ, candidates
			}
		}
	}
	if typ == InsUnknown && len(candidates) == 0 {
		candidates = genericCandidates
	}
	return typ, candidates
}
