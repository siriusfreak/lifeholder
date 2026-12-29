package search

import (
	"cmp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

// scored is one fused chunk.
type scored struct {
	ID    uuid.UUID
	Score float64
}

// rrf fuses ranked lists of chunk ids with Reciprocal Rank Fusion: each list adds 1/(k+rank) for
// every id it contains (rank from 1). Ids are returned best first; ties keep the order in which
// the ids were first seen, so the result is deterministic.
func rrf(k int, lists ...[]uuid.UUID) []scored {
	score := map[uuid.UUID]float64{}
	var order []uuid.UUID
	for _, list := range lists {
		seen := map[uuid.UUID]bool{}
		for i, id := range list {
			if seen[id] {
				continue // a retriever listing one chunk twice must not count it twice
			}
			seen[id] = true
			if _, ok := score[id]; !ok {
				order = append(order, id)
			}
			score[id] += 1 / float64(k+i+1)
		}
	}
	out := make([]scored, len(order))
	for i, id := range order {
		out[i] = scored{ID: id, Score: score[id]}
	}
	slices.SortStableFunc(out, func(a, b scored) int { return cmp.Compare(b.Score, a.Score) })
	return out
}

// subjectKey identifies a record.
type subjectKey struct {
	Kind string
	ID   uuid.UUID
}

// bestPerSubject keeps the best chunk of every record, in fused order, up to limit records: a
// long document matching in five passages is one hit, not five.
func bestPerSubject(fused []scored, chunks map[uuid.UUID]candidate, limit int) []scoredChunk {
	var out []scoredChunk
	seen := map[subjectKey]bool{}
	for _, f := range fused {
		c, ok := chunks[f.ID]
		if !ok {
			continue
		}
		key := subjectKey{c.SubjectKind, c.SubjectID}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, scoredChunk{candidate: c, Score: f.Score})
		if len(out) == limit {
			break
		}
	}
	return out
}

type scoredChunk struct {
	candidate
	Score float64
}

// snippet returns an excerpt of content around the first query term it contains, or its start.
// It works on runes and whole words so Cyrillic text is never cut mid-letter.
func snippet(content, query string, maxRunes int) string {
	content = strings.Join(strings.Fields(content), " ")
	if utf8.RuneCountInString(content) <= maxRunes {
		return content
	}
	runes := []rune(content)
	lower := make([]rune, len(runes)) // rune by rune, so indexes line up with runes
	for i, r := range runes {
		lower[i] = unicode.ToLower(r)
	}
	start := 0
	for _, term := range queryTerms(query) {
		if i := indexRunes(lower, []rune(term)); i >= 0 {
			start = max(0, i-maxRunes/4)
			break
		}
	}
	// Move to a word start.
	for start > 0 && !unicode.IsSpace(runes[start-1]) {
		start--
	}
	end := min(len(runes), start+maxRunes)
	if end < len(runes) {
		for e := end; e > start+maxRunes/2; e-- {
			if unicode.IsSpace(runes[e]) {
				end = e
				break
			}
		}
	}
	out := strings.TrimSpace(string(runes[start:end]))
	if start > 0 {
		out = "…" + out
	}
	if end < len(runes) {
		out += "…"
	}
	return out
}

// queryTerms splits a query into lower-case words of at least three letters (shorter ones match
// everywhere and would anchor the snippet on noise).
func queryTerms(q string) []string {
	var out []string
	for _, w := range strings.FieldsFunc(strings.ToLower(q), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if utf8.RuneCountInString(w) >= 3 {
			out = append(out, w)
		}
	}
	return out
}

func indexRunes(s, sub []rune) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if slices.Equal(s[i:i+len(sub)], sub) {
			return i
		}
	}
	return -1
}
