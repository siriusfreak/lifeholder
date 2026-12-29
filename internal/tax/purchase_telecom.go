package tax

import (
	"regexp"
	"strconv"
	"time"

	"github.com/shopspring/decimal"
)

// The months a phone or internet bill covers (class telekommunikation_20). R 9.1 Abs. 5 Satz 4
// LStR allows 20 % of the Rechnungsbetrag, "höchstens 20 Euro monatlich": the cap is per month of
// the contract, so a quarterly bill may count up to 3 × 20 € and an annual one up to 12 × 20 €
// (https://lsth.bundesfinanzministerium.de/, R 9.1 Abs. 5 LStR 2023, unchanged for 2025/2026).
// The bill still counts in full in the year it was paid (§11 Abs. 2 Satz 1 EStG); only the cap
// is spread over the covered months, which other contracts of the person share.

// maxTelecomMonths bounds a parsed period: a longer prepaid period is rare and a parse error
// (a contract term) must not lift the cap far.
const maxTelecomMonths = 24

var (
	// "01.06.25 - 30.06.25", "01.04.2025 bis 31.03.2026", "01.01. - 31.03.2025".
	telecomDayRange = regexp.MustCompile(`(\d{1,2})\.(\d{1,2})\.(\d{4}|\d{2})?\s*(?:-|–|bis)\s*(\d{1,2})\.(\d{1,2})\.(\d{4}|\d{2})`)
	// "04/2025-03/2026", "04/25 - 03/26".
	telecomMonthRange = regexp.MustCompile(`\b(\d{1,2})/(\d{4}|\d{2})\s*(?:-|–|bis)\s*(\d{1,2})/(\d{4}|\d{2})\b`)
	// A contract term ("24 Monate Mindestlaufzeit") is no billing period.
	telecomTermWords = regexp.MustCompile(`laufzeit|mindest|vertragsdauer|kuendigungsfrist|minimum term`)
	telecomMonthly   = regexp.MustCompile(`monatlich|monthly|pro monat|per month|/monat|/month`)
	telecomNMonths   = regexp.MustCompile(`\b(\d{1,2})\s*(?:monate|monaten|months|-monats|-month)\b`)
	telecomNYears    = regexp.MustCompile(`\b(\d)\s*(?:jahr|jahre|jahren|year|years)\b`)
	telecomHalfYear  = regexp.MustCompile(`halbjaehrlich|halbjahr|semi-?annual|half-?year`)
	telecomYear      = regexp.MustCompile(`jaehrlich|jahresgebuehr|jahresbeitrag|jahrespaket|jahresabo|jahrestarif|annual|yearly`)
	telecomQuarter   = regexp.MustCompile(`vierteljaehrlich|quartal|quarterly|quarter`)
)

// telecomPeriod reads the months a bill line covers from its text: a day or month range, else a
// stated period (quarter, half year, year, n months). ok is false when the text says nothing (one
// month, the paid month). from is the first covered month (day 1, UTC).
func telecomPeriod(desc string, paidOn time.Time) (from time.Time, months int, ok bool) {
	t := normText(desc)
	paidMonth := time.Date(paidOn.Year(), paidOn.Month(), 1, 0, 0, 0, 0, time.UTC)
	clamp := func(n int) int { return min(max(n, 1), maxTelecomMonths) }
	if m := telecomDayRange.FindStringSubmatch(t); m != nil {
		ey := fullYear(m[6])
		em, ed := atoi(m[5]), atoi(m[4])
		sm, sd := atoi(m[2]), atoi(m[1])
		sy := ey
		if m[3] != "" {
			sy = fullYear(m[3])
		} else if sm > em {
			sy = ey - 1
		}
		start := time.Date(sy, time.Month(sm), sd, 0, 0, 0, 0, time.UTC)
		end := time.Date(ey, time.Month(em), ed, 0, 0, 0, 0, time.UTC)
		if validDate(sy, sm, sd) && validDate(ey, em, ed) && !end.Before(start) {
			days := end.Sub(start).Hours()/24 + 1
			n := int(decimal.NewFromFloat(days / 30.44).Round(0).IntPart())
			return time.Date(sy, time.Month(sm), 1, 0, 0, 0, 0, time.UTC), clamp(n), true
		}
	}
	if m := telecomMonthRange.FindStringSubmatch(t); m != nil {
		sm, sy, em, ey := atoi(m[1]), fullYear(m[2]), atoi(m[3]), fullYear(m[4])
		if sm >= 1 && sm <= 12 && em >= 1 && em <= 12 {
			if n := (ey-sy)*12 + em - sm + 1; n >= 1 {
				return time.Date(sy, time.Month(sm), 1, 0, 0, 0, 0, time.UTC), clamp(n), true
			}
		}
	}
	if telecomTermWords.MatchString(t) || telecomMonthly.MatchString(t) {
		return paidMonth, 1, false
	}
	n := 0
	switch {
	case telecomNMonths.MatchString(t):
		n = atoi(telecomNMonths.FindStringSubmatch(t)[1])
	case telecomHalfYear.MatchString(t):
		n = 6
	case telecomNYears.MatchString(t):
		n = 12 * atoi(telecomNYears.FindStringSubmatch(t)[1])
	case telecomQuarter.MatchString(t):
		n = 3
	case telecomYear.MatchString(t):
		n = 12
	}
	if n <= 1 {
		return paidMonth, 1, false
	}
	return paidMonth, clamp(n), true
}

// billTelecomPeriod is telecomPeriod for a line of the bill p. The difference line (999: the VAT
// on net item prices) states no period of its own: it covers what the bill's phone and internet
// lines cover (the first that states a period), not the month the bill was paid; otherwise a
// quarterly bill's VAT would draw on one month's cap alone.
func billTelecomPeriod(p Purchase, l PurchaseLine, paidOn time.Time) (time.Time, int) {
	from, n, ok := telecomPeriod(l.Description, paidOn)
	if ok || l.LineNo != differenceLineNo {
		return from, n
	}
	for _, o := range p.Lines {
		if o.LineNo == differenceLineNo || o.Class.Category != LineWKOther || o.Class.Subcategory != subTelecom {
			continue
		}
		if f, m, ok := telecomPeriod(o.Description, paidOn); ok {
			return f, m
		}
	}
	return from, n
}

// telecomMonthKeys lists the "2006-01" keys of n months from from.
func telecomMonthKeys(from time.Time, n int) []string {
	out := make([]string, 0, max(n, 1))
	for i := range max(n, 1) {
		out = append(out, from.AddDate(0, i, 0).Format("2006-01"))
	}
	return out
}

func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

// fullYear reads a two- or four-digit year (two digits are 20xx).
func fullYear(s string) int {
	n := atoi(s)
	if len(s) == 2 {
		n += 2000
	}
	return n
}

func validDate(y, m, d int) bool {
	if m < 1 || m > 12 || d < 1 || d > 31 {
		return false
	}
	return time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC).Day() == d
}

// capDraw is what a flat telecom line takes from one month's cap.
type capDraw struct {
	Month string // "2006-01"
	Got   decimal.Decimal
}
