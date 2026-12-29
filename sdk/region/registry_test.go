package region

import (
	"strings"
	"testing"
)

// withEmptyRegistry runs the test on an empty registry and puts the previous one back after it
// (the kernel's tests link no country implementation, so it starts empty anyway).
func withEmptyRegistry(t *testing.T) {
	t.Helper()
	registry.Lock()
	countries, regions, enabled := registry.countries, registry.regions, registry.enabled
	registry.countries, registry.regions, registry.enabled = nil, nil, nil
	registry.Unlock()
	t.Cleanup(func() {
		registry.Lock()
		registry.countries, registry.regions, registry.enabled = countries, regions, enabled
		registry.Unlock()
	})
}

func testRegion(t *testing.T, code, country string) Region {
	t.Helper()
	c := testCatalog()
	c.Region, c.Country = code, country
	cal, err := NewCatalogCalendar(c)
	if err != nil {
		t.Fatal(err)
	}
	return Region{Code: code, Country: country, Name: code, Calendar: cal, Rules: neutralRules{}}
}

func mustPanic(t *testing.T, want string, f func()) {
	t.Helper()
	defer func() {
		t.Helper()
		r := recover()
		if s, _ := r.(string); !strings.Contains(s, want) {
			t.Errorf("panic %v, want %q", r, want)
		}
	}()
	f()
}

func TestRegistry(t *testing.T) {
	withEmptyRegistry(t)
	if d := Default(); d.Code != NeutralCode {
		t.Errorf("empty registry: Default() = %s", d.Code)
	}
	if r, ok := Lookup(NeutralCode); !ok || r.Code != NeutralCode {
		t.Error("Lookup(NEUTRAL)")
	}
	a, b := testRegion(t, "XX-A", "XX"), testRegion(t, "XX-B", "XX")
	Register(Country{Code: "XX", Default: "XX-B", Regions: []Region{a, b}})
	if d := Default(); d.Code != "XX-B" {
		t.Errorf("one country: Default() = %s, want its default region", d.Code)
	}
	if r, ok := CountryDefault("XX"); !ok || r.Code != "XX-B" {
		t.Errorf("CountryDefault(XX) = %s, %v", r.Code, ok)
	}
	if _, ok := CountryDefault("YY"); ok {
		t.Error("CountryDefault(YY) found")
	}
	if r, ok := Lookup("XX-A"); !ok || r.Calendar.Code() != "XX-A" {
		t.Error("Lookup(XX-A)")
	}
	if _, ok := Lookup("XX-C"); ok {
		t.Error("Lookup(XX-C) found")
	}
	if got := strings.Join(Codes(), ","); got != "XX-A,XX-B" {
		t.Errorf("Codes() = %s", got)
	}
	mustPanic(t, "country XX registered twice", func() { Register(Country{Code: "XX", Default: "XX-A", Regions: []Region{a}}) })
	// The same regions again (a deprecated init and the pack): nothing changes.
	Register(Country{Code: "XX", Default: "XX-B", Regions: []Region{a, b}})
	other := testRegion(t, "XX-A", "XX") // the same code, another calendar
	if err := RegisterCountry(Country{Code: "XX", Default: "XX-B", Regions: []Region{other, b}}); err == nil {
		t.Error("another calendar under a registered code accepted")
	}
	Register(Country{Code: "YY", Default: "YY", Regions: []Region{testRegion(t, "YY", "YY")}})
	if d := Default(); d.Code != NeutralCode {
		t.Errorf("two countries: Default() = %s, want neutral", d.Code)
	}
	if got := strings.Join(Countries(), ","); got != "XX,YY" {
		t.Errorf("Countries() = %s", got)
	}
}

func TestRegisterChecks(t *testing.T) {
	withEmptyRegistry(t)
	a := testRegion(t, "XX-A", "XX")
	for want, c := range map[string]Country{
		"not ISO 3166-1":             {Code: "xx", Default: "XX-A", Regions: []Region{a}},
		"is not in country":          {Code: "ZZ", Default: "XX-A", Regions: []Region{a}},
		"no calendar or no rules":    {Code: "XX", Default: "XX-A", Regions: []Region{{Code: "XX-A", Country: "XX"}}},
		"has the calendar of XX-A":   {Code: "XX", Default: "XX-C", Regions: []Region{{Code: "XX-C", Country: "XX", Calendar: a.Calendar, Rules: a.Rules}}},
		"is listed twice":            {Code: "XX", Default: "XX-A", Regions: []Region{a, a}},
		"is not one of its regions":  {Code: "XX", Default: "XX-B", Regions: []Region{a}},
		`region code "NEUTRAL" is n`: {Code: "XX", Default: "XX-A", Regions: []Region{a, Neutral()}},
	} {
		mustPanic(t, want, func() { Register(c) })
	}
	if len(Codes()) != 0 {
		t.Errorf("a rejected country left regions: %v", Codes())
	}
}

// TestEnable: only the countries of the enabled packs answer; Default is the only enabled one's.
func TestEnable(t *testing.T) {
	withEmptyRegistry(t)
	Register(Country{Code: "XX", Default: "XX-A", Regions: []Region{testRegion(t, "XX-A", "XX")}})
	Register(Country{Code: "YY", Default: "YY", Regions: []Region{testRegion(t, "YY", "YY")}})
	if d := Default(); d.Code != NeutralCode {
		t.Fatalf("two registered, none enabled yet: %s", d.Code)
	}
	if err := Enable("XX"); err != nil {
		t.Fatal(err)
	}
	if d := Default(); d.Code != "XX-A" {
		t.Errorf("XX enabled: Default() = %s", d.Code)
	}
	if _, ok := Lookup("YY"); ok {
		t.Error("Lookup(YY) answers for a country without an enabled pack")
	}
	if _, ok := CountryDefault("YY"); ok {
		t.Error("CountryDefault(YY) answers")
	}
	if got := strings.Join(Countries(), ","); got != "XX" {
		t.Errorf("Countries() = %s", got)
	}
	if got := strings.Join(Codes(), ","); got != "XX-A" {
		t.Errorf("Codes() = %s", got)
	}
	if got := strings.Join(Registered(), ","); got != "XX,YY" {
		t.Errorf("Registered() = %s", got)
	}
	if err := Enable(); err != nil {
		t.Fatal(err)
	}
	if d := Default(); d.Code != NeutralCode || len(Codes()) != 0 {
		t.Errorf("nothing enabled: Default() = %s, Codes() = %v", d.Code, Codes())
	}
	if r, ok := Lookup(NeutralCode); !ok || r.Code != NeutralCode {
		t.Error("Lookup(NEUTRAL) with nothing enabled")
	}
	if err := Enable("ZZ"); err == nil || !strings.Contains(err.Error(), "ZZ") {
		t.Errorf("Enable(ZZ) = %v", err)
	}
	EnableAll()
	if got := strings.Join(Countries(), ","); got != "XX,YY" {
		t.Errorf("after EnableAll: %s", got)
	}
}
