package documents

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/siriusfreak/lifeholder/sdk/blob"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

var pdf = []byte("%PDF-1.4\n1 0 obj << /Type /Catalog >> endobj\ntrailer << /Root 1 0 R >>\n%%EOF\n")

// recordingInserter stands in for River: it records what would have been enqueued.
type recordingInserter struct {
	mu   sync.Mutex
	args []river.JobArgs
	err  error
}

func (r *recordingInserter) InsertTx(_ context.Context, _ pgx.Tx, args river.JobArgs, _ *river.InsertOpts) (*rivertype.JobInsertResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return nil, r.err
	}
	r.args = append(r.args, args)
	return &rivertype.JobInsertResult{Job: &rivertype.JobRow{}}, nil
}

func (r *recordingInserter) extractJobs() []ExtractArgs {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []ExtractArgs
	for _, a := range r.args {
		if e, ok := a.(ExtractArgs); ok {
			out = append(out, e)
		}
	}
	return out
}

// recordingDerived records derived-row hooks.
type recordingDerived struct {
	visibility []scope.Visibility
	deleted    []uuid.UUID
}

func (r *recordingDerived) SetSubjectVisibility(_ context.Context, _ pgx.Tx, kind string, _ uuid.UUID, v scope.Visibility) error {
	if kind != SubjectKind {
		return errors.New("wrong subject kind")
	}
	r.visibility = append(r.visibility, v)
	return nil
}

func (r *recordingDerived) DeleteSubject(_ context.Context, _ pgx.Tx, _ string, id uuid.UUID) error {
	r.deleted = append(r.deleted, id)
	return nil
}

type fixture struct {
	db      *dbtest.DB
	hh      dbtest.Household
	blobs   *blob.Memory
	jobs    *recordingInserter
	derived *recordingDerived
	outbox  *events.Outbox
	svc     *Service
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	d := dbtest.New(t)
	f := &fixture{db: d, hh: d.SeedHousehold(t), blobs: blob.NewMemory(nil), jobs: &recordingInserter{}, derived: &recordingDerived{}}
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	f.outbox = events.NewOutbox(catalog, f.jobs, clock.System{})
	f.svc = NewService(d, f.blobs, f.outbox, f.jobs, ServiceConfig{MaxUploadBytes: 1 << 20, Derived: []Derived{f.derived}}, discard)
	return f
}

type eventRow struct {
	kind       string
	visibility scope.Visibility
}

// eventsFor lists the events about subject visible in s, oldest first.
func (f *fixture) eventsFor(t *testing.T, s scope.Scope, subject uuid.UUID) []eventRow {
	t.Helper()
	var out []eventRow
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		rows, err := tx.Query(context.Background(), `SELECT kind, visibility FROM events WHERE subject_id = $1 ORDER BY id`, subject)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var e eventRow
			var v string
			if err := rows.Scan(&e.kind, &v); err != nil {
				return err
			}
			e.visibility = scope.Visibility(v)
			out = append(out, e)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (f *fixture) upload(t *testing.T, s scope.Scope, data []byte, v scope.Visibility) Document {
	t.Helper()
	d, created, err := f.svc.Upload(context.Background(), s, UploadInput{Filename: "scan.pdf", Data: data, Visibility: v})
	if err != nil || !created {
		t.Fatalf("upload: created=%v err=%v", created, err)
	}
	return d
}

func uniquePDF() []byte {
	return append(append([]byte{}, pdf...), []byte("% "+uuid.NewString()+"\n")...)
}
