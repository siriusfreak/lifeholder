package db

import (
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

func files(versions ...string) fstest.MapFS {
	m := fstest.MapFS{"README.md": {Data: []byte("not a migration")}}
	for _, v := range versions {
		m[v+"_x_y.sql"] = &fstest.MapFile{Data: []byte("-- +goose Up\nSELECT 1;\n")}
	}
	return m
}

func TestLedgerTable(t *testing.T) {
	for name, want := range map[string]string{
		"core":               "goose_db_version",
		"pack.de":            "goose_pack_de_version",
		"plugin.dhl":         "goose_plugin_dhl_version",
		"plugin.equate-plus": "goose_plugin_equate_plus_version",
		"plugin.a_b2":        "goose_plugin_a_b2_version",
	} {
		got, err := LedgerTable(name)
		if err != nil || got != want {
			t.Errorf("LedgerTable(%q) = %q, %v; want %q", name, got, err, want)
		}
		if !IsLedgerTable(got) {
			t.Errorf("IsLedgerTable(%q) = false", got)
		}
	}
	for _, bad := range []string{"", "Core", "pack", "pack.", "pack.DE", "addon.ru", "plugin.dhl.x", "plugin.-x", "plugin.x-", "plugin.1x",
		"plugin." + strings.Repeat("x", 60)} {
		if got, err := LedgerTable(bad); err == nil {
			t.Errorf("LedgerTable(%q) = %q, want an error", bad, got)
		}
	}
	for _, name := range []string{"goose", "goose_version", "goose__x", "river_migration", "goosey_db_version", "dhl_goose_version"} {
		if IsLedgerTable(name) {
			t.Errorf("IsLedgerTable(%q) = true", name)
		}
	}
}

func TestOrderSources(t *testing.T) {
	core := CoreSource(files("20261120000000", "20270203230000"))
	src := func(name string, after ...string) Source { return Source{Name: name, FS: files(), After: after} }
	names := func(ss []Source) []string {
		var out []string
		for _, s := range ss {
			out = append(out, s.Name)
		}
		return out
	}
	got, err := OrderSources([]Source{
		src("plugin.zeta"), src("plugin.alpha", "plugin.zeta", "pack.nl"), src("pack.nl", "pack.de"), src("pack.de"), src("pack.at"), core,
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"core", "pack.at", "pack.de", "pack.nl", "plugin.zeta", "plugin.alpha"}
	if !slices.Equal(names(got), want) {
		t.Errorf("order = %v, want %v", names(got), want)
	}
	for _, s := range got {
		if want, _ := LedgerTable(s.Name); s.Table != want {
			t.Errorf("%s: table %q, want the derived %q", s.Name, s.Table, want)
		}
	}

	tests := []struct {
		name    string
		sources []Source
		want    string
	}{
		{"no core", []Source{src("pack.de")}, "no core source"},
		{"two cores", []Source{core, core}, "listed twice"},
		{"bad name", []Source{core, src("addon.ru")}, `source name "addon.ru"`},
		{"wrong table", []Source{core, {Name: "pack.de", Table: "goose_db_version", FS: files()}}, `ledger table "goose_db_version", want "goose_pack_de_version"`},
		{"core table elsewhere", []Source{{Name: "core", Table: "goose_core_version", FS: files()}}, `want "goose_db_version"`},
		{"nil FS", []Source{core, {Name: "pack.de"}}, "FS is nil"},
		{"unknown After", []Source{core, src("plugin.dhl", "pack.de")}, "plugin.dhl needs pack.de, which is not in this run"},
		{"After itself", []Source{core, src("pack.de", "pack.de")}, "names itself"},
		{"pack after plugin", []Source{core, src("plugin.dhl"), src("pack.de", "plugin.dhl")}, "packs run before plugins"},
		{"cycle", []Source{core, src("pack.a", "pack.b"), src("pack.b", "pack.a"), src("pack.c")}, "sources pack.a, pack.b: their After lists form a cycle"},
		{"core with After", []Source{{Name: "core", FS: files(), After: []string{"pack.de"}}, src("pack.de")}, "for packs and plugins"},
		{"floor above this binary", []Source{core, {Name: "plugin.dhl", FS: files(), RequiresCore: 20270301000000}},
			"plugin.dhl needs core migration 20270301000000; this binary has 20270203230000"},
		{"floor not in this core", []Source{core, {Name: "plugin.dhl", FS: files(), RequiresCore: 20261201000000}},
			"which this binary's core ledger does not have (newest 20270203230000)"},
		{"adopt without the file", []Source{core, {Name: "pack.de", FS: files(), Adopt: []int64{20261120060000}}}, "has no file with that version"},
		{"adopt a file the core still has", []Source{core, {Name: "pack.de", FS: files("20261120000000"), Adopt: []int64{20261120000000}}}, "the core still has"},
		{"adopt twice", []Source{core, {Name: "pack.de", FS: files("20261120060000"), Adopt: []int64{20261120060000, 20261120060000}}}, "adopts 20261120060000 twice"},
		{"duplicate versions", []Source{core, {Name: "pack.de", FS: fstest.MapFS{"1_a.sql": {}, "01_b.sql": {}}}}, "share version 1"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := OrderSources(tc.sources)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want one containing %q", err, tc.want)
			}
		})
	}
	// A floor this binary has, and an adopted version that moved, are fine.
	if _, err := OrderSources([]Source{core, {Name: "pack.de", FS: files("20261120060000"), RequiresCore: 20270203230000,
		Adopt: []int64{20261120060000}}}); err != nil {
		t.Errorf("valid floor and adopt: %v", err)
	}
}

func TestVersions(t *testing.T) {
	got, err := Versions(fstest.MapFS{"20261120000000_a.sql": {}, "notes.sql": {}, "0_zero.sql": {}, "sub/1_x.sql": {}, "2_b.txt": {}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[20261120000000] != "20261120000000_a.sql" {
		t.Errorf("versions = %v", got)
	}
}
