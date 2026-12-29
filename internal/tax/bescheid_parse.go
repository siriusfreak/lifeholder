package tax

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	noticeport "github.com/siriusfreak/lifeholder/internal/taxbescheid/port"

	"github.com/shopspring/decimal"
)

// Steuerbescheid reader (roadmap #12 / T30, ARCHITECTURE.md §9.37). It reads the transcription
// (OCR / extraction full_text) of an Einkommensteuer notice deterministically: the year, the
// Festsetzung (Einkommensteuer, Solidaritätszuschlag, Kirchensteuer), the Besteuerungsgrundlagen per
// spouse (Bruttoarbeitslohn, Werbungskosten, …), the Abrechnung (Steuerabzug vom Lohn, verbleibende
// Beträge → Erstattung or Nachzahlung), the Vorläufigkeitsvermerk (§165 AO), the Vorbehalt der
// Nachprüfung (§164 AO), the Erläuterungen that say the Finanzamt departed from the return, and the
// Vorauszahlungen it sets (§37 EStG). A Vorauszahlungsbescheid (prepayments only) is read for its
// due dates and amounts. Nothing is guessed: a figure that is not printed stays absent.

// BescheidParserVersion is stored on every notice; a newer version re-reads the notices.
const BescheidParserVersion = 1

// NoticeKind is what a tax notice sets (taxbescheid/port).
type NoticeKind = noticeport.NoticeKind

const (
	NoticeAssessment = noticeport.NoticeAssessment
	NoticePrepayment = noticeport.NoticePrepayment
)

// Figure keys read from a notice. Per-person keys hold one value per column (Person A / B).
const (
	FigBrutto          = "brutto"
	FigWerbungskosten  = "werbungskosten"
	FigEinkuenfteN     = "einkuenfte_n"
	FigKapital         = "einkuenfte_kap"
	FigSummeEinkuenfte = "summe_einkuenfte"
	FigGdE             = "gde"
	FigAltersvorsorge  = "altersvorsorge"
	FigSonstigeVors    = "sonstige_vorsorge"
	FigVorsorge        = "vorsorge"
	FigSonderausgaben  = "sonderausgaben"
	FigZvE             = "zve"
	FigCredit35a       = "credit_35a"
	FigFestgesetzt     = "festgesetzt" // [ESt, Soli, KiSt]
	FigSteuerabzugLohn = "steuerabzug_lohn"
	FigSteuerabzugKap  = "steuerabzug_kap"
	FigVorauszahlungen = "vorauszahlungen_geleistet"
	FigVerbleibend     = "verbleibend"
)

// Prepayment is one quarterly Vorauszahlung a notice sets (taxbescheid/port).
type Prepayment = noticeport.Prepayment

// ParsedNotice is what the reader found in one notice.
type ParsedNotice struct {
	Kind    NoticeKind
	TaxYear int // 0 = not printed
	// IssuedOn is the date of the notice (the day it was posted, §122 Abs. 2 Nr. 1 AO).
	IssuedOn *time.Time
	Amended  bool // Änderungsbescheid / geänderter Bescheid
	// Joint: Zusammenveranlagung; nil when the notice does not say.
	Joint   *bool
	Figures map[string][]decimal.Decimal
	// Refund is positive for an Erstattung, negative for a Nachzahlung; nil = not printed.
	Refund        *decimal.Decimal
	Provisional   bool
	Provisions    string // the Vorläufigkeitsvermerk's points (short excerpt)
	ReviewReserve bool   // Vorbehalt der Nachprüfung
	Deviation     bool   // «Abweichungen von der Steuererklärung»
	DeviationText string // the Erläuterung (short excerpt)
	Prepayments   []Prepayment
	Finanzamt     string
	Steuernummer  string
}

