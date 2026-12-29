package de

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"path"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/google/uuid"
	"go.yaml.in/yaml/v3"

	// The ports that declare the catalogue kinds of finance/ and merchants/ (ADR 0004 §9: every file
	// decodes into its consumer's type in the pack's own tests).
	_ "github.com/siriusfreak/lifeholder/internal/finance/port"
	_ "github.com/siriusfreak/lifeholder/internal/subscriptions/port"
	"github.com/siriusfreak/lifeholder/packs/de/data"
	deregion "github.com/siriusfreak/lifeholder/packs/de/region"
	"github.com/siriusfreak/lifeholder/sdk/catalog"
	"github.com/siriusfreak/lifeholder/sdk/pack"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// unitFile is lifeholder.unit.yaml as this pack fills it (the pack fields of ADR 0001 §2).
type unitFile struct {
	ID       string            `yaml:"id"`
	Kind     string            `yaml:"kind"`
	Version  string            `yaml:"version"`
	Title    map[string]string `yaml:"title"`
	Licence  string            `yaml:"licence"`
	Country  string            `yaml:"country"`
	Regions  []pack.Region     `yaml:"regions"`
	Defaults struct {
		Region        string `yaml:"region"`
		TimeZone      string `yaml:"timezone"`
		Currency      string `yaml:"currency"`
		Locale        string `yaml:"locale"`
		AddressFormat string `yaml:"address_format"`
		FTSLanguage   string `yaml:"fts_language"`
	} `yaml:"defaults"`
	Languages  []string `yaml:"languages"`
	LegalTerms string   `yaml:"legal_terms"`
	Disclaimer string   `yaml:"disclaimer"`
	Catalogs   string   `yaml:"catalogs"`
}

// TestManifestIsTheUnitFile: the Go manifest and lifeholder.unit.yaml say the same (ADR 0001 §2:
// the manifest cannot drift from the code), and the manifest's regions are the Länder whose
// catalogues the pack ships.
func TestManifestIsTheUnitFile(t *testing.T) {
	b, err := os.ReadFile("lifeholder.unit.yaml")
	if err != nil {
		t.Fatal(err)
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	var u unitFile
	if err := dec.Decode(&u); err != nil {
		t.Fatal(err)
	}
	m := Pack{}.Manifest()
	if err := m.Check(); err != nil {
		t.Fatal(err)
	}
	got := pack.Manifest{ID: u.ID, Country: u.Country, Version: u.Version, Regions: u.Regions,
		Defaults: pack.Defaults{Region: u.Defaults.Region, TimeZone: u.Defaults.TimeZone, Currency: u.Defaults.Currency,
			Locale: u.Defaults.Locale, AddressFormat: u.Defaults.AddressFormat, FTSLanguage: u.Defaults.FTSLanguage},
		Languages: u.Languages, LegalTerms: u.LegalTerms, Disclaimer: u.Disclaimer}
	if !reflect.DeepEqual(got, m) {
		t.Errorf("lifeholder.unit.yaml says\n%+v\npack.go says\n%+v", got, m)
	}
	if u.Kind != "pack" || u.Catalogs != "data/" || u.Licence != "MIT" || u.Title["en"] == "" {
		t.Errorf("kind %q, catalogs %q, licence %q, title %v", u.Kind, u.Catalogs, u.Licence, u.Title)
	}
	var cat []pack.Region
	for _, r := range deregion.Regions() {
		cat = append(cat, pack.Region{Code: r.Code, Name: r.Name})
	}
	if !slices.Equal(cat, m.Regions) {
		t.Errorf("the catalogues have the regions\n%v\nthe manifest\n%v", cat, m.Regions)
	}
}

// TestMain declares a stand-in for every catalogue kind of the data folder that no package of this
// test binary declares. A kind declared in a port this test imports (a pack may import ports,
// ADR 0004 §6) decodes into its consumer's type here; the kinds K7 declares in the consuming
// modules themselves (mail.*, documents.*, tasks.*, levies, retention.rules, cases.*,
// emergency.steps, fees.*, shipments.*), which a pack may not import, get a stand-in. A stand-in
// checks a file's envelope and its entries' common fields (key, validity, status, source) and
// leaves the rest unread; those kinds' own checks run in their modules' tests (over this folder)
// and in server, whose TestMain enables the pack with every module linked, as the start
// does.
func TestMain(m *testing.M) {
	if err := declareStandIns(data.FS); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	os.Exit(m.Run())
}

// standInFile is a catalogue file of a kind this binary does not link: the envelope and the
// entries' common fields, every other field kept unread.
type standInFile struct {
	catalog.Header `yaml:",inline"`
	Entries        []standInEntry `yaml:"entries"`
	Rest           map[string]any `yaml:",inline"`
}

func (f *standInFile) CatalogEntries() []*catalog.Entry { return catalog.EntriesOf(f.Entries) }

type standInEntry struct {
	catalog.Entry `yaml:",inline"`
	Rest          map[string]any `yaml:",inline"`
}

// standIns are the kinds declareStandIns declared.
var standIns []string

func declareStandIns(fsys fs.FS) error {
	schemas := map[string]int{}
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path.Ext(p) != ".yaml" {
			return err
		}
		b, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		var h catalog.Header
		if err := yaml.Unmarshal(b, &h); err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		if _, declared := catalog.Kinds.Lookup(h.Catalog); !declared {
			if prev, ok := schemas[h.Catalog]; ok && prev != h.Schema {
				return fmt.Errorf("%s: kind %s in schemas %d and %d", p, h.Catalog, prev, h.Schema)
			}
			schemas[h.Catalog] = h.Schema
		}
		return nil
	})
	for id, schema := range schemas {
		catalog.Declare(catalog.Kind[standInFile, *standInFile]{ID: id, Schema: schema})
		standIns = append(standIns, id)
	}
	slices.Sort(standIns)
	return err
}

