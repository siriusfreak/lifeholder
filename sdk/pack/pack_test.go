package pack

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/catalog"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// calendar is a weekends-only calendar under a region code.
type calendar struct {
	region.Calendar
	code string
}

func (c calendar) Code() string { return c.code }

func cal(code string) region.Calendar {
	return calendar{Calendar: region.Neutral().Calendar, code: code}
}

// Greeter is a contribution point a core module would declare.
type Greeter interface{ Greet() string }

type greeter string

func (g greeter) Greet() string { return string(g) }

// fake is a configurable pack.
type fake struct {
	m          Manifest
	contribute func(r *Registrar) error
}

func (f fake) Manifest() Manifest            { return f.m }
func (f fake) Contribute(r *Registrar) error { return f.contribute(r) }

func manifest(id string, regions ...string) Manifest {
	m := Manifest{ID: id, Country: strings.ToUpper(id), Version: "0.0.1",
		Defaults:  Defaults{Region: regions[0], TimeZone: "Europe/Amsterdam", Currency: "EUR", Locale: "nl", AddressFormat: "nl", FTSLanguage: "nl"},
		Languages: []string{"nl", "fy"}, LegalTerms: "nl", Disclaimer: "pack.disclaimer"}
	for _, r := range regions {
		m.Regions = append(m.Regions, Region{Code: r, Name: "Region " + r})
	}
	return m
}

// withRegions contributes a calendar for each manifest region, then runs more.
func withRegions(more func(r *Registrar) error) func(r *Registrar) error {
	return func(r *Registrar) error {
		for _, reg := range r.Manifest().Regions {
			r.Region(reg.Code, cal(reg.Code), region.Neutral().Rules)
		}
		if more == nil {
			return nil
		}
		return more(r)
	}
}