var (
	reYearHead     = regexp.MustCompile(`(?i)bescheid\s+(?:für|fuer)\s+(?:das\s+jahr\s+|den\s+veranlagungszeitraum\s+)?(20[0-9]{2})`)
	reYearUeber    = regexp.MustCompile(`(?i)(?:für|fuer)\s+(20[0-9]{2})\s+über\s+einkommensteuer`)
	reYearVZ       = regexp.MustCompile(`(?i)(?:veranlagungszeitraum|kalenderjahr|einkommensteuer)\s+(20[0-9]{2})\b`)
	reAssessment   = regexp.MustCompile(`(?i)(festgesetzt\s+werden|festsetzung|festzusetzende|zu\s+versteuerndes\s+einkommen)`)
	reEStNotice    = regexp.MustCompile(`(?i)einkommensteuer`)
	rePrepayNotice = regexp.MustCompile(`(?i)(vorauszahlungsbescheid|bescheid\s+über\s+(?:die\s+)?(?:festsetzung\s+der\s+)?vorauszahlungen|über\s+vorauszahlungen\s+zur\s+einkommensteuer)`)
	reAmended      = regexp.MustCompile(`(?i)(änderungsbescheid|geänderter\s+bescheid|bescheid\s+[^\n]{0,60}geändert|ändert\s+den\s+bescheid)`)
	reJoint        = regexp.MustCompile(`(?i)zusammenveranlagung|zusammen\s+veranlagt`)
	reSeparate     = regexp.MustCompile(`(?i)einzelveranlagung|einzeln\s+veranlagt|getrennte\s+veranlagung`)
	reProvisional  = regexp.MustCompile(`(?is)(vorläufig.{0,200}?§\s*165|§\s*165.{0,200}?vorläufig)`)
	reProvision165 = regexp.MustCompile(`(?is)(?:hinsichtlich|bezüglich|in\s+bezug\s+auf)\s+(.{0,400}?)(?:\n\s*\n|$)`)
	reReview       = regexp.MustCompile(`(?i)vorbehalt\s+der\s+nachprüfung`)
	reReviewOff    = regexp.MustCompile(`(?i)vorbehalt\s+der\s+nachprüfung\s+(?:wird|ist)\s+aufgehoben|ohne\s+vorbehalt\s+der\s+nachprüfung`)
	reDeviation    = regexp.MustCompile(`(?i)(abweich(?:ung|end|t)|abgewichen|weicht[^.\n]{0,60}\bab\b|nicht\s+(?:in\s+voller\s+höhe\s+)?anerkannt|nicht\s+berücksichtigt)`)
	reSteuernummer = regexp.MustCompile(`(?i)steuer(?:nummer|-?nr\.?)\s*:?\s*([0-9][0-9 /]{8,18}[0-9])`)
	reFinanzamt    = regexp.MustCompile(`Finanzamt\s+([A-ZÄÖÜ][A-Za-zÄÖÜäöüß\-]+(?:[ \-][A-ZÄÖÜ][A-Za-zÄÖÜäöüß\-]+)?)`)
	reIssued       = regexp.MustCompile(`(?i)(?:datum|vom)\s*:?\s*([0-3]?[0-9]\.[01]?[0-9]\.20[0-9]{2})`)
	reAnyDate      = regexp.MustCompile(`\b([0-3]?[0-9])\.([01]?[0-9])\.(20[0-9]{2})\b`)
	rePrepayDue    = regexp.MustCompile(`\b10\.(03|06|09|12)\.(20[0-9]{2})\b`)
	// Amounts as a notice prints them: 12.345 / 12.345,67 / 866,00 / -1.230 / 866,00- / 1 234,00.
	reAmount      = regexp.MustCompile(`(?:^|[\s(€:])(-?\s?[0-9]{1,3}(?:[.\x{00a0} ][0-9]{3})+(?:,[0-9]{2})?-?|-?\s?[0-9]+(?:,[0-9]{2})-?|-?\s?[0-9]+-?)(?:$|[\s)€;*]|EUR)`)
	reParagraph   = regexp.MustCompile(`§\s*[0-9]+[a-z]?(\s+(Abs\.?|Absatz)\s*[0-9]+)?(\s+(Satz|S\.)\s*[0-9]+)?(\s+Nr\.?\s*[0-9]+[a-z]?)?`)
	reFestWord    = regexp.MustCompile(`(?i)festgesetzt|festsetzung`)
	reAssessBody  = regexp.MustCompile(`(?i)zu\s+versteuerndes\s+einkommen|steuerabzug\s+vom\s+lohn`)
	reRefundWord  = regexp.MustCompile(`(?i)(erstattung(?:sbetrag)?|zu\s+erstatten(?:de[rn]?)?|guthaben)`)
	reBackpayWord = regexp.MustCompile(`(?i)(nachzahlung|abschlusszahlung|bitte\s+zahlen\s+sie|zu\s+zahlen|zahlen\s+sie\s+bitte)`)
)

