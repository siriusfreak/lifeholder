package db_test

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"

	"github.com/siriusfreak/lifeholder/sdk/db"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
)

func sqlFS(files map[string]string) fstest.MapFS {
	m := fstest.MapFS{}
	for n, s := range files {
		m[n] = &fstest.MapFile{Data: []byte(s)}
	}
	return m
}

// fakePlugin is a second source with a user-data table in the shape ADR 0003 §3 asks for.
func fakePlugin(extra map[string]string) db.Source {
	files := map[string]string{
		"20270301100000_fake_items.sql": `-- +goose Up
CREATE TABLE fake_items (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private', 'household')),
    label        text NOT NULL
);
SELECT lh_enable_rls('fake_items');
GRANT SELECT, INSERT, UPDATE, DELETE ON fake_items TO lifeholder_app;
-- +goose Down
DROP TABLE fake_items;
`,
		"20270301110000_fake_items_note.sql": "-- +goose Up\nALTER TABLE fake_items ADD COLUMN note text NOT NULL DEFAULT '';\n-- +goose Down\nALTER TABLE fake_items DROP COLUMN note;\n",
	}
	for n, s := range extra {
		files[n] = s
	}
	return db.Source{Name: "plugin.fake", FS: sqlFS(files), Owns: []string{"fake_items"}}
}

func query[T any](t *testing.T, dsn, sql string, args ...any) []T {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	rows, err := conn.Query(ctx, sql, args...)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[T])
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func ledgerRows(t *testing.T, dsn string) []string {
	t.Helper()
	rows, err := dbtest.LedgerRows(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

// A plugin's ledger runs after the core in a table of its own; the core's ledger is untouched, a
// second start changes nothing, the bookkeeping grants cover the new ledger, and an older binary
// that knows only the core still starts on the database.
func TestMigrateSourcesRunsASecondLedger(t *testing.T) {
	ctx := context.Background()
	d := dbtest.New(t)
	coreBefore := ledgerRows(t, d.OwnerDSN)
	plugin := fakePlugin(nil)
	sources := []db.Source{dbtest.CoreSource(t), plugin}

	if err := db.MigrateSources(ctx, d.OwnerDSN, sources, discard); err != nil {
		t.Fatal(err)
	}
	got := query[int64](t, d.OwnerDSN, `SELECT version_id FROM goose_plugin_fake_version ORDER BY id`)
	if !slices.Equal(got, []int64{0, 20270301100000, 20270301110000}) {
		t.Fatalf("plugin ledger = %v", got)
	}
	after := ledgerRows(t, d.OwnerDSN)
	core := slices.DeleteFunc(slices.Clone(after), func(r string) bool { return !strings.HasPrefix(r, "goose_db_version ") })
	if diff := dbtest.DiffLines(coreBefore, core); len(diff) > 0 {
		t.Errorf("the core ledger changed:\n%s", strings.Join(diff, "\n"))
	}
	// The new table follows the RLS contract, and its ledger is read-only for app and system.
	dbtest.SchemaRLSCheck(t, d, nil)

	if err := db.MigrateSources(ctx, d.OwnerDSN, sources, discard); err != nil {
		t.Fatal(err)
	}
	if again := ledgerRows(t, d.OwnerDSN); !slices.Equal(again, after) {
		t.Errorf("second start changed the ledgers:\n%s", strings.Join(dbtest.DiffLines(after, again), "\n"))
	}
	// Rollback: the core-only binary starts and leaves the plugin's ledger alone.
	if err := db.Migrate(ctx, d.OwnerDSN, dbtest.CoreFS(t), discard); err != nil {
		t.Fatalf("older binary on the migrated database: %v", err)
	}
	if again := ledgerRows(t, d.OwnerDSN); !slices.Equal(again, after) {
		t.Errorf("the core-only binary changed the ledgers:\n%s", strings.Join(dbtest.DiffLines(after, again), "\n"))
	}

	// migrate status, as the app role (read only): everything applied, then a pending file and a
	// version a newer release applied.
	st, err := db.Status(ctx, d.AppDSN, sources)
	if err != nil {
		t.Fatal(err)
	}
	if len(st) != 2 || st[0].Source != "core" || st[1].Source != "plugin.fake" || !st[1].Exists ||
		st[0].Count(db.StatePending) != 0 || st[1].Count(db.StateApplied) != 2 {
		t.Fatalf("status = %+v", st)
	}
	newer := fakePlugin(map[string]string{"20270301120000_fake_more.sql": "-- +goose Up\nSELECT 1;\n"})
	older := db.Source{Name: "plugin.fake", FS: sqlFS(map[string]string{"20270301100000_fake_items.sql": "-- +goose Up\nSELECT 1;\n"})}
	for _, tc := range []struct {
		src  db.Source
		want string
	}{
		{newer, "plugin.fake: pending 20270301120000 20270301120000_fake_more.sql"},
		{older, "plugin.fake: unknown 20270301110000 (in the ledger, no file in this binary"},
	} {
		var out bytes.Buffer
		if err := db.RunStatus(ctx, d.AppDSN, []db.Source{dbtest.CoreSource(t), tc.src}, &out, false); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), tc.want) || !strings.Contains(out.String(), "goose_db_version") {
			t.Errorf("status output:\n%s\nwant a line %q", out.String(), tc.want)
		}
	}
}

