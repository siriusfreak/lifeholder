package llm

import (
	"math/big"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Class is a kind of personal identifier the redaction layer masks before a prompt leaves the
// process (§9.62). The values are stored in llm_calls and the per-member settings; never rename one.
// A class is not a registry (ADR 0002 §5): a country pack adds recognisers to these classes (a
// Dutch BSN is both tax_id and social_security), never a class of its own.
type Class string

const (
	// ClassIBAN: an IBAN with a valid ISO 13616 mod-97 check and its country's length.
	ClassIBAN Class = "iban"
	// ClassTaxID: a personal tax identification number, recognised by the household's country pack
	// (the German pack: the steuerliche Identifikationsnummer with its check digit), next to a label
	// the pack, the core or the household's languages name it with.
	ClassTaxID Class = "tax_id"
	// ClassSocialSecurity: a social or pension insurance number, recognised by the household's
	// country pack (the German pack: the Versicherungsnummer of the pension insurance).
	ClassSocialSecurity Class = "social_security"
	// ClassIDDocument: passport, ID card and residence permit numbers next to their label (the
	// labels and the number shapes come from the core, the pack and the household's languages), and
	// machine-readable zones (ICAO 9303).
	ClassIDDocument Class = "id_document"
	// ClassCard: a payment card number (13–19 digits, Luhn check, a known issuer prefix).
	ClassCard Class = "card"
	// ClassPhone: an international number (+49…, 0049…), or a national one next to its label (the
	// national shapes come from the pack and the household's languages).
	ClassPhone Class = "phone"
)

// Classes lists every class in detection priority (an earlier class wins an overlap).
var Classes = []Class{ClassIBAN, ClassCard, ClassSocialSecurity, ClassTaxID, ClassIDDocument, ClassPhone}

// ClassSet is a set of classes as bits in Classes' order.
type ClassSet uint16

// KeepClasses builds a ClassSet (unknown classes are ignored).
func KeepClasses(cs ...Class) ClassSet {
	var s ClassSet
	for _, c := range cs {
		if i := slices.Index(Classes, c); i >= 0 {
			s |= 1 << i
		}
	}
	return s
}

// List returns the classes in s.
func (s ClassSet) List() []Class {
	var out []Class
	for i, c := range Classes {
		if s&(1<<i) != 0 {
			out = append(out, c)
		}
	}
	return out
}

// Valid reports a known class.
func (c Class) Valid() bool { return slices.Contains(Classes, c) }

// placeholderTag is the class's name inside a placeholder: [IBAN_DE_1], [TAX_ID_2].
func (c Class) placeholderTag() string {
	switch c {
	case ClassIBAN:
		return "IBAN"
	case ClassTaxID:
		return "TAX_ID"
	case ClassSocialSecurity:
		return "SV_NR"
	case ClassIDDocument:
		return "DOC_NO"
	case ClassCard:
		return "CARD"
	case ClassPhone:
		return "PHONE"
	}
	return "ID"
}

// span is one detected identifier in a text.
type span struct {
	start, end int
	class      Class
	// norm is the value without separators: equal values share one placeholder.
	norm string
	// hint is the non-identifying part kept in the placeholder (an IBAN's country).
	hint string
}

// detect finds every identifier in s with every recogniser this binary has (DefaultRecognizers).
func detect(s string) []span { return DefaultRecognizers().spans(s) }

func overlaps(spans []span, sp span) bool {
	for _, o := range spans {
		if sp.start < o.end && o.start < sp.end {
			return true
		}
	}
	return false
}

// coreRecognizers are the recognisers every household has: the international formats.
var coreRecognizers = []Recognizer{
	NewRecognizer(ClassIBAN, func(s string, _ *Words) []Match { return detectIBAN(s) }),
	NewRecognizer(ClassCard, func(s string, _ *Words) []Match { return detectCard(s) }),
	NewRecognizer(ClassIDDocument, detectIDDocument),
	NewRecognizer(ClassPhone, detectPhone),
}

// IsToken reports whether the bytes around [start,end) are not letters or digits, so a match is
// a whole token (RE2 has no lookbehind).
func IsToken(s string, start, end int) bool {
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

// InNumber reports a match that is part of a longer number or an amount: a digit, or a
// comma/dot followed by a digit, right before or after it.
func InNumber(s string, start, end int) bool {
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

// Digits keeps the ASCII digits of s.
func Digits(s string) string {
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
	if re == nil {
		return false
	}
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

func detectIBAN(s string) []Match {
	var out []Match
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
		off = sp.End
	}
	return out
}

// ibanAt returns the longest valid IBAN at the start of the candidate m.
func ibanAt(s string, m [2]int) (Match, bool) {
	if m[0] > 0 {
		if r, _ := utf8.DecodeLastRuneInString(s[:m[0]]); unicode.IsLetter(r) || unicode.IsDigit(r) {
			return Match{}, false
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
		return Match{}, false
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
		if !IsToken(s, m[0], end) || !ibanValid(string(chars[:n])) {
			continue
		}
		return Match{Start: m[0], End: end, Norm: string(chars[:n]), Hint: country}, true
	}
	return Match{}, false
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

func detectCard(s string) []Match {
	var out []Match
	for _, m := range cardCandidate.FindAllStringIndex(s, -1) {
		if InNumber(s, m[0], m[1]) || !IsToken(s, m[0], m[1]) {
			continue
		}
		d := Digits(s[m[0]:m[1]])
		if len(d) < 13 || len(d) > 19 || !luhn(d) || !cardIssuer(d) {
			continue
		}
		// Separators must be consistent: «4111 1111 1111 1111», «4111-1111-…» or none.
		raw := s[m[0]:m[1]]
		if strings.Contains(raw, " ") && strings.Contains(raw, "-") {
			continue
		}
		out = append(out, Match{Start: m[0], End: m[1], Norm: d})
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

// cardIssuer accepts the prefixes of the card networks: Visa (4), Mastercard (51–55,
// 2221–2720), Amex (34, 37), Maestro / Discover / UnionPay / JCB (50, 56–69, 35, 62).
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

// --- passport, ID card, residence permit numbers ---

// mrzLine is a machine-readable zone line of a passport, ID card or residence permit (ICAO 9303:
// TD1 30, TD2 36, TD3 44 characters of A–Z, 0–9 and <).
var mrzLine = regexp.MustCompile(`(?m)^[A-Z0-9<]{30,44}$`)

// detectIDDocument masks the serial after a document label (Words.DocumentLabels, then
// Words.DocumentValue), and machine-readable zones.
func detectIDDocument(s string, w *Words) []Match {
	var out []Match
	if labels := w.DocumentLabels(); labels != nil {
		value := w.DocumentValue()
		for _, m := range labels.FindAllStringIndex(s, -1) {
			if r, _ := utf8.DecodeLastRuneInString(s[:m[0]]); m[0] > 0 && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
				continue
			}
			rest := s[m[1]:min(len(s), m[1]+64)]
			v := value.FindStringSubmatchIndex(rest)
			if v == nil {
				continue
			}
			start, end := m[1]+v[2], m[1]+v[3]
			val := s[start:end]
			if len(Digits(val)) < 3 || !IsToken(s, start, end) {
				continue
			}
			out = append(out, Match{Start: start, End: end, Norm: alnumOnly(val)})
		}
	}
	for _, m := range mrzLine.FindAllStringIndex(s, -1) {
		line := s[m[0]:m[1]]
		if strings.Count(line, "<") >= 2 && len(Digits(line)) >= 6 {
			out = append(out, Match{Start: m[0], End: m[1], Norm: line})
		}
	}
	return out
}

// --- phone numbers ---

// phoneIntl: + or 00, a country code, an optional (0) or area code in brackets (+49 (30) …,
// +7 (495) …, +1 (415) …), then digit groups with single separators.
var phoneIntl = regexp.MustCompile(`(?:\+|00)[1-9][0-9]{0,2}(?:[ ./-]?\([0-9]{1,5}\))?(?:[ ./-]?[0-9]{1,6}){2,6}`)

// detectPhone masks international numbers (one written with 00 only after a label), then the
// national shapes the active lexicons name (Words.PhoneNational, Words.PhoneBracket) after a
// phone label.
func detectPhone(s string, w *Words) []Match {
	var out []Match
	taken := func(start, end int) bool {
		for _, o := range out {
			if start < o.End && o.Start < end {
				return true
			}
		}
		return false
	}
	add := func(start, end int, minDigits int) {
		// A trailing separator belongs to the text, not the number.
		for end > start && !isDigit(s[end-1]) {
			end--
		}
		d := Digits(s[start:end])
		if len(d) < minDigits || len(d) > 15 || InNumber(s, start, end) || !IsToken(s, start, end) {
			return
		}
		out = append(out, Match{Start: start, End: end, Norm: d})
	}
	for _, m := range phoneIntl.FindAllStringIndex(s, -1) {
		if s[m[0]] == '0' && !w.LabelRightBefore(ClassPhone, s, m[0], 24) {
			continue // 0049… without a label is as likely a reference number
		}
		add(m[0], m[1], 9)
	}
	if national := w.PhoneNational(); national != nil {
		for _, m := range national.FindAllStringIndex(s, -1) {
			start := m[0]
			if start > 0 && s[start-1] == '(' {
				start--
			}
			if w.LabelRightBefore(ClassPhone, s, start, 24) && !taken(start, m[1]) {
				add(start, m[1], 7) // «(030) 1234567» is masked with its bracket, not as «([PHONE_1]»
			}
		}
	}
	if bracket := w.PhoneBracket(); bracket != nil {
		for _, m := range bracket.FindAllStringIndex(s, -1) {
			if w.LabelRightBefore(ClassPhone, s, m[0], 24) && !taken(m[0], m[1]) {
				add(m[0], m[1], 7)
			}
		}
	}
	return out
}

// spans finds every identifier in s with rs, earlier classes first, without overlaps.
func (rs *Recognizers) spans(s string) []span {
	var all []span
	for i, c := range Classes {
		for _, rec := range rs.byClass[i] {
			for _, m := range rec.Find(s, rs.words) {
				sp := span{start: m.Start, end: m.End, class: c, norm: m.Norm, hint: m.Hint}
				if m.Start < 0 || m.End > len(s) || m.Start >= m.End {
					continue // a recogniser's bug must not cut the text
				}
				if !overlaps(all, sp) {
					all = append(all, sp)
				}
			}
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].start < all[j].start })
	return all
}