func TestManifestCheck(t *testing.T) {
	if err := manifest("xa", "XA-A", "XA-B").Check(); err != nil {
		t.Fatal(err)
	}
	for want, edit := range map[string]func(m *Manifest){
		"id":                      func(m *Manifest) { m.ID = "XA" },
		"upper-case form":         func(m *Manifest) { m.Country = "XB" },
		"version is empty":        func(m *Manifest) { m.Version = "" },
		"no regions":              func(m *Manifest) { m.Regions = nil; m.Defaults.Region = "" },
		"not an ISO 3166 code":    func(m *Manifest) { m.Regions[1].Code = "XB-B" },
		"has no name":             func(m *Manifest) { m.Regions[1].Name = "" },
		"not sorted":              func(m *Manifest) { m.Regions[0], m.Regions[1] = m.Regions[1], m.Regions[0] },
		"default region":          func(m *Manifest) { m.Defaults.Region = "XA-C" },
		"time zone":               func(m *Manifest) { m.Defaults.TimeZone = "Local" },
		"currency":                func(m *Manifest) { m.Defaults.Currency = "eur" },
		"default locale":          func(m *Manifest) { m.Defaults.Locale = "nl_NL" },
		"address format":          func(m *Manifest) { m.Defaults.AddressFormat = "" },
		"full-text search":        func(m *Manifest) { m.Defaults.FTSLanguage = "xx-YY-ZZ" },
		"no languages":            func(m *Manifest) { m.Languages = nil },
		"canonical language code": func(m *Manifest) { m.Languages = []string{"NL"} },
		"legal terms":             func(m *Manifest) { m.LegalTerms = "" },
		"no disclaimer":           func(m *Manifest) { m.Disclaimer = "" },
	} {
		m := manifest("xa", "XA-A", "XA-B")
		edit(&m)
		if err := m.Check(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
	if got := manifest("xa", "XA-A", "XA-B").RegionCodes(); !slices.Equal(got, []string{"XA-A", "XA-B"}) {
		t.Errorf("RegionCodes = %v", got)
	}
}

func mustPanic(t *testing.T, want string, f func()) {
	t.Helper()
	defer func() {
		t.Helper()
		if s, _ := recover().(string); !strings.Contains(s, want) {
			t.Errorf("panic %q, want %q", s, want)
		}
	}()
	f()
}

func TestRegister(t *testing.T) {
	r := NewRegistry()
	r.Register(fake{m: manifest("xb", "XB")})
	r.Register(fake{m: manifest("xa", "XA-A")})
	mustPanic(t, "pack xa registered twice", func() { r.Register(fake{m: manifest("xa", "XA-A")}) })
	mustPanic(t, `pack "XC"`, func() { r.Register(fake{m: Manifest{ID: "XC"}}) })
	var ids []string
	for _, m := range r.Compiled() {
		ids = append(ids, m.ID)
	}
	if !slices.Equal(ids, []string{"xa", "xb"}) {
		t.Errorf("Compiled = %v", ids)
	}
	if _, ok := r.Lookup("xb"); !ok {
		t.Error("Lookup(xb)")
	}
}

func TestLoadConfig(t *testing.T) {
	env := func(kv ...string) func(string) string {
		return func(k string) string {
			for i := 0; i < len(kv); i += 2 {
				if kv[i] == k {
					return kv[i+1]
				}
			}
			return ""
		}
	}
	for _, tc := range []struct {
		packs, multi string
		want         []string
		wantMulti    bool
	}{
		{"", "", nil, false},
		{"none", "", []string{}, false},
		{" NONE ", "0", []string{}, false},
		{"de", "1", []string{"de"}, true},
		{"de, nl", "yes", []string{"de", "nl"}, true},
		{"DE de\tnl", "false", []string{"de", "nl"}, false},
	} {
		c, err := LoadConfig(env(EnvPacks, tc.packs, EnvMultiCountry, tc.multi))
		if err != nil || !slices.Equal(c.Packs, tc.want) || (c.Packs == nil) != (tc.want == nil) || c.MultiCountry != tc.wantMulti {
			t.Errorf("%q %q: %+v, %v", tc.packs, tc.multi, c, err)
		}
	}
	for _, kv := range [][]string{{EnvPacks, "none,de"}, {EnvPacks, "deu"}, {EnvPacks, "d1"}, {EnvMultiCountry, "maybe"}} {
		if _, err := LoadConfig(env(kv...)); err == nil || !strings.HasPrefix(err.Error(), kv[0]) {
			t.Errorf("%v: %v", kv, err)
		}
	}
}

func TestSelect(t *testing.T) {
	r := NewRegistry()
	for _, id := range []string{"de", "xa", "xb"} {
		r.Register(fake{m: manifest(id, strings.ToUpper(id))})
	}
	for _, tc := range []struct {
		name         string
		cfg          Config
		households   []string
		newHousehold string
		want         []string
		from         string
		unserved     []string
		err          string
	}{
		{name: "listed", cfg: Config{Packs: []string{"xa"}}, households: []string{"XB"}, want: []string{"xa"}, from: EnvPacks, unserved: []string{"XB"}},
		{name: "none", cfg: Config{Packs: []string{}}, households: []string{""}, want: []string{}, from: EnvPacks, unserved: []string{"DE"}},
		{name: "not compiled", cfg: Config{Packs: []string{"xa", "zz", "zy"}}, err: "LIFEHOLDER_PACKS: zz, zy not compiled into this binary (compiled: de, xa, xb)"},
		{name: "first upgrade", households: []string{"", ""}, want: []string{"de"}, from: "households"},
		{name: "households", households: []string{"XA", "xa"}, want: []string{"xa"}, from: "households"},
		{name: "no pack for them", households: []string{"QQ"}, want: []string{}, from: "households", unserved: []string{"QQ"}},
		{name: "two countries", households: []string{"XA", ""}, err: "several country packs (de, xa, from households)"},
		{name: "two countries allowed", cfg: Config{MultiCountry: true}, households: []string{"XA", ""}, want: []string{"de", "xa"}, from: "households"},
		{name: "two listed", cfg: Config{Packs: []string{"xa", "xb"}}, err: "LIFEHOLDER_MULTI_COUNTRY=1"},
		{name: "fresh", newHousehold: "xb", want: []string{"xb"}, from: "new installation"},
		{name: "fresh, no pack", newHousehold: "QQ", want: []string{}, from: "new installation", unserved: []string{"QQ"}},
		{name: "fresh, no country", want: []string{}, from: "new installation"},
	} {
		sel, err := r.Select(tc.cfg, tc.households, tc.newHousehold)
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%s: %v, want %q", tc.name, err, tc.err)
			}
			continue
		}
		if err != nil || !slices.Equal(sel.IDs, tc.want) || sel.IDs == nil || sel.From != tc.from || !slices.Equal(sel.Unserved, tc.unserved) {
			t.Errorf("%s: %+v, %v", tc.name, sel, err)
		}
	}
}

