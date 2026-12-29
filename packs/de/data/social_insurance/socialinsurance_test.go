package socialinsurance

import (
	"fmt"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/shopspring/decimal"
)

// The shipped catalogue decodes and holds the averages the three former copies held (payroll's
// 2025 and 2026, tax's with their sources, health's 2024 to 2027).
func TestShippedCatalogue(t *testing.T) {
	if _, err := load(files); err != nil {
		t.Fatal(err)
	}
	want := map[int]string{2024: "0.017", 2025: "0.025", 2026: "0.029", 2027: "0.029"}
	rs := ZusatzAverages()
	if len(rs) != len(want) {
		t.Fatalf("years %+v", rs)
	}
	for _, r := range rs {
		if !r.Value.Equal(decimal.RequireFromString(want[r.Year])) || r.Source.Label == "" {
			t.Errorf("%d: %+v", r.Year, r)
		}
	}
	r, exact := ZusatzAverage(2026)
	if !exact || r.Status != StatusFinal || !r.Source.Verified || r.Source.URL == "" ||
		r.Source.Label != "Bekanntmachung des durchschnittlichen Zusatzbeitragssatzes 2026, BAnz AT 10.11.2025 (2,9 %)" {
		t.Errorf("2026: %+v", r)
	}
	if r, _ := ZusatzAverage(2027); r.Status != StatusProvisional || r.Source.Verified {
		t.Errorf("2027 is provisional and unverified: %+v", r)
	}
	if Version() != "2026-12-25" {
		t.Errorf("version %s", Version())
	}
	// A year outside the table: the nearest one, not exact.
	if r, exact := ZusatzAverage(2031); exact || r.Year != 2027 {
		t.Errorf("2031: %+v %v", r, exact)
	}
	if r, exact := ZusatzAverage(2019); exact || r.Year != 2024 {
		t.Errorf("2019: %+v %v", r, exact)
	}
	// The accessor hands out a copy.
	ZusatzAverages()[0].Year = 1900
	if ZusatzAverages()[0].Year != 2024 {
		t.Error("ZusatzAverages shares its slice")
	}
}

const good = `catalog: social_insurance
schema: 1
version: 2026-12-25
entries:
  - key: kv.zusatz_average
    valid_from: 2025-01-01
    valid_to: 2025-12-31
    rate: "0.025"
    status: final
    source: {label: BAnz, url: "https://example.org/", verified: true, checked: 2026-11-22}
`

// A broken file names the file and the entry.
func TestBrokenCatalogue(t *testing.T) {
	if c, err := load(fstest.MapFS{"a.yaml": {Data: []byte(good)}}); err != nil {
		t.Fatalf("good: %v", err)
	} else if r, ok := c.rate(KeyZusatzAverage, 2025); !ok || !r.Value.Equal(decimal.RequireFromString("0.025")) {
		t.Errorf("good: %+v", r)
	}
	// No status is final.
	if c, err := load(fstest.MapFS{"a.yaml": {Data: []byte(strings.Replace(good, "    status: final\n", "", 1))}}); err != nil {
		t.Fatalf("no status: %v", err)
	} else if r, _ := c.rate(KeyZusatzAverage, 2025); r.Status != StatusFinal {
		t.Errorf("no status: %+v", r)
	}
	next := `  - key: kv.zusatz_average
    valid_from: %s-01-01
    valid_to: %s-12-31
    rate: "0.029"
    source: {label: BAnz}
`
	year := func(y string) string { return fmt.Sprintf(next, y, y) }
	for _, tc := range []struct {
		name, file, want string
	}{
		{"unknown field", strings.Replace(good, "rate: \"0.025\"", "rate: \"0.025\"\n    unit: rate", 1), "field unit not found"},
		{"another catalogue", strings.Replace(good, "catalog: social_insurance", "catalog: holidays", 1), `catalog "holidays"`},
		{"another schema", strings.Replace(good, "schema: 1", "schema: 2", 1), "schema 2"},
		{"version not a day", strings.Replace(good, "version: 2026-12-25", "version: v3", 1), `version: "v3"`},
		{"a percentage as a rate", strings.Replace(good, `rate: "0.025"`, `rate: "2.5"`, 1),
			"entry kv.zusatz_average 2025-01-01: rate"},
		{"no rate", strings.Replace(good, `rate: "0.025"`, `rate: ""`, 1), "rate"},
		{"mid-year validity", strings.Replace(good, "valid_from: 2025-01-01", "valid_from: 2025-07-01", 1), "one calendar year"},
		{"two years", strings.Replace(good, "valid_to: 2025-12-31", "valid_to: 2026-12-31", 1), "one calendar year"},
		{"no end", strings.Replace(good, "    valid_to: 2025-12-31\n", "", 1), "valid_to"},
		{"status", strings.Replace(good, "status: final", "status: done", 1), `status "done"`},
		{"no source", strings.Replace(good, `    source: {label: BAnz, url: "https://example.org/", verified: true, checked: 2026-11-22}
`, "", 1), "no source"},
		{"verified without url", strings.Replace(good, `url: "https://example.org/", `, "", 1), "verified source needs a url"},
		{"verified without day", strings.Replace(good, ", checked: 2026-11-22", "", 1), "checked day"},
		{"years out of order", good + year("2024"), "ascend"},
		{"a year twice", good + year("2025"), "do not repeat"},
		{"key", strings.Replace(good, "key: kv.zusatz_average", "key: KV", 1), `key "KV"`},
		{"no average", strings.Replace(good, "key: kv.zusatz_average", "key: kv.other", 1), "kv.zusatz_average missing"},
	} {
		_, err := load(fstest.MapFS{"health_insurance.yaml": {Data: []byte(tc.file)}})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.want)
			continue
		}
		if !strings.HasPrefix(err.Error(), "health_insurance.yaml: ") && tc.name != "no average" {
			t.Errorf("%s: %v does not name the file", tc.name, err)
		}
	}
	if _, err := load(fstest.MapFS{"a.yaml": {Data: []byte(good + year("2026"))}}); err != nil {
		t.Errorf("a second year: %v", err)
	}
	two := fstest.MapFS{"a.yaml": {Data: []byte(good)}, "b.yaml": {Data: []byte(good)}}
	if _, err := load(two); err == nil || !strings.Contains(err.Error(), "b.yaml: entry kv.zusatz_average: already in another file") {
		t.Errorf("an entry in two files: %v", err)
	}
	if _, err := load(fstest.MapFS{}); err == nil {
		t.Error("no file loaded")
	}
}
