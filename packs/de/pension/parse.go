package pension

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// parserVersion is stored on each parsed statement; the run re-reads older ones (unless edited).
const parserVersion = 1

// Deterministic reader of DRV statements as the documents module transcribed them (full_text). No
// LLM: every figure is a regular expression over the printed wording of the Renteninformation
// (§109 Abs. 3 SGB VI lists what it contains), the Rentenauskunft and the Versicherungsverlauf
// (§149 Abs. 3 SGB VI).

const amount = `(\d{1,3}(?:\.\d{3})*,\d{2}|\d+,\d{2})`

var (
	reAuskunft = regexp.MustCompile(`(?i)\brentenauskunft\b`)
	reInfo     = regexp.MustCompile(`(?i)\brenteninformation\b`)
	reVerlauf  = regexp.MustCompile(`(?i)\bversicherungsverlauf\b`)

	reEntitlement = regexp.MustCompile(`(?is)(?:bereits|bisher)\s+(?:erreichte|erworbene)n?\s+rentenanwartschaft.{0,260}?` + amount + `\s*(?:eur|euro|€)`)
	reProjected   = regexp.MustCompile(`(?is)(?:durchschnitt\s+der\s+letzten\s+f(?:ü|ue)nf\s+kalenderjahre|wie\s+im\s+durchschnitt).{0,320}?` + amount + `\s*(?:eur|euro|€)`)
	reDisability  = regexp.MustCompile(`(?is)voller\s+erwerbsminderung.{0,220}?` + amount + `\s*(?:eur|euro|€)`)
	reEP          = regexp.MustCompile(`(?is)(?:summe\s+(?:aller\s+|der\s+)?entgeltpunkte|pers(?:ö|oe)nliche[n]?\s+entgeltpunkte|entgeltpunkte\s+(?:insgesamt|gesamt))\D{0,60}?(\d{1,3},\d{4})`)
	reRetire      = regexp.MustCompile(`(?is)regelalters(?:grenze|rente).{0,90}?(\d{2}\.\d{2}\.\d{4})`)
	reVSNR        = regexp.MustCompile(`(?i)versicherungsnummer\D{0,20}(\d{2})\s?(\d{2})(\d{2})(\d{2})\s?([A-Z])\s?(\d{2})\s?(\d)`)
	reDate        = regexp.MustCompile(`(\d{2})\.(\d{2})\.(\d{4})`)
	reIssued      = regexp.MustCompile(`(?i)(?:datum|,\s*den|,)\s*:?\s*(\d{2}\.\d{2}\.\d{4})`)
	reContribHead = regexp.MustCompile(`(?i)beitr(?:ä|ae)ge|beitragszahlungen`)
	reYearRow     = regexp.MustCompile(`^\s*((?:19|20)\d{2})\b(.*)$`)
	reAmounts     = regexp.MustCompile(amount)
	rePeriodRow   = regexp.MustCompile(`^\s*(\d{2}\.\d{2}\.\d{4})\s*(?:-|–|bis)?\s*(\d{2}\.\d{2}\.\d{4})\s+(.+)$`)
	reEarnings    = regexp.MustCompile(`(?i)(\d{1,3}(?:\.\d{3})*(?:,\d{2})?)\s*(?:eur|euro|€)`)
)

// Parsed is what the reader found; nil fields were not printed (or not readable).
type Parsed struct {
	Kind          string
	IssuedOn      *time.Time
	Entitlement   *decimal.Decimal
	Projected     *decimal.Decimal
	Disability    *decimal.Decimal
	Entgeltpunkte *decimal.Decimal
	RetirementOn  *time.Time
	BirthHint     *time.Time
	Contributions []Contribution
	Periods       []Period
}

// Plausible says whether the reading may feed the projection without the person's review.
func (p Parsed) Plausible() bool {
	limit := d("10000")
	for _, v := range []*decimal.Decimal{p.Entitlement, p.Projected, p.Disability} {
		if v != nil && (v.IsNegative() || v.GreaterThan(limit)) {
			return false
		}
	}
	if p.Entitlement != nil && p.Projected != nil && p.Projected.LessThan(*p.Entitlement) {
		return false
	}
	switch p.Kind {
	case KindVerlauf:
		return len(p.Periods) > 0
	default:
		return p.Entitlement != nil || p.Projected != nil || p.Entgeltpunkte != nil
	}
}

// statementKind tells the three statements apart by the title and the head of the text.
func statementKind(title, text string) string {
	head := title + "\n" + firstN(text, 1500)
	switch {
	case reAuskunft.MatchString(head):
		return KindAuskunft
	case reInfo.MatchString(head):
		return KindInfo
	case reVerlauf.MatchString(head):
		return KindVerlauf
	}
	return KindInfo
}