// testKind is a catalogue kind for the packs of these tests.
type entry struct {
	catalog.Entry `yaml:",inline"`
	Value         int `yaml:"value"`
}

type file = catalog.File[entry, *entry]

var testKind = catalog.Kind[file, *file]{ID: "test.values", Schema: 1}

func kinds() *catalog.Registry {
	k := catalog.NewRegistry()
	k.Declare(testKind)
	return k
}

const goodData = "catalog: test.values\nschema: 1\nversion: 2026-12-25\nentries:\n  - {key: a, value: 1}\n"

// TestEnable: a pack's regions, catalogues and contributions, and how a household reaches them.
func TestEnable(t *testing.T) {
	t.Cleanup(region.EnableAll)
	r := NewRegistry()
	r.Register(fake{m: manifest("xa", "XA-A", "XA-B"), contribute: withRegions(func(reg *Registrar) error {
		reg.Catalogs(fstest.MapFS{"values/a.yaml": {Data: []byte(goodData)}})
		Provide[Greeter](reg, greeter("hallo"))
		return nil
	})})
	r.Register(fake{m: manifest("xb", "XB"), contribute: withRegions(nil)})
	set, err := r.Enable([]string{"xa"}, Options{Kinds: kinds()})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(set.IDs(), []string{"xa"}) || region.Default().Code != "XA-A" {
		t.Fatalf("IDs %v, Default %s", set.IDs(), region.Default().Code)
	}
	if reg, ok := region.Lookup("XA-B"); !ok || reg.Name != "Region XA-B" || reg.Country != "XA" {
		t.Errorf("Lookup(XA-B) = %+v, %v", reg, ok)
	}
	if _, ok := region.Lookup("XB"); ok {
		t.Error("a pack that is not enabled answers")
	}
	p, _ := set.Pack("xa")
	if g, ok := Contribution[Greeter](p); !ok || g.Greet() != "hallo" {
		t.Error("Contribution[Greeter]")
	}
	if _, ok := Contribution[error](p); ok {
		t.Error("a contribution the pack does not make")
	}
	if docs := catalog.Docs(p.Catalogs(), testKind); len(docs) != 1 || docs[0].Entries[0].Value != 1 {
		t.Errorf("catalogues %+v", docs)
	}
	if d := set.Defaults(); d.TimeZone != "Europe/Amsterdam" || d.Region != "XA-A" {
		t.Errorf("Defaults %+v", d)
	}
	if l := set.Languages(); !slices.Equal(l["xa"], []string{"nl", "fy"}) {
		t.Errorf("Languages %v", l)
	}
	ctx, sc := context.Background(), scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	if g, ok := Get[Greeter](ctx, Fixed(p), sc); !ok || g.Greet() != "hallo" {
		t.Error("Get through Fixed")
	}
	if _, ok := Get[Greeter](ctx, nil, sc); ok {
		t.Error("Get without a resolver")
	}
	if g := GetOr[Greeter](ctx, Fixed(nil), sc, greeter("hello")); g.Greet() != "hello" {
		t.Error("GetOr's neutral default")
	}

	// Both, as an installation with the experimental flag would run them.
	both, err := r.Enable([]string{"xa", "xb"}, Options{Kinds: kinds()})
	if err != nil {
		t.Fatal(err)
	}
	if region.Default().Code != region.NeutralCode || len(region.Countries()) != 2 {
		t.Errorf("two packs: Default %s, countries %v", region.Default().Code, region.Countries())
	}
	if _, ok := both.Only(); ok || both.Defaults().TimeZone != "UTC" {
		t.Error("two packs have no single pack and neutral defaults")
	}
	if p, ok := both.ForCountry("XB"); !ok || p.ID() != "xb" {
		t.Error("ForCountry(XB)")
	}
	var none *Set
	if none.IDs() == nil || none.Packs() != nil || none.Defaults().TimeZone != "UTC" {
		t.Error("a nil set")
	}
}

