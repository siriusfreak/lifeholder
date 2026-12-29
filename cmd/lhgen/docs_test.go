package main

import (
	"bytes"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
)

// The reference is loaded once per test binary: type-checking the module takes a while.
var (
	modelOnce sync.Once
	theModel  *model
	modelErr  error
	theRoot   string
)

func testModel(t *testing.T) *model {
	t.Helper()
	modelOnce.Do(func() {
		theRoot, modelErr = moduleRoot()
		if modelErr != nil {
			return
		}
		var l *loader
		if l, modelErr = load(theRoot); modelErr != nil {
			return
		}
		theModel, modelErr = l.extract()
	})
	if modelErr != nil {
		t.Fatal(modelErr)
	}
	return theModel
}

// TestDocsReferenceIsCurrent is the check that docs/units/reference is what `lhgen docs` writes
// for this tree (ADR 0001 §12: the reference cannot drift from the code). It runs with go test
// ./..., so CI fails on a stale reference.
func TestDocsReferenceIsCurrent(t *testing.T) {
	files := render(testModel(t))
	stale, err := staleDocs(filepath.Join(theRoot, docsDir), files)
	if err != nil {
		t.Fatal(err)
	}
	if len(stale) > 0 {
		t.Fatalf("%s is stale (%s): run go run ./cmd/lhgen docs and commit the result", docsDir, strings.Join(stale, ", "))
	}
}

// TestDocsStable: two loads of the same tree render the same bytes (no map order, no positions
// that move, no dates).
func TestDocsStable(t *testing.T) {
	if testing.Short() {
		t.Skip("loads the module a second time")
	}
	first := render(testModel(t))
	again, err := generateDocs(theRoot)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(slices.Sorted(maps.Keys(first)), slices.Sorted(maps.Keys(again))) {
		t.Fatalf("files differ: %v vs %v", slices.Sorted(maps.Keys(first)), slices.Sorted(maps.Keys(again)))
	}
	for name, s := range first {
		if !bytes.Equal([]byte(s), []byte(again[name])) {
			t.Errorf("%s differs between two runs", name)
		}
	}
}

// TestDocsModel pins what the extraction must find, so a generator change that loses a part of
// the reference fails here and not only in review.
func TestDocsModel(t *testing.T) {
	m := testModel(t)

	caps := map[string]capDoc{}
	for _, c := range m.Capabilities {
		caps[c.Ref] = c
	}
	for _, want := range []string{"module.TriggerProvider", "module.EventHandlerProvider", "vocab.SetsProvider",
		"vocab.Provider", "vocab.Consumer", "refs.RecordKindsProvider"} {
		if _, ok := caps[want]; !ok {
			t.Errorf("capability %s not found (have %v)", want, slices.Sorted(maps.Keys(caps)))
		}
	}
	// Base's empty Triggers is no implementation; finance's vocabulary is.
	if tp := caps["module.TriggerProvider"]; len(tp.ImplementedBy) == 0 || len(tp.ImplementedBy) > 40 {
		t.Errorf("TriggerProvider implemented by %d packages: Base's default counted?", len(tp.ImplementedBy))
	}
	if !slices.Contains(caps["vocab.SetsProvider"].ImplementedBy, "internal/finance") {
		t.Errorf("vocab.SetsProvider: finance missing from %v", caps["vocab.SetsProvider"].ImplementedBy)
	}

	kinds := map[string]kindDoc{}
	for _, k := range m.Kinds {
		kinds[k.ID] = k
	}
	h, ok := kinds["holidays"]
	if !ok {
		t.Fatalf("catalogue kind holidays not found")
	}
	if h.DeclaredIn != "sdk/region" || !h.RequireSource || h.Files["packs/de/data"] != 16 {
		t.Errorf("holidays: %+v", h)
	}
	if len(h.Types) == 0 || len(h.Types[0].Fields) == 0 {
		t.Errorf("holidays: no document fields")
	}
	for _, k := range m.Kinds {
		for _, s := range k.Types {
			if s.Ref == "catalog.Header" || s.Ref == "catalog.Entry" {
				t.Errorf("kind %s repeats the envelope type %s", k.ID, s.Ref)
			}
		}
	}

	sets := map[string]setDoc{}
	for _, s := range m.Sets {
		sets[s.Name] = s
	}
	tt := sets["transactions.tax_tag"]
	if !tt.Namespaced || tt.ShapeConst != "ShapeTaxTag" || tt.DeclaredIn != "internal/finance" || len(tt.Columns) != 3 {
		t.Errorf("transactions.tax_tag: %+v", tt)
	}
	// A set built by a helper (invest's set(name, table, column, doc)).
	if b := sets["broker_accounts.broker"]; b.DeclaredIn != "internal/invest" || b.Doc == "" ||
		!reflect.DeepEqual(b.Columns, []string{"broker_accounts.broker"}) {
		t.Errorf("broker_accounts.broker: %+v", b)
	}
	if src := sets["accounts.source"]; !slices.Contains(src.Keys, keyDoc{"enablebanking", "internal/finance"}) {
		t.Errorf("accounts.source keys: %+v", src.Keys)
	}

	var packPoints []string
	for _, p := range m.PackPoints {
		packPoints = append(packPoints, p.Ref)
	}
	if !slices.Contains(packPoints, "rentlaw.Law") {
		t.Errorf("pack points %v: rentlaw.Law missing", packPoints)
	}
	if len(m.Manifests) == 0 || m.Manifests[0].Ref != "pack.Manifest" {
		t.Errorf("manifests: %+v", m.Manifests)
	}
	// The SDK's alias of a manifest is the same type: listed once, with the import a unit uses.
	seenManifest := map[string]int{}
	for _, s := range m.Manifests {
		seenManifest[s.Pkg+"."+s.Ref]++
		if s.Ref == "plugin.Manifest" && s.SDK != "github.com/siriusfreak/lifeholder/sdk/plugin" {
			t.Errorf("plugin.Manifest: SDK import %q", s.SDK)
		}
	}
	for name, n := range seenManifest {
		if n > 1 {
			t.Errorf("manifest %s listed %d times", name, n)
		}
	}

	// A plugin is built from plugin.Host, which the contract lists.
	var contract []string
	for _, c := range m.Contract {
		contract = append(contract, c.Ref)
	}
	if !slices.Contains(contract, "plugin.Host") || !slices.Contains(contract, "plugin.ConfigReader") {
		t.Errorf("contract %v: plugin.Host or plugin.ConfigReader missing", contract)
	}

	// The example plugin contributes its export part through the SDK's generic wrapper
	// (sdk/host.Contribute), which counts as a call of host.Contribute.
	for _, p := range m.Extensions {
		if p.Ref == "export.Part" && !slices.Contains(p.Providers, "plugins/example") {
			t.Errorf("export.Part contributors %v: plugins/example (through sdk/host.Contribute) missing", p.Providers)
		}
	}
}

