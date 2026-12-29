package search

import (
	"context"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/migrations"
	"github.com/siriusfreak/lifeholder/sdk/db"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/index"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The full-text search migrations (20270204070000_search_fts_config.sql and
// 20270204070100_search_chunks_tsv.sql, ADR 0009 §5) tested the way production meets them: a
// database at the schema before them, rows the previous release wrote, then db.Migrate as the
// owner on either path of lifeholder.chunks_tsv.

// beforeFTS is the last core version before the full-text search migrations.
const beforeFTS = "20270204010000"

// coreUpTo returns the core migrations up to version cutoff, as a database migrated by an older
// release has them.
func coreUpTo(t testing.TB, cutoff string) fs.FS {
	t.Helper()
	out := fstest.MapFS{}
	names, err := fs.Glob(migrations.FS, "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		if v, _, _ := strings.Cut(n, "_"); v > cutoff {
			continue
		}
		b, err := fs.ReadFile(migrations.FS, n)
		if err != nil {
			t.Fatal(err)
		}
		out[n] = &fstest.MapFile{Data: b}
	}
	return out
}

// withChunksPath gives a DSN the session setting that picks the migration's path, as an operator
// would put it into MIGRATE_DATABASE_URL.
func withChunksPath(t testing.TB, dsn, path string) string {
	t.Helper()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	// %20, not +: pgx unescapes the query as a path (url.Values would write a + for the space).
	opt := "options=-c%20lifeholder.chunks_tsv%3D" + url.PathEscape(path)
	if u.RawQuery != "" {
		opt = "&" + opt
	}
	u.RawQuery += opt
	return u.String()
}

// superDSN connects to d's database as the test server's superuser (RLS does not apply): for
// reading every row before and after, and for what only a restore or an operator does.
func superDSN(t testing.TB, d *dbtest.DB) string {
	t.Helper()
	u, err := url.Parse(os.Getenv(dbtest.EnvURL))
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + d.Name
	return u.String()
}

func superConn(t testing.TB, d *dbtest.DB) *pgx.Conn {
	t.Helper()
	c, err := pgx.Connect(context.Background(), superDSN(t, d))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c
}

