package server

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	identport "github.com/siriusfreak/lifeholder/internal/identity/port"
	"github.com/siriusfreak/lifeholder/internal/search"
	"github.com/siriusfreak/lifeholder/sdk/embed"
	"github.com/siriusfreak/lifeholder/sdk/index"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// wireSearch builds the search module. The chunkers and the refs registry are collected from all
// modules after module.NewSet, so they are passed as getters read on first use (nothing searches
// or indexes before serving starts). Its component hands Index() to documents and mail as derived
// rows (same-tx visibility/delete) and EventHandler() to the event dispatcher.
//
// No embedding provider (the tei plugin, EMBED_URL) ⇒ d.Embedder is nil ⇒ full-text search only, no
// embedding sweep.
//
// Search talks to the embedding server through two clients of its own: the backlog's (long timeout, a retry, small
// batches: SEARCH_EMBED_BATCH_SIZE, SEARCH_EMBED_BATCH_TOKENS, SEARCH_EMBED_BATCH_TIMEOUT,
// SEARCH_EMBED_RUN_BUDGET, SEARCH_EMBED_CONCURRENCY) and the queries' (no retry, short timeout:
// SEARCH_QUERY_EMBED_TIMEOUT), so a query never waits behind the backlog's retries. Lexical search
// stems a query in the household's content languages (identity's settings, search.Deps.Languages),
// and palette queries are expanded into keywords in those languages by SEARCH_LLM_MODEL (default
// MAIL_LLM_MODEL, then claude-haiku; on another primary provider its default model), on the primary
// provider only, within SEARCH_EXPAND_TIMEOUT; SEARCH_EXPAND=false turns that off.
func wireSearch(d wireDeps, chunkers func() map[string]index.Chunker, refsReg func() *refs.Registry) (*search.Module, error) {
	cfg, err := loadSearchConfig(d.Getenv)
	if err != nil {
		return nil, err
	}
	deps := search.Deps{DB: d.Pools.ForModule(), Jobs: d.Jobs, Chunkers: lazyChunkers(chunkers),
		Refs: lazyRefs(refsReg), Embedder: d.Embedder, Embed: cfg.embed, QueryEmbedTimeout: cfg.queryEmbedTimeout,
		MailKinds: mailSubjectKinds, Logger: d.Logger}
	if d.Households != nil {
		deps.Languages = contentLanguages(d.Households)
	}
	if d.NewEmbedder != nil && d.Embedder != nil {
		if deps.Embedder, err = d.NewEmbedder(embed.Options{HTTPClient: d.HTTPClient(cfg.embed.BatchTimeout + 30*time.Second),
			Attempts: 2, Backoff: 2 * time.Second, BatchSize: cfg.embed.BatchSize, BatchTokens: cfg.embed.BatchTokens}); err != nil {
			return nil, err
		}
		if deps.QueryEmbedder, err = d.NewEmbedder(embed.Options{HTTPClient: d.HTTPClient(cfg.queryEmbedTimeout + time.Second),
			Attempts: 1}); err != nil {
			return nil, err
		}
	}
	// Without an LLM provider a palette query is searched as typed (no expansion to try and fail).
	if ex := d.OptionalExtractor(); cfg.expand && ex != nil {
		deps.Expander = search.NewLLMExpander(ex, cfg.expandModel, cfg.expandTimeout, d.Now)
	}
	return search.New(deps)
}

// contentLanguages are the content languages of the caller's household (ADR 0009 §1) from
// identity's settings port, cached there; search falls back to de, en, ru when they cannot be read.
func contentLanguages(settings identport.Settings) search.Languages {
	return search.LanguagesFunc(func(ctx context.Context, s scope.Scope) ([]string, error) {
		h, err := settings.Settings(ctx, s)
		return h.ContentLanguages, err
	})
}

// searchConfig is the search module's environment.
type searchConfig struct {
	embed             search.EmbedConfig
	queryEmbedTimeout time.Duration
	expand            bool
	expandModel       string
	expandTimeout     time.Duration
}

func loadSearchConfig(getenv func(string) string) (searchConfig, error) {
	c := searchConfig{expand: true}
	var errs []error
	num := func(k string, dst *int) {
		if v := strings.TrimSpace(getenv(k)); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				errs = append(errs, fmt.Errorf("%s: want a positive integer", k))
				return
			}
			*dst = n
		}
	}
	dur := func(k string, dst *time.Duration) {
		if v := strings.TrimSpace(getenv(k)); v != "" {
			d, err := time.ParseDuration(v)
			if err != nil || d <= 0 {
				errs = append(errs, fmt.Errorf("%s: want a positive duration such as 90s", k))
				return
			}
			*dst = d
		}
	}
	num("SEARCH_EMBED_BATCH_SIZE", &c.embed.BatchSize)
	num("SEARCH_EMBED_BATCH_TOKENS", &c.embed.BatchTokens)
	num("SEARCH_EMBED_CONCURRENCY", &c.embed.Concurrency)
	dur("SEARCH_EMBED_BATCH_TIMEOUT", &c.embed.BatchTimeout)
	dur("SEARCH_EMBED_RUN_BUDGET", &c.embed.RunBudget)
	dur("SEARCH_QUERY_EMBED_TIMEOUT", &c.queryEmbedTimeout)
	dur("SEARCH_EXPAND_TIMEOUT", &c.expandTimeout)
	if v := strings.TrimSpace(getenv("SEARCH_EXPAND")); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			errs = append(errs, errors.New("SEARCH_EXPAND: want true or false"))
		}
		c.expand = b
	}
	c.expandModel = envOr(getenv, "SEARCH_LLM_MODEL", envOr(getenv, "MAIL_LLM_MODEL", search.DefaultExpansionModel))
	// Defaults resolved here so the HTTP client timeouts above are derived from real values.
	c.embed = c.embed.WithDefaults()
	if c.queryEmbedTimeout == 0 {
		c.queryEmbedTimeout = search.DefaultQueryEmbedTimeout
	}
	return c, errors.Join(errs...)
}

// errNotBound means a lazily wired registry was used before newApp built it.
var errNotBound = errors.New("registry used before newApp built it")

// lazyChunkers is search.Chunkers over the chunker map newApp builds after the modules.
type lazyChunkers func() map[string]index.Chunker

func (l lazyChunkers) Chunker(kind string) (index.Chunker, bool) {
	c, ok := l()[kind]
	return c, ok
}

// lazyRefs is the search and agent RefResolver over the refs registry newApp builds after the
// modules.
type lazyRefs func() *refs.Registry

func (l lazyRefs) Kinds() []string {
	if r := l(); r != nil {
		return r.Kinds()
	}
	return nil
}

func (l lazyRefs) Resolve(ctx context.Context, tx pgx.Tx, keys []refs.Key) ([]refs.Ref, error) {
	r := l()
	if r == nil {
		return nil, errNotBound
	}
	return r.Resolve(ctx, tx, keys)
}
