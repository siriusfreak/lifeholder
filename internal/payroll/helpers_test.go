package payroll

import (
	"context"
	"crypto/sha256"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

var t0 = time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)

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

func (r *recordingInserter) salaryJobs() []SalaryArgs {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []SalaryArgs
	for _, a := range r.args {
		if p, ok := a.(SalaryArgs); ok {
			out = append(out, p)
		}
	}
	return out
}

func (r *recordingInserter) parseJobs() []ParseArgs {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []ParseArgs
	for _, a := range r.args {
		if p, ok := a.(ParseArgs); ok {
			out = append(out, p)
		}
	}
	return out
}

// dbDocs stands in for the documents adapter: documents are real rows (payslips reference them),
// read under RLS; the text comes from the extraction JSON like the real adapter.
type dbDocs struct{ db *dbtest.DB }

func (d dbDocs) Document(ctx context.Context, s scope.Scope, id uuid.UUID) (SourceDocument, error) {
	var doc SourceDocument
	err := d.db.InScope(ctx, s, func(tx pgx.Tx) error {
		var vis string
		err := tx.QueryRow(ctx, `SELECT id, owner_id, visibility, title, COALESCE(doc_type, ''),
				COALESCE(extracted->>'full_text', '') FROM documents WHERE id = $1`, id).
			Scan(&doc.ID, &doc.OwnerID, &vis, &doc.Title, &doc.DocType, &doc.Text)
		doc.Visibility = scope.Visibility(vis)
		if err == pgx.ErrNoRows {
			return ErrDocumentNotFound
		}
		return err
	})
	return doc, err
}

// addDocument inserts an extracted document with text as its transcription.
func addDocument(t *testing.T, d *dbtest.DB, s scope.Scope, v scope.Visibility, docType, text string) uuid.UUID {
	t.Helper()
	sum := sha256.Sum256([]byte(text + uuid.NewString()))
	var id uuid.UUID
	err := d.InScope(context.Background(), s, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `INSERT INTO documents (owner_id, household_id, visibility, blob_key, sha256,
				mime_type, size_bytes, title, source, status, doc_type, extracted)
			VALUES ($1, $2, $3, gen_random_uuid(), $4, 'application/pdf', 1, 'doc', 'upload', 'extracted', NULLIF($5, ''),
				jsonb_build_object('full_text', $6::text)) RETURNING id`,
			s.UserID, s.HouseholdID, string(v), sum[:], docType, text).Scan(&id)
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

type fakeExtractor struct {
	mu    sync.Mutex
	res   *llm.Extraction
	err   error
	calls int
}

func (f *fakeExtractor) Extract(_ context.Context, req llm.ExtractRequest) (*llm.Extraction, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return f.res, f.err
}

type fakeTasks struct {
	mu     sync.Mutex
	tasks  map[string]tasksport.NewTask
	closed map[string]bool
	err    error
}

func (f *fakeTasks) CloseTask(_ context.Context, _ scope.Scope, key string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed == nil {
		f.closed = map[string]bool{}
	}
	_, ok := f.tasks[key]
	f.closed[key] = ok
	return ok, nil
}

func (f *fakeTasks) CreateTask(_ context.Context, _ scope.Scope, t tasksport.NewTask) (uuid.UUID, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return uuid.Nil, false, f.err
	}
	_, existed := f.tasks[t.DedupeKey]
	f.tasks[t.DedupeKey] = t
	return uuid.New(), !existed, nil
}

type fixture struct {
	db    *dbtest.DB
	hh    dbtest.Household
	jobs  *recordingInserter
	ex    *fakeExtractor
	tasks *fakeTasks
	svc   *Service
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	d := dbtest.New(t)
	// Whatever the test stored reads back as written and has no German column (ADR 0007 §2, the
	// contract); runs before the database is dropped (cleanups run last in, first out).
	t.Cleanup(func() {
		checkStoredFigures(t, d)
		checkNoGermanColumns(t, d)
	})
	f := &fixture{db: d, hh: d.SeedHousehold(t), jobs: &recordingInserter{}, ex: &fakeExtractor{},
		tasks: &fakeTasks{tasks: map[string]tasksport.NewTask{}}}
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	c := clock.NewFake(t0)
	f.svc = NewService(d, events.NewOutbox(catalog, f.jobs, c), f.jobs, dbDocs{d}, f.ex, f.tasks, c, discard)
	return f
}

func (f *fixture) eventKinds(t *testing.T, s scope.Scope) []string {
	t.Helper()
	var out []string
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		rows, err := tx.Query(context.Background(), `SELECT kind FROM events ORDER BY id`)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}
