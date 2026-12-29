package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"go/format"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
)

var update = flag.Bool("update", false, "rewrite the goldens of this package")

// modulePlaceholder stands in the goldens for the Go module path (lifeholder, or its public path
// after the publication rename), so that they hold for either.
const modulePlaceholder = "{{module}}"

// module is the Go module path, read off a package of the SDK (whose path is the module's + /sdk).
var module = strings.TrimSuffix(reflect.TypeFor[i18n.Messages]().PkgPath(), "/sdk/i18n")

// golden compares got with the golden file at path, whose modulePlaceholder/ reads as module/;
// -update writes got with module/ put back as modulePlaceholder/ (review the result).
func golden(t *testing.T, path string, got []byte) {
	t.Helper()
	if *update {
		if err := os.WriteFile(path, bytes.ReplaceAll(got, []byte(module+"/"), []byte(modulePlaceholder+"/")), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (go test ./cmd/lhcodemod -update writes it)", err)
	}
	want = bytes.ReplaceAll(want, []byte(modulePlaceholder+"/"), []byte(module+"/"))
	if !bytes.Equal(got, want) {
		t.Errorf("%s differs (go test ./cmd/lhcodemod -update after a review):\n%s", path, firstDiff(string(want), string(got)))
	}
}

// firstDiff shows the first differing line of two texts.
func firstDiff(want, got string) string {
	w, g := strings.Split(want, "\n"), strings.Split(got, "\n")
	for i := 0; i < len(w) || i < len(g); i++ {
		var a, b string
		if i < len(w) {
			a = w[i]
		}
		if i < len(g) {
			b = g[i]
		}
		if a != b {
			return fmt.Sprintf("line %d:\n- %s\n+ %s", i+1, a, b)
		}
	}
	return ""
}

const fixture = "./testdata/i18nfix"

func fixtureFile(t *testing.T) string {
	t.Helper()
	abs, err := filepath.Abs(filepath.Join(fixture, "fix.go"))
	if err != nil {
		t.Fatal(err)
	}
	// The loader names files by their real path (a checkout under /tmp on macOS is under /private/tmp).
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	return abs
}

// TestRewriteFixture: the rewrite of the fixture (fix.go.golden), its report (report.golden), a
// gofmt-clean result that a second run leaves as it is, and the fixture's own test passing on the
// rewritten code (go test -overlay): no text changes in any locale.
func TestRewriteFixture(t *testing.T) {
	res, err := Rewrite(Options{Dir: ".", Patterns: []string{fixture}})
	if err != nil {
		t.Fatal(err)
	}
	file := fixtureFile(t)
	out, ok := res.Files[file]
	if !ok || len(res.Files) != 1 {
		t.Fatalf("files = %v", len(res.Files))
	}
	golden(t, filepath.Join(fixture, "fix.go.golden"), out)
	var report bytes.Buffer
	res.Report(&report)
	golden(t, filepath.Join(fixture, "report.golden"), report.Bytes())

	if formatted, err := format.Source(out); err != nil || !bytes.Equal(formatted, out) {
		t.Errorf("not gofmt-clean: %v", err)
	}
	again, err := Rewrite(Options{Dir: ".", Patterns: []string{fixture}, Overlay: map[string][]byte{file: out}})
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Files) != 0 {
		t.Errorf("a second run changes %d file(s):\n%s", len(again.Files), firstDiff(string(out), string(again.Files[file])))
	}

	// The fixture's test on the rewritten code.
	dir := t.TempDir()
	rewritten := filepath.Join(dir, "fix.go")
	if err := os.WriteFile(rewritten, out, 0o644); err != nil {
		t.Fatal(err)
	}
	overlay, _ := json.Marshal(map[string]any{"Replace": map[string]string{file: rewritten}})
	overlayFile := filepath.Join(dir, "overlay.json")
	if err := os.WriteFile(overlayFile, overlay, 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "test", "-count=1", "-overlay="+overlayFile, fixture)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the fixture's test on the rewritten code: %v\n%s", err, b)
	}
}

