package main

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The committed files are what the official profile generates (make gen-check runs the same).
func TestOfficialProfileUpToDate(t *testing.T) {
	files, err := Generate("../..", ProfileFile, "cmd/lifeholder", "server", "build/units.json")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 3 {
		t.Fatalf("files %d", len(files))
	}
	for _, f := range files {
		have, err := os.ReadFile(filepath.Join("../..", f.Path))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(have, f.Data) {
			t.Errorf("%s is out of date: go run ./cmd/lhbuild", f.Path)
		}
	}
}

// The official image contains every first-party pack and plugin (ADR 0001 §8) but the author kit's
// example.
func TestOfficialProfileHasEveryUnit(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("../..", ProfileFile))
	if err != nil {
		t.Fatal(err)
	}
	p, err := ParseProfile(b)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		dir    string
		listed []string
		skip   []string
	}{{"packs", p.Packs, nil}, {"plugins", p.Plugins, []string{"example"}}} {
		ms, _ := filepath.Glob(filepath.Join("../..", c.dir, "*", "lifeholder.unit.yaml"))
		if len(ms) == 0 {
			t.Fatalf("no unit under %s", c.dir)
		}
		for _, m := range ms {
			id := filepath.Base(filepath.Dir(m))
			if !slices.Contains(c.listed, id) && !slices.Contains(c.skip, id) {
				t.Errorf("%s/%s is not in %s", c.dir, id, ProfileFile)
			}
			if slices.Contains(c.listed, id) && slices.Contains(c.skip, id) {
				t.Errorf("%s/%s is listed in %s", c.dir, id, ProfileFile)
			}
		}
	}
}

// writeTree writes files (path -> content) under a new directory.
func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for p, s := range files {
		full := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

const (
	packYAML = "id: xx\nkind: pack\nversion: 1.0.0\ntitle: {en: X}\nlicence: MIT\ncountry: XX\n" +
		"regions: [{code: XX-A, name: A}]\n" +
		"defaults: {region: XX-A, timezone: UTC, currency: EUR, locale: en, address_format: de, fts_language: en}\n" +
		"languages: [en]\nlegal_terms: en\ndisclaimer: xx.disclaimer\n"
	pluginYAML = "id: foo\nkind: plugin\nversion: 0.2.0\nsdk: \">=0.1 <0.2\"\ntitle: {en: Foo}\nlicence: MIT\n"
)

func TestGenerate(t *testing.T) {
	root := writeTree(t, map[string]string{
		"go.mod":                           "module example.com/distro\n\ngo 1.27\n",
		"units.yaml":                       "name: mine\npacks: [xx]\nplugins: [foo, example.com/distro/extra/bar]\n",
		"packs/xx/lifeholder.unit.yaml":    packYAML,
		"packs/xx/pack.go":                 "package xx\n",
		"packs/xx/locales/nl.yaml":         "{}\n",
		"plugins/foo/lifeholder.unit.yaml": pluginYAML,
		"plugins/foo/register/register.go": "package register\n",
		"plugins/foo/web/index.ts":         "export {}\n",
		"extra/bar/lifeholder.unit.yaml":   strings.Replace(pluginYAML, "id: foo", "id: bar", 1) + "locales: [ru, en]\n",
		"extra/bar/register/register.go":   "package register\n",
	})
	files, err := Generate(root, "units.yaml", "cmd/x", "", "out/units.json")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || files[0].Path != "cmd/x/units.gen.go" || files[1].Path != "out/units.json" {
		t.Fatalf("files %+v", files)
	}
	src := string(files[0].Data)
	for _, want := range []string{"package main", `_ "example.com/distro/packs/xx"`,
		`_ "example.com/distro/plugins/foo/register"`, `_ "example.com/distro/extra/bar/register"`, `profile "mine"`} {
		if !strings.Contains(src, want) {
			t.Errorf("units.gen.go lacks %s:\n%s", want, src)
		}
	}
	js := string(files[1].Data)
	for _, want := range []string{`"profile": "mine"`, `"server": "example.com/distro/server"`, `"web": "web/index.ts"`,
		`"locales": [
        "nl"
      ]`, `"locales": [
        "en",
        "ru"
      ]`} {
		if !strings.Contains(js, want) {
			t.Errorf("units.json lacks %s:\n%s", want, js)
		}
	}
}

func TestGenerateRefuses(t *testing.T) {
	base := map[string]string{
		"go.mod":                               "module example.com/distro\n",
		"packs/xx/lifeholder.unit.yaml":        packYAML,
		"packs/xx/pack.go":                     "package xx\n",
		"plugins/foo/lifeholder.unit.yaml":     pluginYAML,
		"plugins/foo/register/register.go":     "package register\n",
		"plugins/noreg/lifeholder.unit.yaml":   strings.Replace(pluginYAML, "id: foo", "id: noreg", 1),
		"plugins/noreg/noreg.go":               "package noreg\n",
		"plugins/other/lifeholder.unit.yaml":   pluginYAML,
		"plugins/other/register/r.go":          "package register\n",
		"plugins/webout/lifeholder.unit.yaml":  strings.Replace(pluginYAML, "id: foo", "id: webout", 1) + "web: ../foo/register/register.go\n",
		"plugins/webout/register/r.go":         "package register\n",
		"plugins/webnone/lifeholder.unit.yaml": strings.Replace(pluginYAML, "id: foo", "id: webnone", 1) + "web: web/index.ts\n",
		"plugins/webnone/register/r.go":        "package register\n",
	}
	for name, profile := range map[string]string{
		"unknown field":    "name: x\nextra: 1\n",
		"bad name":         "name: X\n",
		"twice":            "name: x\nplugins: [foo, foo]\n",
		"missing unit":     "name: x\nplugins: [nope]\n",
		"kind":             "name: x\npacks: [example.com/distro/plugins/foo]\n",
		"no register":      "name: x\nplugins: [noreg]\n",
		"id differs":       "name: x\nplugins: [other]\n",
		"same id by paths": "name: x\nplugins: [foo, example.com/distro/plugins/other]\n",
		"path escapes":     "name: x\nplugins: [example.com/distro/plugins/../plugins/foo]\n",
		"web outside":      "name: x\nplugins: [webout]\n",
		"web missing":      "name: x\nplugins: [webnone]\n",
		"a flag":           "name: x\nplugins: [-modfile=x/y]\n",
		"include a flag":   "name: x\ninclude: -modfile=x/y.yaml\n",
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{"units.yaml": profile}
			for k, v := range base {
				files[k] = v
			}
			_, err := Generate(writeTree(t, files), "units.yaml", "cmd/x", "", "")
			if err == nil {
				t.Fatal("no error")
			}
			t.Log(err)
		})
	}
}