func TestEnableRefuses(t *testing.T) {
	t.Cleanup(region.EnableAll)
	r := NewRegistry()
	add := func(id string, regions []string, contribute func(r *Registrar) error) {
		r.Register(fake{m: manifest(id, regions...), contribute: contribute})
	}
	add("ya", []string{"YA"}, func(*Registrar) error { return errors.New("no luck") })
	add("yb", []string{"YB"}, func(*Registrar) error { panic("boom") })
	add("yc", []string{"YC-A", "YC-B"}, func(reg *Registrar) error {
		reg.Region("YC-A", cal("YC-A"), region.Neutral().Rules)
		return nil
	})
	add("yd", []string{"YD"}, withRegions(func(reg *Registrar) error {
		reg.Region("YD-X", cal("YD-X"), region.Neutral().Rules)
		reg.Region("YD", cal("YD"), region.Neutral().Rules)
		reg.Region("YD", nil, nil)
		var g Greeter
		Provide(reg, g)
		var gp *greeter
		Provide[Greeter](reg, gp)
		Provide[Greeter](reg, greeter("a"))
		Provide[Greeter](reg, greeter("b"))
		reg.Catalogs(nil)
		return nil
	}))
	add("ye", []string{"YE"}, withRegions(func(reg *Registrar) error {
		reg.Catalogs(fstest.MapFS{"values/a.yaml": {Data: []byte(strings.Replace(goodData, "value: 1", "value: one", 1))}})
		return nil
	}))
	add("yf", []string{"YF"}, withRegions(nil))
	badZone := manifest("yh", "YH")
	badZone.Defaults.TimeZone = "Nowhere/Atlantis"
	r.Register(fake{m: badZone, contribute: withRegions(nil)})
	add("yi", []string{"YI"}, func(reg *Registrar) error {
		c, err := region.NewCatalogCalendar(&region.HolidayCatalog{
			Header: catalog.Header{Catalog: "holidays", Schema: 1, Version: "2026-12-25", Source: &region.Source{Label: "law"}},
			Region: "YI", Country: "YI", Name: "YI", TimeZone: "Nowhere/Lemuria"})
		if err != nil {
			return err
		}
		reg.Region("YI", c, region.Neutral().Rules)
		return nil
	})
	var kept *Registrar
	add("yg", []string{"YG"}, withRegions(func(reg *Registrar) error { kept = reg; return nil }))
	before := region.Default()
	for id, want := range map[string]string{
		"zz": "pack zz is not compiled into this binary",
		"ya": "pack ya: contribute: no luck",
		"yb": "pack yb: Contribute panicked: boom",
		"yc": "pack yc: region YC-B has no calendar",
		"yd": "pack yd: region YD-X is not in the manifest\nregion YD contributed twice\nregion YD: no calendar or no rules\n" +
			"Provide[pack.Greeter]: nil value\nProvide[pack.Greeter]: nil value\nProvide[pack.Greeter]: contributed twice\nCatalogs: nil folder",
		"ye": "pack ye: data/values/a.yaml: ",
		"yh": `pack yh: default time zone "Nowhere/Atlantis"`,
		"yi": `pack yi: region YI: region YI: time zone "Nowhere/Lemuria"`,
	} {
		_, err := r.Enable([]string{"yf", id}, Options{Kinds: kinds()})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v\nwant %q", id, err, want)
		}
		if region.Default() != before {
			t.Errorf("%s: a failed Enable changed the enabled regions", id)
		}
	}
	if _, err := r.Enable([]string{"yg"}, Options{Kinds: kinds()}); err != nil {
		t.Fatal(err)
	}
	kept.Catalogs(fstest.MapFS{})
	if len(kept.errs) != 1 || !strings.Contains(kept.errs[0].Error(), "after Contribute returned") {
		t.Errorf("a late contribution: %v", kept.errs)
	}
}

