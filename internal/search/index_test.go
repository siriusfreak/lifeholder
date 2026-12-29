package search

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/jobstest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func insertChunk(ctx context.Context, tx pgx.Tx, s scope.Scope, kind string, v scope.Visibility) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO chunks (owner_id, household_id, visibility, subject_kind, subject_id, ordinal,
			content, content_hash)
		VALUES ($1, $2, $3, $4, gen_random_uuid(), 0, 'text', sha256('text'::bytea)) RETURNING id`,
		s.UserID, s.HouseholdID, string(v), kind).Scan(&id)
	return id, err
}

func readChunk(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT count(*) FROM chunks WHERE id = $1`, id).Scan(&n)
	return n == 1, err
}

func TestChunksIsolation(t *testing.T) {
	d := dbtest.New(t)
	t.Run("records", func(t *testing.T) {
		dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			return insertChunk(ctx, tx, s, "document", v)
		}, readChunk)
	})
	// §9.11: mail chunks are private to the mailbox owner, whatever the caller asks for.
	for _, kind := range []string{"email", "email_attachment", "mail_thread"} {
		t.Run(kind, func(t *testing.T) {
			dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
				return insertChunk(ctx, tx, s, kind, v)
			}, readChunk, dbtest.PrivateOnly())
		})
	}
}

func TestIndexIsIdempotent(t *testing.T) {
	f := newFixture(t, true)
	ctx := context.Background()
	a := f.hh.A
	id := uuid.New()
	f.notes.set(id, fakeRecord{owner: a, vis: scope.Private, lang: "de", parts: []string{"eins", "zwei", "drei"}})

	steps := []struct {
		name    string
		change  func()
		written int
		deleted int
		total   int
		embed   bool // an embedding run is queued
	}{
		{"first index writes every passage", func() {}, 3, 0, 3, true},
		{"again without a change writes nothing", func() {}, 0, 0, 3, false},
		{"one changed passage", func() {
			f.notes.set(id, fakeRecord{owner: a, vis: scope.Private, lang: "de", parts: []string{"eins", "ZWEI", "drei"}})
		}, 1, 0, 3, true},
		{"shorter record drops the tail", func() {
			f.notes.set(id, fakeRecord{owner: a, vis: scope.Private, lang: "de", parts: []string{"eins"}})
		}, 0, 2, 1, false},
		{"re-shared record re-shares its passages", func() {
			f.notes.set(id, fakeRecord{owner: a, vis: scope.Household, lang: "de", parts: []string{"eins"}})
		}, 1, 0, 1, true},
		{"deleted record loses its passages", func() { f.notes.remove(id) }, 0, 1, 0, false},
	}
	for _, st := range steps {
		st.change()
		f.jobs.take()
		got, err := f.index.Index(ctx, a, "note", id)
		if err != nil {
			t.Fatalf("%s: %v", st.name, err)
		}
		if got.Written != st.written || got.Deleted != st.deleted {
			t.Fatalf("%s: got %+v, want written %d deleted %d", st.name, got, st.written, st.deleted)
		}
		if total, _ := countChunks(t, f.db, a, id); total != st.total {
			t.Fatalf("%s: %d chunks, want %d", st.name, total, st.total)
		}
		queued := false
		for _, j := range f.jobs.take() {
			if e, ok := j.(EmbedArgs); ok && e.Scope() == a {
				queued = true
			}
		}
		if queued != st.embed {
			t.Fatalf("%s: embedding queued = %v", st.name, queued)
		}
	}

	if _, err := f.index.Index(ctx, a, "unknown_kind", id); err != nil {
		t.Fatalf("a kind without chunker is a no-op: %v", err)
	}
}

