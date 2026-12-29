package migtest

import (
	"slices"
	"strings"
	"testing"
)

func TestParseSQLNormalises(t *testing.T) {
	src := `-- A comment that says UPDATE users SET x = 1
-- +lh system-columns: status, due_at
-- +goose Up
CREATE TABLE "Dhl_Parcels" (   -- trailing comment
    id uuid PRIMARY KEY,
    note text DEFAULT 'it''s an UPDATE users SET',
    esc text DEFAULT E'back\'slash'
);
/* block /* nested */ comment with INSERT INTO users */
-- +goose StatementBegin
DO $body$
BEGIN
    UPDATE dhl_parcels SET note = $1;
END
$body$;
-- +goose StatementEnd
-- +goose Down
DROP TABLE dhl_parcels;
`
	f := parseSQL(src)
	wantUp := `create table dhl_parcels ( id uuid primary key, note text default 'l0', esc text default e'l1' ); do begin update dhl_parcels set note = $1; end ;`
	if f.up.code != wantUp {
		t.Errorf("up =\n%q\nwant\n%q", f.up.code, wantUp)
	}
	if want := []string{"it's an UPDATE users SET", "back'slash"}; !slices.Equal(f.up.literals, want) {
		t.Errorf("literals = %q, want %q", f.up.literals, want)
	}
	if f.down.code != "drop table dhl_parcels;" {
		t.Errorf("down = %q", f.down.code)
	}
	if got := f.headers[SystemColumnsHeader]; !slices.Equal(got, []string{"status, due_at"}) {
		t.Errorf("headers = %q", got)
	}
	// Line numbers survive the normalisation.
	if i := strings.Index(f.up.code, "update"); f.up.lineAt(i) != 13 {
		t.Errorf("update is on line %d, want 13", f.up.lineAt(i))
	}
	if i := strings.Index(f.down.code, "drop"); f.down.lineAt(i) != 18 {
		t.Errorf("drop is on line %d, want 18", f.down.lineAt(i))
	}
}

func TestTableRefs(t *testing.T) {
	src := `-- +goose Up
CREATE TABLE IF NOT EXISTS public.dhl_parcels (
    id           uuid PRIMARY KEY,
    owner_id     uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE ON UPDATE SET NULL,
    household_id uuid NOT NULL REFERENCES households(id),
    tx_id        uuid REFERENCES finance_rules
);
SELECT lh_enable_rls('dhl_parcels');
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS dhl_parcels_idx ON ONLY dhl_parcels (owner_id);
CREATE INDEX ON dhl_events (x);
CREATE TRIGGER dhl_touch BEFORE INSERT OR UPDATE OF note ON dhl_parcels FOR EACH ROW EXECUTE FUNCTION lh_touch_updated_at();
CREATE POLICY dhl_select ON dhl_parcels FOR SELECT USING (true);
GRANT SELECT, UPDATE ON dhl_parcels TO lifeholder_app;
GRANT REFERENCES ON tasks TO lifeholder_app;
GRANT USAGE ON SCHEMA public TO lifeholder_app;
GRANT SELECT ON ALL TABLES IN SCHEMA public TO lifeholder_app;
INSERT INTO tasks (title) VALUES ('x') ON CONFLICT (id) DO UPDATE SET title = excluded.title;
UPDATE ONLY transactions AS t SET note = 'x' FROM dhl_parcels p WHERE p.id = t.id;
WITH moved AS (DELETE FROM ONLY emails RETURNING id) SELECT 1;
TRUNCATE TABLE dhl_a, dhl_b;
MERGE INTO ONLY users u USING dhl_parcels p ON u.id = p.owner_id WHEN MATCHED THEN UPDATE SET email = 'x';
ALTER TABLE IF EXISTS ONLY accounts ADD COLUMN dhl_ref text;
COMMENT ON TABLE dhl_parcels IS 'parcels';
SELECT * FROM documents FOR UPDATE;
-- +goose Down
DROP TABLE IF EXISTS dhl_parcels, dhl_events;
`
	f := parseSQL(src)
	var got []string
	for _, r := range f.refs() {
		got = append(got, r.kind+" "+r.table)
	}
	want := []string{
		"creates dhl_parcels", "references users", "references households", "references finance_rules",
		"enables RLS on dhl_parcels", "indexes dhl_parcels", "indexes dhl_events", "adds a trigger to dhl_parcels",
		"changes a policy of dhl_parcels", "grants on dhl_parcels", "grants on tasks", "inserts into tasks",
		"updates transactions", "deletes from emails", "truncates dhl_a", "truncates dhl_b", "merges into users", "alters accounts",
		"comments on dhl_parcels", "drops dhl_parcels", "drops dhl_events",
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("refs =\n%q\nwant\n%q", got, want)
	}
}

// A quote inside a dollar-quoted text ends with the text, as in Postgres: an apostrophe in
// COMMENT ON … IS $$…$$ must not turn the rest of the file into a string literal.
func TestParseSQLDollarQuotesBoundLiterals(t *testing.T) {
	src := `-- +goose Up
COMMENT ON TABLE dhl_a IS $$don't$$;
ALTER TABLE users ADD COLUMN dhl_z int;
DO $do$ BEGIN EXECUTE $q$SELECT 'it''s'$q$; PERFORM 'a $q$ b'; END $do$;
CREATE FUNCTION dhl_f() RETURNS int LANGUAGE sql AS $$ SELECT 1 -- one$$;
UPDATE tasks SET note = 'x';
SELECT '$$ is text here';
`
	f := parseSQL(src)
	var got []string
	for _, r := range f.refs() {
		got = append(got, r.kind+" "+r.table)
	}
	want := []string{"comments on dhl_a", "alters users", "updates tasks"}
	if !slices.Equal(got, want) {
		t.Errorf("refs = %q, want %q\ncode: %s", got, want, f.up.code)
	}
	if want := []string{"t", "it's", "a $q$ b", "x", "$$ is text here"}; !slices.Equal(f.up.literals, want) {
		t.Errorf("literals = %q, want %q", f.up.literals, want)
	}
}