// TestCatalogues is the catalogue validation of ADR 0004 §9 over the whole data folder: every
// file decodes into its kind (the holidays' and any port's own type, the module kinds' envelope
// through their stand-ins), validity ranges of a repeated key do not overlap, every verified
// source has a URL and a checked day (catalog.Kind), and every file is of a kind.
func TestCatalogues(t *testing.T) {
	s, err := catalog.Kinds.Load(data.FS, "data/")
	if err != nil {
		t.Fatal(err)
	}
	kinds := s.Kinds()
	if !slices.Contains(kinds, "holidays") || len(s.Files("holidays")) != 16 || len(s.Files("glossary")) != 1 {
		t.Errorf("kinds %v, %d holiday files, %d glossaries: want the 16 Länder and one glossary", kinds,
			len(s.Files("holidays")), len(s.Files("glossary")))
	}
	// The kinds of K6, K8 and K9, declared in the ports and platform packages this test links:
	// decoded into their own types, never a stand-in.
	for _, k := range []string{"bank_csv", "booking_rules", "finance_categories", "glossary", "merchants",
		"mt940_dialects", "permits.sources", "prompts", "subscription_rules"} {
		if !slices.Contains(kinds, k) || slices.Contains(standIns, k) {
			t.Errorf("kind %s: in %v, stand-in %v", k, kinds, slices.Contains(standIns, k))
		}
	}
	for _, k := range []string{"mail.senders", "documents.case_refs", "tasks.templates", "levies", "retention.rules",
		"cases.steps", "emergency.steps", "fees.patterns", "shipments.numbers"} {
		if !slices.Contains(kinds, k) {
			t.Errorf("no file of kind %s (kinds %v)", k, kinds)
		}
	}
	t.Logf("checked by envelope only (kinds declared in modules): %v", standIns)
	n := 0
	_ = fs.WalkDir(data.FS, ".", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			n++
		}
		return err
	})
	if s.Len() != n {
		t.Errorf("%d of %d files loaded", s.Len(), n)
	}
	for _, k := range kinds {
		for _, l := range s.Files(k) {
			if v := l.Version(); v == "" {
				t.Errorf("%s has no version", l.Path)
			}
		}
	}
}

