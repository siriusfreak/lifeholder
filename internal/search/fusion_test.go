package search

import (
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestRRF(t *testing.T) {
	a, b, c, d := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	tests := []struct {
		name  string
		lists [][]uuid.UUID
		want  []uuid.UUID
	}{
		{"empty", nil, []uuid.UUID{}},
		{"one list keeps its order", [][]uuid.UUID{{a, b, c}}, []uuid.UUID{a, b, c}},
		// b is second in both lists: 2/(60+2) beats a's and c's single first places 1/(60+1).
		{"agreement beats a single first place", [][]uuid.UUID{{a, b}, {c, b}}, []uuid.UUID{b, a, c}},
		{"ties keep first-seen order", [][]uuid.UUID{{a}, {c}}, []uuid.UUID{a, c}},
		{"duplicates inside one list count once", [][]uuid.UUID{{a, a, b}, {b, d}}, []uuid.UUID{b, a, d}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := rrf(60, tc.lists...)
			ids := make([]uuid.UUID, len(got))
			for i, s := range got {
				ids[i] = s.ID
			}
			if len(ids) != len(tc.want) {
				t.Fatalf("got %d ids, want %d", len(ids), len(tc.want))
			}
			for i := range ids {
				if ids[i] != tc.want[i] {
					t.Fatalf("position %d: got %v, want %v (%v)", i, ids[i], tc.want[i], got)
				}
			}
		})
	}
	got := rrf(60, []uuid.UUID{a, b}, []uuid.UUID{b})
	if want := 1.0/62 + 1.0/61; math.Abs(got[0].Score-want) > 1e-12 || got[0].ID != b {
		t.Fatalf("score of b = %v, want %v", got[0], want)
	}
}

func TestBestPerSubject(t *testing.T) {
	doc, mail := uuid.New(), uuid.New()
	c1, c2, c3, c4 := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	chunks := map[uuid.UUID]candidate{
		c1: {ID: c1, SubjectKind: "document", SubjectID: doc, Content: "p1"},
		c2: {ID: c2, SubjectKind: "document", SubjectID: doc, Content: "p2"},
		c3: {ID: c3, SubjectKind: "email", SubjectID: mail, Content: "m"},
		// c4 has the same id as the document but another kind: a different record.
		c4: {ID: c4, SubjectKind: "email", SubjectID: doc, Content: "m2"},
	}
	fused := []scored{{c2, 0.9}, {c1, 0.8}, {c3, 0.7}, {uuid.New(), 0.6}, {c4, 0.5}}
	got := bestPerSubject(fused, chunks, 10)
	if len(got) != 3 || got[0].ID != c2 || got[1].ID != c3 || got[2].ID != c4 {
		t.Fatalf("got %+v", got)
	}
	if got := bestPerSubject(fused, chunks, 1); len(got) != 1 || got[0].ID != c2 {
		t.Fatalf("limit: %+v", got)
	}
}

func TestSnippet(t *testing.T) {
	long := strings.Repeat("Anfang des Briefes ohne Treffer. ", 20) + "Die Rechnung über 860 Euro für Malerarbeiten im Flur. " +
		strings.Repeat("Weitere Zeilen danach. ", 20)
	tests := []struct {
		name, content, query string
		contains             []string
		prefix, suffix       bool
	}{
		{"short text is returned whole", "Kurzer  Text\nmit Zeilen", "x", []string{"Kurzer Text mit Zeilen"}, false, false},
		{"window around the first term", long, "rechnung", []string{"Rechnung über 860 Euro"}, true, true},
		{"no term found: start", long, "zzz", []string{"Anfang des Briefes"}, false, true},
		{"cyrillic is cut on runes", strings.Repeat("слово ", 100) + "квитанция", "квитанция", []string{"квитанция"}, true, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := snippet(tc.content, tc.query, 120)
			for _, c := range tc.contains {
				if !strings.Contains(got, c) {
					t.Fatalf("%q does not contain %q", got, c)
				}
			}
			if strings.HasPrefix(got, "…") != tc.prefix || strings.HasSuffix(got, "…") != tc.suffix {
				t.Fatalf("ellipses wrong: %q", got)
			}
			if n := len([]rune(got)); n > 122 {
				t.Fatalf("snippet has %d runes", n)
			}
		})
	}
}

func TestQueryNormalize(t *testing.T) {
	tests := []struct {
		name string
		in   Query
		want Query
		err  bool
	}{
		{"defaults", Query{Text: "  Rechnung "}, Query{Text: "Rechnung", Scope: ScopeAll, Limit: DefaultLimit}, false},
		{"limit capped", Query{Text: "x", Scope: ScopeMine, Limit: 500}, Query{Text: "x", Scope: ScopeMine, Limit: MaxLimit}, false},
		{"empty", Query{Text: "   "}, Query{}, true},
		{"too long", Query{Text: strings.Repeat("я", MaxQueryRunes+1)}, Query{}, true},
		{"bad scope", Query{Text: "x", Scope: "spouse"}, Query{}, true},
		{"bad kind", Query{Text: "x", Kinds: []string{"Robert'); DROP"}}, Query{}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.in.normalize()
			if tc.err {
				if !errors.Is(err, ErrInvalid) {
					t.Fatalf("err = %v, want ErrInvalid", err)
				}
				return
			}
			if err != nil || got.Text != tc.want.Text || got.Scope != tc.want.Scope || got.Limit != tc.want.Limit {
				t.Fatalf("got %+v, %v", got, err)
			}
		})
	}
}