func TestCheck(t *testing.T) {
	root := writeTree(t, map[string]string{
		"go.mod":                           "module example.com/distro\n",
		"lifeholder.units.yaml":            "name: x\nplugins: [foo]\n",
		"plugins/foo/lifeholder.unit.yaml": pluginYAML,
		"plugins/foo/register/register.go": "package register\n",
	})
	var out, errOut bytes.Buffer
	args := []string{"-root", root, "-test", "", "-json", ""}
	if err := run(append([]string{"-check"}, args...), &out, &errOut); err == nil {
		t.Fatal("-check passed with nothing written")
	}
	if err := run(args, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if err := run(append([]string{"-check"}, args...), &out, &errOut); err != nil {
		t.Fatalf("-check after writing: %v", err)
	}
}

// A distribution's profile includes the core's (ADR 0010 §1): the included units come first,
// resolved inside the core's module (its folder from go list -m: a replace), then the
// distribution's own; a unit the core already lists is not repeated.
func TestGenerateInclude(t *testing.T) {
	root := writeTree(t, map[string]string{
		"go.mod": "module example.com/distro\n\ngo 1.27\n\nrequire example.com/core v0.0.0\n\nreplace example.com/core => ./core\n",
		"lifeholder.units.yaml": "name: home\ninclude: example.com/core/lifeholder.units.yaml\n" +
			"plugins: [example.com/distro/plugins/bar, example.com/core/plugins/foo]\n",
		"plugins/bar/lifeholder.unit.yaml":      strings.Replace(pluginYAML, "id: foo", "id: bar", 1),
		"plugins/bar/register/register.go":      "package register\n",
		"core/go.mod":                           "module example.com/core\n\ngo 1.27\n",
		"core/lifeholder.units.yaml":            "name: official\npacks: [xx]\nplugins: [foo]\n",
		"core/packs/xx/lifeholder.unit.yaml":    packYAML,
		"core/packs/xx/pack.go":                 "package xx\n",
		"core/plugins/foo/lifeholder.unit.yaml": pluginYAML,
		"core/plugins/foo/register/register.go": "package register\n",
		"core/plugins/foo/foo.go":               "package foo\n",
	})
	files, err := Generate(root, ProfileFile, "cmd/lifeholder", "testdata/server", "build/units.json")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 3 || files[1].Path != "testdata/server/units_gen_test.go" {
		t.Fatalf("files %+v", files)
	}
	src := string(files[0].Data)
	want := []string{`_ "example.com/core/packs/xx"`, `_ "example.com/core/plugins/foo/register"`, `_ "example.com/distro/plugins/bar/register"`}
	last := -1
	for _, w := range want {
		i := strings.Index(src, w)
		if i < 0 || i < last {
			t.Errorf("units.gen.go: %s missing or out of order:\n%s", w, src)
		}
		last = i
	}
	if strings.Count(src, "plugins/foo/register") != 1 || !strings.Contains(src, `profile "home"`) {
		t.Errorf("units.gen.go:\n%s", src)
	}
	js := string(files[2].Data)
	for _, w := range []string{`"profile": "home"`, `"include": "example.com/core/lifeholder.units.yaml"`, `"server": "example.com/core/server"`} {
		if !strings.Contains(js, w) {
			t.Errorf("units.json lacks %s:\n%s", w, js)
		}
	}

	for name, profile := range map[string]string{
		"same id, other unit": "name: home\ninclude: example.com/core/lifeholder.units.yaml\nplugins: [example.com/distro/plugins/foo2]\n",
		"unknown module":      "name: home\ninclude: example.com/nowhere/lifeholder.units.yaml\n",
		"no file":             "name: home\ninclude: example.com/core/other.units.yaml\n",
		"not a path":          "name: home\ninclude: lifeholder.units.yaml\n",
		"includes itself":     "name: home\ninclude: example.com/distro/lifeholder.units.yaml\n",
	} {
		t.Run(name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(root, ProfileFile), []byte(profile), 0o644); err != nil {
				t.Fatal(err)
			}
			if name == "same id, other unit" {
				dir := filepath.Join(root, "plugins", "foo2", "register")
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "r.go"), []byte("package register\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(root, "plugins", "foo2", "lifeholder.unit.yaml"), []byte(pluginYAML), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			_, err := Generate(root, ProfileFile, "cmd/lifeholder", "", "")
			if err == nil {
				t.Fatal("no error")
			}
			t.Log(err)
		})
	}
}

