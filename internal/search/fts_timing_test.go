package search

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/db"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
)

// Environment of TestChunksTSVPathsTimed.
const (
	// envTimingRows is the size of the synthetic chunks table; unset skips the test.
	envTimingRows = "LIFEHOLDER_FTS_TIMING_ROWS"
	// envTimingMWM is maintenance_work_mem for the migration (default 1GB, the reference
	// deployment's; Postgres' own default is 64MB, and an HNSW graph that does not fit builds on
	// disk, many times slower).
	envTimingMWM = "LIFEHOLDER_FTS_TIMING_MWM"
	// envTimingPaths limits the paths timed ("rewrite", "trigger"; default both).
	envTimingPaths = "LIFEHOLDER_FTS_TIMING_PATHS"
)

// timingWords are what the synthetic passages are made of: German, English and Russian words of a
// household's mail and documents, nothing of anybody's.
var timingWords = strings.Fields(`Rechnung Betrag Vertrag Kündigung Wohnung Miete Nebenkosten Abrechnung Versicherung Beitrag
Konto Überweisung Lastschrift Zahlung Frist Termin Bestellung Lieferung Paket Sendung Steuer Finanzamt Bescheid Arbeitgeber
Gehalt Abrechnung Strom Gas Wasser Heizung Vermieter Hausverwaltung Kaution Bank Karte Antrag Bestätigung Unterlagen
sehr geehrte Damen und Herren vielen Dank für Ihre Nachricht mit freundlichen Grüßen anbei erhalten Sie die den der das
invoice amount contract notice apartment rent service charges statement insurance premium account transfer direct debit
payment deadline appointment order delivery parcel shipment tax office notice employer salary electricity heating landlord
deposit card application confirmation documents dear customer thank you for your message kind regards please find attached the
счёт сумма договор расторжение квартира аренда коммунальные платежи страховка взнос перевод оплата срок заказ доставка посылка
налог работодатель зарплата электричество отопление арендодатель залог карта заявление подтверждение документы уважаемый
спасибо за сообщение с уважением во вложении 2025 2026 EUR 49,90 12.03.2026 DE89370400440532013000 www.example.org`)

// TestChunksTSVPathsTimed times both paths of 20270204070100_search_chunks_tsv.sql on a synthetic
// chunks table of LIFEHOLDER_FTS_TIMING_ROWS rows, as ADR 0011 §2 asks of the one large rewrite
// of R2. It is skipped unless the size is set: a realistic size takes minutes and several cores.
//
// The table is shaped like production's: two members, mail (private) and documents and bookings,
// German, English, Russian and unknown languages, passages of 60-400 words (TOASTed above ~2 kB),
// 95 % of them with a 1024-dimensional embedding in the HNSW index (built after the load, as a
// table grown over time has it), the GIN index of tsv. The rewrite path rewrites the table and
// rebuilds every index; the trigger path only scans it (the CHECK, the partial index), so its
// table is loaded without the HNSW index, which that path never touches.
//
//	LIFEHOLDER_FTS_TIMING_ROWS=200000 go test ./internal/search -run TestChunksTSVPathsTimed -v -timeout 2h
func TestChunksTSVPathsTimed(t *testing.T) {
	rows, _ := strconv.Atoi(os.Getenv(envTimingRows))
	if rows <= 0 {
		t.Skip(envTimingRows + " is not set")
	}
	mwm := os.Getenv(envTimingMWM)
	if mwm == "" {
		mwm = "1GB"
	}
	paths := strings.Fields(strings.ReplaceAll(os.Getenv(envTimingPaths), ",", " "))
	if len(paths) == 0 {
		paths = []string{"rewrite", "trigger"}
	}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			ctx := context.Background()
			d := dbtest.New(t, dbtest.WithMigrations(coreUpTo(t, beforeFTS)))
			h := d.SeedHousehold(t)
			su := superConn(t, d)
			for _, q := range []string{
				fmt.Sprintf(`ALTER DATABASE %s SET maintenance_work_mem = %s`, pgx.Identifier{d.Name}.Sanitize(), quoteLiteral(mwm)),
				`SET maintenance_work_mem = ` + quoteLiteral(mwm),
				`DROP INDEX chunks_embedding_idx`,
			} {
				if _, err := su.Exec(ctx, q); err != nil {
					t.Fatalf("%s: %v", q, err)
				}
			}
			start := time.Now()
			if _, err := su.Exec(ctx, timingFill, h.A.UserID, h.B.UserID, h.ID, timingWords, rows); err != nil {
				t.Fatalf("fill: %v", err)
			}
			loaded := time.Since(start)
			var hnsw time.Duration
			if path == "rewrite" {
				start = time.Now()
				if _, err := su.Exec(ctx, `CREATE INDEX chunks_embedding_idx ON chunks USING hnsw (embedding halfvec_cosine_ops) WITH (m = 16, ef_construction = 64)`); err != nil {
					t.Fatal(err)
				}
				hnsw = time.Since(start)
			}
			if _, err := su.Exec(ctx, `ANALYZE chunks`); err != nil {
				t.Fatal(err)
			}
			before := relationSizes(t, su)
			t.Logf("%d rows loaded in %v, HNSW built in %v; maintenance_work_mem %s; sizes before: %s", rows, loaded.Round(time.Second),
				hnsw.Round(time.Second), mwm, before)

			start = time.Now()
			if err := db.Migrate(ctx, withChunksPath(t, d.OwnerDSN, path), coreUpTo(t, "20270204229999"), discard); err != nil {
				t.Fatal(err)
			}
			took := time.Since(start)
			t.Logf("path %s: migrations 20270204070000 + 20270204070100 took %v; sizes after: %s", path, took.Round(time.Millisecond),
				relationSizes(t, su))

			var missing, total int
			if err := su.QueryRow(ctx, `SELECT count(*) FILTER (WHERE tsv IS NULL), count(*) FROM chunks`).Scan(&missing, &total); err != nil {
				t.Fatal(err)
			}
			var differ int
			if err := su.QueryRow(ctx, `SELECT count(*) FROM (SELECT * FROM chunks TABLESAMPLE SYSTEM (1)) c
				WHERE c.tsv IS DISTINCT FROM search_chunks_tsv(c.lang, c.header, c.content)`).Scan(&differ); err != nil {
				t.Fatal(err)
			}
			if missing != 0 || total != rows || differ != 0 {
				t.Fatalf("after the migration: %d of %d rows without a vector, %d sampled rows differ", missing, total, differ)
			}
		})
	}
}

