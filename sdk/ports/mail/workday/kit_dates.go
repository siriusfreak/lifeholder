package workday

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// DatedText is a date FindDates found in a text, and where (byte offsets).
type DatedText struct {
	Day      time.Time
	Pos, End int
}

var (
	dateISO     = regexp.MustCompile(`\b(\d{4})-(\d{2})-(\d{2})\b`)
	dateNumeric = regexp.MustCompile(`\b(\d{1,2})[./](\d{1,2})[./](\d{4}|\d{2})\b`)
	// «5 March 2025», «5. März 2025», «5 мар. 2025 г.», «Wednesday 5 March» (year optional).
	dateDayMonth = regexp.MustCompile(`(?i)\b(\d{1,2})(?:st|nd|rd|th)?\.?\s+(?:of\s+)?(\p{L}{3,10})\.?,?(?:\s+(\d{4}))?`)
	// «March 5, 2025», «Mar 5 2025», «Wed, Mar 5» (year optional).
	dateMonthDay = regexp.MustCompile(`(?i)\b(\p{L}{3,10})\.?\s+(\d{1,2})(?:st|nd|rd|th)?\b,?(?:\s+(\d{4}))?`)
)

// kitMonths are the month names FindDates reads (UseMonthNames), else englishMonths.
var kitMonths atomic.Pointer[map[string]time.Month]

// englishMonths are the English month names and abbreviations: what FindDates reads until the mail
// module hands in every language's (a rule's tests outside the core).
var englishMonths = map[string]time.Month{
	"january": time.January, "jan": time.January, "february": time.February, "feb": time.February,
	"march": time.March, "mar": time.March, "april": time.April, "apr": time.April, "may": time.May,
	"june": time.June, "jun": time.June, "july": time.July, "jul": time.July, "august": time.August,
	"aug": time.August, "september": time.September, "sep": time.September, "sept": time.September,
	"october": time.October, "oct": time.October, "november": time.November, "nov": time.November,
	"december": time.December, "dec": time.December,
}

// UseMonthNames installs the month names FindDates reads (lower case): the mail module hands in
// those of every language of the core's language data when it loads; nothing else does.
func UseMonthNames(names map[string]time.Month) { kitMonths.Store(&names) }

// FindDates returns the dates written in text, in order of appearance: ISO, numeric day-first
// (dd.mm.yyyy, dd/mm/yyyy) and with a month name (UseMonthNames; English without the mail module).
// A date without a year takes ref's year (none when ref is zero), moved to the next year when it
// would lie more than four months before ref (a booking for early January sent in December).
func FindDates(text string, ref time.Time) []DatedText {
	monthNames := englishMonths
	if p := kitMonths.Load(); p != nil {
		monthNames = *p
	}
	var out []DatedText
	add := func(y, mon, d, pos, end int) {
		if y < 100 {
			y += 2000
		}
		if mon < 1 || mon > 12 || d < 1 || d > 31 || y < 2000 || y > 2100 {
			return
		}
		t := time.Date(y, time.Month(mon), d, 0, 0, 0, 0, time.UTC)
		if t.Day() != d {
			return
		}
		out = append(out, DatedText{Day: t, Pos: pos, End: end})
	}
	atoi := func(s string) int { n, _ := strconv.Atoi(s); return n }
	for _, m := range dateISO.FindAllStringSubmatchIndex(text, -1) {
		add(atoi(text[m[2]:m[3]]), atoi(text[m[4]:m[5]]), atoi(text[m[6]:m[7]]), m[0], m[1])
	}
	for _, m := range dateNumeric.FindAllStringSubmatchIndex(text, -1) {
		add(atoi(text[m[6]:m[7]]), atoi(text[m[4]:m[5]]), atoi(text[m[2]:m[3]]), m[0], m[1])
	}
	named := func(re *regexp.Regexp, dayGroup, monGroup int) {
		for _, m := range re.FindAllStringSubmatchIndex(text, -1) {
			mon, ok := monthNames[strings.ToLower(text[m[2*monGroup]:m[2*monGroup+1]])]
			if !ok {
				continue
			}
			d := atoi(text[m[2*dayGroup]:m[2*dayGroup+1]])
			y := 0
			if m[6] >= 0 {
				y = atoi(text[m[6]:m[7]])
			} else if !ref.IsZero() {
				y = ref.Year()
				if t := time.Date(y, mon, d, 0, 0, 0, 0, time.UTC); t.Before(ref.AddDate(0, -4, 0)) {
					y++
				}
			}
			if y == 0 {
				continue
			}
			add(y, int(mon), d, m[0], m[1])
		}
	}
	named(dateDayMonth, 1, 2)
	named(dateMonthDay, 2, 1)
	slices.SortStableFunc(out, func(a, b DatedText) int { return a.Pos - b.Pos })
	// Overlapping matches of different forms are one date (the first form found wins).
	keep := out[:0]
	for _, d := range out {
		if len(keep) > 0 && d.Pos < keep[len(keep)-1].End {
			continue
		}
		keep = append(keep, d)
	}
	return keep
}