// TestEnable: enabling the pack makes the German regions the installation's, with DE-BE the
// default; enabling none (the core profile) leaves only the neutral region.
func TestEnable(t *testing.T) {
	t.Cleanup(region.EnableAll)
	if !slices.ContainsFunc(pack.Compiled(), func(m pack.Manifest) bool { return m.ID == ID }) {
		t.Fatal("the pack is not registered by its init")
	}
	set, err := pack.Enable([]string{ID}, pack.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := region.Default(); got.Code != deregion.DefaultRegion {
		t.Errorf("Default() = %s", got.Code)
	}
	if got := len(region.Codes()); got != 16 {
		t.Errorf("%d regions", got)
	}
	if d := set.Defaults(); d.TimeZone != "Europe/Berlin" || d.Region != "DE-BE" || d.Currency != "EUR" {
		t.Errorf("defaults %+v", d)
	}
	p, ok := set.ForCountry("DE")
	if !ok || p.ID() != ID || len(catalog.Docs(p.Catalogs(), region.HolidaysKind)) != 16 {
		t.Fatalf("ForCountry(DE) = %v, %v", p, ok)
	}
	ctx, sc := context.Background(), scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	res := set.Household(func(context.Context, scope.Scope) (string, error) { return "DE", nil }, nil)
	if got, ok := res.For(ctx, sc); !ok || got != p {
		t.Error("a German household's pack")
	}
	if _, ok := set.Household(func(context.Context, scope.Scope) (string, error) { return "NL", nil }, nil).For(ctx, sc); ok {
		t.Error("a Dutch household got the German pack")
	}

	none, err := pack.Enable(nil, pack.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := region.Default(); got.Code != region.NeutralCode || len(region.Codes()) != 0 || len(none.IDs()) != 0 {
		t.Errorf("no pack: Default() = %s, codes %v", got.Code, region.Codes())
	}
	if d := none.Defaults(); d.TimeZone != "UTC" {
		t.Errorf("no pack: defaults %+v", d)
	}
	if _, err := pack.Enable([]string{ID}, pack.Options{}); err != nil { // the German regions are registered already
		t.Fatalf("enabling again: %v", err)
	}
}

// brokenData is the pack with one of its catalogues replaced.
type brokenData struct {
	Pack
	fsys fs.FS
}

func (b brokenData) Contribute(r *pack.Registrar) error {
	r.Catalogs(b.fsys)
	for _, reg := range deregion.Regions() {
		r.Region(reg.Code, reg.Calendar, reg.Rules)
	}
	return nil
}

// TestBrokenCatalogueStopsTheStart: a broken file stops Enable, naming the pack, the file and the
// entry, and enables nothing.
func TestBrokenCatalogueStopsTheStart(t *testing.T) {
	t.Cleanup(region.EnableAll)
	good, err := fs.ReadFile(data.FS, "holidays/DE-BE.yaml")
	if err != nil {
		t.Fatal(err)
	}
	broken := strings.Replace(string(good), `date: "10-03"`, `date: "10-32"`, 1)
	if broken == string(good) {
		t.Fatal("the fixture did not change the file")
	}
	r := pack.NewRegistry()
	r.Register(brokenData{fsys: fstest.MapFS{"holidays/DE-BE.yaml": {Data: []byte(broken)}}})
	before := region.Default()
	_, err = r.Enable([]string{ID}, pack.Options{})
	if err == nil || !strings.Contains(err.Error(), `pack de: data/holidays/DE-BE.yaml: entry "tag_der_deutschen_einheit": date`) {
		t.Fatalf("Enable = %v", err)
	}
	if region.Default() != before {
		t.Error("a failed Enable changed the enabled regions")
	}
}
