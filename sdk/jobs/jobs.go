package jobs

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivertype"
	"github.com/riverqueue/rivercontrib/otelriver"
	"go.opentelemetry.io/otel/trace"

	"github.com/siriusfreak/lifeholder/sdk/observability"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Queue names (§9.2). Live work and bulk backfills use separate queues so a multi-day backfill
// never delays the 90 s mail sync or an approved action.
const (
	QueueDefault    = "default"
	QueueLiveGoogle = "live_google"
	QueueBulkGoogle = "bulk_google"
	QueueLLMLive    = "llm_live"
	QueueLLMBulk    = "llm_bulk"
	QueueEmbed      = "embed"
	QueueBank       = "bank"
	QueueActions    = "actions"
)

// Queues returns the queue configuration. Bulk and embed queues are narrow: CPU TEI and the LLM
// budget are the bottleneck, not River.
func Queues() map[string]river.QueueConfig {
	return map[string]river.QueueConfig{
		QueueDefault:    {MaxWorkers: 10},
		QueueLiveGoogle: {MaxWorkers: 4},
		QueueBulkGoogle: {MaxWorkers: 2},
		QueueLLMLive:    {MaxWorkers: 4},
		QueueLLMBulk:    {MaxWorkers: 2},
		QueueEmbed:      {MaxWorkers: 2},
		QueueBank:       {MaxWorkers: 2},
		QueueActions:    {MaxWorkers: 4},
	}
}

// LLMQueues are subject to the daily budget middleware.
var LLMQueues = []string{QueueLLMLive, QueueLLMBulk}

// ScopedArgs is embedded in the args of every per-owner job. The scope middleware reads these two
// fields from the encoded args and puts the scope into the worker's context, so the worker can
// only run InScope of the row owner. Args carry ids and enums only, never content (§9.2).
type ScopedArgs struct {
	UserID      uuid.UUID `json:"user_id"`
	HouseholdID uuid.UUID `json:"household_id"`
}

// Scoped builds ScopedArgs from a scope.
func Scoped(s scope.Scope) ScopedArgs {
	return ScopedArgs{UserID: s.UserID, HouseholdID: s.HouseholdID}
}

// Scope returns the scope the job runs in.
func (a ScopedArgs) Scope() scope.Scope {
	return scope.Scope{UserID: a.UserID, HouseholdID: a.HouseholdID}
}

// Registry is what modules receive in Module.Jobs. Workers are added with the generic AddWorker
// (Go methods cannot be generic), periodic jobs with AddPeriodic.
type Registry interface {
	Workers() *river.Workers
	AddPeriodic(p *river.PeriodicJob)
}

// Collector is the Registry implementation the composition root hands to every module.
type Collector struct {
	workers  *river.Workers
	periodic []*river.PeriodicJob
}

var _ Registry = (*Collector)(nil)

// NewCollector returns an empty registry.
func NewCollector() *Collector { return &Collector{workers: river.NewWorkers()} }

// Workers implements Registry.
func (c *Collector) Workers() *river.Workers { return c.workers }

// AddPeriodic implements Registry.
func (c *Collector) AddPeriodic(p *river.PeriodicJob) { c.periodic = append(c.periodic, p) }

// Periodic returns the collected periodic jobs.
func (c *Collector) Periodic() []*river.PeriodicJob { return c.periodic }

// AddWorker registers w and returns an error (instead of River's panic) on a duplicate kind.
func AddWorker[T river.JobArgs](r Registry, w river.Worker[T]) error {
	if err := river.AddWorkerSafely(r.Workers(), w); err != nil {
		return fmt.Errorf("jobs: %w", err)
	}
	return nil
}

// ClientConfig wires the River client.
type ClientConfig struct {
	Logger         *slog.Logger
	TracerProvider trace.TracerProvider
	Metrics        *observability.JobMetrics
	Budget         BudgetChecker // nil = no LLM budget
	Queues         map[string]river.QueueConfig
	// Extra middleware runs innermost (after scope/redaction), e.g. module-specific concerns.
	Extra []rivertype.Middleware
}

// Defaults chosen in §9.2: completed jobs are kept a day for debugging, stuck jobs are rescued a
// little after the longest worker timeout, and each worker without its own Timeout gets 5 min.
const (
	CompletedRetention   = 24 * time.Hour
	RescueStuckJobsAfter = 15 * time.Minute
	DefaultJobTimeout    = 5 * time.Minute
)

// Middleware returns the standard middleware stack, outermost first: tracing, metrics, error
// redaction, scope, budget. Redaction sits outside scope so that errors produced while resolving
// the scope are redacted too.
func Middleware(cfg ClientConfig) []rivertype.Middleware {
	mw := []rivertype.Middleware{
		otelriver.NewMiddleware(&otelriver.MiddlewareConfig{TracerProvider: cfg.TracerProvider, EnableTracePropagation: true}),
	}
	if cfg.Metrics != nil {
		mw = append(mw, &MetricsMiddleware{Metrics: cfg.Metrics})
	}
	mw = append(mw, &RedactMiddleware{Logger: cfg.Logger}, &ScopeMiddleware{})
	if cfg.Budget != nil {
		mw = append(mw, &BudgetMiddleware{Checker: cfg.Budget, Queues: LLMQueues})
	}
	return append(mw, cfg.Extra...)
}

// RiverConfig builds the river.Config shared by the real client and jobstest.
func RiverConfig(cfg ClientConfig, c *Collector) *river.Config {
	queues := cfg.Queues
	if queues == nil {
		queues = Queues()
	}
	rc := &river.Config{
		Logger:                      cfg.Logger,
		Queues:                      queues,
		Middleware:                  Middleware(cfg),
		CompletedJobRetentionPeriod: CompletedRetention,
		RescueStuckJobsAfter:        RescueStuckJobsAfter,
		JobTimeout:                  DefaultJobTimeout,
	}
	if c != nil {
		rc.Workers = c.Workers()
		rc.PeriodicJobs = c.Periodic()
	}
	return rc
}

// NewClient creates the River client on the app pool. River's tables have no RLS and the app role
// has DML on them; worker transactions still go through db.InScope.
func NewClient(pool *pgxpool.Pool, c *Collector, cfg ClientConfig) (*river.Client[pgx.Tx], error) {
	client, err := river.NewClient(riverpgxv5.New(pool), RiverConfig(cfg, c))
	if err != nil {
		return nil, fmt.Errorf("jobs: river client: %w", err)
	}
	return client, nil
}

// Stopper is the part of river.Client Shutdown needs.
type Stopper interface {
	Stop(ctx context.Context) error
	StopAndCancel(ctx context.Context) error
}

// Shutdown stops the client gracefully: running jobs get soft to finish, then they are
// cancelled (their contexts are cancelled, workers return, River marks them for retry) and we wait
// up to hard more. This is the SIGTERM sequence of §9.2 after /readyz went 503 and SSE closed.
func Shutdown(ctx context.Context, c Stopper, soft, hard time.Duration) error {
	softCtx, cancel := context.WithTimeout(ctx, soft)
	err := c.Stop(softCtx)
	cancel()
	if err == nil {
		return nil
	}
	hardCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), hard)
	defer cancel()
	return c.StopAndCancel(hardCtx)
}
