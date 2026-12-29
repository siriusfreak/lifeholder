package migtest

import (
	"strings"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/db"
)

func TestStatementProblems(t *testing.T) {
	const f = "20270301100000_dhl_parcels.sql"
	src := func(name, sql string) db.Source { return db.Source{Name: name, FS: sqlFS(map[string]string{f: sql})} }
	tests := []struct {
		name string
		src  db.Source
		want string
	}{
		{"backfill with FORCE lifted and restored", src("plugin.dhl", `-- +goose Up
ALTER TABLE dhl_parcels NO FORCE ROW LEVEL SECURITY;
UPDATE dhl_parcels SET status = 'new';
ALTER TABLE dhl_parcels FORCE ROW LEVEL SECURITY;
-- +goose Down
ALTER TABLE dhl_parcels NO FORCE ROW LEVEL SECURITY;
DELETE FROM dhl_parcels WHERE status = 'x';
ALTER TABLE dhl_parcels FORCE ROW LEVEL SECURITY;
`), ""},
		{"inside a DO block", src("plugin.dhl", `-- +goose Up
-- +goose StatementBegin
DO $$
BEGIN
    ALTER TABLE dhl_parcels NO FORCE ROW LEVEL SECURITY;
    UPDATE dhl_parcels SET status = 'new';
    ALTER TABLE dhl_parcels FORCE ROW LEVEL SECURITY;
END
$$;
-- +goose StatementEnd
`), ""},
		{"NO FORCE never restored", src("core", `-- +goose Up
ALTER TABLE tasks NO FORCE ROW LEVEL SECURITY;
UPDATE tasks SET x = 1;
`), "ALTER TABLE tasks NO FORCE ROW LEVEL SECURITY has no matching FORCE later in the Up section"},
		{"restored only in Down", src("core", `-- +goose Up
ALTER TABLE tasks NO FORCE ROW LEVEL SECURITY;
UPDATE tasks SET x = 1;
-- +goose Down
ALTER TABLE tasks FORCE ROW LEVEL SECURITY;
`), "no matching FORCE later in the Up section"},
		{"FORCE before NO FORCE", src("core", `-- +goose Up
ALTER TABLE tasks FORCE ROW LEVEL SECURITY;
ALTER TABLE tasks NO FORCE ROW LEVEL SECURITY;
`), "no matching FORCE"},
		{"FORCE of another table", src("core", `-- +goose Up
ALTER TABLE tasks NO FORCE ROW LEVEL SECURITY;
ALTER TABLE task_tombstones FORCE ROW LEVEL SECURITY;
`), "ALTER TABLE tasks NO FORCE"},
		{"the core may keep its historic DISABLE", src("core", "-- +goose Down\nALTER TABLE subscription_signals DISABLE ROW LEVEL SECURITY;\n"), ""},
		{"plugin: SECURITY DEFINER", src("plugin.dhl", "-- +goose Up\nCREATE FUNCTION dhl_f() RETURNS int LANGUAGE sql SECURITY DEFINER AS $$ SELECT 1 $$;\n"), "SECURITY DEFINER"},
		{"plugin: DISABLE RLS", src("plugin.dhl", "-- +goose Up\nALTER TABLE dhl_parcels DISABLE ROW LEVEL SECURITY;\n"), "DISABLE ROW LEVEL SECURITY"},
		{"pack: CREATE SCHEMA", src("pack.nl", "-- +goose Up\nCREATE SCHEMA nl;\n"), "CREATE SCHEMA"},
		{"plugin: CREATE ROLE", src("plugin.dhl", "-- +goose Up\nCREATE USER dhl;\n"), "CREATE ROLE"},
		{"plugin: BYPASSRLS", src("plugin.dhl", "-- +goose Up\nALTER ROLE lifeholder_app BYPASSRLS;\n"), "BYPASSRLS"},
		{"plugin: default privileges", src("plugin.dhl", "-- +goose Up\nALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT ALL ON TABLES TO lifeholder_app;\n"), "ALTER DEFAULT PRIVILEGES"},
		{"plugin: hidden in dynamic SQL", src("plugin.dhl", "-- +goose Up\nDO $$ BEGIN EXECUTE 'ALTER TABLE dhl_parcels   DISABLE ROW\n LEVEL SECURITY'; END $$;\n"), "in a string literal"},
		{"plugin: replaces a core RLS helper", src("plugin.dhl", "-- +goose Up\nCREATE OR REPLACE FUNCTION public.lh_household_id() RETURNS uuid LANGUAGE sql AS $$ SELECT NULL::uuid $$;\n"), "lh_* helpers"},
		{"pack: drops a core helper", src("pack.nl", "-- +goose Up\nDROP FUNCTION IF EXISTS lh_guard_owner();\n"), "lh_* helpers"},
		{"plugin: uses the core helpers", src("plugin.dhl", "-- +goose Up\nSELECT lh_enable_rls('dhl_parcels');\n"+
			"CREATE TRIGGER dhl_touch BEFORE UPDATE ON dhl_parcels FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();\n"+
			"CREATE FUNCTION dhl_guard() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NEW; END $$;\n"), ""},
		{"plugin: a comment is no statement", src("plugin.dhl", "-- +goose Up\n-- never SECURITY DEFINER here\nCOMMENT ON TABLE dhl_parcels IS 'parcels';\n"), ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assertProblems(t, StatementProblems(tc.src), tc.want)
		})
	}
}

