package documents

import (
	"path"
	"regexp"
	"strings"
	"unicode"
)

// Search over the household's documents. Full-text matching runs in Postgres (documents_query in
// migration documents_search); this file turns the typed text into word groups and adds the
// cross-language words for document types, so «чек» finds a German Kassenbon and "Rechnung" finds
// what the extraction typed as invoice. The search module's LLM keyword expansion is not reachable
// from here (no port), and a list search should not cost an LLM call per keystroke anyway.

// maxQueryWords bounds the AND groups of one query.
const maxQueryWords = 8

// typeSynonyms are words for a document type in ru/de/en; each word of a query that is one of them
// matches any of them (the doc_type itself is indexed, e.g. "receipt", "tax notice").
var typeSynonyms = [][]string{
	{"receipt", "чек", "чеки", "квитанция", "квитанции", "kassenbon", "quittung", "beleg", "ebon", "bon"},
	{"invoice", "счёт", "счет", "счета", "инвойс", "rechnung", "rechnungen"},
	{"contract", "договор", "контракт", "vertrag", "verträge"},
	{"letter", "письмо", "письма", "brief", "briefe", "schreiben"},
	{"statement", "выписка", "выписки", "kontoauszug", "auszug", "depotauszug"},
	{"payslip", "пейслип", "зарплата", "расчётка", "расчетка", "gehaltsabrechnung", "lohnabrechnung", "entgeltabrechnung"},
	{"tax", "налог", "налоги", "налоговый", "налоговая", "steuer", "steuerbescheid", "finanzamt"},
	{"insurance", "страховка", "страхование", "versicherung"},
}

var synonymIndex = func() map[string]int {
	m := map[string]int{}
	for i, words := range typeSynonyms {
		for _, w := range words {
			m[w] = i
		}
	}
	return m
}()

// maxTokenParts bounds the phrase a punctuated token becomes.
const maxTokenParts = 8

// queryGroups splits text at spaces and returns one group per token (nil means "no search"). A token
// is lower-cased and keeps letters and digits; punctuation inside it ("20.08.2025", "rewe.de",
// "54,12") joins its parts with "." so Postgres matches them as a phrase, punctuation around it is
// dropped. A plain word gets its type synonyms, marked "=" so they match whole words only (the
// typed word itself is a prefix): «налог» must not find every "Steuernummer" or "Taxi".
func queryGroups(text string) []string {
	var out []string
	seen := map[string]bool{}
	for _, tok := range strings.Fields(strings.ToLower(text)) {
		parts := strings.FieldsFunc(tok, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r)
		})
		if len(parts) == 0 {
			continue
		}
		w := strings.Join(parts[:min(len(parts), maxTokenParts)], ".")
		if seen[w] {
			continue
		}
		seen[w] = true
		group := []string{w}
		if i, ok := synonymIndex[w]; ok {
			for _, s := range typeSynonyms[i] {
				if s != w {
					group = append(group, "="+s)
				}
			}
		}
		out = append(out, strings.Join(group, " "))
		if len(out) == maxQueryWords {
			break
		}
	}
	return out
}

// Snippet markers: private-use characters ts_headline wraps hits in. They are stripped from the
// text first, so a document cannot fake a highlight.
const (
	hitStart = ""
	hitStop  = ""
)

// parseSnippet splits a ts_headline result into parts; nil when nothing in it was a hit (the match
// was on the title or sender, not in the text).
func parseSnippet(s string) []SnippetPart {
	if !strings.Contains(s, hitStart) {
		return nil
	}
	var out []SnippetPart
	for s != "" {
		i := strings.Index(s, hitStart)
		if i < 0 {
			out = appendPart(out, s, false)
			break
		}
		out = appendPart(out, s[:i], false)
		s = s[i+len(hitStart):]
		j := strings.Index(s, hitStop)
		if j < 0 {
			out = appendPart(out, s, true)
			break
		}
		out = appendPart(out, s[:j], true)
		s = s[j+len(hitStop):]
	}
	return out
}

func appendPart(out []SnippetPart, text string, hit bool) []SnippetPart {
	text = strings.Join(strings.Fields(text), " ")
	if text == "" {
		return out
	}
	if n := len(out); n > 0 && out[n-1].Hit == hit {
		out[n-1].Text += " " + text
		return out
	}
	return append(out, SnippetPart{Text: text, Hit: hit})
}

var (
	// 64-bit and longer hex ids, Gmail/Drive ids and UUIDs in file names.
	reHash = regexp.MustCompile(`(?i)\b(?:[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}|[0-9a-f]{16,}|[0-9a-z]*\d[0-9a-z]*[a-z][0-9a-z]{14,})\b`)
	// Clock times with optional seconds and fractions: 12:51, 12:51:37.635.
	reTime = regexp.MustCompile(`\b\d{1,2}:\d{2}(?::\d{2}(?:[.,]\d{1,6})?)?\b`)
	reSep  = regexp.MustCompile(`[_\s]+`)
)

// CleanName turns a file name into something to read: no extension, no hashes or ids, no clock
// times, underscores as spaces. "Imbiss_Musterstrasse_2025-03-14_09:41:05.218_65f2c1…"
// becomes "Imbiss Musterstrasse 2025-03-14". Empty when nothing readable is left.
func CleanName(name string) string {
	s := strings.TrimSuffix(name, path.Ext(name))
	s = reSep.ReplaceAllString(s, " ")
	s = reHash.ReplaceAllString(s, " ")
	s = reTime.ReplaceAllString(s, " ")
	s = strings.Trim(strings.Join(strings.Fields(s), " "), " -–_.,;")
	if !strings.ContainsFunc(s, unicode.IsLetter) {
		return ""
	}
	return s
}

// Label is the document's name for lists: the person's own title when they renamed it, else the
// sender, else the model's short title, else the cleaned file name. Amount and date are added by
// the client in the reader's locale.
func (d Document) Label() string {
	if d.Title != "" && d.Title != titleFromFilename(d.Filename) && d.Title != "Document" {
		return d.Title
	}
	if d.Issuer != nil && strings.TrimSpace(*d.Issuer) != "" {
		return strings.TrimSpace(*d.Issuer)
	}
	if d.ExtractedTitle != nil && strings.TrimSpace(*d.ExtractedTitle) != "" {
		return truncate(strings.TrimSpace(*d.ExtractedTitle), MaxTitle)
	}
	if c := CleanName(d.Filename); c != "" {
		return c
	}
	if c := CleanName(d.Title); c != "" {
		return c
	}
	return d.Title
}