func TestSDKImport(t *testing.T) {
	for _, c := range []struct{ pkg, name, want string }{
		{modulePath + "/sdk/plugin", "Manifest", "github.com/siriusfreak/lifeholder/sdk/plugin"}, // moved into the SDK (F10)
		{modulePath + "/internal/export", "Part", "github.com/siriusfreak/lifeholder/sdk/ports/export"},
		{modulePath + "/internal/export", "Archive", ""}, // not in the facade's Only list
		{modulePath + "/sdk/plugin", "funcPackage", ""},  // unexported
		{modulePath + "/internal/finance", "Module", ""}, // no facade
	} {
		if got := sdkImport(c.pkg, c.name); got != c.want {
			t.Errorf("sdkImport(%s, %s) = %q, want %q", c.pkg, c.name, got, c.want)
		}
	}
}

func TestYAMLName(t *testing.T) {
	for _, c := range []struct {
		field, tag, want string
		inline, skip     bool
	}{
		{"Key", `yaml:"key"`, "key", false, false},
		{"ValidFrom", `yaml:"valid_from,omitempty"`, "valid_from", false, false},
		{"Header", `yaml:",inline"`, "", true, false},
		{"Secret", `yaml:"-"`, "", false, true},
		{"TimeZone", ``, "timezone", false, false},
		{"Plain", `json:"plain"`, "plain", false, false},
	} {
		name, inline, skip := yamlName(c.field, reflect.StructTag(c.tag))
		if name != c.want || inline != c.inline || skip != c.skip {
			t.Errorf("%s %s: %q %v %v", c.field, c.tag, name, inline, skip)
		}
	}
}

func TestCatalogField(t *testing.T) {
	for in, want := range map[string]string{
		"# comment\ncatalog: holidays\nschema: 1\n": "holidays",
		"catalog: \"mail.senders\"  # quoted\n":     "mail.senders",
		"catalog: 'x.y'\n":                          "x.y",
		"  catalog: nested\n":                       "",
		"schema: 1\n":                               "",
	} {
		if got := catalogField(in); got != want {
			t.Errorf("catalogField(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAnchorAndCell(t *testing.T) {
	if got := anchor("kind mail.senders"); got != "kind-mailsenders" {
		t.Errorf("anchor = %q", got)
	}
	if got := anchor("*pack.Registrar"); got != "packregistrar" {
		t.Errorf("anchor = %q", got)
	}
	if got := cell("a |b\n  <c> *d"); got != `a \|b \<c> \*d` {
		t.Errorf("cell = %q", got)
	}
}

// TestStaleDocs: a missing, a changed and a left-over file are all stale.
func TestStaleDocs(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{"a.md": "A\n", "b.md": "B\n"}
	if err := writeDocs(dir, files); err != nil {
		t.Fatal(err)
	}
	if stale, err := staleDocs(dir, files); err != nil || len(stale) != 0 {
		t.Fatalf("fresh: %v %v", stale, err)
	}
	changed := map[string]string{"a.md": "A2\n", "c.md": "C\n"}
	stale, err := staleDocs(dir, changed)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(stale, []string{"a.md", "c.md", "b.md"}) {
		t.Errorf("stale = %v", stale)
	}
	if err := writeDocs(dir, changed); err != nil {
		t.Fatal(err)
	}
	if stale, _ := staleDocs(dir, changed); len(stale) != 0 {
		t.Errorf("after write: %v (b.md left over?)", stale)
	}
}
