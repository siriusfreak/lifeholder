package search

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/embed"
	"github.com/siriusfreak/lifeholder/sdk/index"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RefResolver turns record keys into citations in the caller's scope; *refs.Registry satisfies it.
type RefResolver interface {
	Kinds() []string
	Resolve(ctx context.Context, tx pgx.Tx, keys []refs.Key) ([]refs.Ref, error)
}

// Service answers hybrid queries: Postgres full-text and pgvector nearest neighbours over the
// chunks the caller may see, plus full-text over the query's keywords in other languages, fused
// with RRF, one hit per record, each hit a resolved citation.
type Service struct {
	db        DB
	embedder  embed.Embedder // nil = full-text only
	expander  Expander       // nil = no cross-language expansion
	languages Languages      // nil = index.DefaultLanguages
	refs      RefResolver
	logger    *slog.Logger
	// embedTimeout bounds the query embedding: a busy CPU TEI degrades a search to full-text
	// instead of stalling the palette behind the embedding backlog.
	embedTimeout time.Duration
}

// ServiceOption configures a Service.
type ServiceOption func(*Service)

// WithExpander enables cross-language query expansion for queries that ask for it.
func WithExpander(e Expander) ServiceOption { return func(s *Service) { s.expander = e } }

// WithLanguages sets where the household's content languages come from (default: German,
// English and Russian for every household).
func WithLanguages(l Languages) ServiceOption { return func(s *Service) { s.languages = l } }

// WithQueryEmbedTimeout overrides DefaultQueryEmbedTimeout.
func WithQueryEmbedTimeout(d time.Duration) ServiceOption {
	return func(s *Service) {
		if d > 0 {
			s.embedTimeout = d
		}
	}
}

// NewService builds the service; embedder may be nil. The embedder should be a client dedicated
// to queries (no retries, short HTTP timeout), not the one the backlog uses.
func NewService(db DB, embedder embed.Embedder, resolver RefResolver, logger *slog.Logger, opts ...ServiceOption) *Service {
	s := &Service{db: db, embedder: embedder, refs: resolver, logger: logger, embedTimeout: DefaultQueryEmbedTimeout}
	for _, o := range opts {
		o(s)
	}
	return s
}

// DefaultQueryEmbedTimeout bounds the query embedding.
const DefaultQueryEmbedTimeout = 3 * time.Second