// Parse reads a statement's transcription.
func Parse(title, text string) Parsed {
	p := Parsed{Kind: statementKind(title, text)}
	p.Entitlement = amountOf(reEntitlement, text)
	p.Projected = amountOf(reProjected, text)
	p.Disability = amountOf(reDisability, text)
	if m := reEP.FindStringSubmatch(text); m != nil {
		if v, err := decimal.NewFromString(strings.ReplaceAll(m[1], ",", ".")); err == nil {
			p.Entgeltpunkte = &v
		}
	}
	if m := reRetire.FindStringSubmatch(text); m != nil {
		p.RetirementOn = parseDate(m[1])
	}
	if m := reVSNR.FindStringSubmatch(text); m != nil {
		dd, _ := strconv.Atoi(m[2])
		mm, _ := strconv.Atoi(m[3])
		yy, _ := strconv.Atoi(m[4])
		if dd >= 1 && dd <= 31 && mm >= 1 && mm <= 12 {
			// No one insured today was born before 1930 or after 2015.
			y := 1900 + yy
			if y < 1930 {
				y += 100
			}
			if b := day(y, time.Month(mm), dd); b.Day() == dd && y <= 2015 {
				p.BirthHint = &b
			}
		}
	}
	if m := reIssued.FindStringSubmatch(firstN(text, 1500)); m != nil {
		p.IssuedOn = parseDate(m[1])
	}
	p.Contributions = contributionsOf(text)
	p.Periods = periodsOf(text)
	return p
}

func amountOf(re *regexp.Regexp, text string) *decimal.Decimal {
	m := re.FindStringSubmatch(text)
	if m == nil {
		return nil
	}
	v, ok := germanAmount(m[1])
	if !ok {
		return nil
	}
	return &v
}

// germanAmount reads «1.234,56» (or «52.000» without cents).
func germanAmount(s string) (decimal.Decimal, bool) {
	s = strings.ReplaceAll(strings.TrimSpace(s), ".", "")
	v, err := decimal.NewFromString(strings.ReplaceAll(s, ",", "."))
	return v, err == nil
}

func parseDate(s string) *time.Time {
	m := reDate.FindStringSubmatch(s)
	if m == nil {
		return nil
	}
	dd, _ := strconv.Atoi(m[1])
	mm, _ := strconv.Atoi(m[2])
	yy, _ := strconv.Atoi(m[3])
	if mm < 1 || mm > 12 || dd < 1 || yy < 1940 || yy > 2100 {
		return nil
	}
	t := day(yy, time.Month(mm), dd)
	if t.Day() != dd {
		return nil
	}
	return &t
}

// contributionsOf reads the «Beitragszahlungen» table: rows starting with a year followed by the
// employee's, the employer's (and maybe public funds') amounts, after a heading naming Beiträge.
func contributionsOf(text string) []Contribution {
	var out []Contribution
	inTable := false
	for line := range strings.Lines(text) {
		line = strings.TrimRight(line, "\r\n")
		if reContribHead.MatchString(line) && !rePeriodRow.MatchString(line) {
			inTable = true
			continue
		}
		if !inTable {
			continue
		}
		m := reYearRow.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		as := reAmounts.FindAllString(m[2], -1)
		if len(as) == 0 {
			continue
		}
		y, _ := strconv.Atoi(m[1])
		c := Contribution{Year: y}
		c.Employee, _ = germanAmount(as[0])
		if len(as) > 1 {
			c.Employer, _ = germanAmount(as[1])
		}
		if !slices.ContainsFunc(out, func(x Contribution) bool { return x.Year == y }) {
			out = append(out, c)
		}
	}
	slices.SortFunc(out, func(a, b Contribution) int { return a.Year - b.Year })
	return out
}

// periodsOf reads the Versicherungsverlauf rows «01.01.2019 - 31.12.2019 Pflichtbeitragszeit …».
func periodsOf(text string) []Period {
	var out []Period
	for line := range strings.Lines(text) {
		m := rePeriodRow.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		from, to := parseDate(m[1]), parseDate(m[2])
		if from == nil || to == nil || to.Before(*from) {
			continue
		}
		label := strings.TrimSpace(m[3])
		p := Period{From: *from, To: *to, Kind: periodKind(label), Label: firstN(label, 200), Country: countryIn(label)}
		if p.Country != "" && p.Kind == PeriodOther {
			p.Kind = PeriodForeign
		}
		if e := reEarnings.FindStringSubmatch(label); e != nil {
			if v, ok := germanAmount(e[1]); ok {
				p.Earnings = &v
			}
		}
		out = append(out, p)
	}
	return out
}

var periodKinds = []struct {
	re   *regexp.Regexp
	kind string
}{
	{regexp.MustCompile(`(?i)l(?:ü|ue)cke|ungekl(?:ä|ae)rt|nicht\s+belegt`), PeriodGap},
	{regexp.MustCompile(`(?i)ausland|ausl(?:ä|ae)ndisch`), PeriodForeign},
	{regexp.MustCompile(`(?i)kindererziehung|ber(?:ü|ue)cksichtigungszeit`), PeriodChild},
	{regexp.MustCompile(`(?i)pflichtbeitr|beitragszeit|besch(?:ä|ae)ftigung|freiwillig|geringf(?:ü|ue)gig|minijob|versicherungspflicht|pflegeperson|berufsausbildung`), PeriodContribution},
	{regexp.MustCompile(`(?i)arbeitslos|\balg\b|b(?:ü|ue)rgergeld|arbeitsuchend`), PeriodUnemployment},
	{regexp.MustCompile(`(?i)krankheit|arbeitsunf(?:ä|ae)hig|krankengeld|mutterschutz`), PeriodIllness},
	{regexp.MustCompile(`(?i)schul|hochschul|studium|fachschul`), PeriodSchool},
	{regexp.MustCompile(`(?i)anrechnungszeit|zurechnungszeit`), PeriodCredit},
}

func periodKind(label string) string {
	for _, k := range periodKinds {
		if k.re.MatchString(label) {
			return k.kind
		}
	}
	return PeriodOther
}

func firstN(s string, n int) string {
	if len(s) <= n {
		return s
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
