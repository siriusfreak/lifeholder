package nl

import (
	"regexp"

	"github.com/siriusfreak/lifeholder/sdk/llm"
)

// The Dutch pack's redaction recognisers (ADR 0002 §5, ADR 0004 §2 "PII recognisers"): the
// burgerservicenummer with its eleven-test, and the Dutch words the core's label-driven recognisers
// read. They mask a household whose pack is this one, and every request whose household the
// redaction layer cannot tell (llm.DefaultRecognizers has every compiled pack's: the layer fails
// closed); a German household never gets them.
func init() { llm.RegisterPack(ID, RedactionLexicon, BSNRecognizer, BSNTaxIDRecognizer) }

// RedactionLexicon is the Dutch words: the labels of the BSN (also the fiscal number and, before
// 2007, the sofinummer), of passports, identity cards, residence documents and driving licences,
// and of phone numbers; the number words after a document label; and the national phone shape
// with the trunk 0.
var RedactionLexicon = llm.Lexicon{
	Labels: map[llm.Class][]string{
		llm.ClassTaxID: {`bsn`, `burger\s?service\s?-?nummer`, `sofi-?\s?nummer`, `fiscaal\s+(?:identificatie)?nummer`,
			`persoonsgebonden\s+nummer`},
		llm.ClassIDDocument: {`paspoort(?:[- ]?(?:nummer|nr\.?))?`, `identiteitskaart(?:[- ]?(?:nummer|nr\.?))?`,
			`id[- ]kaart(?:[- ]?(?:nummer|nr\.?))?`, `verblijfs(?:document|vergunning|pas)(?:[- ]?(?:nummer|nr\.?))?`,
			`documentnummer`, `rijbewijs(?:[- ]?(?:nummer|nr\.?))?`},
		llm.ClassPhone: {`telefoon(?:nummer)?`, `tel`, `mobiel(?:\s+nummer)?`, `gsm`},
	},
	NumberWords: []string{`nr`, `nummer`},
	// A Dutch number with the trunk 0: ten digits (020-1234567, 06-12345678, 0612345678,
	// 010 123 4567, 0222 123456).
	PhoneNational: []string{`0[1-9][0-9]{0,2}(?:[ -]?[0-9]){6,8}`},
}

// BSNRecognizer finds a burgerservicenummer (Wet algemene bepalingen burgerservicenummer: nine
// digits passing the eleven-test) next to a BSN label (the pack's, the core's English ones and the
// household's languages'), or printed in its usual grouping 1234.56.789. The BSN is the social
// security number and the tax number at once (ADR 0002 §5): this recogniser finds it as
// social_security, BSNTaxIDRecognizer as tax_id, so that a member who lets one class through still
// has the other mask it.
var BSNRecognizer = llm.NewRecognizer(llm.ClassSocialSecurity, findBSN)

// BSNTaxIDRecognizer is the same number as the fiscal number (ClassTaxID).
var BSNTaxIDRecognizer = llm.NewRecognizer(llm.ClassTaxID, findBSN)

var (
	// bsnCandidate: nine digits with optional single separators (123456782, 1234.56.782,
	// 123 456 782, 123-45-6782).
	bsnCandidate = regexp.MustCompile(`[0-9](?:[ .\-]?[0-9]){8}`)
	bsnGrouped   = regexp.MustCompile(`^[0-9]{4}\.[0-9]{2}\.[0-9]{3}$`)
)

func findBSN(s string, w *llm.Words) []llm.Match {
	var out []llm.Match
	for _, m := range bsnCandidate.FindAllStringIndex(s, -1) {
		if llm.InNumber(s, m[0], m[1]) || !llm.IsToken(s, m[0], m[1]) {
			continue
		}
		raw := s[m[0]:m[1]]
		if mixedSeparators(raw) {
			continue
		}
		norm := llm.Digits(raw)
		if !BSNValid(norm) {
			continue
		}
		if !bsnGrouped.MatchString(raw) && !w.LabelNear(llm.ClassTaxID, s, m[0], 48) {
			continue
		}
		out = append(out, llm.Match{Start: m[0], End: m[1], Norm: norm})
	}
	return out
}

// BSNValid is the eleven-test of a BSN: nine digits d1..d9 with 9·d1 + 8·d2 + … + 2·d8 − d9
// divisible by 11, not all zero.
func BSNValid(n string) bool {
	if len(n) != 9 || n == "000000000" {
		return false
	}
	sum := 0
	for i := range 9 {
		c := n[i]
		if c < '0' || c > '9' {
			return false
		}
		weight := 9 - i
		if i == 8 {
			weight = -1
		}
		sum += weight * int(c-'0')
	}
	return sum%11 == 0
}

// mixedSeparators reports a number written with more than one kind of separator.
func mixedSeparators(raw string) bool {
	var sep byte
	for i := 0; i < len(raw); i++ {
		if c := raw[i]; c < '0' || c > '9' {
			if sep != 0 && c != sep {
				return true
			}
			sep = c
		}
	}
	return false
}
