package index

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// EstimateTokens guesses a text's token count for chunk sizing: about three bytes per token,
// which overestimates English and matches Cyrillic and German under bge-m3's XLM-R tokenizer
// closely enough for a target of ~800.
func EstimateTokens(s string) int {
	return (len(s) + 2) / 3
}

// SplitOptions sizes chunks in estimated tokens.
type SplitOptions struct {
	MaxTokens     int // target upper bound per chunk
	OverlapTokens int // tail of the previous chunk repeated at the start of the next
	// SingleMaxTokens: a text up to this size stays one chunk even above MaxTokens, so a typical
	// mail is not cut in two.
	SingleMaxTokens int
}

// DefaultSplit is the ingest report's sizing: one chunk up to ~1200 tokens, otherwise ~800 with
// ~100 overlap.
var DefaultSplit = SplitOptions{MaxTokens: 800, OverlapTokens: 100, SingleMaxTokens: 1200}

var paragraphBreak = regexp.MustCompile(`\n[ \t]*\n+`)

// Split cuts text into chunks on paragraph boundaries. A paragraph larger than MaxTokens is cut on
// sentence ends, and a sentence larger than that on spaces (or, failing all, on rune boundaries).
// Consecutive chunks share up to OverlapTokens of whole pieces so a fact on a boundary is found
// from either side.
func Split(text string, opt SplitOptions) []string {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	if opt.MaxTokens <= 0 {
		opt = DefaultSplit
	}
	if EstimateTokens(text) <= max(opt.SingleMaxTokens, opt.MaxTokens) {
		return []string{text}
	}

	var units []string
	for _, p := range paragraphBreak.Split(text, -1) {
		if p = strings.TrimSpace(p); p != "" {
			units = append(units, pieces(p, opt.MaxTokens)...)
		}
	}

	var chunks []string
	for start := 0; start < len(units); {
		end, size := start, 0
		for end < len(units) && (end == start || size+EstimateTokens(units[end]) <= opt.MaxTokens) {
			size += EstimateTokens(units[end])
			end++
		}
		chunks = append(chunks, strings.Join(units[start:end], "\n\n"))
		if end == len(units) {
			break
		}
		// The next chunk starts with the last pieces of this one that fit into the overlap, but
		// always moves forward.
		next, overlap := end, 0
		for next-1 > start && overlap+EstimateTokens(units[next-1]) <= opt.OverlapTokens {
			next--
			overlap += EstimateTokens(units[next])
		}
		start = next
	}
	return chunks
}

var sentenceEnd = regexp.MustCompile(`[.!?…]+["»”)]*\s+`)

// pieces cuts one paragraph into parts of at most maxTokens.
func pieces(p string, maxTokens int) []string {
	if EstimateTokens(p) <= maxTokens {
		return []string{p}
	}
	var sentences []string
	last := 0
	for _, loc := range sentenceEnd.FindAllStringIndex(p, -1) {
		sentences = append(sentences, strings.TrimSpace(p[last:loc[1]]))
		last = loc[1]
	}
	if last < len(p) {
		sentences = append(sentences, strings.TrimSpace(p[last:]))
	}
	var out []string
	cur := ""
	flush := func() {
		if cur != "" {
			out = append(out, cur)
			cur = ""
		}
	}
	for _, s := range sentences {
		if EstimateTokens(s) > maxTokens {
			flush()
			out = append(out, hardSplit(s, maxTokens)...)
			continue
		}
		if cur != "" && EstimateTokens(cur)+1+EstimateTokens(s) > maxTokens {
			flush()
		}
		if cur == "" {
			cur = s
		} else {
			cur += " " + s
		}
	}
	flush()
	return out
}

// hardSplit cuts on the last space before the limit, or on a rune boundary when there is none.
func hardSplit(s string, maxTokens int) []string {
	maxBytes := max(maxTokens*3, 4)
	var out []string
	for len(s) > maxBytes {
		cut := maxBytes
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		if sp := strings.LastIndexFunc(s[:cut], unicode.IsSpace); sp > maxBytes/2 {
			cut = sp
		}
		out = append(out, strings.TrimSpace(s[:cut]))
		s = strings.TrimSpace(s[cut:])
	}
	if s != "" {
		out = append(out, s)
	}
	return out
}

// Quote attribution lines. Mail clients wrap long ones, so the "wrote:" part may sit on the
// next line; attributionStart matches the first line and attributionEnd the line that closes it.
var (
	attributionLine = []*regexp.Regexp{
		regexp.MustCompile(`(?i)^On\s.+\swrote:\s*$`),
		regexp.MustCompile(`(?i)^Am\s.+\sschrieb\s.*:\s*$`),
		// A date, address or "<" keeps "Он мне пишет:" in a body from counting.
		regexp.MustCompile(`(?i)^.*[\d@<].*\s(пишет|написал|написала|написал\(а\)):\s*$`),
		regexp.MustCompile(`(?i)^-{2,}\s*(Original Message|Ursprüngliche Nachricht|Исходное сообщение)\s*-{2,}\s*$`),
	}
	attributionStart = []*regexp.Regexp{
		regexp.MustCompile(`(?i)^On\s.+`),
		regexp.MustCompile(`(?i)^Am\s.+`),
	}
	attributionEnd = regexp.MustCompile(`(?i)(^|\s)(wrote|schrieb(\s.*)?|пишет|написал\(?а?\)?):\s*$`)
	// Outlook puts a header block instead of an attribution line.
	outlookFrom = regexp.MustCompile(`(?i)^\*?(From|Von|От|De):\*?\s`)
	outlookSent = regexp.MustCompile(`(?i)^\*?(Sent|Gesendet|Отправлено|Date|Datum|Дата):\*?\s`)
)

// StripQuotes removes quoted history from a plain-text mail body: everything from the first
// reply attribution ("On … wrote:", "Am … schrieb …:", "… пишет:", "-----Original Message-----",
// an Outlook From:/Sent: block) on, and every line starting with ">". The new text of a reply is
// what deserves indexing; the quoted part is indexed with its own message.
func StripQuotes(body string) string {
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	cut := len(lines)
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if isAttribution(t, lines, i) {
			cut = i
			break
		}
	}
	var out []string
	for _, l := range lines[:cut] {
		if strings.HasPrefix(strings.TrimLeft(l, " \t"), ">") {
			continue
		}
		out = append(out, strings.TrimRight(l, " \t"))
	}
	return collapseBlankLines(strings.TrimSpace(strings.Join(out, "\n")))
}

func isAttribution(t string, lines []string, i int) bool {
	for _, re := range attributionLine {
		if re.MatchString(t) {
			return true
		}
	}
	if i+1 < len(lines) {
		next := strings.TrimSpace(lines[i+1])
		for _, re := range attributionStart {
			if re.MatchString(t) && attributionEnd.MatchString(next) && len(t) < 200 {
				return true
			}
		}
	}
	if outlookFrom.MatchString(t) {
		for j := i + 1; j < len(lines) && j <= i+3; j++ {
			if outlookSent.MatchString(strings.TrimSpace(lines[j])) {
				return true
			}
		}
	}
	return false
}

var blankRun = regexp.MustCompile(`\n{3,}`)

func collapseBlankLines(s string) string { return blankRun.ReplaceAllString(s, "\n\n") }