func TestEmbedKeepsUnchangedVectors(t *testing.T) {
	f := newFixture(t, true)
	ctx := context.Background()
	a := f.hh.A
	id := f.note(t, a, scope.Private, "de", "eins", "zwei")
	n, more, err := f.index.EmbedPending(ctx, a, 5)
	if err != nil || n != 2 || more {
		t.Fatalf("embed: n=%d more=%v err=%v", n, more, err)
	}
	if _, emb := countChunks(t, f.db, a, id); emb != 2 {
		t.Fatalf("%d embedded", emb)
	}
	calls := f.emb.Calls()
	if n, _, _ := f.index.EmbedPending(ctx, a, 5); n != 0 || f.emb.Calls() != calls+0 {
		t.Fatalf("nothing pending, yet embedded %d (calls %d -> %d)", n, calls, f.emb.Calls())
	}
	// Changing one passage makes only that one pending.
	f.notes.set(id, fakeRecord{owner: a, vis: scope.Private, lang: "de", parts: []string{"eins", "drei"}})
	if _, err := f.index.Index(ctx, a, "note", id); err != nil {
		t.Fatal(err)
	}
	if _, emb := countChunks(t, f.db, a, id); emb != 1 {
		t.Fatalf("%d embedded after the change, want 1", emb)
	}
	if n, _, err := f.index.EmbedPending(ctx, a, 5); n != 1 || err != nil {
		t.Fatalf("re-embedded %d, %v", n, err)
	}
	// B's run never touches A's passages.
	f.notes.set(id, fakeRecord{owner: a, vis: scope.Household, lang: "de", parts: []string{"vier"}})
	if _, err := f.index.Index(ctx, a, "note", id); err != nil {
		t.Fatal(err)
	}
	if n, _, err := f.index.EmbedPending(ctx, f.hh.B, 5); n != 0 || err != nil {
		t.Fatalf("B embedded %d of A's passages (%v)", n, err)
	}
}

func TestIndexRejectsForeignChunks(t *testing.T) {
	f := newFixture(t, false)
	id := uuid.New()
	// The chunker reports A as owner, but the job runs in B's scope.
	f.notes.set(id, fakeRecord{owner: f.hh.A, vis: scope.Household, parts: []string{"x"}})
	if _, err := f.index.Index(context.Background(), f.hh.B, "note", id); !errors.Is(err, ErrForeignChunk) {
		t.Fatalf("err = %v, want ErrForeignChunk", err)
	}
}

func TestMailChunksCannotBeShared(t *testing.T) {
	f := newFixture(t, false)
	ctx := context.Background()
	id := uuid.New()
	f.mails.set(id, fakeRecord{owner: f.hh.A, vis: scope.Household, parts: []string{"Kontoauszug"}})
	if _, err := f.index.Index(ctx, f.hh.A, "email", id); err == nil {
		t.Fatal("a household mail chunk was stored")
	}
	f.mails.set(id, fakeRecord{owner: f.hh.A, vis: scope.Private, parts: []string{"Kontoauszug"}})
	if _, err := f.index.Index(ctx, f.hh.A, "email", id); err != nil {
		t.Fatal(err)
	}
	err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		return f.index.SetSubjectVisibility(ctx, tx, "email", id, scope.Household)
	})
	if err == nil {
		t.Fatal("a mail chunk was re-shared")
	}
}

func TestDerivedVisibilityAndDelete(t *testing.T) {
	f := newFixture(t, false)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	id := f.note(t, a, scope.Private, "en", "household budget")
	visibleToB := func() int {
		n, _ := countChunks(t, f.db, b, id)
		return n
	}
	inTx := func(fn func(tx pgx.Tx) error) {
		t.Helper()
		if err := f.db.InScope(ctx, a, fn); err != nil {
			t.Fatal(err)
		}
	}
	inTx(func(tx pgx.Tx) error { return f.index.SetSubjectVisibility(ctx, tx, "note", id, scope.Household) })
	if visibleToB() != 1 {
		t.Fatal("shared passage not visible to B")
	}
	inTx(func(tx pgx.Tx) error { return f.index.SetSubjectVisibility(ctx, tx, "note", id, scope.Private) })
	if visibleToB() != 0 {
		t.Fatal("un-shared passage still visible to B")
	}
	// B cannot change A's passages even inside B's own transaction.
	_ = f.db.InScope(ctx, b, func(tx pgx.Tx) error { return f.index.SetSubjectVisibility(ctx, tx, "note", id, scope.Household) })
	if visibleToB() != 0 {
		t.Fatal("B re-shared A's passage")
	}
	inTx(func(tx pgx.Tx) error { return f.index.DeleteSubject(ctx, tx, "note", id) })
	if n, _ := countChunks(t, f.db, a, id); n != 0 {
		t.Fatalf("%d passages left after delete", n)
	}
}

