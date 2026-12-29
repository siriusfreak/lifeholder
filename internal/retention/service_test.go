package retention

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

	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var discard = slog.New(slog.NewTextHandler(io.Discard, nil))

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

func (r *recordingInserter) clears() []ClearArgs {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []ClearArgs
	for _, a := range r.args {
		if c, ok := a.(ClearArgs); ok {
			out = append(out, c)
		}
	}
	return out
}

// fakeDocs plays the documents module: it reads the visible documents' ids and owners from the
// database (RLS) and adds the rule inputs kept in memory; ClearOriginalLocation clears the owner's own.
type fakeDocs struct {
	db       *dbtest.DB
	mu       sync.Mutex
	inputs   map[uuid.UUID]Document
	cleared  map[uuid.UUID]uuid.UUID // document -> who cleared it
	failNext bool                    // the next clear fails (a lost connection after the mark committed)
}

func (f *fakeDocs) RetentionDocuments(ctx context.Context, s scope.Scope) ([]Document, error) {
	var out []Document
	err := f.db.InScope(ctx, s, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT id, owner_id, visibility, COALESCE(original_location, '') FROM documents ORDER BY created_at`)
		if err != nil {
			return err
		}
		defer rows.Close()
		f.mu.Lock()
		defer f.mu.Unlock()
		for rows.Next() {
			var id, owner uuid.UUID
			var vis, loc string
			if err := rows.Scan(&id, &owner, &vis, &loc); err != nil {
				return err
			}
			d := f.inputs[id]
			d.ID, d.OwnerID, d.Visibility, d.OriginalLocation = id, owner, scope.Visibility(vis), loc
			out = append(out, d)
		}
		return rows.Err()
	})
	return out, err
}

func (f *fakeDocs) ClearOriginalLocation(ctx context.Context, s scope.Scope, id uuid.UUID) error {
	f.mu.Lock()
	if f.failNext {
		f.failNext = false
		f.mu.Unlock()
		return errors.New("connection lost")
	}
	f.cleared[id] = s.UserID
	f.mu.Unlock()
	return f.db.InScope(ctx, s, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE documents SET original_location = NULL WHERE id = $1 AND owner_id = lh_user_id()`, id)
		if err == nil && tag.RowsAffected() == 0 {
			err = errors.New("not the owner's document")
		}
		return err
	})
}

type fixture struct {
	db   *dbtest.DB
	hh   dbtest.Household
	jobs *recordingInserter
	docs *fakeDocs
	clk  *clock.Fake
	svc  *Service
}

func newFixture(t *testing.T, now string) *fixture {
	t.Helper()
	d := dbtest.New(t)
	f := &fixture{db: d, hh: d.SeedHousehold(t), jobs: &recordingInserter{},
		docs: &fakeDocs{db: d, inputs: map[uuid.UUID]Document{}, cleared: map[uuid.UUID]uuid.UUID{}}, clk: clock.NewFake(day(now))}
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	m, err := New(Deps{DB: d, Publisher: events.NewOutbox(catalog, f.jobs, f.clk), Jobs: f.jobs, Documents: f.docs,
		Locations: f.docs, Clock: f.clk, Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	f.svc = m.Service()
	return f
}

// add inserts a document row of s with the given paper location and rule inputs.
func (f *fixture) add(t *testing.T, s scope.Scope, vis scope.Visibility, location string, in Document) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	var loc any
	if location != "" {
		loc = location
	}
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `INSERT INTO documents (owner_id, household_id, visibility, blob_key, sha256,
			mime_type, size_bytes, title, source, original_location) VALUES ($1, $2, $3, gen_random_uuid(),
			sha256(gen_random_uuid()::text::bytea), 'application/pdf', 1, 'd', 'upload', $4) RETURNING id`,
			s.UserID, s.HouseholdID, string(vis), loc).Scan(&id)
	})
	if err != nil {
		t.Fatal(err)
	}
	f.docs.mu.Lock()
	f.docs.inputs[id] = in
	f.docs.mu.Unlock()
	return id
}