func TestHouseholdResolver(t *testing.T) {
	t.Cleanup(region.EnableAll)
	r := NewRegistry()
	r.Register(fake{m: manifest("xa", "XA-A", "XA-B"), contribute: withRegions(nil)})
	set, err := r.Enable([]string{"xa"}, Options{Kinds: kinds()})
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	ctx, sc := context.Background(), scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	for _, tc := range []struct {
		country string
		err     error
		want    string
		log     string
	}{
		{"XA", nil, "xa", ""},
		{"", nil, "xa", ""},
		{"QQ", nil, "", "no enabled pack for the household's country"},
		{"XA", errors.New("db down"), "xa", "settings unavailable"},
	} {
		logs.Reset()
		res := set.Household(func(context.Context, scope.Scope) (string, error) { return tc.country, tc.err }, logger)
		p, ok := res.For(ctx, sc)
		if p.ID() != tc.want || ok != (tc.want != "") {
			t.Errorf("%q, %v: %s, %v", tc.country, tc.err, p.ID(), ok)
		}
		res.For(ctx, sc)
		if got := logs.String(); (tc.log == "") != (got == "") || !strings.Contains(got, tc.log) {
			t.Errorf("%q: log %q", tc.country, got)
		}
		if tc.country == "QQ" && strings.Count(logs.String(), tc.log) != 1 {
			t.Errorf("logged %d times, want once", strings.Count(logs.String(), tc.log))
		}
	}
	none := &Set{}
	if p, ok := none.Household(func(context.Context, scope.Scope) (string, error) { return "", errors.New("x") }, nil).For(ctx, sc); ok || p != nil {
		t.Error("no pack enabled, a failed read")
	}
}

func TestHouseholdCountries(t *testing.T) {
	d := dbtest.New(t)
	ctx := context.Background()
	if got, err := HouseholdCountries(ctx, d); err != nil || len(got) != 0 {
		t.Fatalf("empty database: %v, %v", got, err)
	}
	a, b := d.SeedHousehold(t), d.SeedHousehold(t)
	d.SeedHousehold(t)
	if err := d.AsSystem(ctx, "test", func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE households SET country = CASE id WHEN $1 THEN 'NL' ELSE 'DE' END WHERE id IN ($1, $2)`, a.ID, b.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	got, err := HouseholdCountries(ctx, d)
	// The third household keeps the seed's country (DE: NOT NULL since the contract release, T10).
	if err != nil || !slices.Equal(got, []string{"DE", "NL"}) {
		t.Errorf("HouseholdCountries = %q, %v", got, err)
	}
}

// TestStartup: the binary's compiled packs (none in this test binary) chosen from the database.
func TestStartup(t *testing.T) {
	t.Cleanup(region.EnableAll)
	d := dbtest.New(t)
	ctx := context.Background()
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	env := map[string]string{}
	getenv := func(k string) string { return env[k] }
	set, err := Startup(ctx, getenv, d, "DE", logger)
	if err != nil || len(set.IDs()) != 0 || region.Default().Code != region.NeutralCode {
		t.Fatalf("Startup = %v, %v", set.IDs(), err)
	}
	if !strings.Contains(logs.String(), "packs enabled") || !strings.Contains(logs.String(), "country-neutral defaults") {
		t.Errorf("logs %s", logs.String())
	}
	env[EnvPacks] = "de"
	if _, err := Startup(ctx, getenv, d, "", logger); err == nil || !strings.Contains(err.Error(), "de not compiled") {
		t.Errorf("an uncompiled pack: %v", err)
	}
	env[EnvPacks] = "d e"
	if _, err := Startup(ctx, getenv, d, "", logger); err == nil {
		t.Error("a malformed LIFEHOLDER_PACKS")
	}
}
