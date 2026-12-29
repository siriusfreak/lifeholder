package migtest

import (
	"testing"
	"testing/fstest"

	"github.com/siriusfreak/lifeholder/sdk/db"
)

const parcelsSQL = `-- +goose Up
CREATE TABLE dhl_parcels (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id     uuid NOT NULL REFERENCES users (id),
    household_id uuid NOT NULL REFERENCES households (id),
    visibility   text NOT NULL DEFAULT 'private',
    document_id  uuid REFERENCES documents (id),
    status       text NOT NULL DEFAULT 'new'
);
SELECT lh_enable_rls('dhl_parcels');
CREATE INDEX dhl_parcels_owner_idx ON dhl_parcels (owner_id);
-- +goose Down
DROP TABLE dhl_parcels;
`

func sqlFS(files map[string]string) fstest.MapFS {
	m := fstest.MapFS{}
	for n, s := range files {
		m[n] = &fstest.MapFile{Data: []byte(s)}
	}
	return m
}

func TestReferenceProblems(t *testing.T) {
	plugin := func(owns []string, files map[string]string) db.Source {
		return db.Source{Name: "plugin.dhl", FS: sqlFS(files), Owns: owns}
	}
	const p1 = "20270301100000_dhl_parcels.sql"
	const p2 = "20270301110000_dhl_more.sql"
	core := db.CoreSource(sqlFS(map[string]string{
		"20261120000100_platform_households_users.sql": "-- +goose Up\nCREATE TABLE households (id uuid);\n",
		"20270401000000_tasks_link.sql":                "-- +goose Up\nALTER TABLE tasks ADD COLUMN parcel_id uuid REFERENCES dhl_parcels (id);\n",
	}))
	tests := []struct {
		name    string
		sources []db.Source
		opts    ReferenceOptions
		want    string
	}{
		{"own table, anchors", []db.Source{plugin([]string{"dhl_parcels"}, map[string]string{p1: parcelsSQL})}, ReferenceOptions{}, ""},
		{"creates a table not in Owns", []db.Source{plugin([]string{"dhl_parcels"}, map[string]string{p1: parcelsSQL,
			p2: "-- +goose Up\nCREATE TABLE dhl_events (id uuid);\n"})}, ReferenceOptions{}, "creates dhl_events, which is not in its Owns"},
		{"Owns a table no file creates", []db.Source{plugin([]string{"dhl_parcels", "dhl_events"}, map[string]string{p1: parcelsSQL})},
			ReferenceOptions{}, "Owns lists dhl_events, but none of its files creates it"},
		{"foreign key to a core table that is no anchor", []db.Source{plugin([]string{"dhl_parcels", "dhl_x"}, map[string]string{p1: parcelsSQL,
			p2: "-- +goose Up\nCREATE TABLE dhl_x (id uuid, task_id uuid REFERENCES tasks (id));\n"})}, ReferenceOptions{}, "references tasks: foreign keys across sources"},
		{"alters a core table", []db.Source{plugin([]string{"dhl_parcels"}, map[string]string{p1: parcelsSQL,
			p2: "-- +goose Up\nALTER TABLE transactions ADD COLUMN dhl_ref text;\n"})}, ReferenceOptions{}, "alters transactions, a table it does not own"},
		{"backfills a core table", []db.Source{plugin([]string{"dhl_parcels"}, map[string]string{p1: parcelsSQL,
			p2: "-- +goose Up\nUPDATE shipments SET carrier = 'dhl' WHERE carrier IS NULL;\n"})}, ReferenceOptions{}, "updates shipments"},
		{"indexes a core table in Down", []db.Source{plugin([]string{"dhl_parcels"}, map[string]string{p1: parcelsSQL,
			p2: "-- +goose Up\nSELECT 1;\n-- +goose Down\nCREATE INDEX x ON emails (id);\n"})}, ReferenceOptions{}, "indexes emails"},
		{"plugin table without prefix", []db.Source{plugin([]string{"dhl_parcels", "parcels"}, map[string]string{p1: parcelsSQL,
			p2: "-- +goose Up\nCREATE TABLE parcels (id uuid);\n"})}, ReferenceOptions{}, "carry its id as prefix (dhl_*)"},
		{"a pack table named like a ledger", []db.Source{{Name: "pack.de", FS: sqlFS(map[string]string{
			p1: "-- +goose Up\nCREATE TABLE goose_de_extra_version (id uuid, owner_id uuid);\n"}), Owns: []string{"goose_de_extra_version"}}},
			ReferenceOptions{}, "a name of the migration bookkeeping"},
		{"a pack table named like River's", []db.Source{{Name: "pack.de", FS: sqlFS(map[string]string{
			p1: "-- +goose Up\nCREATE TABLE river_de_queue (id uuid, owner_id uuid);\n"}), Owns: []string{"river_de_queue"}}},
			ReferenceOptions{}, "a name of the migration bookkeeping"},
		{"a plugin whose id makes its tables River's", []db.Source{{Name: "plugin.river", FS: sqlFS(map[string]string{
			p1: "-- +goose Up\nCREATE TABLE river_jobs (id uuid, owner_id uuid);\n"}), Owns: []string{"river_jobs"}}},
			ReferenceOptions{}, "a name of the migration bookkeeping"},
		{"pack tables need no prefix", []db.Source{{Name: "pack.de", FS: sqlFS(map[string]string{
			p1: "-- +goose Up\nCREATE TABLE pension_x (id uuid REFERENCES tax_years (id));\n"}), Owns: []string{"pension_x"}}}, ReferenceOptions{}, ""},
		{"two sources own one table", []db.Source{
			plugin([]string{"dhl_parcels"}, map[string]string{p1: parcelsSQL}),
			{Name: "plugin.gls", FS: sqlFS(nil), Owns: []string{"dhl_parcels"}},
		}, ReferenceOptions{}, "owned by both plugin.dhl and plugin.gls"},
		{"the core names a plugin's table", []db.Source{core, plugin([]string{"dhl_parcels"}, map[string]string{p1: parcelsSQL})},
			ReferenceOptions{}, "the core references dhl_parcels, a table of plugin.dhl"},
		{"historic core files are exempt", []db.Source{core, plugin([]string{"dhl_parcels"}, map[string]string{p1: parcelsSQL})},
			ReferenceOptions{HistoricCore: 20270401000000}, ""},
		{"core on its own", []db.Source{core}, ReferenceOptions{}, ""},
		{"own anchors list", []db.Source{plugin([]string{"dhl_parcels"}, map[string]string{p1: parcelsSQL})},
			ReferenceOptions{Anchors: []string{"users", "households"}}, "references documents"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assertProblems(t, ReferenceProblems(tc.sources, tc.opts), tc.want)
		})
	}
}

