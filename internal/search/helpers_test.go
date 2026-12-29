package search

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/embed"
	"github.com/siriusfreak/lifeholder/sdk/index"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

// recordingInserter stands in for River.
type recordingInserter struct {
	mu   sync.Mutex
	args []river.JobArgs
}

func (r *recordingInserter) InsertTx(_ context.Context, _ pgx.Tx, args river.JobArgs, _ *river.InsertOpts) (*rivertype.JobInsertResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.args = append(r.args, args)
	return &rivertype.JobInsertResult{Job: &rivertype.JobRow{}}, nil
}

func (r *recordingInserter) InsertManyTx(_ context.Context, _ pgx.Tx, params []river.InsertManyParams) ([]*rivertype.JobInsertResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*rivertype.JobInsertResult, len(params))
	for i, p := range params {
		r.args = append(r.args, p.Args)
		out[i] = &rivertype.JobInsertResult{Job: &rivertype.JobRow{}}
	}
	return out, nil
}

func (r *recordingInserter) take() []river.JobArgs {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.args
	r.args = nil
	return out
}

// fakeChunker serves scripted passages per record, like a module's chunker reading its row.
type fakeChunker struct {
	kind string
	mu   sync.Mutex
	recs map[uuid.UUID]fakeRecord
}

type fakeRecord struct {
	owner scope.Scope
	vis   scope.Visibility
	lang  string
	parts []string
}

func newFakeChunker(kind string) *fakeChunker {
	return &fakeChunker{kind: kind, recs: map[uuid.UUID]fakeRecord{}}
}

func (f *fakeChunker) set(id uuid.UUID, r fakeRecord) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.recs[id] = r
}

func (f *fakeChunker) remove(id uuid.UUID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.recs, id)
}

func (f *fakeChunker) SubjectKind() string { return f.kind }

func (f *fakeChunker) Chunks(_ context.Context, _ pgx.Tx, id uuid.UUID) ([]index.Chunk, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.recs[id]
	if !ok {
		return nil, nil
	}
	out := make([]index.Chunk, len(r.parts))
	for i, p := range r.parts {
		out[i] = index.Chunk{SubjectKind: f.kind, SubjectID: id, Ordinal: i, OwnerID: r.owner.UserID,
			HouseholdID: r.owner.HouseholdID, Visibility: r.vis, Lang: r.lang, Header: f.kind + " header",
			Content: p, OccurredAt: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)}
	}
	return out, nil
}

// chunkerMap is the Chunkers port over a map, as main builds it.
type chunkerMap map[string]index.Chunker

func (m chunkerMap) Chunker(kind string) (index.Chunker, bool) {
	c, ok := m[kind]
	return c, ok
}

// fakeRefs resolves every id of its kinds to a ref, except the hidden ones (a record the viewer
// cannot see, or one deleted since it was indexed).
type fakeRefs struct {
	kinds  []string
	hidden map[uuid.UUID]bool
}

func (f fakeRefs) Kinds() []string { return f.kinds }

// Resolve reads the record's visibility from its passages, under the viewer's RLS like a real resolver.
func (f fakeRefs) Resolve(ctx context.Context, tx pgx.Tx, keys []refs.Key) ([]refs.Ref, error) {
	var out []refs.Ref
	for _, k := range keys {
		if f.hidden[k.ID] {
			continue
		}
		var vis string
		err := tx.QueryRow(ctx, `SELECT visibility FROM chunks WHERE subject_kind = $1 AND subject_id = $2 LIMIT 1`, k.Kind, k.ID).Scan(&vis)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, refs.Ref{Kind: k.Kind, ID: k.ID, Title: k.Kind + " " + k.ID.String()[:8], URL: "/" + k.Kind,
			Visibility: scope.Visibility(vis)})
	}
	return out, nil
}

type fixture struct {
	db    *dbtest.DB
	hh    dbtest.Household
	jobs  *recordingInserter
	notes *fakeChunker
	mails *fakeChunker
	emb   *embed.Fake
	index *Index
	svc   *Service
	refs  fakeRefs
}

func newFixture(t *testing.T, withEmbedder bool) *fixture {
	t.Helper()
	d := dbtest.New(t)
	f := &fixture{db: d, hh: d.SeedHousehold(t), jobs: &recordingInserter{}, notes: newFakeChunker("note"),
		mails: newFakeChunker("email"), refs: fakeRefs{kinds: []string{"email", "note"}, hidden: map[uuid.UUID]bool{}}}
	var emb embed.Embedder
	if withEmbedder {
		f.emb = embed.NewFake(1024)
		emb = f.emb
	}
	chunkers := chunkerMap{"note": f.notes, "email": f.mails}
	f.index = NewIndex(d, chunkers, emb, f.jobs, discard, EmbedConfig{})
	f.svc = NewService(d, emb, f.refs, discard)
	return f
}

// note indexes a note record and returns its id.
func (f *fixture) note(t *testing.T, owner scope.Scope, vis scope.Visibility, lang string, parts ...string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	f.notes.set(id, fakeRecord{owner: owner, vis: vis, lang: lang, parts: parts})
	if _, err := f.index.Index(context.Background(), owner, "note", id); err != nil {
		t.Fatalf("index note: %v", err)
	}
	return id
}

func (f *fixture) search(t *testing.T, s scope.Scope, q Query) Result {
	t.Helper()
	res, err := f.svc.Search(context.Background(), s, q)
	if err != nil {
		t.Fatalf("search %q: %v", q.Text, err)
	}
	return res
}

func hitIDs(r Result) []uuid.UUID {
	out := make([]uuid.UUID, len(r.Hits))
	for i, h := range r.Hits {
		out[i] = h.Ref.ID
	}
	return out
}

func countChunks(t *testing.T, d *dbtest.DB, s scope.Scope, id uuid.UUID) (total, embedded int) {
	t.Helper()
	ctx := context.Background()
	if err := d.InScope(ctx, s, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*), count(embedding) FROM chunks WHERE subject_id = $1`, id).Scan(&total, &embedded)
	}); err != nil {
		t.Fatal(err)
	}
	return total, embedded
}