// fakeCore is a tiny core ledger for runner tests on an unmigrated database (no template build).
func fakeCore(extra map[string]string) db.Source {
	files := map[string]string{
		"20261120000000_platform_order_log.sql": "-- +goose Up\nCREATE TABLE order_log (seq bigserial PRIMARY KEY, name text NOT NULL);\n",
	}
	for n, s := range extra {
		files[n] = s
	}
	return db.CoreSource(sqlFS(files))
}

func logging(name, version string) db.Source {
	return db.Source{Name: name, FS: sqlFS(map[string]string{
		version + "_x_log.sql": "-- +goose Up\nINSERT INTO order_log (name) VALUES ('" + name + "');\n",
	})}
}

// Sources run core first, then packs by After and name, then plugins; a floor this binary lacks
// stops the run before it touches the database.
func TestMigrateSourcesOrderAndFloors(t *testing.T) {
	ctx := context.Background()
	e := dbtest.NewUnmigrated(t)

	floor := logging("plugin.later", "20270301100000")
	floor.RequiresCore = 20270301000000
	err := db.MigrateSources(ctx, e.OwnerDSN, []db.Source{fakeCore(nil), floor}, discard)
	if err == nil || !strings.Contains(err.Error(), "plugin.later needs core migration 20270301000000; this binary has 20261120000000") {
		t.Fatalf("floor: %v", err)
	}
	if n := query[int64](t, e.OwnerDSN, `SELECT count(*) FROM pg_class WHERE relnamespace = 'public'::regnamespace`); n[0] != 0 {
		t.Fatalf("a refused run created %d relations", n[0])
	}

	b := logging("pack.b", "20270301100000")
	b.After = []string{"pack.a"}
	x := logging("plugin.x", "20270301100000")
	x.After = []string{"pack.b", "core"}
	if err := db.MigrateSources(ctx, e.OwnerDSN, []db.Source{x, logging("plugin.a", "20270301100000"), b,
		logging("pack.a", "20270301100000"), fakeCore(nil)}, discard); err != nil {
		t.Fatal(err)
	}
	got := query[string](t, e.OwnerDSN, `SELECT name FROM order_log ORDER BY seq`)
	if want := []string{"pack.a", "pack.b", "plugin.a", "plugin.x"}; !slices.Equal(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
	tables := query[string](t, e.OwnerDSN, `SELECT relname::text FROM pg_class
		WHERE relnamespace = 'public'::regnamespace AND relname LIKE 'goose%' AND relkind = 'r' ORDER BY 1`)
	if want := []string{"goose_db_version", "goose_pack_a_version", "goose_pack_b_version", "goose_plugin_a_version", "goose_plugin_x_version"}; !slices.Equal(tables, want) {
		t.Errorf("ledgers = %v, want %v", tables, want)
	}
	// Every ledger is read-only for the app and system roles.
	for _, tb := range tables {
		for _, role := range []string{"lifeholder_app", "lifeholder_system"} {
			if w := query[bool](t, e.OwnerDSN, `SELECT has_table_privilege($1, $2, 'INSERT, UPDATE, DELETE, TRUNCATE')`, role, tb); w[0] {
				t.Errorf("%s may write %s", role, tb)
			}
			if r := query[bool](t, e.OwnerDSN, `SELECT has_table_privilege($1, $2, 'SELECT')`, role, tb); !r[0] {
				t.Errorf("%s may not read %s", role, tb)
			}
		}
	}
}

// ADR 0003 §4: a file that moves from the core to a pack with its version is adopted, not run
// again, on a database that applied it as a core migration; adopting is idempotent; the core rows
// stay, so the older binary still starts; and a fresh database runs the file in the pack's ledger.
func TestAdoptTakesOverAMovedVersion(t *testing.T) {
	ctx := context.Background()
	const moved = "20261120010000_pension_products.sql"
	movedSQL := "-- +goose Up\nCREATE TABLE pension_products (id int PRIMARY KEY);\n-- +goose Down\nDROP TABLE pension_products;\n"
	before := fakeCore(map[string]string{moved: movedSQL})
	after := []db.Source{fakeCore(nil), {
		Name: "pack.de",
		FS: sqlFS(map[string]string{
			moved:                             movedSQL,
			"20270301100000_pension_kind.sql": "-- +goose Up\nALTER TABLE pension_products ADD COLUMN kind text;\n",
		}),
		Adopt: []int64{20261120010000},
		Owns:  []string{"pension_products"},
	}}

	e := dbtest.NewUnmigrated(t)
	if err := db.MigrateSources(ctx, e.OwnerDSN, []db.Source{before}, discard); err != nil {
		t.Fatal(err)
	}
	coreRows := ledgerRows(t, e.OwnerDSN)
	// CREATE TABLE without IF NOT EXISTS: running the moved file again would fail here.
	if err := db.MigrateSources(ctx, e.OwnerDSN, after, discard); err != nil {
		t.Fatalf("upgrade with the moved file: %v", err)
	}
	pack := query[int64](t, e.OwnerDSN, `SELECT version_id FROM goose_pack_de_version ORDER BY id`)
	if !slices.Equal(pack, []int64{0, 20261120010000, 20270301100000}) {
		t.Fatalf("pack ledger = %v", pack)
	}
	rows := ledgerRows(t, e.OwnerDSN)
	core := slices.DeleteFunc(slices.Clone(rows), func(r string) bool { return !strings.HasPrefix(r, "goose_db_version ") })
	if !slices.Equal(core, coreRows) {
		t.Errorf("the core ledger changed:\n%s", strings.Join(dbtest.DiffLines(coreRows, core), "\n"))
	}
	if err := db.MigrateSources(ctx, e.OwnerDSN, after, discard); err != nil {
		t.Fatal(err)
	}
	if again := ledgerRows(t, e.OwnerDSN); !slices.Equal(again, rows) {
		t.Errorf("adopting again changed the ledgers:\n%s", strings.Join(dbtest.DiffLines(rows, again), "\n"))
	}
	if err := db.MigrateSources(ctx, e.OwnerDSN, []db.Source{before}, discard); err != nil {
		t.Fatalf("older binary after the move: %v", err)
	}

	st, err := db.Status(ctx, e.AppDSN, after)
	if err != nil {
		t.Fatal(err)
	}
	coreSt := st[0].Versions
	if i := slices.IndexFunc(coreSt, func(v db.LedgerVersion) bool { return v.Version == 20261120010000 }); i < 0 ||
		coreSt[i].State != db.StateUnknown || coreSt[i].MovedTo != "pack.de" {
		t.Errorf("core status of the moved version: %+v", coreSt)
	}
	if st[1].Count(db.StateApplied) != 2 {
		t.Errorf("pack status: %+v", st[1])
	}

	fresh := dbtest.NewUnmigrated(t)
	if err := db.MigrateSources(ctx, fresh.OwnerDSN, after, discard); err != nil {
		t.Fatalf("fresh database: %v", err)
	}
	if got := query[int64](t, fresh.OwnerDSN, `SELECT version_id FROM goose_db_version WHERE version_id = 20261120010000`); len(got) != 0 {
		t.Errorf("fresh core ledger has the moved version")
	}
	if got := query[string](t, fresh.OwnerDSN, `SELECT column_name::text FROM information_schema.columns
		WHERE table_name = 'pension_products' ORDER BY ordinal_position`); !slices.Equal(got, []string{"id", "kind"}) {
		t.Errorf("fresh pension_products columns = %v", got)
	}
}

// Status only reads: on a database no binary has migrated it reports every ledger missing and
// every file pending, and creates nothing.
func TestStatusCreatesNothing(t *testing.T) {
	ctx := context.Background()
	e := dbtest.NewUnmigrated(t)
	st, err := db.Status(ctx, e.OwnerDSN, []db.Source{fakeCore(nil), logging("pack.a", "20270301100000")})
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range st {
		if l.Exists || l.Count(db.StatePending) != 1 || l.Newest() != 0 {
			t.Errorf("status of %s = %+v", l.Source, l)
		}
	}
	if n := query[int64](t, e.OwnerDSN, `SELECT count(*) FROM pg_class WHERE relnamespace = 'public'::regnamespace`); n[0] != 0 {
		t.Fatalf("status created %d relations", n[0])
	}
}

// singleLedgerMigrate is the migration step of the binaries before the ledgers split (R1): River,
// goose on goose_db_version, the grants that named its tables. Kept verbatim so the multi-ledger
// runner is compared with what production last ran.
func singleLedgerMigrate(t *testing.T, ownerDSN string) {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, ownerDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	pool, err := pgxpool.New(ctx, ownerDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	rm, err := rivermigrate.New(riverpgxv5.New(pool), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rm.Migrate(ctx, rivermigrate.DirectionUp, nil); err != nil {
		t.Fatal(err)
	}
	locker, err := lock.NewPostgresSessionLocker()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB := stdlib.OpenDBFromPool(pool)
	defer sqlDB.Close()
	p, err := goose.NewProvider(goose.DialectPostgres, sqlDB, dbtest.CoreFS(t),
		goose.WithAllowOutofOrder(true), goose.WithSessionLocker(locker), goose.WithDisableGlobalRegistry(true))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `
REVOKE INSERT, UPDATE, DELETE, TRUNCATE ON goose_db_version, river_migration FROM lifeholder_app, lifeholder_system;
GRANT SELECT ON goose_db_version, river_migration TO lifeholder_app, lifeholder_system;
DO $$
DECLARE t text;
BEGIN
    FOR t IN SELECT c.relname FROM pg_class c
              WHERE c.relnamespace = 'public'::regnamespace AND c.relkind IN ('r', 'p')
                AND c.relname LIKE 'river\_%' AND c.relname <> 'river_migration'
    LOOP
        EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON %I TO lifeholder_system', t);
    END LOOP;
END
$$;`); err != nil {
		t.Fatal(err)
	}
}

// The rehearsal property of M1 (roadmap §2): the first multi-ledger binary, started on a database
// the single-ledger binary migrated, executes no DDL besides re-applying the same grants, adopts
// nothing, leaves the core ledger's rows exactly as they were and the schema (with every
// privilege) identical; and the single-ledger binary starts again on the result (rollback).
// An event trigger, set up by the superuser, records every DDL command either binary issues.
func TestMultiLedgerBinaryIsANoOpOnASingleLedgerDatabase(t *testing.T) {
	ctx := context.Background()
	e := dbtest.NewUnmigrated(t)
	singleLedgerMigrate(t, e.OwnerDSN)
	schemaA, err := dbtest.SchemaSnapshot(ctx, e.OwnerDSN)
	if err != nil {
		t.Fatal(err)
	}
	ledgerA := ledgerRows(t, e.OwnerDSN)

	super, err := pgx.Connect(ctx, e.SuperDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer super.Close(ctx)
	if _, err := super.Exec(ctx, `
CREATE SCHEMA rehearse;
CREATE TABLE rehearse.ddl (seq bigserial PRIMARY KEY, tag text NOT NULL, who text NOT NULL);
CREATE FUNCTION rehearse.log_ddl() RETURNS event_trigger LANGUAGE plpgsql SECURITY DEFINER AS $$
BEGIN
    INSERT INTO rehearse.ddl (tag, who) VALUES (tg_tag, session_user);
END
$$;
CREATE EVENT TRIGGER rehearse_ddl ON ddl_command_start EXECUTE FUNCTION rehearse.log_ddl();`); err != nil {
		t.Fatal(err)
	}
	ddl := func() []string {
		t.Helper()
		var tags []string
		rows, err := super.Query(ctx, `SELECT DISTINCT tag FROM rehearse.ddl WHERE who = 'lifeholder_owner' ORDER BY tag`)
		if err != nil {
			t.Fatal(err)
		}
		tags, err = pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := super.Exec(ctx, `TRUNCATE rehearse.ddl`); err != nil {
			t.Fatal(err)
		}
		return tags
	}
	onlyGrants := func(tags []string) bool {
		return !slices.ContainsFunc(tags, func(tag string) bool { return tag != "GRANT" && tag != "REVOKE" })
	}

	if err := db.MigrateSources(ctx, e.OwnerDSN, []db.Source{dbtest.CoreSource(t)}, discard); err != nil {
		t.Fatal(err)
	}
	tags := ddl()
	t.Logf("commands of the multi-ledger binary on an up-to-date database: %v", tags)
	if !onlyGrants(tags) {
		t.Errorf("the multi-ledger binary executed DDL on an up-to-date database: %v", tags)
	}
	schemaB, err := dbtest.SchemaSnapshot(ctx, e.OwnerDSN)
	if err != nil {
		t.Fatal(err)
	}
	if diff := dbtest.DiffLines(schemaA, schemaB); len(diff) > 0 {
		t.Errorf("schema changed:\n%s", strings.Join(diff, "\n"))
	}
	if ledgerB := ledgerRows(t, e.OwnerDSN); !slices.Equal(ledgerA, ledgerB) {
		t.Errorf("ledgers changed (nothing may be adopted):\n%s", strings.Join(dbtest.DiffLines(ledgerA, ledgerB), "\n"))
	}

	singleLedgerMigrate(t, e.OwnerDSN)
	if tags := ddl(); !onlyGrants(tags) {
		t.Errorf("the single-ledger binary executed DDL after the multi-ledger one: %v", tags)
	}
	if schemaC, err := dbtest.SchemaSnapshot(ctx, e.OwnerDSN); err != nil || len(dbtest.DiffLines(schemaA, schemaC)) > 0 {
		t.Errorf("schema after rollback differs (%v):\n%s", err, strings.Join(dbtest.DiffLines(schemaA, schemaC), "\n"))
	}

	// The trigger does see the owner's DDL.
	owner, err := pgx.Connect(ctx, e.OwnerDSN)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close(ctx)
	if _, err := owner.Exec(ctx, `CREATE TEMP TABLE probe (x int)`); err != nil {
		t.Fatal(err)
	}
	if tags := ddl(); !slices.Contains(tags, "CREATE TABLE") {
		t.Fatalf("the event trigger recorded %v for a CREATE TABLE: the DDL checks above saw nothing", tags)
	}
}
