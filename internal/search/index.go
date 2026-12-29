package search

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/sdk/embed"
	"github.com/siriusfreak/lifeholder/sdk/index"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// DB is the part of db.DB the index and the queries use: scoped transactions only.
type DB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
}

// Inserter enqueues jobs inside a transaction (River client or jobs.Deferred).
type Inserter interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// Chunkers finds the chunker of a subject kind; the composition root backs it with the chunkers
// every module contributes.
type Chunkers interface {
	Chunker(subjectKind string) (index.Chunker, bool)
}

// Index keeps the chunks table in step with the records: it re-chunks a record in its owner's
// scope, keeps unchanged passages (and their vectors), drops vanished ones and leaves changed
// ones for the embedding sweep. It also implements the documents module's Derived port, so a
// document's visibility change or delete reaches its chunks in the same transaction (§9.1).
type Index struct {
	db       DB
	chunkers Chunkers
	embedder embed.Embedder // nil = full-text only
	jobs     Inserter
	logger   *slog.Logger
	embedCfg EmbedConfig
	sem      chan struct{} // embedding requests in flight

	sizeMu sync.Mutex
	sizes  map[uuid.UUID]int // per member: the batch size the last run ended with (after splits)

	// privacy knows the record kinds that never become household-visible (UsePrivacy; unset: the
	// database's chunks_mail_private alone, which covers the mail kinds).
	privacy atomic.Pointer[privacyRules]
}

type privacyRules struct{ index.Privacy }

// checkShare refuses re-sharing the chunks of a private-only kind with the household.
func (x *Index) checkShare(kind string, v scope.Visibility) error {
	if p := x.privacy.Load(); p != nil {
		return index.CheckPrivacy(p, []index.Chunk{{SubjectKind: kind, Visibility: v}})
	}
	return nil
}

// UsePrivacy hands the index the composition's private-only record kinds (ADR 0002 §5a): a chunk of
// such a kind is refused household visibility for every unit, before the database's backstop.
func (x *Index) UsePrivacy(p index.Privacy) {
	if p != nil {
		x.privacy.Store(&privacyRules{p})
	}
}

// NewIndex builds the index; embedder may be nil. cfg's zero fields take the defaults.
func NewIndex(db DB, chunkers Chunkers, embedder embed.Embedder, ins Inserter, logger *slog.Logger, cfg EmbedConfig) *Index {
	cfg = cfg.WithDefaults()
	return &Index{db: db, chunkers: chunkers, embedder: embedder, jobs: ins, logger: logger, embedCfg: cfg,
		sem: make(chan struct{}, cfg.Concurrency), sizes: map[uuid.UUID]int{}}
}

// EmbedConfig returns the backlog settings in effect.
func (x *Index) EmbedConfig() EmbedConfig { return x.embedCfg }

// ErrForeignChunk means a chunker returned a passage of another owner, subject or household: the
// index job runs in the record owner's scope and can only write that owner's rows.
var ErrForeignChunk = errors.New("search: chunker returned a chunk of another record or owner")

// IndexStats says what one Index call changed.
type IndexStats struct {
	Written, Deleted int
}

// Index re-indexes one record in s, which must be the record owner's scope. A record that is gone
// or has no text loses its chunks. Calling it again without a change writes nothing.
func (x *Index) Index(ctx context.Context, s scope.Scope, kind string, id uuid.UUID) (IndexStats, error) {
	ch, ok := x.chunkers.Chunker(kind)
	if !ok {
		return IndexStats{}, nil
	}
	var st IndexStats
	err := x.db.InScope(ctx, s, func(tx pgx.Tx) error {
		chunks, err := ch.Chunks(ctx, tx, id)
		if err != nil {
			return fmt.Errorf("search: chunk %s: %w", kind, err)
		}
		if err := checkChunks(s, kind, id, chunks); err != nil {
			return err
		}
		if p := x.privacy.Load(); p != nil {
			if err := index.CheckPrivacy(p, chunks); err != nil {
				return err
			}
		}
		stored, err := subjectChunks(ctx, tx, kind, id)
		if err != nil {
			return err
		}
		for _, c := range chunks {
			hash := chunkHash(c)
			if old, ok := stored[c.Ordinal]; ok && bytes.Equal(old.Hash, hash) && old.Visibility == c.Visibility {
				continue
			}
			if err := upsertChunk(ctx, tx, c, hash); err != nil {
				return err
			}
			st.Written++
		}
		n, err := deleteChunks(ctx, tx, kind, id, len(chunks))
		if err != nil {
			return err
		}
		st.Deleted = int(n)
		if st.Written > 0 && x.embedder != nil {
			_, err = x.jobs.InsertTx(ctx, tx, EmbedArgs{ScopedArgs: jobs.Scoped(s)}, nil)
		}
		return err
	})
	return st, err
}