func (f *fixture) overview(t *testing.T, s scope.Scope) Overview {
	t.Helper()
	o, err := f.svc.Overview(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func ids(xs []Item) map[uuid.UUID]Item {
	out := map[uuid.UUID]Item{}
	for _, x := range xs {
		out[x.Doc.ID] = x
	}
	return out
}

func handwerker() Document {
	return Document{DocType: "invoice", Title: "Malerbetrieb Rechnung", TaxCategory: "Handwerkerleistung_35a",
		Date: ptr(day("2023-06-14")), HasCopy: true}
}

func TestOverviewAndShred(t *testing.T) {
	f := newFixture(t, "2026-01-01")
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	inv := f.add(t, a, scope.Private, "Ordner Haus", handwerker())
	noCopy := handwerker()
	noCopy.HasCopy = false
	nc := f.add(t, a, scope.Private, "Ordner Haus", noCopy)
	permit := f.add(t, a, scope.Private, "Mappe", Document{DocType: "other", Title: "Aufenthaltstitel", HasCopy: true})
	noPaper := f.add(t, a, scope.Private, "", handwerker())
	shared := f.add(t, a, scope.Household, "Ordner Haus", handwerker())

	o := f.overview(t, a)
	may := ids(o.MayShred)
	if _, ok := may[inv]; !ok {
		t.Fatalf("2023 Handwerker invoice not in «may shred» on 1.1.2026: %+v", o)
	}
	for _, id := range []uuid.UUID{nc, permit, noPaper} {
		if _, ok := may[id]; ok {
			t.Errorf("%v in «may shred»", id)
		}
	}
	if _, ok := ids(o.Never)[permit]; !ok {
		t.Error("permit not in «never shred»")
	}
	if o.NoCopy != 1 {
		t.Errorf("no copy count %d", o.NoCopy)
	}
	// The invoice with no paper location is in no list, but counted so the page can say why.
	if _, ok := ids(o.Keep)[noPaper]; ok {
		t.Error("no-paper invoice in «keep»")
	}
	if o.NoPaper != 1 {
		t.Errorf("no paper count %d", o.NoPaper)
	}
	// The spouse sees only the shared document.
	ob := f.overview(t, b)
	if len(ob.MayShred) != 1 || ob.MayShred[0].Doc.ID != shared || len(ob.Never) != 0 {
		t.Fatalf("spouse view %+v", ob)
	}
	// A day earlier nothing may go.
	f.clk.Set(day("2025-12-31"))
	if o := f.overview(t, a); len(o.MayShred) != 0 {
		t.Errorf("shreddable on 31.12.2025: %d", len(o.MayShred))
	}
	f.clk.Set(day("2026-01-01"))

	// Never and no-copy papers are refused; the spouse cannot reach a private one.
	if err := f.svc.MarkShredded(ctx, a, permit); !errors.Is(err, ErrConflict) {
		t.Errorf("permit shred: %v", err)
	}
	if err := f.svc.MarkShredded(ctx, a, nc); !errors.Is(err, ErrConflict) {
		t.Errorf("no copy shred: %v", err)
	}
	if err := f.svc.MarkShredded(ctx, b, inv); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse shreds a private paper: %v", err)
	}

	// The owner shreds: the location is cleared at once.
	if err := f.svc.MarkShredded(ctx, a, inv); err != nil {
		t.Fatal(err)
	}
	if f.docs.cleared[inv] != a.UserID {
		t.Error("location not cleared")
	}
	o = f.overview(t, a)
	if it, ok := ids(o.Shredded)[inv]; !ok || it.Shred.ByID != a.UserID || it.Shred.ByName != "A" {
		t.Errorf("shredded %+v", o.Shredded)
	}

	// The spouse shreds the shared one without consent: the record names B, the owner's job clears it.
	if err := f.svc.MarkShredded(ctx, b, shared); err != nil {
		t.Fatal(err)
	}
	cl := f.jobs.clears()
	if len(cl) != 1 || cl[0].UserID != a.UserID || cl[0].DocumentID != shared {
		t.Fatalf("clear jobs %+v", cl)
	}
	if it, ok := ids(f.overview(t, a).Shredded)[shared]; !ok || it.Shred.ByName != "B" {
		t.Errorf("owner's view of the spouse's shred %+v", it)
	}
	if err := f.svc.clearLocation(ctx, a, shared); err != nil {
		t.Fatal(err)
	}
	if f.docs.cleared[shared] != a.UserID {
		t.Error("owner's job did not clear the location")
	}

	// Unsharing the document takes the record along (Derived): the spouse no longer sees it.
	err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE documents SET visibility = 'private' WHERE id = $1`, shared); err != nil {
			return err
		}
		return DocumentDerived{}.SetSubjectVisibility(ctx, tx, "document", shared, scope.Private)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.InScope(ctx, b, func(tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM retention_shreds`).Scan(&n); err != nil {
			return err
		}
		if n != 0 {
			t.Errorf("spouse sees %d shred rows of a private document", n)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Undo by the owner.
	if err := f.svc.UndoShredded(ctx, a, shared); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.UndoShredded(ctx, a, shared); !errors.Is(err, ErrNotFound) {
		t.Errorf("second undo: %v", err)
	}
}

// Regression: when clearing the owner's paper location fails after the mark committed, a retry clears it.
func TestShredRetryClearsLocation(t *testing.T) {
	f := newFixture(t, "2026-03-01")
	ctx := context.Background()
	doc := f.add(t, f.hh.A, scope.Private, "Ordner", handwerker())
	f.docs.failNext = true
	if err := f.svc.MarkShredded(ctx, f.hh.A, doc); err == nil {
		t.Fatal("first clear should fail")
	}
	if _, ok := f.docs.cleared[doc]; ok {
		t.Fatal("cleared despite the failure")
	}
	if err := f.svc.MarkShredded(ctx, f.hh.A, doc); err != nil {
		t.Fatal(err)
	}
	if f.docs.cleared[doc] != f.hh.A.UserID {
		t.Error("retry did not clear the location")
	}
}

// Either member may undo the mark on a shared document.
func TestSpouseUndo(t *testing.T) {
	f := newFixture(t, "2026-03-01")
	ctx := context.Background()
	doc := f.add(t, f.hh.A, scope.Household, "Ordner", handwerker())
	if err := f.svc.MarkShredded(ctx, f.hh.A, doc); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.UndoShredded(ctx, f.hh.B, doc); err != nil {
		t.Fatal(err)
	}
	if o := f.overview(t, f.hh.A); len(o.Shredded) != 0 {
		t.Errorf("still shredded %+v", o.Shredded)
	}
}

func TestIsolation(t *testing.T) {
	d := dbtest.New(t)
	dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
		var doc, id uuid.UUID
		if err := tx.QueryRow(ctx, `INSERT INTO documents (owner_id, household_id, visibility, blob_key, sha256, mime_type,
			size_bytes, title, source) VALUES ($1, $2, $3, gen_random_uuid(), sha256(gen_random_uuid()::text::bytea),
			'image/png', 1, 'p', 'upload') RETURNING id`, s.UserID, s.HouseholdID, string(v)).Scan(&doc); err != nil {
			return id, err
		}
		err := tx.QueryRow(ctx, `INSERT INTO retention_shreds (owner_id, household_id, visibility, document_id, shredded_by,
			shredded_on, rule) VALUES ($1, $2, $3, $4, $1, '2026-01-01', 'invoice') RETURNING id`,
			s.UserID, s.HouseholdID, string(v), doc).Scan(&id)
		return id, err
	}, func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
		var n int
		err := tx.QueryRow(ctx, `SELECT count(*) FROM retention_shreds WHERE id = $1`, id).Scan(&n)
		return n > 0, err
	})
}

// The spouse may not file a shred record for the owner's private document through the shared policy.
func TestSpouseCannotShredPrivateRow(t *testing.T) {
	f := newFixture(t, "2026-01-01")
	ctx := context.Background()
	doc := f.add(t, f.hh.A, scope.Private, "Ordner", handwerker())
	err := f.db.InScope(ctx, f.hh.B, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO retention_shreds (owner_id, household_id, visibility, document_id, shredded_by,
			shredded_on, rule) VALUES ($1, $2, 'household', $3, $4, '2026-01-01', 'invoice')`,
			f.hh.A.UserID, f.hh.ID, doc, f.hh.B.UserID)
		return err
	})
	if err == nil {
		t.Fatal("spouse inserted a shred row for a private document")
	}
}