// chunkVectors reads every chunk's stored vector, as text, by id.
func chunkVectors(t testing.TB, c *pgx.Conn) map[uuid.UUID]string {
	t.Helper()
	rows, err := c.Query(context.Background(), `SELECT id, tsv::text FROM chunks`)
	if err != nil {
		t.Fatal(err)
	}
	out := map[uuid.UUID]string{}
	for rows.Next() {
		var id uuid.UUID
		var v *string
		if err := rows.Scan(&id, &v); err != nil {
			t.Fatal(err)
		}
		if v == nil {
			out[id] = "<null>"
		} else {
			out[id] = *v
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// writeChunk writes c the way search's index does (the previous release's statement is the same
// one), in its owner's scope.
func writeChunk(t testing.TB, d *dbtest.DB, s scope.Scope, c index.Chunk) {
	t.Helper()
	c.OwnerID, c.HouseholdID = s.UserID, s.HouseholdID
	if c.SubjectKind == "" {
		c.SubjectKind = "note"
	}
	if c.SubjectID == uuid.Nil {
		c.SubjectID = uuid.New()
	}
	if c.Visibility == "" {
		c.Visibility = scope.Private
	}
	if err := d.InScope(context.Background(), s, func(tx pgx.Tx) error {
		return upsertChunk(context.Background(), tx, c, chunkHash(c))
	}); err != nil {
		t.Fatalf("write chunk %+v: %v", c, err)
	}
}

// The previous release's passages: each of the languages its CHECK allowed.
var r1Chunks = []index.Chunk{
	{Lang: "de", Header: "Email from: Stadtwerke | Subject: Rechnungen", Content: "Ihre Rechnungen für Strom und Gas, Grüße aus München"},
	{Lang: "ru", Header: "Email from: Управляющая компания", Content: "Квитанции за отопление и горячую воду"},
	{Lang: "en", Header: "Document: Lease", Content: "The leases of both apartments were renewed for running costs"},
	{Lang: "simple", Header: "Transaction", Content: "REWE Markt 49,90 EUR 20.08.2025 rewe.de"},
}

func TestChunksTSVMigrationPaths(t *testing.T) {
	for _, path := range []string{"rewrite", "trigger"} {
		t.Run(path, func(t *testing.T) {
			ctx := context.Background()
			d := dbtest.New(t, dbtest.WithMigrations(coreUpTo(t, beforeFTS)))
			h := d.SeedHousehold(t)
			for i, c := range r1Chunks {
				owner := h.A
				if i%2 == 1 {
					owner, c.Visibility = h.B, scope.Household
				}
				writeChunk(t, d, owner, c)
			}
			su := superConn(t, d)
			before := chunkVectors(t, su)

			if err := db.Migrate(ctx, withChunksPath(t, d.OwnerDSN, path), coreUpTo(t, "20270204229999"), discard); err != nil {
				t.Fatal(err)
			}
			// Every stored vector is the same, byte for byte, on either path.
			if after := chunkVectors(t, su); !mapsEqual(before, after) {
				t.Fatalf("vectors changed:\nbefore %v\nafter  %v", before, after)
			}
			var generated string
			if err := su.QueryRow(ctx, `SELECT attgenerated::text FROM pg_attribute
				WHERE attrelid = 'chunks'::regclass AND attname = 'tsv'`).Scan(&generated); err != nil {
				t.Fatal(err)
			}
			if want := map[string]string{"rewrite": "s", "trigger": ""}[path]; generated != want {
				t.Fatalf("attgenerated %q, want %q", generated, want)
			}
			plain, err := tsvIsPlain(ctx, d)
			if err != nil || plain != (path == "trigger") {
				t.Fatalf("tsvIsPlain %v %v", plain, err)
			}

			// New passages in any mapped language get their own stemmer; the previous release's
			// statement (no tsv column) keeps working on both shapes.
			nl := index.Chunk{SubjectID: uuid.New(), Lang: "nl", Header: "Document: Huurovereenkomst", Content: "De facturen van de energieleverancier"}
			writeChunk(t, d, h.A, nl)
			var got, want string
			if err := su.QueryRow(ctx, `SELECT c.tsv::text, search_chunks_tsv('nl', c.header, c.content)::text
				FROM chunks c WHERE subject_id = $1`, nl.SubjectID).Scan(&got, &want); err != nil {
				t.Fatal(err)
			}
			if got != want || !strings.Contains(got, "'factur'") {
				t.Fatalf("nl vector %s, want %s with the Dutch stem", got, want)
			}
			// A changed text changes the vector, a visibility change leaves it.
			nl.Content = "Het contract is opgezegd"
			writeChunk(t, d, h.A, nl)
			if err := su.QueryRow(ctx, `SELECT tsv::text FROM chunks WHERE subject_id = $1`, nl.SubjectID).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(got, "'contract'") || strings.Contains(got, "factur") {
				t.Fatalf("vector after a new text %s", got)
			}
			if err := d.InScope(ctx, h.A, func(tx pgx.Tx) error {
				return setChunksVisibility(ctx, tx, "note", nl.SubjectID, scope.Household)
			}); err != nil {
				t.Fatal(err)
			}
			var again string
			if err := su.QueryRow(ctx, `SELECT tsv::text FROM chunks WHERE subject_id = $1`, nl.SubjectID).Scan(&again); err != nil || again != got {
				t.Fatalf("vector after a visibility change %s %v", again, err)
			}

			// The CHECK takes code shapes, not anything.
			for lang, ok := range map[string]bool{"nl": true, "yi": true, "fil": true, "simple": true, "NL": false, "x1": false, "": false, "dutch": false} {
				_, err := su.Exec(ctx, `INSERT INTO chunks (owner_id, household_id, subject_kind, subject_id, ordinal, lang, content, content_hash)
					VALUES ($1, $2, 'note', gen_random_uuid(), 0, $3, 'x', sha256('x'))`, h.A.UserID, h.A.HouseholdID, lang)
				if (err == nil) != ok {
					t.Errorf("lang %q: insert error %v, want ok=%v", lang, err, ok)
				}
			}

			if path == "trigger" {
				// Nobody writes a vector of their own: the trigger computes it on every write of tsv.
				if _, err := su.Exec(ctx, `UPDATE chunks SET tsv = NULL WHERE subject_id = $1`, nl.SubjectID); err != nil {
					t.Fatal(err)
				}
				if err := su.QueryRow(ctx, `SELECT tsv::text FROM chunks WHERE subject_id = $1`, nl.SubjectID).Scan(&again); err != nil || again != got {
					t.Fatalf("vector after writing NULL %s %v", again, err)
				}
			}

			// pg_restore computes generated columns with an empty search_path: every function on
			// that way names public.* itself.
			tx, err := su.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(ctx) }()
			if _, err := tx.Exec(ctx, `SET LOCAL search_path = ''`); err != nil {
				t.Fatal(err)
			}
			if _, err := tx.Exec(ctx, `INSERT INTO public.chunks (owner_id, household_id, subject_kind, subject_id, ordinal, lang, header, content, content_hash)
				VALUES ($1, $2, 'note', gen_random_uuid(), 0, 'de', 'Rechnung', 'Rechnungen', pg_catalog.sha256('x'))`, h.A.UserID, h.A.HouseholdID); err != nil {
				t.Fatalf("insert without a search_path: %v", err)
			}
			var cfg, q string
			if err := tx.QueryRow(ctx, `SELECT public.documents_lang_config('de')::text, public.documents_query('{rechnung}'::text[])::text`).Scan(&cfg, &q); err != nil ||
				cfg != "german" || q == "" {
				t.Fatalf("documents functions without a search_path: %q %q %v", cfg, q, err)
			}
			if err := tx.Rollback(ctx); err != nil {
				t.Fatal(err)
			}

			// A second start applies nothing.
			if err := db.Migrate(ctx, withChunksPath(t, d.OwnerDSN, path), coreUpTo(t, "20270204229999"), discard); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// An unknown path stops the migration before it changes anything.
func TestChunksTSVMigrationRefusesAnUnknownPath(t *testing.T) {
	d := dbtest.New(t, dbtest.WithMigrations(coreUpTo(t, beforeFTS)))
	err := db.Migrate(context.Background(), withChunksPath(t, d.OwnerDSN, "fast"), coreUpTo(t, "20270204229999"), discard)
	if err == nil || !strings.Contains(err.Error(), "want rewrite or trigger") {
		t.Fatalf("migrate with an unknown path: %v", err)
	}
	plain, err := tsvIsPlain(context.Background(), d)
	if err != nil || plain {
		t.Fatalf("after the refused path: plain %v %v", plain, err)
	}
}

func mapsEqual(a, b map[uuid.UUID]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// documentsQueryR1 is documents_query as 20261121020000 created it.
const documentsQueryR1 = `CREATE FUNCTION pg_temp.documents_query_r1(groups text[]) RETURNS tsquery
LANGUAGE plpgsql IMMUTABLE PARALLEL SAFE
AS $$
DECLARE
    g text; w text; p text; phrase text; wq tsquery; gq tsquery; q tsquery;
BEGIN
    IF groups IS NULL THEN
        RETURN NULL;
    END IF;
    FOREACH g IN ARRAY groups LOOP
        gq := NULL;
        FOREACH w IN ARRAY regexp_split_to_array(btrim(g), '\s+') LOOP
            IF w ~ '^=[[:alnum:]]+$' THEN
                w := lower(substr(w, 2));
                wq := to_tsquery('simple'::regconfig, quote_literal(w))
                      || plainto_tsquery('german'::regconfig, w)
                      || plainto_tsquery('russian'::regconfig, w)
                      || plainto_tsquery('english'::regconfig, w);
            ELSIF w ~ '^[[:alnum:]]+$' THEN
                wq := to_tsquery('simple'::regconfig, quote_literal(lower(w)) || ':*')
                      || plainto_tsquery('german'::regconfig, w)
                      || plainto_tsquery('russian'::regconfig, w)
                      || plainto_tsquery('english'::regconfig, w);
            ELSIF w ~ '^[[:alnum:]]+(\.[[:alnum:]]+)+$' THEN
                phrase := NULL;
                FOREACH p IN ARRAY string_to_array(lower(w), '.') LOOP
                    phrase := CASE WHEN phrase IS NULL THEN quote_literal(p) ELSE phrase || ' <-> ' || quote_literal(p) END;
                END LOOP;
                wq := to_tsquery('simple'::regconfig, phrase || ':*');
            ELSE
                CONTINUE;
            END IF;
            gq := CASE WHEN gq IS NULL THEN wq ELSE gq || wq END;
        END LOOP;
        CONTINUE WHEN gq IS NULL;
        q := CASE WHEN q IS NULL THEN gq ELSE q && gq END;
    END LOOP;
    RETURN q;
END
$$`

// The documents search answers as before for every query the previous release could send:
// documents_query(groups) equals its R1 body and documents_query(groups, german, russian,
// english); documents_lang_config gives the same configuration for every language the
// extraction stores, so stored documents.search_tsv stay valid.
func TestDocumentsSearchFunctionsKeepTheirAnswers(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	su := superConn(t, d)
	if _, err := su.Exec(ctx, documentsQueryR1); err != nil {
		t.Fatal(err)
	}
	for _, groups := range [][]string{
		{"rechnung"}, {"Rechnungen", "stadtwerke"}, {"чек =квитанция =receipt =kassenbon"}, {"20.08.2025"}, {"rewe.de", "54.12"},
		{"налог =steuer =tax"}, {"x:*&!", "a'b"}, {}, {""}, {"verträge =contract =договор"},
	} {
		var r1, now, explicit *string
		if err := su.QueryRow(ctx, `SELECT pg_temp.documents_query_r1($1)::text, documents_query($1)::text,
				documents_query($1, '{german,russian,english}'::regconfig[])::text`, groups).Scan(&r1, &now, &explicit); err != nil {
			t.Fatal(err)
		}
		if deref(r1) != deref(now) || deref(r1) != deref(explicit) {
			t.Errorf("groups %q: R1 %q, now %q, explicit %q", groups, deref(r1), deref(now), deref(explicit))
		}
	}
	var dutch string
	if err := su.QueryRow(ctx, `SELECT documents_query('{facturen}', '{dutch}'::regconfig[])::text`).Scan(&dutch); err != nil ||
		!strings.Contains(dutch, "'factur'") || strings.Contains(dutch, "german") {
		t.Errorf("dutch query %q %v", dutch, err)
	}
	var none string
	if err := su.QueryRow(ctx, `SELECT documents_query('{rechnungen}', NULL)::text`).Scan(&none); err != nil || none != "'rechnungen':*" {
		t.Errorf("query without configurations %q %v", none, err)
	}
	for _, lang := range []*string{ptr("de"), ptr("ru"), ptr("en"), ptr("other"), ptr(""), nil} {
		var cfg string
		if err := su.QueryRow(ctx, `SELECT documents_lang_config($1)::text`, lang).Scan(&cfg); err != nil {
			t.Fatal(err)
		}
		want := map[string]string{"de": "german", "ru": "russian", "en": "english"}[deref(lang)]
		if want == "" {
			want = "simple"
		}
		if cfg != want {
			t.Errorf("documents_lang_config(%v) = %q, want %q", deref(lang), cfg, want)
		}
	}
}

func deref(s *string) string {
	if s == nil {
		return "<null>"
	}
	return *s
}

func ptr(s string) *string { return &s }

// flakyDB fails InScope from the failAt-th call on, as a stop in the middle of a backfill would.
type flakyDB struct {
	ModuleDB
	calls, failAt int
}

func (f *flakyDB) InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error {
	f.calls++
	if f.failAt > 0 && f.calls >= f.failAt {
		return errors.New("stopped")
	}
	return f.ModuleDB.InScope(ctx, s, fn)
}

// On the trigger path a passage without a vector is filled by the backfill, member by member, in
// batches that survive a stop; on the generated column the backfill has nothing to do.
func TestBackfillTSV(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t, dbtest.WithMigrations(coreUpTo(t, beforeFTS)))
	h := d.SeedHousehold(t)
	if err := db.Migrate(ctx, withChunksPath(t, d.OwnerDSN, "trigger"), coreUpTo(t, "20270204229999"), discard); err != nil {
		t.Fatal(err)
	}
	for i := range 7 {
		owner := h.A
		if i >= 5 {
			owner = h.B
		}
		writeChunk(t, d, owner, index.Chunk{Lang: []string{"de", "nl", "ru", "en", "simple"}[i%5], Header: "Header", Content: "Rechnungen und facturen"})
	}
	su := superConn(t, d)
	want := chunkVectors(t, su)
	// What a writer around the trigger would leave (none in this code base): passages without one.
	if _, err := su.Exec(ctx, `ALTER TABLE chunks DISABLE TRIGGER chunks_tsv`); err != nil {
		t.Fatal(err)
	}
	if _, err := su.Exec(ctx, `UPDATE chunks SET tsv = NULL`); err != nil {
		t.Fatal(err)
	}
	if _, err := su.Exec(ctx, `ALTER TABLE chunks ENABLE TRIGGER chunks_tsv`); err != nil {
		t.Fatal(err)
	}

	// Batches of two: A has five passages (three batches), B two (two, the last one empty). The
	// run stops in A's second batch; the next one continues.
	flaky := &flakyDB{ModuleDB: d, failAt: 2}
	n, err := BackfillTSV(ctx, flaky, 2)
	if err == nil || n != 2 {
		t.Fatalf("stopped run: %d filled, %v", n, err)
	}
	var missing int
	if err := su.QueryRow(ctx, `SELECT count(*) FROM chunks WHERE tsv IS NULL`).Scan(&missing); err != nil || missing != 5 {
		t.Fatalf("%d passages without a vector after the stop (%v)", missing, err)
	}
	if n, err := BackfillTSV(ctx, d, 2); err != nil || n != 5 {
		t.Fatalf("second run: %d filled, %v", n, err)
	}
	if got := chunkVectors(t, su); !mapsEqual(got, want) {
		t.Fatalf("vectors after the backfill:\n%v\nwant\n%v", got, want)
	}
	if n, err := BackfillTSV(ctx, d, 2); err != nil || n != 0 {
		t.Fatalf("third run: %d filled, %v", n, err)
	}

	// The generated column (the rewrite path): nothing to fill, and no write is tried.
	g := dbtest.New(t, dbtest.WithMigrations(coreUpTo(t, beforeFTS)))
	if err := db.Migrate(ctx, withChunksPath(t, g.OwnerDSN, "rewrite"), coreUpTo(t, "20270204229999"), discard); err != nil {
		t.Fatal(err)
	}
	if n, err := BackfillTSV(ctx, &flakyDB{ModuleDB: g, failAt: 1}, 2); err != nil || n != 0 {
		t.Fatalf("generated column: %d filled, %v", n, err)
	}
}

// Search on the trigger path finds what it finds on the generated column.
func TestSearchOnTheTriggerPath(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t, dbtest.WithMigrations(coreUpTo(t, beforeFTS)))
	h := d.SeedHousehold(t)
	if err := db.Migrate(ctx, withChunksPath(t, d.OwnerDSN, "trigger"), coreUpTo(t, "20270204229999"), discard); err != nil {
		t.Fatal(err)
	}
	notes := newFakeChunker("note")
	refsFake := fakeRefs{kinds: []string{"note"}, hidden: map[uuid.UUID]bool{}}
	idx := NewIndex(d, chunkerMap{"note": notes}, nil, &recordingInserter{}, discard, EmbedConfig{})
	id := uuid.New()
	notes.set(id, fakeRecord{owner: h.A, vis: scope.Household, lang: "de", parts: []string{"Der Vertrag ist unterschrieben"}})
	if _, err := idx.Index(ctx, h.A, "note", id); err != nil {
		t.Fatal(err)
	}
	svc := NewService(d, nil, refsFake, discard)
	for _, s := range []scope.Scope{h.A, h.B} {
		res, err := svc.Search(ctx, s, Query{Text: "Verträge"})
		if err != nil || !slices.Equal(hitIDs(res), []uuid.UUID{id}) {
			t.Fatalf("hits %v %v", hitIDs(res), err)
		}
	}
}