// checkChunks makes sure every chunk belongs to the record and to s: ordinals 0..n-1, the
// record's kind and id, the caller's own row, a valid visibility.
func checkChunks(s scope.Scope, kind string, id uuid.UUID, chunks []index.Chunk) error {
	for i, c := range chunks {
		switch {
		case c.SubjectKind != kind, c.SubjectID != id, c.Ordinal != i:
			return fmt.Errorf("%w: %s %s ordinal %d", ErrForeignChunk, kind, id, c.Ordinal)
		case c.OwnerID != s.UserID, c.HouseholdID != s.HouseholdID:
			return fmt.Errorf("%w: %s %s is not the job owner's", ErrForeignChunk, kind, id)
		case !c.Visibility.Valid():
			return fmt.Errorf("%w: %s %s visibility %q", ErrForeignChunk, kind, id, c.Visibility)
		}
	}
	return nil
}

// SetSubjectVisibility re-shares a record's chunks inside the caller's transaction (documents'
// Derived port). Mail chunks refuse 'household' by constraint (§9.11).
func (x *Index) SetSubjectVisibility(ctx context.Context, tx pgx.Tx, subjectKind string, id uuid.UUID, v scope.Visibility) error {
	if !v.Valid() {
		return fmt.Errorf("search: visibility %q", v)
	}
	if err := x.checkShare(subjectKind, v); err != nil {
		return err
	}
	return setChunksVisibility(ctx, tx, subjectKind, id, v)
}

// DeleteSubject removes a record's chunks inside the caller's transaction (documents' Derived port).
func (x *Index) DeleteSubject(ctx context.Context, tx pgx.Tx, subjectKind string, id uuid.UUID) error {
	_, err := deleteChunks(ctx, tx, subjectKind, id, 0)
	return err
}

// SetSubjectsVisibility re-shares the chunks of many records of one kind inside the caller's
// transaction (finance's Derived port: an account's transactions follow the account).
func (x *Index) SetSubjectsVisibility(ctx context.Context, tx pgx.Tx, subjectKind string, ids []uuid.UUID, v scope.Visibility) error {
	if !v.Valid() {
		return fmt.Errorf("search: visibility %q", v)
	}
	if err := x.checkShare(subjectKind, v); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE chunks SET visibility = $3 WHERE subject_kind = $1 AND subject_id = ANY($2) AND visibility <> $3`,
		subjectKind, ids, string(v))
	return err
}

// DeleteSubjects removes the chunks of many records of one kind inside the caller's transaction.
func (x *Index) DeleteSubjects(ctx context.Context, tx pgx.Tx, subjectKind string, ids []uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM chunks WHERE subject_kind = $1 AND subject_id = ANY($2)`, subjectKind, ids)
	return err
}

