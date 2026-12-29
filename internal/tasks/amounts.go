package tasks

import (
	"regexp"
	"strings"
	"unicode"
)

// Generated to-do titles quote sums the way their source wrote them: a document's action text in
// German («13.572,40 EUR»), a rule's decimal string («-7.82 EUR»), or no grouping at all
// («3150,25 EUR»), whole euros («1.234 EUR», «500 EUR»). Russian titles get the one form the cards
// beside them use (fmt.money): «13 572,40 €», with no-break spaces so a title never wraps inside a
// sum.

// nbsp separates thousands and the currency, as Intl.NumberFormat('ru') does.
const nbsp = "\u00a0"

// amountRe finds a sum: Russian grouping (spaces) with or without a comma decimal, German grouping with a comma decimal, English grouping with a point
// decimal, plain digits with either decimal, or whole euros (German grouping or plain digits),
// then an optional currency after an optional space (a no-break one too). It never starts or ends
// inside a longer run of digits, points or commas, so dates (14.11.2026) and IBANs stay as they are.
var amountRe = regexp.MustCompile(`(^|[^\d.,])([-−+]?)(\d{1,3}(?:[ \x{00a0}\x{202f}]\d{3})+(?:,\d{2})?|\d{1,3}(?:\.\d{3})+,\d{2}|\d{1,3}(?:,\d{3})+\.\d{2}|\d+[.,]\d{2}|\d{1,3}(?:\.\d{3})+|\d+)([\s\x{00a0}\x{202f}]?(?:EUR|€))?($|[^\d.,]|[.,](?:\s|$))`)

// wholeRe is a sum of whole euros as amountRe finds it: «1.234» or «500».
var wholeRe = regexp.MustCompile(`^(?:\d{1,3}(?:\.\d{3})+|\d+)$`)

// ruAmounts rewrites the sums in a Russian text as «1 234,56 €». A sum with a point decimal and no
// grouping («7.82») or with no decimals at all («1.234», «500») is only taken for one when a
// currency follows, since «12.11» may be a date and «2026» a year.
func ruAmounts(s string) string {
	if !hasCyrillic(s) {
		return s
	}
	var b strings.Builder
	for pos := 0; ; {
		m := amountRe.FindStringSubmatchIndex(s[pos:])
		if m == nil {
			b.WriteString(s[pos:])
			return b.String()
		}
		at := func(g int) string {
			if m[2*g] < 0 {
				return ""
			}
			return s[pos+m[2*g] : pos+m[2*g+1]]
		}
		// The sum ends before the character after it, which may be the one the next sum needs
		// before it.
		end := pos + m[7]
		if m[8] >= 0 {
			end = pos + m[9]
		}
		b.WriteString(s[pos : pos+m[4]]) // text up to the sign
		b.WriteString(ruAmount(at(2), at(3), at(4), s[pos+m[4]:end]))
		pos = end
	}
}

// ruAmount writes one sum found by amountRe, or keeps orig when it is not one.
func ruAmount(sign, num, cur, orig string) string {
	num = strings.NewReplacer(" ", "", nbsp, "", "\u202f", "").Replace(num)
	var whole, frac string
	switch {
	case wholeRe.MatchString(num): // 1.234 or 500: a sum only with a currency
		if cur == "" {
			return orig
		}
		whole, frac = strings.ReplaceAll(num, ".", ""), "00"
	case strings.Contains(num, ".") && strings.Contains(num, ","):
		if strings.LastIndexByte(num, ',') > strings.LastIndexByte(num, '.') { // 13.572,40
			whole, frac, _ = strings.Cut(strings.ReplaceAll(num, ".", ""), ",")
		} else { // 13,572.40
			whole, frac, _ = strings.Cut(strings.ReplaceAll(num, ",", ""), ".")
		}
	case strings.Contains(num, ","):
		whole, frac, _ = strings.Cut(num, ",")
	default: // 7.82: a sum only with a currency
		if cur == "" {
			return orig
		}
		whole, frac, _ = strings.Cut(num, ".")
	}
	if sign == "−" {
		sign = "-"
	}
	out := sign + group(whole) + "," + frac
	if cur != "" {
		out += nbsp + "€"
	}
	return out
}

// group puts a no-break space between thousands: 13572 → «13 572».
func group(whole string) string {
	var b strings.Builder
	for i, r := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteString(nbsp)
		}
		b.WriteRune(r)
	}
	return b.String()
}

func hasCyrillic(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return unicode.Is(unicode.Cyrillic, r) }) >= 0
}
