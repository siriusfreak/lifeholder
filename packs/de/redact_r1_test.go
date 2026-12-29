package de_test

// The redaction layer of R1 as it was before K8 split it into core, pack and language
// recognisers (internal/platform/llm/redact.go at b9381518), kept verbatim as the reference of
// TestRedactionEqualsR1: the German household (the German pack, content languages de, en, ru) and
// every request whose household is unknown must be masked exactly as before.

import (
	"fmt"
	"math/big"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Class is a kind of personal identifier the redaction layer masks before a prompt leaves the
// process (§9.62). The values are stored in llm_calls and the per-member settings; never rename one.
type Class string

const (
	// ClassIBAN: an IBAN with a valid ISO 13616 mod-97 check and its country's length.
	ClassIBAN Class = "iban"
	// ClassTaxID: the steuerliche Identifikationsnummer (§139b AO; §1 StIdV: ten digits and a check
	// digit, ISO 7064 MOD 11,10), only next to its label or printed in its 2-3-3-3 grouping.
	ClassTaxID Class = "tax_id"
	// ClassSocialSecurity: the Versicherungsnummer of the pension insurance (§147 SGB VI, §2 VKVV:
	// area number, birth date, letter, serial, check digit).
	ClassSocialSecurity Class = "social_security"
	// ClassIDDocument: passport, ID card and residence permit numbers (§4 PassG, §5 PAuswG, §78
	// AufenthG: a serial of letters and digits), next to their label, and machine-readable zones.
	ClassIDDocument Class = "id_document"
	// ClassCard: a payment card number (13–19 digits, Luhn check, a known issuer prefix).
	ClassCard Class = "card"
	// ClassPhone: an international number (+49…, 0049…), or a national one next to its label.
	ClassPhone Class = "phone"
)

// Classes lists every class in detection priority (an earlier class wins an overlap).
var Classes = []Class{ClassIBAN, ClassCard, ClassSocialSecurity, ClassTaxID, ClassIDDocument, ClassPhone}

// span is one detected identifier in a text.
type span struct {
	start, end int
	class      Class
	// norm is the value without separators: equal values share one placeholder.
	norm string
	// hint is the non-identifying part kept in the placeholder (an IBAN's country).
	hint string
}

// detect finds every identifier in s, earlier classes first, without overlaps.
func detect(s string) []span {
	var all []span
	for _, c := range Classes {
		for _, sp := range detectors[c](s) {
			if !overlaps(all, sp) {
				all = append(all, sp)
			}
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].start < all[j].start })
	return all
}

func overlaps(spans []span, sp span) bool {
	for _, o := range spans {
		if sp.start < o.end && o.start < sp.end {
			return true
		}
	}
	return false
}

var detectors = map[Class]func(string) []span{
	ClassIBAN:           detectIBAN,
	ClassCard:           detectCard,
	ClassSocialSecurity: detectSVNr,
	ClassTaxID:          detectTaxID,
	ClassIDDocument:     detectIDDocument,
	ClassPhone:          detectPhone,
}

// boundary reports whether the bytes around [start,end) are not letters or digits, so a match is
// a whole token (RE2 has no lookbehind).
func boundary(s string, start, end int) bool {
	if start > 0 {
		r, _ := utf8.DecodeLastRuneInString(s[:start])
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return false
		}
	}
	if end < len(s) {
		r, _ := utf8.DecodeRuneInString(s[end:])
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

// numberContinues reports a match that is part of a longer number or an amount: a digit, or a
// comma/dot followed by a digit, right before or after it.
func numberContinues(s string, start, end int) bool {
	if start > 0 {
		b := s[start-1]
		if isDigit(b) || ((b == ',' || b == '.') && start > 1 && isDigit(s[start-2])) {
			return true
		}
	}
	if end < len(s) {
		b := s[end]
		if isDigit(b) || ((b == ',' || b == '.') && end+1 < len(s) && isDigit(s[end+1])) {
			return true
		}
	}
	return false
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }

// alnumOnly keeps the ASCII letters and digits of s («45 12 № 345678» → 4512345678).
func alnumOnly(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if c := s[i]; isDigit(c) || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') {
			b.WriteByte(c)
		}
	}
	return b.String()
}