// EmbedConfig shapes the embedding backlog for a CPU text-embeddings server, where one request of
// a few thousand tokens takes seconds and a request queued behind it waits that long too.
type EmbedConfig struct {
	// BatchSize is the most passages sent in one request (default 16). A run starts there, halves
	// it after a request timed out and grows back after successes.
	BatchSize int
	// BatchTokens is the most estimated tokens in one request (default 1024), so one request stays
	// short enough that a query embedding queued behind it still answers in time.
	BatchTokens int
	// BatchTimeout bounds one request (default 90 s). A request that runs out is retried in halves;
	// a passage that runs out alone is set aside with a growing delay.
	BatchTimeout time.Duration
	// RunBudget is how long one run embeds before it yields (default 3 min); the worker's timeout
	// is this plus BatchTimeout plus a margin, so a run ends on its own, never by being killed.
	RunBudget time.Duration
	// Concurrency is how many embedding requests this process has in flight across all runs
	// (default 1): the rest of the server's cores stay free for query embeddings.
	Concurrency int
}

// Embedding backlog defaults.
const (
	DefaultEmbedBatchSize    = 16
	DefaultEmbedBatchTokens  = 1024
	DefaultEmbedBatchTimeout = 90 * time.Second
	DefaultEmbedRunBudget    = 3 * time.Minute
	DefaultEmbedConcurrency  = 1
	// embedRetryBase and embedRetryMax bound the delay before a set-aside passage is tried again.
	embedRetryBase = 15 * time.Minute
	embedRetryMax  = 24 * time.Hour
)

// WithDefaults fills zero fields with the defaults.
func (c EmbedConfig) WithDefaults() EmbedConfig {
	if c.BatchSize <= 0 {
		c.BatchSize = DefaultEmbedBatchSize
	}
	if c.BatchTokens <= 0 {
		c.BatchTokens = DefaultEmbedBatchTokens
	}
	if c.BatchTimeout <= 0 {
		c.BatchTimeout = DefaultEmbedBatchTimeout
	}
	if c.RunBudget <= 0 {
		c.RunBudget = DefaultEmbedRunBudget
	}
	if c.Concurrency <= 0 {
		c.Concurrency = DefaultEmbedConcurrency
	}
	return c
}

// ErrEmbedderBusy means the embedder answered "overloaded" even after its own retries; the run
// stops and is snoozed instead of burning an attempt.
var ErrEmbedderBusy = errors.New("search: the embedder is overloaded")

// embedFailure says what a failed request tells about the batch.
type embedFailure int

const (
	failDown     embedFailure = iota // the embedder is unreachable or broken: stop, retry the run later
	failBusy                         // overloaded (429): stop, snooze
	failTooLarge                     // timed out or rejected: the batch is the problem, split it
)

func classifyEmbedError(err error) embedFailure {
	if errors.Is(err, context.DeadlineExceeded) {
		return failTooLarge
	}
	var se *embed.StatusError
	if errors.As(err, &se) {
		switch se.StatusCode {
		case http.StatusTooManyRequests:
			return failBusy
		case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity,
			http.StatusRequestTimeout, http.StatusGatewayTimeout:
			return failTooLarge
		}
		return failDown
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return failTooLarge
	}
	return failDown
}

