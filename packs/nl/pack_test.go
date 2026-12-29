package nl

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
	"time"

	"github.com/google/uuid"
	"go.yaml.in/yaml/v3"

	// The ports that declare the catalogue kinds of finance/ and merchants/ (ADR 0004 §9: every file
	// decodes into its consumer's type in the pack's own tests).
	_ "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/contractlaw"
	_ "github.com/siriusfreak/lifeholder/internal/subscriptions/port"
	"github.com/siriusfreak/lifeholder/packs/nl/data"
	nlregion "github.com/siriusfreak/lifeholder/packs/nl/region"
	"github.com/siriusfreak/lifeholder/sdk/catalog"
	"github.com/siriusfreak/lifeholder/sdk/i18n"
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
// the manifest cannot drift from the code), and the manifest's region is the one whose catalogue the
// pack ships.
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
	if r := nlregion.Region(); !slices.Equal([]pack.Region{{Code: r.Code, Name: r.Name}}, m.Regions) {
		t.Errorf("the catalogue has the region %s %s, the manifest %v", r.Code, r.Name, m.Regions)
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
// source has a URL and a checked day (catalog.Kind), and every file is of a kind. No Dutch value is
// verified yet (ADR 0004 §10: a reviewer other than the author; owner decision 4).
func TestCatalogues(t *testing.T) {
	s, err := catalog.Kinds.Load(data.FS, "data/")
	if err != nil {
		t.Fatal(err)
	}
	kinds := s.Kinds()
	if !slices.Contains(kinds, "holidays") || len(s.Files("holidays")) != 1 {
		t.Errorf("kinds %v, %d holiday files: want the one region", kinds, len(s.Files("holidays")))
	}
	// The kinds of the finance port and the platform, decoded into their own types here, never a
	// stand-in; the module kinds are checked by their envelope here and fully in server.
	for _, k := range []string{"bank_csv", "booking_rules", "finance_categories", "glossary", "merchants", "prompts"} {
		if !slices.Contains(kinds, k) || slices.Contains(standIns, k) {
			t.Errorf("kind %s: in %v, stand-in %v", k, kinds, slices.Contains(standIns, k))
		}
	}
	for _, k := range []string{"retention.rules", "tasks.templates", "cases.steps", "cases.links", "emergency.steps",
		"fees.patterns", "shipments.senders", "shipments.numbers", "shipments.labels", "shipments.links"} {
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
	// Owner decision 4: unverified values ship and are shown "to verify"; none is verified by its
	// author. Every source line of the folder says so.
	_ = fs.WalkDir(data.FS, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path.Ext(p) != ".yaml" {
			return err
		}
		b, _ := fs.ReadFile(data.FS, p)
		if bytes.Contains(b, []byte("verified: true")) {
			t.Errorf("%s has a verified value: NL values need a second reviewer first", p)
		}
		return nil
	})
}

// TestEnable: enabling the pack makes NL the installation's region, in Amsterdam's zone, with the
// Dutch defaults, the Dutch contract law for a Dutch household and nothing for a German one; the
// German pack is not involved (one country per installation).
func TestEnable(t *testing.T) {
	t.Cleanup(region.EnableAll)
	if !slices.ContainsFunc(pack.Compiled(), func(m pack.Manifest) bool { return m.ID == ID }) {
		t.Fatal("the pack is not registered by its init")
	}
	set, err := pack.Enable([]string{ID}, pack.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := region.Default(); got.Code != nlregion.Code || got.Calendar.Location().String() != "Europe/Amsterdam" {
		t.Errorf("Default() = %s", got.Code)
	}
	if got := region.Codes(); !slices.Equal(got, []string{"NL"}) {
		t.Errorf("regions %v", got)
	}
	if d := set.Defaults(); d.TimeZone != "Europe/Amsterdam" || d.Region != "NL" || d.Currency != "EUR" || d.Locale != "nl" ||
		d.FTSLanguage != "nl" {
		t.Errorf("defaults %+v", d)
	}
	if got := set.Languages()[ID]; !slices.Equal(got, []string{"nl"}) {
		t.Errorf("languages %v", got)
	}
	p, ok := set.ForCountry("NL")
	if !ok || p.ID() != ID || len(catalog.Docs(p.Catalogs(), region.HolidaysKind)) != 1 {
		t.Fatalf("ForCountry(NL) = %v, %v", p, ok)
	}
	ctx, sc := context.Background(), scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	dutch := set.Household(func(context.Context, scope.Scope) (string, error) { return "NL", nil }, nil)
	if got, ok := dutch.For(ctx, sc); !ok || got != p {
		t.Error("a Dutch household's pack")
	}
	law, ok := pack.Get[contractlaw.Law](ctx, dutch, sc)
	if !ok {
		t.Fatal("no contract law for a Dutch household")
	}
	start := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	if r := law.Rules(contractlaw.Contract{Start: &start, Consumer: true},
		contractlaw.Stated(contractlaw.Notice{Value: 3, Unit: contractlaw.Months}, 12)); !r.Indefinite || r.Notice.Value != 1 {
		t.Errorf("the Wet van Dam: %+v", r)
	}
	german := set.Household(func(context.Context, scope.Scope) (string, error) { return "DE", nil }, nil)
	if _, ok := german.For(ctx, sc); ok {
		t.Error("a German household got the Dutch pack")
	}
	if _, ok := pack.Get[contractlaw.Law](ctx, german, sc); ok {
		t.Error("a German household got the Dutch contract law")
	}
}

// TestSelection: compiled into a German installation the pack is never chosen: the households are
// German (an empty country counts as German, pack.LegacyCountry), and naming nl needs no other
// pack. A new installation whose first household is Dutch chooses it.
func TestSelection(t *testing.T) {
	r := pack.NewRegistry()
	r.Register(Pack{})
	for _, c := range []struct {
		name       string
		households []string
		first      string
		want       []string
	}{
		{"German households", []string{"DE", ""}, "", []string{}},
		{"a Dutch household", []string{"NL"}, "", []string{"nl"}},
		{"a new Dutch installation", nil, "NL", []string{"nl"}},
		{"a new German installation", nil, "DE", []string{}},
	} {
		sel, err := r.Select(pack.Config{}, c.households, c.first)
		if err != nil || !slices.Equal(sel.IDs, c.want) {
			t.Errorf("%s: %v, %v; want %v", c.name, sel.IDs, err, c.want)
		}
	}
}

// TestTexts: the pack's own catalogue has every text in en and ru (the maintained locales), and in
// the partial nl and de locales.
func TestTexts(t *testing.T) {
	for _, key := range []string{DisclaimerKey, "region.appeal.nl.bezwaar"} {
		txt, ok := Texts().Text(key)
		if !ok {
			t.Fatalf("no text %s", key)
		}
		for _, loc := range []i18n.Locale{i18n.EN, i18n.RU, "nl", i18n.DE} {
			if strings.TrimSpace(txt[loc]) == "" {
				t.Errorf("%s: no %s", key, loc)
			}
		}
	}
	if (Pack{}).Manifest().Disclaimer != DisclaimerKey {
		t.Error("the manifest names another disclaimer")
	}
}

// brokenData is the pack with its holiday catalogue replaced.
type brokenData struct {
	Pack
	fsys fs.FS
}

func (b brokenData) Contribute(r *pack.Registrar) error {
	r.Catalogs(b.fsys)
	reg := nlregion.Region()
	r.Region(reg.Code, reg.Calendar, reg.Rules)
	return nil
}

// TestBrokenCatalogueStopsTheStart: a broken file stops Enable, naming the pack, the file and the
// entry, and enables nothing.
func TestBrokenCatalogueStopsTheStart(t *testing.T) {
	t.Cleanup(region.EnableAll)
	good, err := fs.ReadFile(data.FS, "holidays/NL.yaml")
	if err != nil {
		t.Fatal(err)
	}
	broken := strings.Replace(string(good), `date: "04-27"`, `date: "04-31"`, 1)
	if broken == string(good) {
		t.Fatal("the fixture did not change the file")
	}
	r := pack.NewRegistry()
	r.Register(brokenData{fsys: fstest.MapFS{"holidays/NL.yaml": {Data: []byte(broken)}}})
	before := region.Default()
	_, err = r.Enable([]string{ID}, pack.Options{})
	if err == nil || !strings.Contains(err.Error(), `pack nl: data/holidays/NL.yaml: entry "koningsdag": date`) {
		t.Fatalf("Enable = %v", err)
	}
	if region.Default() != before {
		t.Error("a failed Enable changed the enabled regions")
	}
}