func TestSystemColumnsProblems(t *testing.T) {
	const f = "20270301100000_dhl_parcels.sql"
	src := func(sql string) db.Source { return db.Source{Name: "plugin.dhl", FS: sqlFS(map[string]string{f: sql})} }
	tests := []struct {
		name, sql, want string
	}{
		{"fan-out columns only", "-- +goose Up\nGRANT SELECT (id, owner_id, household_id) ON dhl_parcels TO lifeholder_system;\n", ""},
		{"declared", "-- +lh system-columns: status, due_at\n-- +goose Up\nGRANT SELECT (id, owner_id, household_id, status, due_at) ON dhl_parcels TO lifeholder_system;\n", ""},
		{"declared over two lines and grants", "-- +lh system-columns: status\n-- +lh system-columns: due_at\n-- +goose Up\n" +
			"GRANT SELECT (id, owner_id, household_id, status) ON dhl_parcels TO lifeholder_system;\n" +
			"GRANT SELECT (id, owner_id, household_id, due_at) ON dhl_events TO lifeholder_app, lifeholder_system;\n", ""},
		{"undeclared", "-- +goose Up\nGRANT SELECT (id, owner_id, household_id, status) ON dhl_parcels TO lifeholder_system;\n",
			"grants lifeholder_system the column status; declare it in the header: -- +lh system-columns: status"},
		{"stale header", "-- +lh system-columns: status, due_at\n-- +goose Up\nGRANT SELECT (id, owner_id, household_id, status) ON dhl_parcels TO lifeholder_system;\n",
			"declares due_at, but no GRANT"},
		{"app grants do not count", "-- +goose Up\nGRANT SELECT (id, status) ON dhl_parcels TO lifeholder_app;\n", ""},
		{"whole table", "-- +goose Up\nGRANT SELECT ON dhl_parcels TO lifeholder_system;\n", "SELECT on every column of dhl_parcels"},
		{"all privileges", "-- +goose Up\nGRANT ALL ON dhl_parcels TO lifeholder_system;\n", "SELECT on every column"},
		{"revokes in Down are not grants", "-- +goose Up\nSELECT 1;\n-- +goose Down\nREVOKE SELECT ON dhl_parcels FROM lifeholder_system;\n", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assertProblems(t, SystemColumnsProblems(src(tc.sql)), tc.want)
		})
	}
	// The core's historic files predate the header.
	core := db.CoreSource(sqlFS(map[string]string{f: "-- +goose Up\nGRANT SELECT (id, owner_id, household_id, due_at) ON tasks TO lifeholder_system;\n"}))
	assertProblems(t, SystemColumnsProblems(core), "")
}

func TestCheckSource(t *testing.T) {
	good := db.Source{Name: "plugin.dhl", Owns: []string{"dhl_parcels"}, FS: sqlFS(map[string]string{
		"20270301100000_dhl_parcels.sql": "-- +lh system-columns: status\n" + strings.Replace(parcelsSQL, "-- +goose Down",
			"GRANT SELECT (id, owner_id, household_id, status) ON dhl_parcels TO lifeholder_system;\n-- +goose Down", 1),
	})}
	r := &recorder{TB: t}
	CheckSource(r, good, SourceOptions{Ledger: []byte("20270301100000\n"), LedgerOptions: LedgerOptions{AheadOfCalendar: true}})
	assertProblems(t, r.errs, "")

	bad := good
	bad.Owns = nil
	r = &recorder{TB: t}
	CheckSource(r, bad, SourceOptions{LedgerOptions: LedgerOptions{AheadOfCalendar: true}})
	assertProblems(t, r.errs, "missing from versions.txt")
	assertProblems(t, r.errs, "not in its Owns")
}
