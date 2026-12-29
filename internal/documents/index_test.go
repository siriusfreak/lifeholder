package documents

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/jobstest"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestChunkerAndResolver(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	extracted := f.upload(t, f.hh.A, pdf, scope.Household)
	if _, err := jobstest.Run(t, f.db, NewExtractWorker(f.db, f.blobs, okExtractor(), f.outbox, false, discard),
		ExtractArgs{ScopedArgs: jobs.Scoped(f.hh.A), DocumentID: extracted.ID}, nil); err != nil {
		t.Fatal(err)
	}
	pending := f.upload(t, f.hh.A, uniquePDF(), scope.Private)

	err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		chunks, err := Chunker{}.Chunks(ctx, tx, extracted.ID)
		if err != nil {
			return err
		}
		if len(chunks) != 1 {
			t.Fatalf("chunks = %+v", chunks)
		}
		c := chunks[0]
		if c.SubjectKind != SubjectKind || c.SubjectID != extracted.ID || c.OwnerID != f.hh.A.UserID ||
			c.Visibility != scope.Household || c.Lang != "de" || c.Content != "Bescheid für 2025 über Einkommensteuer" ||
			c.Header != "Document: scan | tax_notice | 2026-05-04" || c.OccurredAt.Format("2006-01-02") != "2026-05-04" {
			t.Errorf("chunk = %+v", c)
		}
		none, err := Chunker{}.Chunks(ctx, tx, pending.ID)
		if err != nil || len(none) != 0 {
			t.Errorf("not extracted: %v %v", none, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	reg, err := refs.NewRegistry(Resolver{})
	if err != nil {
		t.Fatal(err)
	}
	keys := []refs.Key{{Kind: SubjectKind, ID: pending.ID}, {Kind: SubjectKind, ID: extracted.ID}, {Kind: SubjectKind, ID: uuid.New()}}
	resolve := func(s scope.Scope) []refs.Ref {
		var out []refs.Ref
		if err := f.db.InScope(ctx, s, func(tx pgx.Tx) error {
			var err error
			out, err = reg.Resolve(ctx, tx, keys)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if a := resolve(f.hh.A); len(a) != 2 || a[0].ID != pending.ID || a[1].URL != "/documents/"+extracted.ID.String() {
		t.Errorf("A refs = %+v", a)
	}
	// Titles are the documents' labels as lists show them, not the raw title column.
	for i, id := range []uuid.UUID{pending.ID, extracted.ID} {
		d, err := f.svc.Get(ctx, f.hh.A, id)
		if err != nil {
			t.Fatal(err)
		}
		if a := resolve(f.hh.A); a[i].Title != d.Label() {
			t.Errorf("ref %d title = %q, want label %q", i, a[i].Title, d.Label())
		}
	}
	if a := resolve(f.hh.A); a[1].Title == "scan" {
		t.Errorf("extracted document is named by its file name: %+v", a[1])
	}
	if b := resolve(f.hh.B); len(b) != 1 || b[0].ID != extracted.ID {
		t.Errorf("B refs = %+v (private document must be absent)", b)
	}
}
