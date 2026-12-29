package i18n

import (
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"golang.org/x/text/currency"
)

// Number and date conventions per language. A locale without an entry uses its language's, then
// en's. The tables reproduce what the server wrote before (tax.FormatEUR, the notify and tax date
// formats), so moving a module onto Localizer changes no output in en and ru.

// numberFormat is how a language writes amounts.
type numberFormat struct {
	group, decimal string
	// symbolFirst: the currency symbol goes before the amount ("€1.50"), else after it.
	symbolFirst bool
	// symbolSep separates the symbol from the amount.
	symbolSep string
}

const (
	nbsp       = "\u00a0"
	narrowNbsp = "\u202f"
	minus      = "\u2212"
)

var numberFormats = map[Locale]numberFormat{
	"en": {group: ",", decimal: ".", symbolFirst: true},
	"ru": {group: nbsp, decimal: ",", symbolSep: nbsp},
	"uk": {group: nbsp, decimal: ",", symbolSep: nbsp},
	"de": {group: ".", decimal: ",", symbolSep: nbsp},
	"nl": {group: ".", decimal: ",", symbolFirst: true, symbolSep: nbsp},
	"fr": {group: narrowNbsp, decimal: ",", symbolSep: nbsp},
	"es": {group: ".", decimal: ",", symbolSep: nbsp},
	"it": {group: ".", decimal: ",", symbolSep: nbsp},
	"pt": {group: ".", decimal: ",", symbolSep: nbsp},
	"pl": {group: nbsp, decimal: ",", symbolSep: nbsp},
	"tr": {group: ".", decimal: ",", symbolFirst: true},
}

// currencySymbols are the symbols written instead of the ISO code.
var currencySymbols = map[string]string{
	"EUR": "€", "USD": "$", "GBP": "£", "RUB": "₽", "UAH": "₴", "JPY": "¥", "INR": "₹", "TRY": "₺",
	"PLN": "zł", "CHF": "CHF",
}

func formatsOf(loc Locale) numberFormat {
	for _, l := range Chain(loc) {
		if f, ok := numberFormats[l]; ok {
			return f
		}
	}
	return numberFormats[Reference]
}

// Number writes d with scale fraction digits in loc's convention ("1 234,50" in ru, "1,234.50" in
// en), with a true minus sign for a negative d.
func Number(d decimal.Decimal, scale int32, loc Locale) string {
	f := formatsOf(loc)
	s := groupDigits(d.Abs().StringFixed(scale), f)
	if d.IsNegative() {
		return minus + s
	}
	return s
}

func groupDigits(fixed string, f numberFormat) string {
	intPart, frac, hasFrac := strings.Cut(fixed, ".")
	var b strings.Builder
	for i, r := range intPart {
		if i > 0 && (len(intPart)-i)%3 == 0 {
			b.WriteString(f.group)
		}
		b.WriteRune(r)
	}
	if hasFrac {
		b.WriteString(f.decimal)
		b.WriteString(frac)
	}
	return b.String()
}

// Money writes an amount in an ISO 4217 currency for loc: "1 234,50 €" (ru), "€1,234.50" (en),
// "1.234,50 €" (de), with the currency's own number of fraction digits. A negative amount starts
// with a true minus sign ("−€82.00"), as tax.FormatEUR wrote it.
func Money(d decimal.Decimal, code string, loc Locale) string {
	code = strings.ToUpper(strings.TrimSpace(code))
	scale := int32(2)
	if u, err := currency.ParseISO(code); err == nil {
		if s, _ := currency.Standard.Rounding(u); s >= 0 {
			scale = int32(s)
		}
	}
	f := formatsOf(loc)
	amount := groupDigits(d.Abs().StringFixed(scale), f)
	sym, ok := currencySymbols[code]
	if !ok {
		sym = code
	}
	sep := f.symbolSep
	if sep == "" && isAlpha(sym) {
		sep = nbsp // "CHF 12.00", never "CHF12.00"
	}
	out := amount + sep + sym
	if f.symbolFirst {
		out = sym + sep + amount
	}
	if d.IsNegative() {
		out = minus + out
	}
	return out
}

func isAlpha(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < 'A' || r > 'Z' && r < 'a' || r > 'z' {
			return false
		}
	}
	return true
}

// Style is a date format.
type Style int

const (
	// DateDefault is the app's usual date: "2 Jan 2006" (en), "02.01.2006" (ru, de).
	DateDefault Style = iota
	// DateNumeric is digits only: "02/01/2006" (en), "02.01.2006" (ru, de), "02-01-2006" (nl).
	DateNumeric
	// DateLong spells the month: "2 January 2006" (en), "2 января 2006" (ru), "2. Januar 2006" (de).
	DateLong
	// DateWeekday is the default date with the weekday: "Mon 2 Jan 2006" (en), "02.01.2006" (ru).
	DateWeekday
)

// dateFormat is how a language writes dates in each style; a month name list replaces "January"
// of a Go layout (DateLong), since time.Format writes English names only.
type dateFormat struct {
	layouts [4]string
	months  [12]string
}

var englishMonths = [12]string{"January", "February", "March", "April", "May", "June", "July", "August",
	"September", "October", "November", "December"}

var dateFormats = map[Locale]dateFormat{
	"en": {layouts: [4]string{"2 Jan 2006", "02/01/2006", "2 January 2006", "Mon 2 Jan 2006"}, months: englishMonths},
	"ru": {layouts: [4]string{"02.01.2006", "02.01.2006", "2 January 2006", "02.01.2006"},
		months: [12]string{"января", "февраля", "марта", "апреля", "мая", "июня", "июля", "августа", "сентября",
			"октября", "ноября", "декабря"}},
	"uk": {layouts: [4]string{"02.01.2006", "02.01.2006", "2 January 2006", "02.01.2006"},
		months: [12]string{"січня", "лютого", "березня", "квітня", "травня", "червня", "липня", "серпня", "вересня",
			"жовтня", "листопада", "грудня"}},
	"de": {layouts: [4]string{"02.01.2006", "02.01.2006", "2. January 2006", "02.01.2006"},
		months: [12]string{"Januar", "Februar", "März", "April", "Mai", "Juni", "Juli", "August", "September",
			"Oktober", "November", "Dezember"}},
	"nl": {layouts: [4]string{"2-1-2006", "02-01-2006", "2 January 2006", "2-1-2006"},
		months: [12]string{"januari", "februari", "maart", "april", "mei", "juni", "juli", "augustus", "september",
			"oktober", "november", "december"}},
}

// Date writes t (its own zone) in loc and style.
func Date(t time.Time, style Style, loc Locale) string {
	f := dateFormats[Reference]
	for _, l := range Chain(loc) {
		if x, ok := dateFormats[l]; ok {
			f = x
			break
		}
	}
	if style < DateDefault || style > DateWeekday {
		style = DateDefault
	}
	layout := f.layouts[style]
	if !strings.Contains(layout, "January") {
		return t.Format(layout)
	}
	// Format around the month name, so a name that contains layout letters stays as it is.
	before, after, _ := strings.Cut(layout, "January")
	return t.Format(before) + f.months[t.Month()-1] + t.Format(after)
}
