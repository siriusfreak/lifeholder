package search

import (
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// ListScope narrows a query to whose records it searches (the UI's Мои / Общие / Все). RLS
// already limits every query to what the caller may see; this only narrows further.
type ListScope string

const (
	ScopeMine      ListScope = "mine"      // records I own, private or shared
	ScopeHousehold ListScope = "household" // shared records of either member
	ScopeAll       ListScope = "all"       // everything RLS lets me see
)

// Valid reports whether s is a known scope.
func (s ListScope) Valid() bool { return s == ScopeMine || s == ScopeHousehold || s == ScopeAll }

// Limits of a query.
const (
	MaxQueryRunes = 500
	DefaultLimit  = 20
	MaxLimit      = 50
	// candidates is how many chunks each retriever contributes to the fusion.
	candidates = 50
	// rrfK is the usual Reciprocal Rank Fusion constant: it damps the head of each list so that
	// agreement between full-text and vector search beats a single first place.
	rrfK = 60
	// snippetRunes bounds the passage excerpt returned with a hit.
	snippetRunes = 240
)

// Errors returned by the service.
var (
	ErrInvalid = errors.New("search: invalid query")
)

// Query is one search.
type Query struct {
	Text  string
	Scope ListScope // default all
	Kinds []string  // subject kinds to search; empty = all
	Limit int       // records, default DefaultLimit, max MaxLimit
	// Expand asks the expander for keywords in the household's content languages (the palette
	// does; the agent writes its own queries in any language and does not).
	Expand bool
}

func (q Query) normalize() (Query, error) {
	q.Text = strings.TrimSpace(q.Text)
	if q.Text == "" || utf8.RuneCountInString(q.Text) > MaxQueryRunes {
		return q, errors.Join(ErrInvalid, errors.New("query must be 1..500 characters"))
	}
	if q.Scope == "" {
		q.Scope = ScopeAll
	}
	if !q.Scope.Valid() {
		return q, errors.Join(ErrInvalid, errors.New("unknown scope"))
	}
	switch {
	case q.Limit <= 0:
		q.Limit = DefaultLimit
	case q.Limit > MaxLimit:
		q.Limit = MaxLimit
	}
	for _, k := range q.Kinds {
		if !subjectKindPattern.MatchString(k) {
			return q, errors.Join(ErrInvalid, errors.New("unknown kind"))
		}
	}
	return q, nil
}

// Mode tells which retrievers answered.
type Mode string

const (
	ModeHybrid   Mode = "hybrid"   // full-text + vector, fused
	ModeFullText Mode = "fulltext" // no embedder configured, or it failed for this query
)

// Hit is one record matching a query: its citation and the best-matching passage.
type Hit struct {
	Ref        refs.Ref
	Snippet    string // excerpt of the best passage; untrusted record content
	Score      float64
	OccurredAt *time.Time
	Mine       bool
}

// Degradation names a part of the search that should have run but did not.
type Degradation string

const (
	// DegradedSemantic: the embedder is configured but did not embed the query in time.
	DegradedSemantic Degradation = "semantic"
	// DegradedExpansion: the expander is configured but unavailable (LLM error, timeout, budget).
	DegradedExpansion Degradation = "expansion"
)

// Result is the answer to a query.
type Result struct {
	Hits []Hit
	Mode Mode
	// Degraded lists what did not run for this query although it is configured; empty when the
	// search ran in full.
	Degraded []Degradation
	// Expansion holds the keywords the query was expanded to, per content language; nil when it
	// was not expanded.
	Expansion Expansion
	// Languages are the content languages the query was searched in (index.NormalizeLanguages).
	Languages []string
}

// KindCoverage is the embedding progress of one subject kind in the caller's view.
type KindCoverage struct {
	Kind     string
	Total    int
	Embedded int
}

// Coverage is the embedding progress of the passages the caller can search.
type Coverage struct {
	Semantic bool // an embedder is configured
	Total    int
	Embedded int
	Kinds    []KindCoverage
}

// candidate is one chunk a retriever returned.
type candidate struct {
	ID          uuid.UUID
	SubjectKind string
	SubjectID   uuid.UUID
	OwnerID     uuid.UUID
	Visibility  scope.Visibility
	Content     string
	OccurredAt  *time.Time
}
