// Package prices is the price history per item (§9.44): the line items of receipts — mail
// extractions and receipt/invoice documents — folded into products by a normalized name, with the
// unit price over time per merchant and how much dearer a repeated purchase got. Nothing is stored:
// the history is computed per request from what the caller sees, so it follows the sources'
// visibility by construction (the owner's mail receipts reach the spouse only when the owner shared
// them, §9.11).
package prices

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/shopspring/decimal"
)

// Unit is what a price is per.
type Unit string

const (
	UnitPiece Unit = "piece"
	UnitKg    Unit = "kg"
	UnitL     Unit = "l"
)

var (
	// sizeRe reads a pack size: «500g», «1,5 l», «6x0,33l», «750 ml», «1kg».
	sizeRe = regexp.MustCompile(`(?i)(?:(\d{1,2})\s*[x×]\s*)?(\d+(?:[.,]\d+)?)\s*(kg|g|gr|mg|l|ltr|ml|cl)\b`)
	// qtyPrefixRe drops a leading count («2x», «3 x», «2 St»).
	qtyPrefixRe = regexp.MustCompile(`(?i)^\s*\d+\s*(?:x|×|st\.?|stk\.?|pcs)\s+`)
	// noiseRe drops prices, percents and codes inside a line («1,99», «19%», «A», «*»).
	noiseRe = regexp.MustCompile(`\d+[.,]\d{2}\b|\d+\s*%|[*#]`)
)

// skipPrefixes start words of lines that are no product (German compounds: «Versandkosten»,
// «Pfandrückgabe»); skipWords are such words on their own.
var skipPrefixes = []string{"pfand", "leergut", "rabatt", "coupon", "gutschein", "voucher", "discount", "versand",
	"shipping", "liefergeb", "liefer-", "servicegeb", "summe", "zwischensumme", "subtotal", "mwst", "trinkgeld",
	"rückgeld", "rueckgeld", "wechselgeld", "payback", "nachlass", "storno", "gebühr", "gebuehr"}

var skipWords = []string{"total", "gesamt", "ust", "vat", "steuer", "tip", "zahlung", "payment", "bonus", "service fee",
	"delivery fee", "lieferung"}

// stopWords carry no product meaning.
var stopWords = map[string]bool{"stk": true, "st": true, "stück": true, "stueck": true, "pcs": true, "pack": true,
	"packung": true, "pkg": true, "ca": true, "je": true, "per": true, "kg": true, "g": true, "l": true, "ml": true,
	"x": true, "und": true, "mit": true, "the": true, "and": true, "of": true}

var fold = strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "ß", "ss", "é", "e", "è", "e", "à", "a", "ç", "c")

// Size is a pack size in the base unit (kg or l).
type Size struct {
	Amount decimal.Decimal
	Unit   Unit
}

// parseSize reads the pack size of a product name, in kg or l (nil when it states none).
func parseSize(name string) *Size {
	m := sizeRe.FindStringSubmatch(name)
	if m == nil {
		return nil
	}
	v, err := decimal.NewFromString(strings.ReplaceAll(m[2], ",", "."))
	if err != nil || !v.IsPositive() {
		return nil
	}
	if m[1] != "" {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			v = v.Mul(decimal.NewFromInt(int64(n)))
		}
	}
	switch strings.ToLower(m[3]) {
	case "kg":
		return &Size{v, UnitKg}
	case "g", "gr":
		return &Size{v.Div(decimal.NewFromInt(1000)), UnitKg}
	case "mg":
		return &Size{v.Div(decimal.NewFromInt(1_000_000)), UnitKg}
	case "l", "ltr":
		return &Size{v, UnitL}
	case "ml":
		return &Size{v.Div(decimal.NewFromInt(1000)), UnitL}
	case "cl":
		return &Size{v.Div(decimal.NewFromInt(100)), UnitL}
	}
	return nil
}

// isProduct says whether a line names a product (not a fee, deposit, discount or total).
func isProduct(desc string) bool {
	d := strings.ToLower(desc)
	for _, w := range skipWords {
		if containsWord(d, w) {
			return false
		}
	}
	for _, w := range strings.FieldsFunc(d, func(r rune) bool { return !isWordRune(r) && r != '-' }) {
		for _, p := range skipPrefixes {
			if strings.HasPrefix(w, p) {
				return false
			}
		}
	}
	return true
}

func containsWord(s, w string) bool {
	for i := 0; ; {
		j := strings.Index(s[i:], w)
		if j < 0 {
			return false
		}
		start, end := i+j, i+j+len(w)
		before := start == 0 || !isWordRune(rune(s[start-1]))
		after := end == len(s) || !isWordRune(rune(s[end]))
		if before && after {
			return true
		}
		i = start + 1
	}
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || r >= 0x80 }

// Normalize folds a line's description into a product key: lower case, umlauts folded, counts,
// pack sizes, prices and codes out, words of two letters or more, in order. "" = not usable.
func Normalize(desc string) string {
	s := strings.ToLower(strings.TrimSpace(desc))
	s = qtyPrefixRe.ReplaceAllString(s, "")
	s = sizeRe.ReplaceAllString(s, " ")
	s = noiseRe.ReplaceAllString(s, " ")
	s = fold.Replace(s)
	var words []string
	for _, w := range strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if len([]rune(w)) < 2 || stopWords[w] || isNumber(w) {
			continue
		}
		words = append(words, w)
		if len(words) == 6 {
			break
		}
	}
	key := strings.Join(words, " ")
	if len([]rune(key)) < 3 {
		return ""
	}
	return key
}

func isNumber(w string) bool {
	for _, r := range w {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}