// timingFill writes $5 synthetic passages for members $1 and $2 of household $3 from the words $4.
const timingFill = `INSERT INTO chunks (owner_id, household_id, visibility, subject_kind, subject_id, ordinal, lang, header,
	content, content_hash, occurred_at, embedding, embed_model)
SELECT CASE WHEN i % 3 = 0 THEN $2::uuid ELSE $1::uuid END, $3::uuid,
	CASE WHEN i % 3 = 1 THEN 'private' WHEN i % 5 = 0 THEN 'household' ELSE 'private' END,
	(ARRAY['document', 'email', 'transaction'])[1 + i % 3],
	gen_random_uuid(), 0,
	(ARRAY['de', 'de', 'de', 'en', 'ru', 'simple'])[1 + i % 6],
	'Email from: Sender ' || (i % 997) || ' <sender' || (i % 997) || '@example.org> | Subject: Rechnung ' || i || ' | 2026-01-01',
	(SELECT string_agg(($4::text[])[1 + floor(random() * cardinality($4::text[]))::int], ' ')
	   FROM generate_series(1, 60 + (i * 7919) % 340)),
	sha256(int4send(i)),
	now() - make_interval(mins => i),
	CASE WHEN i % 20 <> 0 THEN (SELECT array_agg(random()::real) FROM generate_series(1, 1024) WHERE i > 0)::halfvec END,
	CASE WHEN i % 20 <> 0 THEN 'bge-m3' END
FROM generate_series(1, $5::int) i`

// relationSizes describes chunks' heap, TOAST and indexes.
func relationSizes(t testing.TB, c *pgx.Conn) string {
	t.Helper()
	var out string
	if err := c.QueryRow(context.Background(), `SELECT format('table %s (heap %s, toast %s), indexes: %s',
		pg_size_pretty(pg_total_relation_size('chunks')), pg_size_pretty(pg_relation_size('chunks')),
		pg_size_pretty(COALESCE(pg_total_relation_size(NULLIF(reltoastrelid, 0)), 0)),
		(SELECT string_agg(i.indexrelid::regclass::text || ' ' || pg_size_pretty(pg_relation_size(i.indexrelid)), ', ' ORDER BY 1)
		   FROM pg_index i WHERE i.indrelid = 'chunks'::regclass))
		FROM pg_class WHERE oid = 'chunks'::regclass`).Scan(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func quoteLiteral(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
