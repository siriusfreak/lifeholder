package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const keysFixture = `package unit

import (
	"fmt"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
)

var page = map[string]i18n.Text{
	"title": {i18n.EN: "Invitation", i18n.RU: "Приглашение"},
}

var keyed = i18n.Messages{"a": {i18n.EN: "a", i18n.RU: "а"}}

func f(loc string, n int, name string) []string {
	return []string{
		i18n.Text{i18n.RU: "Срок", i18n.EN: "Deadline"}.Pick(i18n.Locale(loc)),
		i18n.Text{i18n.RU: "Срок", i18n.EN: "Deadline"}.Pick(i18n.Locale(loc)),
		i18n.Text{i18n.RU: "Длинный " +
			"текст", i18n.EN: "A long " +
			"text"}.Pick(i18n.Locale(loc)),
		i18n.Text{i18n.RU: fmt.Sprintf("через %d дн.", n), i18n.EN: fmt.Sprintf("in %d days", n)}.Pick(i18n.Locale(loc)),
		i18n.Text{i18n.RU: "Счёт " + name, i18n.EN: "Bill of " + name}.Pick(i18n.Locale(loc)),
	}
}
`

func TestKeys(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "internal", "unit")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module lifeholder\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "unit.go")
	if err := os.WriteFile(file, []byte(keysFixture), 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(sprintf bool) *KeysResult {
		t.Helper()
		res, err := Keys(KeysOptions{Sprintf: sprintf}, []string{dir})
		if err != nil {
			t.Fatal(err)
		}
		if err := res.Write(); err != nil {
			t.Fatal(err)
		}
		return res
	}
	res := run(false)
	if len(res.Packages) != 1 || res.Packages[0].Moved != 4 || len(res.Packages[0].Left) != 2 || res.Packages[0].Unit != "unit" {
		t.Fatalf("first run = %+v", res.Packages)
	}
	src, _ := os.ReadFile(file)
	cat, _ := os.ReadFile(filepath.Join(dir, catalogueFile))
	for _, want := range []string{`"title": texts.Message("invitation")`, `texts.Message("deadline").Pick(i18n.Locale(loc)),
		texts.Message("deadline").Pick`, `texts.Message("a_long_text")`, `fmt.Sprintf("in %d days", n)`, `i18n.Messages{"a": {`} {
		if !strings.Contains(string(src), want) {
			t.Errorf("rewritten file lacks %s:\n%s", want, src)
		}
	}
	for _, want := range []string{`var texts = i18n.Register("unit", i18n.Messages{`,
		`"a_long_text": {i18n.RU: "Длинный " + "текст", i18n.EN: "A long " + "text"},`,
		`"deadline":    {i18n.RU: "Срок", i18n.EN: "Deadline"},`} {
		if !strings.Contains(string(cat), want) {
			t.Errorf("catalogue lacks %s:\n%s", want, cat)
		}
	}
	// The Sprintf texts with the same arguments in every locale move with -sprintf; a second
	// run keeps the keys of the first, and overlays appear once locales/ has files.
	if err := os.MkdirAll(filepath.Join(dir, "locales"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "locales", "de.yaml"), []byte("deadline: Frist\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if res = run(true); res.Packages[0].Moved != 1 {
		t.Fatalf("second run = %+v", res.Packages)
	}
	src, _ = os.ReadFile(file)
	cat, _ = os.ReadFile(filepath.Join(dir, catalogueFile))
	if !strings.Contains(string(src), `texts.Message("in_d_days").Sprintf(n)`) || strings.Contains(string(src), `"fmt"`) {
		t.Errorf("sprintf run:\n%s", src)
	}
	for _, want := range []string{`"in_d_days":`, `"deadline":`, `//go:embed locales`, `.WithOverlays(overlayFiles, "locales")`} {
		if !strings.Contains(string(cat), want) {
			t.Errorf("catalogue after the second run lacks %s:\n%s", want, cat)
		}
	}
	if res = run(true); res.Packages[0].Moved != 0 {
		t.Errorf("third run moved %d", res.Packages[0].Moved)
	}
}