func TestAdoptableProblems(t *testing.T) {
	const v = "20261120060000_invest_broker_tax.sql"
	pack := func(sql string, owns ...string) db.Source {
		return db.Source{Name: "pack.de", FS: sqlFS(map[string]string{v: sql}), Owns: owns, Adopt: []int64{20261120060000}}
	}
	selfContained := "-- +goose Up\nCREATE TABLE broker_tax_statements (id uuid, owner_id uuid REFERENCES users (id), document_id uuid REFERENCES documents (id));\n"
	core := sqlFS(map[string]string{"20261120050000_finance_core.sql": "-- +goose Up\nSELECT 1;\n"})
	tests := []struct {
		name string
		src  db.Source
		core fstest.MapFS
		want string
	}{
		{"self-contained", pack(selfContained, "broker_tax_statements"), core, ""},
		{"rebuilds a core CHECK", pack(selfContained+"ALTER TABLE broker_events DROP CONSTRAINT broker_events_kind_check;\n", "broker_tax_statements"),
			core, "not self-contained, cannot be adopted: pack.de alters broker_events"},
		{"references a core table that is no anchor", pack("-- +goose Up\nCREATE TABLE exemption_orders (id uuid, account_id uuid REFERENCES broker_accounts (id));\n", "exemption_orders"),
			core, "references broker_accounts"},
		{"creates a table outside Owns", pack(selfContained), core, "creates broker_tax_statements, which is not in its Owns"},
		{"still in the core", pack(selfContained, "broker_tax_statements"), sqlFS(map[string]string{v: "-- +goose Up\nSELECT 1;\n"}), "the core still has"},
		{"no such file", db.Source{Name: "pack.de", FS: sqlFS(nil), Adopt: []int64{20261120060000}}, core, "has no file with that version"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assertProblems(t, AdoptableProblems(tc.src, tc.core, nil), tc.want)
		})
	}
	// CheckReferences leaves adopted files to CheckAdoptable: a historic file is judged once.
	src := pack(selfContained+"ALTER TABLE broker_events DROP CONSTRAINT x;\n", "broker_tax_statements")
	assertProblems(t, ReferenceProblems([]db.Source{src}, ReferenceOptions{}), "")
}