// figureLabels maps each figure to the label patterns of its line; the first match of a line wins.
var figureLabels = []struct {
	key string
	re  *regexp.Regexp
}{
	{FigBrutto, regexp.MustCompile(`(?i)bruttoarbeitslohn|bruttoarbeitslöhne`)},
	{FigWerbungskosten, regexp.MustCompile(`(?i)werbungskosten|arbeitnehmer-?\s?pauschbetrag`)},
	{FigEinkuenfteN, regexp.MustCompile(`(?i)einkünfte\s+aus\s+nichtselbständiger\s+arbeit`)},
	{FigKapital, regexp.MustCompile(`(?i)einkünfte\s+aus\s+kapitalvermögen`)},
	{FigSummeEinkuenfte, regexp.MustCompile(`(?i)summe\s+der\s+einkünfte`)},
	{FigGdE, regexp.MustCompile(`(?i)gesamtbetrag\s+der\s+einkünfte`)},
	{FigAltersvorsorge, regexp.MustCompile(`(?i)altersvorsorge(?:beiträge|aufwendungen)`)},
	{FigSonstigeVors, regexp.MustCompile(`(?i)(?:sonstige|weitere|andere)\s+vorsorgeaufwendungen`)},
	{FigVorsorge, regexp.MustCompile(`(?i)vorsorgeaufwendungen`)},
	{FigSonderausgaben, regexp.MustCompile(`(?i)sonderausgaben`)},
	{FigZvE, regexp.MustCompile(`(?i)zu\s+versteuerndes\s+einkommen`)},
	{FigCredit35a, regexp.MustCompile(`(?i)steuerermäßigung[^\n]{0,80}(?:haushaltsnah|handwerker|§\s*35a)`)},
	{FigFestgesetzt, regexp.MustCompile(`(?i)festgesetzt\s+werden|festzusetzende\s+(?:einkommen)?steuer|festgesetzte\s+(?:einkommen)?steuer`)},
	{FigSteuerabzugLohn, regexp.MustCompile(`(?i)(?:steuerabzug|lohnsteuer)[^\n]{0,20}(?:vom|einbehalten)?\s*(?:lohn|arbeitslohn)|anzurechnende\s+lohnsteuer`)},
	{FigSteuerabzugKap, regexp.MustCompile(`(?i)(?:steuerabzug|kapitalertragsteuer)[^\n]{0,20}(?:vom\s+)?kapitalertr`)},
	{FigVorauszahlungen, regexp.MustCompile(`(?i)(?:abzüglich\s+)?(?:geleistete|anzurechnende)\s+vorauszahlungen`)},
	{FigVerbleibend, regexp.MustCompile(`(?i)verbleibende\s+(?:beträge|steuer|beträge\s+insgesamt)`)},
}

// ParseGermanAmount reads «1.234,56», «1 234», «866,00-» or «-1.230» as a decimal.
func ParseGermanAmount(s string) (decimal.Decimal, bool) {
	s = strings.TrimSpace(s)
	neg := false
	if strings.HasSuffix(s, "-") {
		neg, s = true, strings.TrimSuffix(s, "-")
	}
	if strings.HasPrefix(s, "-") {
		neg, s = true, strings.TrimPrefix(s, "-")
	}
	s = strings.TrimSpace(s)
	s = strings.NewReplacer(".", "", " ", "", " ", "").Replace(s)
	s = strings.Replace(s, ",", ".", 1)
	d, err := decimal.NewFromString(s)
	if err != nil {
		return decimal.Zero, false
	}
	if neg {
		d = d.Neg()
	}
	return d, true
}

// lineAmounts returns the amounts printed after the label on a line (dates, years and
// paragraph numbers left out).
func lineAmounts(rest string) []decimal.Decimal {
	rest = reAnyDate.ReplaceAllString(rest, " ")
	rest = reParagraph.ReplaceAllString(rest, " ")
	var out []decimal.Decimal
	// The pattern consumes its delimiters: scan with overlapping windows.
	for i := 0; i < len(rest); {
		loc := reAmount.FindStringSubmatchIndex(rest[i:])
		if loc == nil {
			break
		}
		raw := rest[i+loc[2] : i+loc[3]]
		if d, ok := ParseGermanAmount(raw); ok && !isYearLike(raw) {
			out = append(out, d)
		}
		i += loc[3]
	}
	return out
}

func isYearLike(raw string) bool {
	raw = strings.TrimSpace(raw)
	if len(raw) != 4 {
		return false
	}
	n, err := strconv.Atoi(raw)
	return err == nil && n >= 2000 && n <= 2099
}

// ParseNotice reads one notice's transcription; issued is the document date the extraction found
// (nil = read it from the text). ok is false when the text is no Einkommensteuer notice.
func ParseNotice(text string, issued *time.Time) (ParsedNotice, bool) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if !reEStNotice.MatchString(text) {
		return ParsedNotice{}, false
	}
	n := ParsedNotice{Figures: map[string][]decimal.Decimal{}}
	assessment := reAssessment.MatchString(text) && reFestWord.MatchString(text)
	prepay := rePrepayNotice.MatchString(text)
	switch {
	case assessment && (!prepay || reAssessBody.MatchString(text)):
		n.Kind = NoticeAssessment
	case prepay || len(rePrepayDue.FindAllString(text, -1)) >= 2:
		n.Kind = NoticePrepayment
	default:
		return ParsedNotice{}, false
	}
	for _, re := range []*regexp.Regexp{reYearHead, reYearUeber, reYearVZ} {
		if m := re.FindStringSubmatch(text); m != nil {
			n.TaxYear, _ = strconv.Atoi(m[1])
			break
		}
	}
	n.IssuedOn = issued
	if n.IssuedOn == nil {
		if m := reIssued.FindStringSubmatch(text); m != nil {
			if t, ok := parseDE(m[1]); ok {
				n.IssuedOn = &t
			}
		}
	}
	n.Amended = reAmended.MatchString(text)
	switch {
	case reJoint.MatchString(text):
		n.Joint = ptr(true)
	case reSeparate.MatchString(text):
		n.Joint = ptr(false)
	}
	if m := reSteuernummer.FindStringSubmatch(text); m != nil {
		n.Steuernummer = strings.Join(strings.Fields(m[1]), " ")
	}
	if m := reFinanzamt.FindStringSubmatch(text); m != nil {
		n.Finanzamt = "Finanzamt " + strings.TrimSpace(m[1])
	}
	if n.Kind == NoticeAssessment {
		n.readFigures(text)
		n.readRefund(text)
		if reProvisional.MatchString(text) {
			n.Provisional = true
			if m := reProvision165.FindStringSubmatch(text); m != nil {
				n.Provisions = excerpt(m[1], 400)
			}
		}
		n.ReviewReserve = reReview.MatchString(text) && !reReviewOff.MatchString(text)
		n.readDeviation(text)
	}
	n.Prepayments = readPrepayments(text, n.TaxYear, n.Kind)
	return n, true
}

func parseDE(s string) (time.Time, bool) {
	m := reAnyDate.FindStringSubmatch(s)
	if m == nil {
		return time.Time{}, false
	}
	d, _ := strconv.Atoi(m[1])
	mo, _ := strconv.Atoi(m[2])
	y, _ := strconv.Atoi(m[3])
	if mo < 1 || mo > 12 || d < 1 || d > 31 {
		return time.Time{}, false
	}
	t := time.Date(y, time.Month(mo), d, 0, 0, 0, 0, time.UTC)
	if t.Day() != d {
		return time.Time{}, false
	}
	return t, true
}

func excerpt(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return strings.TrimSpace(string(r[:n-1])) + "…"
}

// readFigures reads the labelled lines; a label first seen keeps its values (the Festsetzung table
// comes before the explanations that repeat some labels).
func (n *ParsedNotice) readFigures(text string) {
	for _, line := range strings.Split(text, "\n") {
		for _, l := range figureLabels {
			loc := l.re.FindStringIndex(line)
			if loc == nil {
				continue
			}
			if _, seen := n.Figures[l.key]; !seen {
				if vals := lineAmounts(line[loc[1]:]); len(vals) > 0 {
					// Werbungskosten and Vorsorge are deductions: printed with or without a minus.
					if l.key == FigWerbungskosten || l.key == FigVorsorge || l.key == FigAltersvorsorge ||
						l.key == FigSonstigeVors || l.key == FigSonderausgaben || l.key == FigSteuerabzugLohn ||
						l.key == FigSteuerabzugKap || l.key == FigVorauszahlungen || l.key == FigCredit35a {
						for i := range vals {
							vals[i] = vals[i].Abs()
						}
					}
					n.Figures[l.key] = vals
				}
			}
			break
		}
	}
	// Vorsorgeaufwendungen printed as two lines only: their sum is the deduction.
	if _, ok := n.Figures[FigVorsorge]; !ok {
		a, okA := n.Figures[FigAltersvorsorge]
		s, okS := n.Figures[FigSonstigeVors]
		if okA || okS {
			n.Figures[FigVorsorge] = []decimal.Decimal{sumVals(a).Add(sumVals(s))}
		}
	}
}

func sumVals(v []decimal.Decimal) decimal.Decimal {
	var s decimal.Decimal
	for _, x := range v {
		s = s.Add(x)
	}
	return s
}

// readRefund: the «verbleibende Beträge» line (negative = to be refunded) is the Abrechnung's sum per
// tax; without it an «Erstattung» / «Nachzahlung» line with an amount.
func (n *ParsedNotice) readRefund(text string) {
	if v, ok := n.Figures[FigVerbleibend]; ok && len(v) > 0 {
		r := sumVals(v).Neg()
		// A notice that prints the remaining amounts unsigned and speaks only of an «Erstattung»
		// means a refund.
		if r.IsNegative() && reRefundWord.MatchString(text) && !reBackpayWord.MatchString(text) {
			r = r.Neg()
		}
		n.Refund = &r
		return
	}
	for _, line := range strings.Split(text, "\n") {
		if loc := reRefundWord.FindStringIndex(line); loc != nil {
			if vals := lineAmounts(line[loc[1]:]); len(vals) > 0 {
				r := sumVals(vals).Abs()
				n.Refund = &r
				return
			}
		}
		if loc := reBackpayWord.FindStringIndex(line); loc != nil {
			if vals := lineAmounts(line[loc[1]:]); len(vals) > 0 {
				r := sumVals(vals).Abs().Neg()
				n.Refund = &r
				return
			}
		}
	}
}

// readDeviation finds the Erläuterung saying the notice departs from the return.
func (n *ParsedNotice) readDeviation(text string) {
	idx := strings.Index(strings.ToLower(text), "erläuterung")
	scan := text
	if idx >= 0 {
		scan = text[idx:]
	}
	loc := reDeviation.FindStringIndex(scan)
	if loc == nil {
		return
	}
	n.Deviation = true
	start := strings.LastIndexAny(scan[:loc[0]], ".\n")
	end := min(len(scan), loc[1]+600)
	if p := strings.Index(scan[loc[1]:end], "\n\n"); p >= 0 {
		end = loc[1] + p
	}
	n.DeviationText = excerpt(scan[start+1:end], 600)
}

// readPrepayments reads «10.03.2026 … 1.000 …» rows: the sum of a row's amounts (ESt, Soli, KiSt)
// is the amount due that day. For an assessment only dates after its tax year count (the assessed
// year's own prepayments are what was paid, listed in the Abrechnung).
func readPrepayments(text string, taxYear int, kind NoticeKind) []Prepayment {
	byDue := map[time.Time]decimal.Decimal{}
	for _, line := range strings.Split(text, "\n") {
		ms := rePrepayDue.FindAllStringSubmatchIndex(line, -1)
		if len(ms) != 1 {
			continue // a sentence listing all four dates carries no amounts per date
		}
		m := ms[0]
		mo, _ := strconv.Atoi(line[m[2]:m[3]])
		y, _ := strconv.Atoi(line[m[4]:m[5]])
		if kind == NoticeAssessment && taxYear != 0 && y <= taxYear {
			continue
		}
		vals := lineAmounts(line[m[1]:])
		sum := decimal.Zero
		for _, v := range vals {
			if v.IsPositive() {
				sum = sum.Add(v)
			}
		}
		if !sum.IsPositive() {
			continue
		}
		due := time.Date(y, time.Month(mo), 10, 0, 0, 0, 0, time.UTC)
		if _, seen := byDue[due]; !seen {
			byDue[due] = sum
		}
	}
	out := make([]Prepayment, 0, len(byDue))
	for d, a := range byDue {
		out = append(out, Prepayment{Due: d, Amount: a})
	}
	slices.SortFunc(out, func(a, b Prepayment) int { return a.Due.Compare(b.Due) })
	return out
}
