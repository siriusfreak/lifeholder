package search

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/embed"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/vocab"
)

// ModuleDB is what the module needs from db.DB: scoped transactions, plus the system path for the
// embedding sweep's member fan-out.
type ModuleDB interface {
	DB
	SystemDB
}

// Deps are the ports the module is built from.
type Deps struct {
	DB   ModuleDB
	Jobs interface {
		Inserter
		jobs.ManyInserter
	}
	Chunkers Chunkers       // every module's index.Chunker by subject kind
	Refs     RefResolver    // the refs registry
	Embedder embed.Embedder // nil = full-text only; the backlog's client
	// QueryEmbedder embeds queries (same model, its own client: no retries, a short timeout, so a
	// query never queues behind the backlog's retries). nil = Embedder.
	QueryEmbedder embed.Embedder
	// QueryEmbedTimeout bounds a query embedding (default DefaultQueryEmbedTimeout).
	QueryEmbedTimeout time.Duration
	// Expander adds keywords in the household's content languages to palette queries; nil = no
	// expansion.
	Expander Expander
	// Languages are the households' content languages (ADR 0009 §1); nil = German, English and
	// Russian for every household, what search always covered.
	Languages Languages
	// Embed shapes the embedding backlog (zero fields = defaults).
	Embed EmbedConfig
	// MailKinds are the subject kinds that are mail: search_records leaves them out for a caller
	// without mail (agenttools.MailAllowed).
	MailKinds []string
	Logger    *slog.Logger
}

// EmbeddingDim is the size of chunks.embedding (halfvec(1024), bge-m3).
const EmbeddingDim = 1024

// Module is the search bounded context.
type Module struct {
	module.Base
	deps    Deps
	index   *Index
	svc     *Service
	handler *EventHandler
	tool    agenttools.Tool
	logger  *slog.Logger
}

var _ module.Module = (*Module)(nil)

// New wires the module.
func New(d Deps) (*Module, error) {
	if d.DB == nil || d.Jobs == nil || d.Chunkers == nil || d.Refs == nil || d.Logger == nil {
		return nil, errors.New("search: DB, Jobs, Chunkers, Refs and Logger are required")
	}
	if d.Embedder != nil && d.Embedder.Dim() != EmbeddingDim {
		return nil, fmt.Errorf("search: the embedder makes %d-dimensional vectors; chunks store %d", d.Embedder.Dim(), EmbeddingDim)
	}
	if d.Embedder == nil {
		d.QueryEmbedder = nil
	} else if d.QueryEmbedder == nil {
		d.QueryEmbedder = d.Embedder
	} else if d.QueryEmbedder.Model() != d.Embedder.Model() || d.QueryEmbedder.Dim() != d.Embedder.Dim() {
		return nil, errors.New("search: the query embedder must serve the same model as the backlog's")
	}
	opts := []ServiceOption{WithQueryEmbedTimeout(d.QueryEmbedTimeout)}
	if d.Expander != nil {
		opts = append(opts, WithExpander(d.Expander))
	}
	if d.Languages != nil {
		opts = append(opts, WithLanguages(d.Languages))
	}
	svc := NewService(d.DB, d.QueryEmbedder, d.Refs, d.Logger, opts...)
	tool, err := NewTool(svc, MailKinds{Mail: d.MailKinds, All: d.Refs.Kinds})
	if err != nil {
		return nil, err
	}
	return &Module{
		deps:    d,
		index:   NewIndex(d.DB, d.Chunkers, d.Embedder, d.Jobs, d.Logger, d.Embed),
		svc:     svc,
		handler: &EventHandler{db: d.DB, chunkers: d.Chunkers, ins: d.Jobs},
		tool:    tool,
		logger:  d.Logger,
	}, nil
}

// Service returns the query use case.
func (m *Module) Service() *Service { return m.svc }

// Index returns the index; main hands it to the documents module as its Derived port.
func (m *Module) Index() *Index { return m.index }

var _ vocab.Consumer = (*Module)(nil)

// UseVocabulary implements vocab.Consumer: the composition's private-only record kinds reach the
// chunk writer (ADR 0002 §5a).
func (m *Module) UseVocabulary(r *vocab.Registry) {
	if r != nil {
		m.index.UsePrivacy(r)
	}
}

// EventHandler returns the dispatcher handler that queues re-indexing; main passes it to
// events.NewDispatcher.
func (m *Module) EventHandler() events.Handler { return m.handler }

// Name implements module.Module.
func (m *Module) Name() string { return "search" }

// Routes implements module.Module.
func (m *Module) Routes(mux *http.ServeMux, mw httpx.Chain) {
	Mount(mux, mw, NewServer(m.svc), m.logger)
}

// RPC implements module.Module: lifeholder.search.v1 over the REST handlers (rpc.go).
func (m *Module) RPC(s *rpc.Servers) { NewRPCServer(NewServer(m.svc)).Register(s.Public) }

// Jobs implements module.Module.
func (m *Module) Jobs(r jobs.Registry) error {
	if err := jobs.AddWorker(r, &IndexWorker{index: m.index}); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, &EmbedWorker{index: m.index}); err != nil {
		return err
	}
	if err := jobs.AddWorker(r, &SweepWorker{db: m.deps.DB, ins: m.deps.Jobs}); err != nil {
		return err
	}
	if m.deps.Embedder != nil {
		r.AddPeriodic(PeriodicSweep())
	}
	return nil
}

// Start implements module.Module: on the trigger path of chunks.tsv it starts the backfill of
// passages without a vector in the background (BackfillTSV); on the generated column it only
// looks.
func (m *Module) Start(ctx context.Context) error {
	m.startBackfill(ctx)
	return nil
}

// Tools implements module.Module.
func (m *Module) Tools() []agenttools.Tool {
	if m.tool == nil {
		return nil
	}
	return []agenttools.Tool{m.tool}
}
