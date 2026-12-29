package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/plugin"
)

// TestSDKFacadeIsCurrent: every facade file is what lhgen sdk writes from today's packages, so the
// SDK never lags behind the internal packages it re-exports (CI runs lhgen sdk -check too).
func TestSDKFacadeIsCurrent(t *testing.T) {
	files, err := FacadeFiles("../..", facades)
	if err != nil {
		t.Fatal(err)
	}
	for dir, want := range files {
		have, err := os.ReadFile(filepath.Join("../..", dir, facadeFile))
		if err != nil || !bytes.Equal(have, want) {
			t.Errorf("%s/%s is out of date (%v): run go run ./cmd/lhgen sdk", dir, facadeFile, err)
		}
	}
	// Every facade folder of sdk/ is in the table: a removed entry leaves no stale file behind.
	err = filepath.WalkDir("../../sdk", func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() != facadeFile {
			return err
		}
		rel, _ := filepath.Rel("../..", filepath.Dir(p))
		if _, ok := files[filepath.ToSlash(rel)]; !ok {
			t.Errorf("%s is no facade of the table (facades.go)", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestPackManifestFromTheUnitFile: the German pack's lifeholder.unit.yaml reads through the unit
// schema into a valid pack manifest, and generates (the pack's own test keeps the file equal to its
// Go manifest; no core package imports a pack, so this one does not compare them).
func TestPackManifestFromTheUnitFile(t *testing.T) {
	b, err := os.ReadFile("../../packs/de/" + plugin.FileName)
	if err != nil {
		t.Fatal(err)
	}
	m, err := plugin.Parse(b)
	if err != nil {
		t.Fatal(err)
	}
	pm, err := m.PackManifest()
	if err != nil {
		t.Fatal(err)
	}
	if pm.ID != "de" || pm.Country != "DE" || pm.Defaults.Region != "DE-BE" || len(pm.Regions) != 16 {
		t.Errorf("the unit file's pack manifest: %+v", pm)
	}
	out, err := UnitFile("../../packs/de", defaultSDK)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"package de", `"github.com/siriusfreak/lifeholder/sdk/plugin"`, `"github.com/siriusfreak/lifeholder/sdk/pack"`, `Country:    "DE"`,
		`Code: "DE-BE",`, "&plugin.PackDefaults{"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("the generated file lacks %s:\n%s", want, out)
		}
	}
}

func TestUnitCheck(t *testing.T) {
	dir := t.TempDir()
	src := "id: tiny\nkind: plugin\nversion: 0.1.0\ntitle: {en: Tiny}\nlicence: MIT\ncapabilities: [rpc]\n"
	if err := os.WriteFile(filepath.Join(dir, plugin.FileName), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if err := run([]string{"unit", "-check", dir}, &out, &errb); err == nil {
		t.Fatal("-check passed without a unit_gen.go")
	}
	if err := run([]string{"unit", dir}, &out, &errb); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"unit", "-check", dir}, &out, &errb); err != nil {
		t.Fatal(err)
	}
	gen, _ := os.ReadFile(filepath.Join(dir, genFile))
	for _, want := range []string{"package tiny", `ID:           "tiny"`, `Capabilities: []plugin.Capability{"rpc"}`} {
		if !strings.Contains(string(gen), want) {
			t.Errorf("unit_gen.go lacks %s:\n%s", want, gen)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, plugin.FileName), []byte(src+"version: 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"unit", dir}, &out, &errb); err == nil {
		t.Fatal("a broken manifest generated")
	}
}