// Search runs q for the caller. Records the caller cannot see never enter the candidate lists
// (RLS on chunks), and a record whose citation does not resolve for the caller is dropped. The
// query is matched stemmed in each of the household's content languages and unstemmed, and
// expanded into keywords in each of them. The query embedding and the expansion run side by side,
// each bounded on its own; whichever fails is left out and named in Result.Degraded.
func (s *Service) Search(ctx context.Context, sc scope.Scope, q Query) (Result, error) {
	if err := sc.Validate(); err != nil {
		return Result{}, scope.ErrMissing
	}
	q, err := q.normalize()
	if err != nil {
		return Result{}, err
	}
	langs := contentLanguages(ctx, s.languages, sc, s.logger)
	configs := index.Configs(langs)
	var (
		wg     sync.WaitGroup
		vec    []float32
		exp    Expansion
		expErr error
	)
	if s.embedder != nil {
		wg.Go(func() { vec = s.queryVector(ctx, q.Text) })
	}
	if q.Expand && s.expander != nil && worthExpanding(q.Text) {
		wg.Go(func() {
			x, err := s.expander.Expand(ctx, sc.UserID, langs, q.Text)
			if err != nil {
				expErr = err
				return
			}
			if x == nil {
				x = Expansion{}
			}
			exp = x
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	res := Result{Mode: ModeFullText, Expansion: exp, Languages: langs}
	if vec != nil {
		res.Mode = ModeHybrid
	} else if s.embedder != nil {
		res.Degraded = append(res.Degraded, DegradedSemantic)
	}
	if expErr != nil {
		s.logger.WarnContext(ctx, "search: query expansion unavailable; searching as typed", "error", expErr)
		res.Degraded = append(res.Degraded, DegradedExpansion)
	}
	var terms []expandedTerm
	if exp != nil {
		terms = exp.terms(langs)
	}
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		lists := make([][]uuid.UUID, 0, 3)
		byID := map[uuid.UUID]candidate{}
		add := func(cs []candidate) {
			ids := make([]uuid.UUID, len(cs))
			for i, c := range cs {
				ids[i] = c.ID
				byID[c.ID] = c
			}
			lists = append(lists, ids)
		}
		fts, err := fullTextCandidates(ctx, tx, q, configs)
		if err != nil {
			return err
		}
		add(fts)
		if len(terms) > 0 {
			more, err := expandedCandidates(ctx, tx, q, terms)
			if err != nil {
				return err
			}
			add(more)
		}
		if vec != nil {
			near, err := vectorCandidates(ctx, tx, q, vec, s.embedder.Model())
			if err != nil {
				return err
			}
			add(near)
		}
		// Ask for more records than needed: some may not resolve (no resolver, or hidden).
		best := bestPerSubject(rrf(rrfK, lists...), byID, q.Limit*2)
		snipQuery := q.Text
		if exp != nil {
			snipQuery += " " + strings.Join(exp.All(langs), " ")
		}
		res.Hits, err = s.resolve(ctx, tx, sc, q.Limit, snipQuery, best)
		return err
	})
	return res, err
}

// Coverage reports how much of the caller's searchable text has a vector (narrowed to ls like a
// query): the palette warns that semantic results may be incomplete while the backlog drains.
func (s *Service) Coverage(ctx context.Context, sc scope.Scope, ls ListScope) (Coverage, error) {
	if err := sc.Validate(); err != nil {
		return Coverage{}, scope.ErrMissing
	}
	if ls == "" {
		ls = ScopeAll
	}
	if !ls.Valid() {
		return Coverage{}, errors.Join(ErrInvalid, errors.New("unknown scope"))
	}
	out := Coverage{Semantic: s.embedder != nil, Kinds: []KindCoverage{}}
	model := ""
	if s.embedder != nil {
		model = s.embedder.Model()
	}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		kinds, err := coverage(ctx, tx, ls, model)
		if err != nil {
			return err
		}
		for _, k := range kinds {
			out.Total += k.Total
			out.Embedded += k.Embedded
		}
		out.Kinds = kinds
		return nil
	})
	return out, err
}

func (s *Service) queryVector(ctx context.Context, text string) []float32 {
	ctx, cancel := context.WithTimeout(ctx, s.embedTimeout)
	defer cancel()
	vec, err := s.embedder.EmbedQuery(ctx, text)
	if err != nil {
		s.logger.WarnContext(ctx, "search: query embedding failed; full-text only", "error", err)
		return nil
	}
	if len(vec) != s.embedder.Dim() {
		s.logger.WarnContext(ctx, "search: query embedding has the wrong size; full-text only", "dim", len(vec))
		return nil
	}
	return vec
}

// resolve turns the best chunks into hits with citations, in order, at most q.Limit.
func (s *Service) resolve(ctx context.Context, tx pgx.Tx, sc scope.Scope, limit int, snipQuery string, best []scoredChunk) ([]Hit, error) {
	known := s.refs.Kinds()
	keys := make([]refs.Key, 0, len(best))
	for _, b := range best {
		if slices.Contains(known, b.SubjectKind) {
			keys = append(keys, refs.Key{Kind: b.SubjectKind, ID: b.SubjectID})
		}
	}
	if len(keys) == 0 {
		return []Hit{}, nil
	}
	resolved, err := s.refs.Resolve(ctx, tx, keys)
	if err != nil {
		return nil, err
	}
	byKey := make(map[refs.Key]refs.Ref, len(resolved))
	for _, r := range resolved {
		byKey[r.Key()] = r
	}
	hits := make([]Hit, 0, limit)
	for _, b := range best {
		ref, ok := byKey[refs.Key{Kind: b.SubjectKind, ID: b.SubjectID}]
		if !ok {
			continue
		}
		hits = append(hits, Hit{Ref: ref, Snippet: snippet(b.Content, snipQuery, snippetRunes), Score: b.Score,
			OccurredAt: b.OccurredAt, Mine: b.OwnerID == sc.UserID})
		if len(hits) == limit {
			break
		}
	}
	return hits, nil
}
