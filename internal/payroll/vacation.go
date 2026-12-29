package payroll

import (
	"regexp"
	"strings"

	"github.com/shopspring/decimal"
)

// The vacation counter of a payslip (ParserVersion 6): the days of leave taken so far in the year.
// DATEV prints it in the header block, either labelled («Url.Tg.gen. 12,0», «Urlaub genommen: 12»)
// or as a column header over a row of values («Url.Anspr. Url.Tg.gen. Resturlaub» / «30,0 12,0 18,0»).

var (
	vacationTakenRe = regexp.MustCompile(`(?i)\burl(?:aubs?)?\.?\s?-?\s?t(?:a)?g(?:e)?\.?\s?gen(?:\.|ommen)?|` +
		`\burlaub\s+genommen\b|\bgenommene[rn]?\s+urlaub(?:stage)?\b|\bvacation\s+(?:days\s+)?taken\b|\bleave\s+taken\b`)
	// dayCountRe is a day count right after a label: "12", "12,0", "12.5".
	dayCountRe = regexp.MustCompile(`^\s*:?\s*(\d{1,3}(?:[,.]\d{1,2})?)(?:\s|;|$)`)
	dayTokenRe = regexp.MustCompile(`^\d{1,3}(?:[,.]\d{1,2})?$`)
)

// maxVacationDays bounds a plausible counter (a year has 366 days).
var maxVacationDays = decimal.NewFromInt(366)

// vacationTaken reads the vacation counter from a payslip's segments; nil when none is printed.
func vacationTaken(segs []string) *decimal.Decimal {
	for i, l := range segs {
		loc := vacationTakenRe.FindStringIndex(l)
		if loc == nil {
			continue
		}
		if m := dayCountRe.FindStringSubmatch(l[loc[1]:]); m != nil {
			return dayCount(m[1])
		}
		// A column header: the value sits in the same column of the next row of numbers.
		if i+1 >= len(segs) {
			continue
		}
		header := strings.Fields(l)
		col := len(strings.Fields(l[:loc[0]]))
		values := strings.Fields(segs[i+1])
		if len(values) != len(header) || col >= len(values) {
			continue
		}
		numeric := true
		for _, v := range values {
			numeric = numeric && dayTokenRe.MatchString(v)
		}
		if numeric {
			return dayCount(values[col])
		}
	}
	return nil
}

func dayCount(s string) *decimal.Decimal {
	d, err := decimal.NewFromString(strings.Replace(s, ",", ".", 1))
	if err != nil || d.IsNegative() || d.GreaterThan(maxVacationDays) {
		return nil
	}
	return &d
}