// EmbedPending embeds the caller's passages that have no vector in the embedder's space yet, at
// most maxBatches requests and at most the run budget long. Every batch is stored in its own
// transaction as soon as it is embedded, so a run cut short (timeout, shutdown, embedder outage)
// loses at most the batch in flight and the next run starts after what is done. more is true
// when passages are left.
func (x *Index) EmbedPending(ctx context.Context, s scope.Scope, maxBatches int) (done int, more bool, err error) {
	if x.embedder == nil {
		return 0, false, nil
	}
	cfg := x.embedCfg
	model := x.embedder.Model()
	// A run starts at the size the member's last run ended with: when a batch keeps timing out,
	// the halving goes on across runs until the passage at fault is alone and set aside, even
	// when one run's budget fits only a couple of requests.
	size := x.batchSize(s.UserID)
	defer func() { x.setBatchSize(s.UserID, size) }()
	deadline := time.Now().Add(cfg.RunBudget)
	for range maxBatches {
		if time.Now().After(deadline) {
			return done, true, nil
		}
		var pending []pendingEmbedding
		if err := x.db.InScope(ctx, s, func(tx pgx.Tx) error {
			var err error
			pending, err = pendingChunks(ctx, tx, model, size)
			return err
		}); err != nil {
			return done, false, err
		}
		if len(pending) == 0 {
			return done, false, nil
		}
		// A short read that was sent whole leaves nothing pending.
		last := len(pending) < size
		read := len(pending)
		pending = capTokens(pending, cfg.BatchTokens)
		last = last && len(pending) == read
		vecs, err := x.embedBatch(ctx, pending, deadline)
		if err != nil {
			if errors.Is(err, errSlotWait) {
				return done, true, nil
			}
			if ctx.Err() != nil {
				return done, true, ctx.Err()
			}
			switch classifyEmbedError(err) {
			case failBusy:
				return done, true, fmt.Errorf("%w: %w", ErrEmbedderBusy, err)
			case failDown:
				return done, true, fmt.Errorf("search: embed: %w", err)
			}
			if len(pending) > 1 {
				size = max(1, len(pending)/2)
				continue
			}
			// This passage alone is too much for the embedder: set it aside, go on with the rest.
			if err := x.db.InScope(ctx, s, func(tx pgx.Tx) error { return deferEmbedding(ctx, tx, pending[0]) }); err != nil {
				return done, true, err
			}
			x.logger.WarnContext(ctx, "search: passage set aside after the embedder failed on it alone",
				"chunk_id", pending[0].ID, "error", err)
			continue
		}
		if err := x.db.InScope(ctx, s, func(tx pgx.Tx) error {
			for i, p := range pending {
				if len(vecs[i]) != x.embedder.Dim() {
					return fmt.Errorf("search: embedding has %d dimensions, want %d", len(vecs[i]), x.embedder.Dim())
				}
				if err := setEmbedding(ctx, tx, p, vecs[i], model); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return done, true, err
		}
		done += len(pending)
		size = min(cfg.BatchSize, size*2)
		if last {
			return done, false, nil
		}
	}
	return done, true, nil
}

// capTokens keeps the longest prefix of passages within tokens estimated tokens, at least one.
func capTokens(pending []pendingEmbedding, tokens int) []pendingEmbedding {
	n := 0
	for i, p := range pending {
		n += embed.EstimateTokens(p.Text)
		if n > tokens && i > 0 {
			return pending[:i]
		}
	}
	return pending
}

// batchSize is the size member's next run starts with.
func (x *Index) batchSize(member uuid.UUID) int {
	x.sizeMu.Lock()
	defer x.sizeMu.Unlock()
	if n, ok := x.sizes[member]; ok && n >= 1 && n <= x.embedCfg.BatchSize {
		return n
	}
	return x.embedCfg.BatchSize
}

func (x *Index) setBatchSize(member uuid.UUID, n int) {
	x.sizeMu.Lock()
	defer x.sizeMu.Unlock()
	if n >= x.embedCfg.BatchSize {
		delete(x.sizes, member)
		return
	}
	x.sizes[member] = max(1, n)
}

// errSlotWait means the run's budget ran out while it waited for a free request slot.
var errSlotWait = errors.New("search: run budget spent waiting for the embedder")

// embedBatch sends one request, waiting for a free slot first, at most until the run's deadline
// (so a run never outlives budget + one request, whatever other runs hold the slot). The slot
// wait does not count against the request's timeout.
func (x *Index) embedBatch(ctx context.Context, pending []pendingEmbedding, deadline time.Time) ([][]float32, error) {
	wait := time.NewTimer(time.Until(deadline))
	defer wait.Stop()
	select {
	case x.sem <- struct{}{}:
	case <-wait.C:
		return nil, errSlotWait
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-x.sem }()
	bctx, cancel := context.WithTimeout(ctx, x.embedCfg.BatchTimeout)
	defer cancel()
	texts := make([]string, len(pending))
	for i, p := range pending {
		texts[i] = p.Text
	}
	vecs, err := x.embedder.EmbedDocuments(bctx, texts)
	if err != nil {
		return nil, err
	}
	if len(vecs) != len(pending) {
		return nil, fmt.Errorf("search: embedder returned %d vectors for %d passages", len(vecs), len(pending))
	}
	return vecs, nil
}
