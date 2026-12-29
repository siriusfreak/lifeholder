package dbtest

import (
	"io/fs"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/siriusfreak/lifeholder/sdk/db"
)

func TestMissingCommands(t *testing.T) {
	tests := []struct {
		name          string
		cmds, granted []string
		want          []string
	}{
		{"all four", []string{"r", "a", "w", "d"}, []string{"SELECT", "INSERT", "UPDATE", "DELETE"}, nil},
		{"for all", []string{"*"}, []string{"SELECT", "INSERT", "UPDATE", "DELETE"}, nil},
		{"append only", []string{"r", "a"}, []string{"SELECT", "INSERT"}, nil},
		{"granted but no policy", []string{"r", "a"}, []string{"SELECT", "INSERT", "DELETE"}, []string{"DELETE"}},
		{"select always", nil, nil, []string{"SELECT"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := missingCommands(tc.cmds, tc.granted); !slices.Equal(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestDSNHelpers(t *testing.T) {
	const super = "postgres://postgres:pw@localhost:55432/lifeholder?sslmode=disable"
	if got := withDB(super, "x", "lifeholder_app", "app"); got != "postgres://lifeholder_app:app@localhost:55432/x?sslmode=disable" {
		t.Errorf("withDB = %s", got)
	}
	if got := withDB(super, "postgres", "", ""); got != "postgres://postgres:pw@localhost:55432/postgres?sslmode=disable" {
		t.Errorf("withDB keep user = %s", got)
	}
	if dbName(super) != "lifeholder" || dbName("postgres://h/") != "lifeholder" {
		t.Error("dbName")
	}
}

func TestHashSourcesChangesWithContent(t *testing.T) {
	core := func(m fstest.MapFS) []db.Source { return []db.Source{db.CoreSource(m)} }
	a := fstest.MapFS{"1_x.sql": {Data: []byte("a")}, "README.md": {Data: []byte("x")}}
	b := fstest.MapFS{"1_x.sql": {Data: []byte("b")}, "README.md": {Data: []byte("x")}}
	c := fstest.MapFS{"1_x.sql": {Data: []byte("a")}, "README.md": {Data: []byte("changed")}}
	plugin := fstest.MapFS{"2_y.sql": {Data: []byte("p")}}
	hash := func(s []db.Source) string {
		t.Helper()
		h, err := hashSources(s)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	ha, hb, hc := hash(core(a)), hash(core(b)), hash(core(c))
	if ha == hb {
		t.Error("hash ignores sql content")
	}
	if ha != hc {
		t.Error("hash depends on non-sql files")
	}
	withPlugin := hash(append(core(a), db.Source{Name: "plugin.x", FS: plugin}))
	if withPlugin == ha {
		t.Error("hash ignores a second source")
	}
	if hash(append(core(a), db.Source{Name: "plugin.y", FS: plugin})) == withPlugin {
		t.Error("hash ignores the source name (its ledger table)")
	}
	if hash(append(core(a), db.Source{Name: "plugin.x", FS: plugin, RequiresCore: 1})) == withPlugin {
		t.Error("hash ignores RequiresCore")
	}
	// The set is hashed in run order, so listing it differently keeps the template.
	two := []db.Source{{Name: "pack.b", FS: plugin}, {Name: "pack.a", FS: fstest.MapFS{"3_z.sql": {Data: []byte("z")}}}}
	if hash(append(core(a), two...)) != hash(append([]db.Source{two[1], two[0]}, core(a)...)) {
		t.Error("hash depends on the order the sources are listed in")
	}
	if _, err := hashSources([]db.Source{{Name: "plugin.x", FS: plugin}}); err == nil {
		t.Error("a set without the core hashed")
	}
}

func TestWithMigrationsReplacesOnlyTheCore(t *testing.T) {
	older := fstest.MapFS{"1_x.sql": {Data: []byte("a")}}
	plugin := db.Source{Name: "plugin.x", FS: fstest.MapFS{"2_y.sql": {Data: []byte("p")}}}
	o := options{sources: DefaultSources()}
	Sources(CoreSource(t), plugin)(&o)
	WithMigrations(older)(&o)
	if len(o.sources) != 2 || o.sources[0].Name != db.CoreSourceName || o.sources[1].Name != "plugin.x" {
		t.Fatalf("sources = %v", o.sources)
	}
	if _, err := fs.Stat(o.sources[0].FS, "1_x.sql"); err != nil {
		t.Errorf("core FS not replaced: %v", err)
	}
	o = options{}
	WithMigrations(older)(&o)
	if len(o.sources) != 1 || o.sources[0].Name != db.CoreSourceName {
		t.Fatalf("WithMigrations on an empty set: %v", o.sources)
	}
}