// A distribution's plugin imports, of the core, only sdk/** (ADR 0001 §8, ADR 0010 §1): Go stops an
// internal/** import across modules, lhbuild stops package server, a pack or another plugin.
func TestGenerateIncludeImports(t *testing.T) {
	files := map[string]string{
		"go.mod":                                "module example.com/distro\n\ngo 1.27\n\nrequire example.com/core v0.0.0\n\nreplace example.com/core => ./core\n",
		"lifeholder.units.yaml":                 "name: home\ninclude: example.com/core/lifeholder.units.yaml\nplugins: [example.com/distro/plugins/bar]\n",
		"plugins/bar/lifeholder.unit.yaml":      strings.Replace(pluginYAML, "id: foo", "id: bar", 1),
		"plugins/bar/register/register.go":      "package register\n\nimport _ \"example.com/distro/plugins/bar\"\n",
		"plugins/bar/bar.go":                    "package bar\n\nimport _ \"example.com/core/sdk/kit\"\n",
		"core/go.mod":                           "module example.com/core\n\ngo 1.27\n",
		"core/lifeholder.units.yaml":            "name: official\nplugins: [foo]\n",
		"core/plugins/foo/lifeholder.unit.yaml": pluginYAML,
		"core/plugins/foo/register/register.go": "package register\n",
		"core/plugins/foo/foo.go":               "package foo\n",
		"core/sdk/kit/kit.go":                   "package kit\n",
		"core/server/server.go":                 "package server\n",
	}
	if _, err := Generate(writeTree(t, files), ProfileFile, "cmd/lifeholder", "", ""); err != nil {
		t.Fatalf("sdk only: %v", err)
	}
	for name, file := range map[string][2]string{
		"server":         {"plugins/bar/bar.go", "package bar\n\nimport _ \"example.com/core/server\"\n"},
		"another plugin": {"plugins/bar/bar.go", "package bar\n\nimport _ \"example.com/core/plugins/foo\"\n"},
		"in a test":      {"plugins/bar/bar_test.go", "package bar_test\n\nimport _ \"example.com/core/server\"\n"},
	} {
		t.Run(name, func(t *testing.T) {
			tree := maps.Clone(files)
			tree[file[0]] = file[1]
			_, err := Generate(writeTree(t, tree), ProfileFile, "cmd/lifeholder", "", "")
			if err == nil || !strings.Contains(err.Error(), "only example.com/core/sdk/**") {
				t.Fatalf("err = %v", err)
			}
		})
	}
}