func TestDerivedBulkVisibilityAndDelete(t *testing.T) {
	f := newFixture(t, false)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	ids := []uuid.UUID{f.note(t, a, scope.Household, "en", "rent"), f.note(t, a, scope.Household, "en", "groceries")}
	other := f.note(t, a, scope.Household, "en", "untouched")
	visibleToB := func(id uuid.UUID) int {
		n, _ := countChunks(t, f.db, b, id)
		return n
	}
	inTx := func(fn func(tx pgx.Tx) error) {
		t.Helper()
		if err := f.db.InScope(ctx, a, fn); err != nil {
			t.Fatal(err)
		}
	}
	inTx(func(tx pgx.Tx) error { return f.index.SetSubjectsVisibility(ctx, tx, "note", ids, scope.Private) })
	if visibleToB(ids[0]) != 0 || visibleToB(ids[1]) != 0 || visibleToB(other) != 1 {
		t.Fatal("bulk unshare missed a record or touched another")
	}
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		return f.index.SetSubjectsVisibility(ctx, tx, "note", ids, "public")
	}); err == nil {
		t.Error("invalid visibility accepted")
	}
	inTx(func(tx pgx.Tx) error { return f.index.DeleteSubjects(ctx, tx, "note", ids) })
	for _, id := range ids {
		if n, _ := countChunks(t, f.db, a, id); n != 0 {
			t.Fatalf("%d passages left after delete", n)
		}
	}
	if n, _ := countChunks(t, f.db, a, other); n != 1 {
		t.Fatal("bulk delete removed another record's passage")
	}
}

func TestEventHandlerQueuesIndexing(t *testing.T) {
	f := newFixture(t, false)
	h := &EventHandler{db: f.db, chunkers: chunkerMap{"note": f.notes}, ins: f.jobs}
	id := uuid.New()
	ev := events.Event{Kind: "note.updated", SubjectKind: "note", SubjectID: id, OwnerID: f.hh.A.UserID,
		HouseholdID: f.hh.A.HouseholdID, Visibility: scope.Household}
	if err := h.HandleEvent(context.Background(), ev); err != nil {
		t.Fatal(err)
	}
	got := f.jobs.take()
	if len(got) != 1 {
		t.Fatalf("jobs %v", got)
	}
	if a, ok := got[0].(IndexArgs); !ok || a.SubjectID != id || a.SubjectKind != "note" || a.Scope() != f.hh.A {
		t.Fatalf("job %+v", got[0])
	}
	ev.SubjectKind = "shipment"
	if err := h.HandleEvent(context.Background(), ev); err != nil || len(f.jobs.take()) != 0 {
		t.Fatal("a kind without chunker queued indexing")
	}
}

func TestWorkersRunInJobScope(t *testing.T) {
	f := newFixture(t, true)
	a := f.hh.A
	id := uuid.New()
	f.notes.set(id, fakeRecord{owner: a, vis: scope.Private, lang: "en", parts: []string{"one", "two"}})
	if _, err := jobstest.Run(t, f.db, &IndexWorker{index: f.index},
		IndexArgs{ScopedArgs: jobs.Scoped(a), SubjectKind: "note", SubjectID: id}, nil); err != nil {
		t.Fatal(err)
	}
	if n, _ := countChunks(t, f.db, a, id); n != 2 {
		t.Fatalf("%d chunks after the index job", n)
	}
	if _, err := jobstest.Run(t, f.db, &EmbedWorker{index: f.index}, EmbedArgs{ScopedArgs: jobs.Scoped(a)}, nil); err != nil {
		t.Fatal(err)
	}
	if _, emb := countChunks(t, f.db, a, id); emb != 2 {
		t.Fatalf("%d embedded after the embed job", emb)
	}
	// A job in B's scope for A's record is cancelled, not retried.
	res, err := jobstest.Run(t, f.db, &IndexWorker{index: f.index},
		IndexArgs{ScopedArgs: jobs.Scoped(f.hh.B), SubjectKind: "note", SubjectID: id}, nil)
	if err == nil && res.EventKind != river.EventKindJobCancelled {
		t.Fatalf("foreign index job: %v %v", res.EventKind, err)
	}
}