// TestInventoryKeepsTexts: the server texts inventory reads the fixture the same before and after
// the rewrite, so the sweep S1 keeps server_texts.golden.json as it is.
func TestInventoryKeepsTexts(t *testing.T) {
	res, err := Rewrite(Options{Dir: ".", Patterns: []string{fixture}})
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(fixtureFile(t))
	if err != nil {
		t.Fatal(err)
	}
	inv := func(content []byte) []byte {
		t.Helper()
		root := t.TempDir()
		if err := os.MkdirAll(filepath.Join(root, "i18nfix"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "i18nfix", "fix.go"), content, 0o644); err != nil {
			t.Fatal(err)
		}
		i, err := Inventory(root)
		if err != nil {
			t.Fatal(err)
		}
		return i.JSON()
	}
	before, after := inv(src), inv(res.Files[fixtureFile(t)])
	if !bytes.Equal(before, after) {
		t.Errorf("the inventory changed with the rewrite:\n%s", firstDiff(string(before), string(after)))
	}
	if !bytes.Contains(before, []byte(`"en": "\"Deadline\"", "ru": "\"Срок\""`)) ||
		!bytes.Contains(before, []byte(`«en: \"nested\" | ru: \"вложенный\"»@locale`)) {
		t.Errorf("inventory of the fixture:\n%s", before)
	}
}

// TestServerTextsGolden: the server's texts in en, ru and the other locales, as
// testdata/server_texts.golden.json lists them. A change of a text (or a rewrite that loses one)
// shows here; review the diff, then go test ./cmd/lhcodemod -run TestServerTextsGolden -update.
func TestServerTextsGolden(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	inv, err := Inventory(root)
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "testdata/server_texts.golden.json", inv.JSON())
}

func TestEdits(t *testing.T) {
	src := []byte("f(a, g(b))")
	es := []edit{
		{start: 0, end: 10, parts: []part{text("F["), span(2, 3), text("|"), span(5, 9), text("]")}},
		{start: 5, end: 9, parts: []part{text("G<"), span(7, 8), text(">")}},
		{start: 7, end: 7, parts: []part{text("^")}},
	}
	if err := sortEdits(es); err != nil {
		t.Fatal(err)
	}
	if got := render(src, es, 0, len(src)); got != "F[a|G<^b>]" {
		t.Errorf("render = %q", got)
	}
	bad := []edit{{start: 0, end: 5}, {start: 3, end: 8}}
	if err := sortEdits(bad); err == nil {
		t.Error("overlapping edits accepted")
	}
	// An edit inside a replaced range that no part moves is dropped with it.
	drop := []edit{{start: 0, end: 10, parts: []part{text("X")}}, {start: 2, end: 3, parts: []part{text("Y")}}}
	if err := sortEdits(drop); err != nil || render(src, drop, 0, len(src)) != "X" {
		t.Errorf("dropped inner edit: %v", err)
	}
}

func TestOneLine(t *testing.T) {
	for in, want := range map[string]string{
		"f(a,\n\tb,\n)":            "f(a, b)",
		"T{\n\tA: \"x  y\",\n}":    `T{A: "x  y"}`,
		"`raw\n  text` + s":        "`raw\n  text` + s",
		"g(\"a\" +\n\t\t\"b\", c)": `g("a" + "b", c)`,
	} {
		if got := oneLine(in); got != want {
			t.Errorf("oneLine(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRun(t *testing.T) {
	var out, errs bytes.Buffer
	if err := run(nil, &out, &errs); err == nil {
		t.Error("no command accepted")
	}
	if err := run([]string{"nope"}, &out, &errs); err == nil {
		t.Error("unknown command accepted")
	}
	if err := run([]string{"i18n", "-n", fixture}, &out, &errs); err != nil || !strings.Contains(out.String(), "file(s) changed") {
		t.Errorf("i18n -n: %v %s", err, out.String())
	}
	if b, err := os.ReadFile(fixtureFile(t)); err != nil || bytes.Contains(b, []byte("sdk/i18n")) {
		t.Error("-n wrote the fixture")
	}
}