func digitsOnly(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if isDigit(s[i]) {
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// labelBefore reports whether re matches within the window bytes before start. A run of
// whitespace counts as one space, so a label separated from its value by a table layout (tabs,
// padding, a line break) is still seen; at most labelScan raw bytes are looked at.
func labelBefore(s string, start, window int, re *regexp.Regexp) bool {
	from := max(start-labelScan, 0)
	for from > 0 && !utf8.RuneStart(s[from]) {
		from--
	}
	c := collapseSpace(s[from:start])
	cut := max(len(c)-window, 0)
	for cut > 0 && !utf8.RuneStart(c[cut]) {
		cut--
	}
	return re.MatchString(c[cut:])
}

const labelScan = 512

// collapseSpace replaces every run of whitespace (tabs, line breaks, no-break spaces) with one
// ASCII space.
func collapseSpace(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	space := false
	for _, r := range s {
		if unicode.IsSpace(r) || r == '\u00a0' || r == '\u202f' {
			if !space {
				b.WriteByte(' ')
			}
			space = true
			continue
		}
		space = false
		b.WriteRune(r)
	}
	return b.String()
}

// --- IBAN ---

// ibanLengths are the IBAN lengths of the SEPA countries and the usual others (SWIFT IBAN
// registry); another country code is accepted with any length 15–34 that passes mod 97.
var ibanLengths = map[string]int{
	"AD": 24, "AE": 23, "AL": 28, "AT": 20, "BA": 20, "BE": 16, "BG": 22, "BH": 22, "BR": 29, "CH": 21,
	"CY": 28, "CZ": 24, "DE": 22, "DK": 18, "EE": 20, "ES": 24, "FI": 18, "FO": 18, "FR": 27, "GB": 22,
	"GE": 22, "GI": 23, "GL": 18, "GR": 27, "HR": 21, "HU": 28, "IE": 22, "IL": 23, "IS": 26, "IT": 27,
	"KZ": 20, "LI": 21, "LT": 20, "LU": 20, "LV": 21, "MC": 27, "MD": 24, "ME": 22, "MK": 19, "MT": 31,
	"NL": 18, "NO": 15, "PL": 28, "PT": 25, "RO": 24, "RS": 22, "SA": 24, "SE": 24, "SI": 19, "SK": 24,
	"SM": 27, "TR": 26, "UA": 29, "VA": 22, "XK": 20,
}

// ibanCandidate: country, check digits, then alphanumerics in groups separated by one space, tab,
// line break, no-break space or dash; either case (online banking prints «de89 3704 …»).
var ibanCandidate = regexp.MustCompile(`(?i)[A-Z]{2}[0-9]{2}(?:(?:\s|-|\x{00A0}|\x{202F})?[A-Z0-9]){11,32}`)

func detectIBAN(s string) []span {
	var out []span
	for off := 0; off < len(s); {
		loc := ibanCandidate.FindStringIndex(s[off:])
		if loc == nil {
			break
		}
		m := [2]int{off + loc[0], off + loc[1]}
		sp, ok := ibanAt(s, m)
		if !ok {
			// The candidate may have swallowed the start of a real IBAN: search again just after
			// this start, not after the whole candidate.
			off = m[0] + 1
			continue
		}
		out = append(out, sp)
		// A second IBAN right after the first ("DE89… DE44…") is inside this candidate: search
		// again from the end of the one found.
		off = sp.end
	}
	return out
}

// ibanAt returns the longest valid IBAN at the start of the candidate m.
func ibanAt(s string, m [2]int) (span, bool) {
	if m[0] > 0 {
		if r, _ := utf8.DecodeLastRuneInString(s[:m[0]]); unicode.IsLetter(r) || unicode.IsDigit(r) {
			return span{}, false
		}
	}
	// Positions of the alphanumerics, so a valid prefix can be cut off ("DE89 … 00 BIC").
	var pos []int
	var chars []byte
	for i := m[0]; i < m[1]; i++ {
		if c := s[i]; isDigit(c) || (c|0x20 >= 'a' && c|0x20 <= 'z') {
			if c >= 'a' && c <= 'z' {
				c -= 'a' - 'A'
			}
			pos, chars = append(pos, i), append(chars, c)
		}
	}
	country := string(chars[:2])
	lengths := []int{ibanLengths[country]}
	lower := s[m[0]] >= 'a'
	if lower && lengths[0] == 0 {
		// A lower-case candidate of an unknown country is as likely a word followed by text.
		return span{}, false
	}
	if lengths[0] == 0 {
		lengths = lengths[:0]
		for n := min(len(chars), 34); n >= 15; n-- {
			lengths = append(lengths, n)
		}
	}
	for _, n := range lengths {
		if n > len(chars) {
			continue
		}
		end := pos[n-1] + 1
		if lower && strings.ToLower(s[m[0]:end]) != s[m[0]:end] {
			continue // «de89 … Ab»: mixed case is text, not one IBAN
		}
		if !boundary(s, m[0], end) || !ibanValid(string(chars[:n])) {
			continue
		}
		return span{start: m[0], end: end, class: ClassIBAN, norm: string(chars[:n]), hint: country}, true
	}
	return span{}, false
}

// ibanValid is the ISO 13616 / ISO 7064 mod 97-10 check.
func ibanValid(iban string) bool {
	if len(iban) < 15 || len(iban) > 34 {
		return false
	}
	var b strings.Builder
	for _, r := range iban[4:] + iban[:4] {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r >= 'A' && r <= 'Z':
			b.WriteString(strconv.Itoa(int(r-'A') + 10))
		default:
			return false
		}
	}
	n, ok := new(big.Int).SetString(b.String(), 10)
	return ok && new(big.Int).Mod(n, big.NewInt(97)).Int64() == 1
}

// --- payment cards ---

var cardCandidate = regexp.MustCompile(`[0-9](?:[ -]?[0-9]){12,18}`)

func detectCard(s string) []span {
	var out []span
	for _, m := range cardCandidate.FindAllStringIndex(s, -1) {
		if numberContinues(s, m[0], m[1]) || !boundary(s, m[0], m[1]) {
			continue
		}
		d := digitsOnly(s[m[0]:m[1]])
		if len(d) < 13 || len(d) > 19 || !luhn(d) || !cardIssuer(d) {
			continue
		}
		// Separators must be consistent: «4111 1111 1111 1111», «4111-1111-…» or none.
		raw := s[m[0]:m[1]]
		if strings.Contains(raw, " ") && strings.Contains(raw, "-") {
			continue
		}
		out = append(out, span{start: m[0], end: m[1], class: ClassCard, norm: d})
	}
	return out
}

// luhn is the ISO/IEC 7812-1 check digit.
func luhn(d string) bool {
	sum, double := 0, false
	for i := len(d) - 1; i >= 0; i-- {
		n := int(d[i] - '0')
		if double {
			if n *= 2; n > 9 {
				n -= 9
			}
		}
		sum, double = sum+n, !double
	}
	return sum%10 == 0
}

// cardIssuer accepts the prefixes of the networks cards in Germany carry: Visa (4), Mastercard
// (51–55, 2221–2720), Amex (34, 37), Maestro / Discover / UnionPay / JCB (50, 56–69, 35, 62).
func cardIssuer(d string) bool {
	p2, _ := strconv.Atoi(d[:2])
	p4, _ := strconv.Atoi(d[:4])
	switch {
	case d[0] == '4':
		return true
	case p2 >= 51 && p2 <= 55, p4 >= 2221 && p4 <= 2720:
		return true
	case p2 == 34 || p2 == 37:
		return len(d) == 15
	case p2 == 35 || p2 == 50 || (p2 >= 56 && p2 <= 69):
		return true
	}
	return false
}

// --- Versicherungsnummer (SV-Nr) ---

var svCandidate = regexp.MustCompile(`[0-9]{2} ?[0-9]{6} ?[A-Z] ?[0-9]{2} ?[0-9]`)

func detectSVNr(s string) []span {
	var out []span
	for _, m := range svCandidate.FindAllStringIndex(s, -1) {
		if numberContinues(s, m[0], m[1]) || !boundary(s, m[0], m[1]) {
			continue
		}
		norm := strings.ReplaceAll(s[m[0]:m[1]], " ", "")
		if svNrValid(norm) {
			out = append(out, span{start: m[0], end: m[1], class: ClassSocialSecurity, norm: norm})
		}
	}
	return out
}

// svNrValid checks a twelve-character Versicherungsnummer by §2 VKVV: a birth date that can be
// one (day and month; Abs. 3), and the check digit of Abs. 6 — the letter becomes its two-digit
// place in the alphabet, the twelve digits are weighted 2,1,2,5,7,1,2,1,2,1,2,1, the digit sums of
// the products are added, and the remainder mod 10 is the check digit.
func svNrValid(n string) bool {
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

// --- Steuer-ID ---

var (
	// taxIDCandidate: eleven digits with optional single separators (86095742719, 86 095 742 719,
	// 860 957 427 19, 86-095-742-719); mixed separators are rejected in detectTaxID.
	taxIDCandidate = regexp.MustCompile(`[0-9](?:[ .\-]?[0-9]){10}`)
	taxIDGrouped   = regexp.MustCompile(`^[0-9]{2} [0-9]{3} [0-9]{3} [0-9]{3}$`)
	// taxIDLabel: the labels a Steuer-ID is printed under on payslips, the Lohnsteuerbescheinigung,
	// tax notices and letters, plus the English and Russian ones expats use. «Gläubiger-
	// Identifikationsnummer» (SEPA creditor id) has its own format and never passes the check.
	taxIDLabel = regexp.MustCompile(`(?i)(steuer[- ]?id|st\.?[- ]?id|idnr|id-nr|identifikations-?\s?nummer|steueridentifikationsnummer|tax\s?(?:id|identification)|\btin\b|ИНН|налогов\S* номер)`)
)

func detectTaxID(s string) []span {
	var out []span
	for _, m := range taxIDCandidate.FindAllStringIndex(s, -1) {
		if numberContinues(s, m[0], m[1]) || !boundary(s, m[0], m[1]) {
			continue
		}
		raw := s[m[0]:m[1]]
		norm := digitsOnly(raw)
		if mixedSeparators(raw) {
			continue // «12.03.2024 123»: a date and a number, not one id
		}
		if !taxIDValid(norm) {
			continue
		}
		if !taxIDGrouped.MatchString(raw) && !labelBefore(s, m[0], 48, taxIDLabel) {
			continue
		}
		out = append(out, span{start: m[0], end: m[1], class: ClassTaxID, norm: norm})
	}
	return out
}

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

// taxIDValid: eleven digits, the first not 0, in the first ten one digit twice or three times and
// the rest at most once, and the ISO 7064 MOD 11,10 check digit (§1 StIdV).
func taxIDValid(n string) bool {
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

// --- passport, ID card, residence permit numbers ---

var (
	// docLabel: the labels in front of a document number (German, English, Russian), with an
	// optional «Nr.», «No.», «number», «№» and colon.
	docLabel = regexp.MustCompile(`(?i)(?:reise)?pass(?:port)?(?:[- ]?(?:nummer|nr\.?|no\.?|number))?|ausweis(?:[- ]?(?:nummer|nr\.?))?|personalausweis(?:nummer)?|dokumenten?[- ]?(?:nummer|nr\.?)|document\s+(?:no\.?|number)|aufenthaltstitel(?:[- ]?(?:nummer|nr\.?))?|aufenthaltserlaubnis(?:[- ]?nr\.?)?|niederlassungserlaubnis(?:[- ]?nr\.?)?|blaue\s+karte(?:\s+eu)?(?:[- ]?nr\.?)?|residence\s+permit(?:\s+(?:no\.?|number))?|id\s+card(?:\s+(?:no\.?|number))?|fiktionsbescheinigung(?:[- ]?nr\.?)?|паспорт\S*|загранпаспорт\S*|вид на жительство`)
	// docValue: a serial after the label, up to 24 bytes on: letters and digits with at least three
	// digits (C01X00T47), or a Russian series and number (45 12 345678, «серия 45 12 № 345678»,
	// «серия 4512, номер 345678», 72 1234567).
	docValue = regexp.MustCompile(`^[\s:#№.\-]*(?:(?i:nr|no|number|nummer|номер|серия)\.?[\s:#№.\-]*)?([A-Z0-9]{6,10}|[0-9]{2} ?[0-9]{2}[\s,]*(?:(?:№|(?i:номер|nr\.?|no\.?))[\s:.]*)?[0-9]{6}|[0-9]{2} ?[0-9]{7})\b`)
	// mrzLine is a machine-readable zone line of a passport, ID card or eAT (ICAO 9303: TD1 30,
	// TD2 36, TD3 44 characters of A–Z, 0–9 and <).
	mrzLine = regexp.MustCompile(`(?m)^[A-Z0-9<]{30,44}$`)
)

func detectIDDocument(s string) []span {
	var out []span
	for _, m := range docLabel.FindAllStringIndex(s, -1) {
		if r, _ := utf8.DecodeLastRuneInString(s[:m[0]]); m[0] > 0 && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			continue
		}
		rest := s[m[1]:min(len(s), m[1]+64)]
		v := docValue.FindStringSubmatchIndex(rest)
		if v == nil {
			continue
		}
		start, end := m[1]+v[2], m[1]+v[3]
		val := s[start:end]
		if len(digitsOnly(val)) < 3 || !boundary(s, start, end) {
			continue
		}
		out = append(out, span{start: start, end: end, class: ClassIDDocument, norm: alnumOnly(val)})
	}
	for _, m := range mrzLine.FindAllStringIndex(s, -1) {
		line := s[m[0]:m[1]]
		if strings.Count(line, "<") >= 2 && len(digitsOnly(line)) >= 6 {
			out = append(out, span{start: m[0], end: m[1], class: ClassIDDocument, norm: line})
		}
	}
	return out
}

// --- phone numbers ---

var (
	// phoneIntl: + or 00, a country code, an optional (0) or area code in brackets (+49 (30) …,
	// +7 (495) …, +1 (415) …), then digit groups with single separators.
	phoneIntl = regexp.MustCompile(`(?:\+|00)[1-9][0-9]{0,2}(?:[ ./-]?\([0-9]{1,5}\))?(?:[ ./-]?[0-9]{1,6}){2,6}`)
	// phoneNational: a German number starting with the trunk 0 (030 1234567, 0151/23456789).
	phoneNational = regexp.MustCompile(`0[1-9][0-9]{1,4}(?:[ /-]|\) ?)?[0-9]{2,9}(?:[ -][0-9]{1,6}){0,3}`)
	// phoneBracket: a national number with its area code in brackets, after a label: the Russian
	// trunk 8 (8 (916) 123-45-67) or none ((415) 555-0132).
	phoneBracket = regexp.MustCompile(`(?:8[ -]?)?\([0-9]{2,5}\) ?[0-9]{2,4}(?:[ .-]?[0-9]{2,4}){0,3}`)
	phoneLabel   = regexp.MustCompile(`(?i)(tel\.?|telefon|fon|phone|mobil|mobile|handy|fax|rufnummer|whatsapp|signal|тел\.?|телефон|☎|📞)\s*[:.]?\s*(?:\(\s*)?$`)
)

func detectPhone(s string) []span {
	var out []span
	add := func(start, end int, minDigits int) {
		// A trailing separator belongs to the text, not the number.
		for end > start && !isDigit(s[end-1]) {
			end--
		}
		d := digitsOnly(s[start:end])
		if len(d) < minDigits || len(d) > 15 || numberContinues(s, start, end) || !boundary(s, start, end) {
			return
		}
		out = append(out, span{start: start, end: end, class: ClassPhone, norm: d})
	}
	for _, m := range phoneIntl.FindAllStringIndex(s, -1) {
		if s[m[0]] == '0' && !labelBefore(s, m[0], 24, phoneLabel) {
			continue // 0049… without a label is as likely a reference number
		}
		add(m[0], m[1], 9)
	}
	for _, m := range phoneNational.FindAllStringIndex(s, -1) {
		start := m[0]
		if start > 0 && s[start-1] == '(' {
			start--
		}
		if labelBefore(s, start, 24, phoneLabel) && !overlaps(out, span{start: start, end: m[1]}) {
			add(start, m[1], 7) // «(030) 1234567» is masked with its bracket, not as «([PHONE_1]»
		}
	}
	for _, m := range phoneBracket.FindAllStringIndex(s, -1) {
		if labelBefore(s, m[0], 24, phoneLabel) && !overlaps(out, span{start: m[0], end: m[1]}) {
			add(m[0], m[1], 7)
		}
	}
	return out
}
