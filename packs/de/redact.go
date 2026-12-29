package de

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/siriusfreak/lifeholder/sdk/llm"
)

// The German pack's redaction recognisers (ADR 0002 §5, ADR 0004 §2): the national identifiers
// with their check digits, and the German words the core's label-driven recognisers read. They
// mask a household whose pack is this one, and every request whose household the redaction layer
// cannot tell (llm.DefaultRecognizers). The English words are the core's; the Russian ones are
// language data (data/lang/ru/redact.yaml).

func init() { llm.RegisterPack(ID, RedactionLexicon, SVNrRecognizer, TaxIDRecognizer) }

// RedactionLexicon is the German words: the labels of the Steuer-ID, of passports, ID cards and residence
// titles (§4 PassG, §5 PAuswG, §78 AufenthG) and of phone numbers, the number words after a
// document label, and the national phone shape with the trunk 0.
var RedactionLexicon = llm.Lexicon{
	Labels: map[llm.Class][]string{
		// The labels a Steuer-ID is printed under on payslips, the Lohnsteuerbescheinigung, tax
		// notices and letters. «Gläubiger-Identifikationsnummer» (SEPA creditor id) has its own
		// format and never passes the check.
		llm.ClassTaxID: {`steuer[- ]?id`, `st\.?[- ]?id`, `idnr`, `id-nr`, `identifikations-?\s?nummer`,
			`steueridentifikationsnummer`},
		llm.ClassIDDocument: {`(?:reise)?pass(?:port)?(?:[- ]?(?:nummer|nr\.?|no\.?|number))?`,
			`ausweis(?:[- ]?(?:nummer|nr\.?))?`, `personalausweis(?:nummer)?`, `dokumenten?[- ]?(?:nummer|nr\.?)`,
			`aufenthaltstitel(?:[- ]?(?:nummer|nr\.?))?`, `aufenthaltserlaubnis(?:[- ]?nr\.?)?`,
			`niederlassungserlaubnis(?:[- ]?nr\.?)?`, `blaue\s+karte(?:\s+eu)?(?:[- ]?nr\.?)?`,
			`fiktionsbescheinigung(?:[- ]?nr\.?)?`},
		llm.ClassPhone: {`telefon`, `fon`, `mobil`, `handy`, `rufnummer`},
	},
	NumberWords: []string{`nr`, `nummer`},
	// A German number with the trunk 0 (030 1234567, 0151/23456789, (030) 1234567).
	PhoneNational: []string{`0[1-9][0-9]{1,4}(?:[ /-]|\) ?)?[0-9]{2,9}(?:[ -][0-9]{1,6}){0,3}`},
}

// SVNrRecognizer finds the Versicherungsnummer of the pension insurance (§147 SGB VI, §2 VKVV:
// area number, birth date, letter, serial, check digit), with or without its spaces.
var SVNrRecognizer = llm.NewRecognizer(llm.ClassSocialSecurity, func(s string, _ *llm.Words) []llm.Match {
	var out []llm.Match
	for _, m := range svCandidate.FindAllStringIndex(s, -1) {
		if llm.InNumber(s, m[0], m[1]) || !llm.IsToken(s, m[0], m[1]) {
			continue
		}
		norm := strings.ReplaceAll(s[m[0]:m[1]], " ", "")
		if SVNrValid(norm) {
			out = append(out, llm.Match{Start: m[0], End: m[1], Norm: norm})
		}
	}
	return out
})

var svCandidate = regexp.MustCompile(`[0-9]{2} ?[0-9]{6} ?[A-Z] ?[0-9]{2} ?[0-9]`)

// SVNrValid checks a twelve-character Versicherungsnummer by §2 VKVV: a birth date that can be
// one (day and month; Abs. 3), and the check digit of Abs. 6 — the letter becomes its two-digit
// place in the alphabet, the twelve digits are weighted 2,1,2,5,7,1,2,1,2,1,2,1, the digit sums of
// the products are added, and the remainder mod 10 is the check digit.
func SVNrValid(n string) bool {
	if len(n) != 12 || n[8] < 'A' || n[8] > 'Z' {
		return false
	}
	day, _ := strconv.Atoi(n[2:4])
	month, _ := strconv.Atoi(n[4:6])
	if day < 1 || day > 31 || month < 1 || month > 12 {
		return false
	}
	digits := n[:8] + fmt.Sprintf("%02d", int(n[8]-'A')+1) + n[9:11]
	weights := []int{2, 1, 2, 5, 7, 1, 2, 1, 2, 1, 2, 1}
	sum := 0
	for i := range 12 {
		if !isDigit(digits[i]) {
			return false
		}
		p := int(digits[i]-'0') * weights[i]
		sum += p/10 + p%10
	}
	return isDigit(n[11]) && sum%10 == int(n[11]-'0')
}

// TaxIDRecognizer finds the steuerliche Identifikationsnummer (§139b AO; §1 StIdV: ten digits and
// a check digit, ISO 7064 MOD 11,10), only next to a tax-id label (the pack's, the core's English
// ones and the household's languages') or printed in its 2-3-3-3 grouping.
var TaxIDRecognizer = llm.NewRecognizer(llm.ClassTaxID, func(s string, w *llm.Words) []llm.Match {
	var out []llm.Match
	for _, m := range taxIDCandidate.FindAllStringIndex(s, -1) {
		if llm.InNumber(s, m[0], m[1]) || !llm.IsToken(s, m[0], m[1]) {
			continue
		}
		raw := s[m[0]:m[1]]
		norm := llm.Digits(raw)
		if mixedSeparators(raw) {
			continue // «12.03.2024 123»: a date and a number, not one id
		}
		if !TaxIDValid(norm) {
			continue
		}
		if !taxIDGrouped.MatchString(raw) && !w.LabelNear(llm.ClassTaxID, s, m[0], 48) {
			continue
		}
		out = append(out, llm.Match{Start: m[0], End: m[1], Norm: norm})
	}
	return out
})

var (
	// taxIDCandidate: eleven digits with optional single separators (86095742719, 86 095 742 719,
	// 860 957 427 19, 86-095-742-719); mixed separators are rejected.
	taxIDCandidate = regexp.MustCompile(`[0-9](?:[ .\-]?[0-9]){10}`)
	taxIDGrouped   = regexp.MustCompile(`^[0-9]{2} [0-9]{3} [0-9]{3} [0-9]{3}$`)
)

// mixedSeparators reports a number written with more than one kind of separator.
func mixedSeparators(raw string) bool {
	var sep byte
	for i := 0; i < len(raw); i++ {
		if c := raw[i]; !isDigit(c) {
			if sep != 0 && c != sep {
				return true
			}
			sep = c
		}
	}
	return false
}

// TaxIDValid: eleven digits, the first not 0, in the first ten one digit twice or three times and
// the rest at most once, and the ISO 7064 MOD 11,10 check digit (§1 StIdV).
func TaxIDValid(n string) bool {
	if len(n) != 11 || n[0] == '0' {
		return false
	}
	var counts [10]int
	for i := range 10 {
		if !isDigit(n[i]) {
			return false
		}
		counts[n[i]-'0']++
	}
	repeated := 0
	for _, c := range counts {
		switch {
		case c > 3:
			return false
		case c >= 2:
			repeated++
		}
	}
	if repeated != 1 {
		return false
	}
	product := 10
	for i := range 10 {
		sum := (int(n[i]-'0') + product) % 10
		if sum == 0 {
			sum = 10
		}
		product = (sum * 2) % 11
	}
	check := 11 - product
	if check == 10 {
		check = 0
	}
	return isDigit(n[10]) && int(n[10]-'0') == check
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }
