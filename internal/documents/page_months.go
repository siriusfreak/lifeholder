package documents

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Which month each page of a payslip print is for. A DATEV Brutto/Netto-Abrechnung reprinted
// after a Rückrechnung (an RSU vest booked late, a corrected tax class) carries the payslips of
// the earlier months it recomputed: the September print has the pages of April, May, ... too. An
// upload form asks for the month's own pages only. Each DATEV page starts with «Abrechnung der
// Brutto/Netto-Bezüge für <Monat> <Jahr>» (English: «Pay Advice for <Month> <Year>»); a page
// without the title continues the page before it.

// Page month sources.
const (
	// MonthFromHeader: the page's text layer shows the title.
	MonthFromHeader = "header"
	// MonthContinued: the page has text but no title; it continues the page before.
	MonthContinued = "continued"
	// MonthFromTranscription: the file has no readable text layer; the titles of the extraction's
	// transcription were taken in order, one per page — a guess for a person to confirm.
	MonthFromTranscription = "transcription"
)

// PageMonth is the month a page is for ("" = unknown).
type PageMonth struct {
	Page   int    `json:"page"`
	Month  string `json:"month,omitempty" jsonschema:"YYYY-MM of the page's title, empty when unknown"`
	Source string `json:"source,omitempty" jsonschema:"header (the page's own title), continued (no title: continues the page before), transcription (guessed from the transcription's titles in order)"`
}

// PageMap are a document's pages with their months.
type PageMap struct {
	Pages []PageMonth
	// Reliable: every page's month comes from the file's own text layer.
	Reliable bool
}

// OwnPages are the pages of month m; ok is false when the map is not reliable or no page is for m.
func (pm PageMap) OwnPages(m time.Time) (pages []int, ok bool) {
	if !pm.Reliable {
		return nil, false
	}
	want := m.Format("2006-01")
	for _, p := range pm.Pages {
		if p.Month == want {
			pages = append(pages, p.Page)
		}
	}
	return pages, len(pages) > 0
}

var monthNumbers = map[string]time.Month{
	"januar": 1, "jänner": 1, "january": 1, "februar": 2, "february": 2, "märz": 3, "maerz": 3, "marz": 3, "march": 3,
	"april": 4, "mai": 5, "may": 5, "juni": 6, "june": 6, "juli": 7, "july": 7, "august": 8, "september": 9,
	"oktober": 10, "october": 10, "november": 11, "dezember": 12, "december": 12,
}

// payslipTitleRe finds the title on text with all white space removed and lower-cased.
var payslipTitleRe = regexp.MustCompile(`(?:brutto/netto-?bez(?:ü|ue)gef(?:ü|ue)r|payadvicefor)` +
	`(?:(januar|jänner|january|februar|february|märz|maerz|marz|march|april|mai|may|juni|june|juli|july|august|september|oktober|october|november|dezember|december)` +
	`|(0?[1-9]|1[0-2])[/.])(20\d\d)`)

// payslipShortTitleRe is the title as some layouts carry it in the text layer: the words
// «Abrechnung der Brutto/Netto-Bezüge» (or «Pay Advice») are part of the printed form, and only
// «für <Monat> <Jahr>» («for <Month> <Year>») is text, after the personnel numbers.
var payslipShortTitleRe = regexp.MustCompile(`(?:für|fuer|for)` +
	`(?:(januar|jänner|january|februar|february|märz|maerz|marz|march|april|mai|may|juni|june|juli|july|august|september|oktober|october|november|dezember|december)` +
	`|(0?[1-9]|1[0-2])[/.])(20\d\d)`)

// shortTitleSpan is how far into a page's squashed text the short title is looked for: the
// page head (employer, address, personnel numbers), not the lines of the payslip below it.
const shortTitleSpan = 600

func squash(s string) string {
	return strings.Map(func(r rune) rune {
		if r == ' ' || r == '\n' || r == '\r' || r == '\t' || r == ' ' {
			return -1
		}
		return r
	}, strings.ToLower(s))
}

// titleMonths are the months of the payslip titles in text, in order (YYYY-MM).
func titleMonths(text string) []string {
	return matchMonths(payslipTitleRe.FindAllStringSubmatch(squash(text), -1))
}

// pageMonth is the month of a page's title: the full title anywhere on the page, else the short
// one in the page head.
func pageMonth(text string) string {
	if ms := titleMonths(text); len(ms) > 0 {
		return ms[0]
	}
	head := squash(text)
	if len(head) > shortTitleSpan {
		head = head[:shortTitleSpan]
	}
	if m := payslipShortTitleRe.FindStringSubmatch(head); m != nil {
		return matchMonths([][]string{m})[0]
	}
	return ""
}

func matchMonths(matches [][]string) []string {
	var out []string
	for _, m := range matches {
		y, _ := strconv.Atoi(m[3])
		mo := monthNumbers[m[1]]
		if m[2] != "" {
			n, _ := strconv.Atoi(m[2])
			mo = time.Month(n)
		}
		out = append(out, fmt.Sprintf("%04d-%02d", y, mo))
	}
	return out
}

// monthsFromTexts maps pages by the titles of their text layers (texts[i] is page i+1). When no
// page has text, it falls back to the transcription.
func monthsFromTexts(texts []string, transcription string) PageMap {
	pm := PageMap{Pages: make([]PageMonth, len(texts)), Reliable: len(texts) > 0}
	anyText := false
	prev := ""
	for i, t := range texts {
		p := PageMonth{Page: i + 1}
		switch m := pageMonth(t); {
		case m != "":
			p.Month, p.Source = m, MonthFromHeader
		case strings.TrimSpace(t) != "" && prev != "":
			p.Month, p.Source = prev, MonthContinued
		}
		if strings.TrimSpace(t) != "" {
			anyText = true
		}
		if p.Month == "" {
			pm.Reliable = false
		}
		prev = p.Month
		pm.Pages[i] = p
	}
	if anyText || transcription == "" {
		return pm
	}
	// A scan without text layer: the transcription's titles, one per page, if they add up.
	pm.Reliable = false
	if ms := titleMonths(transcription); len(ms) == len(texts) {
		for i := range pm.Pages {
			pm.Pages[i].Month, pm.Pages[i].Source = ms[i], MonthFromTranscription
		}
	}
	return pm
}

// ParsePages reads a page selection like "1-2,5" (1-based) into page numbers in the written
// order ("3,1-2" puts page 3 first); a repeated page keeps its first place. "" is nil (all pages).
func ParsePages(s string) ([]int, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	seen := map[int]bool{}
	var out []int
	bad := fmt.Errorf("%w: pages %q: use page numbers and ranges like 1-2,5", ErrInvalid, s)
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		lo, hi, isRange := strings.Cut(part, "-")
		a, err := strconv.Atoi(strings.TrimSpace(lo))
		if err != nil {
			return nil, bad
		}
		b := a
		if isRange {
			if b, err = strconv.Atoi(strings.TrimSpace(hi)); err != nil {
				return nil, bad
			}
		}
		if a < 1 || b < a || b > maxSelectPage {
			return nil, bad
		}
		for n := a; n <= b; n++ {
			if !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	return out, nil
}

// maxSelectPage bounds a page number in a selection (pdfops.MaxPages).
const maxSelectPage = 500

// FormatPages writes page numbers as "1-2,5" (ascending runs become ranges; the order is kept).
func FormatPages(pages []int) string {
	var sb strings.Builder
	for i := 0; i < len(pages); {
		j := i
		for j+1 < len(pages) && pages[j+1] == pages[j]+1 {
			j++
		}
		if sb.Len() > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(strconv.Itoa(pages[i]))
		if j > i {
			sb.WriteString("-" + strconv.Itoa(pages[j]))
		}
		i = j + 1
	}
	return sb.String()
}
