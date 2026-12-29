package tax

import (
	"testing"

	"github.com/shopspring/decimal"
)

func mustParams(t *testing.T, year int) Params {
	t.Helper()
	p, ok := ParamsFor(year)
	if !ok {
		t.Fatalf("no params for %d", year)
	}
	return p
}

// Golden values of the §32a EStG tariff. The research report (reports/tax.md §2) gives the zone
// formulas and coefficients but no official BMF example values, so these were produced by an
// independent implementation of the same formulas (Python decimal, zvE and result floored to
// whole euros) and are cross-checked below by continuity at every zone boundary. Values at the
// Grundfreibetrag (0) and the splitting relation are exact by definition.
func TestTariffGolden(t *testing.T) {
	cases := []struct {
		year      int
		zvE       int64
		grund     int64
		splitting int64
	}{
		{2025, 0, 0, 0},
		{2025, 12096, 0, 0},
		{2025, 12348, 35, 0},
		{2025, 15000, 485, 0},
		{2025, 17443, 1015, 0},
		{2025, 20000, 1639, 0},
		{2025, 30000, 4303, 970},
		{2025, 40000, 7320, 3278},
		{2025, 50000, 10691, 5854},
		{2025, 68480, 17849, 11078},
		{2025, 80000, 22688, 14640},
		{2025, 100000, 31088, 21382},
		{2025, 277825, 105774, 94862},
		{2025, 300000, 115753, 104176},
		{2026, 0, 0, 0},
		{2026, 12348, 0, 0},
		{2026, 15000, 435, 0},
		{2026, 17799, 1034, 0},
		{2026, 20000, 1570, 0},
		{2026, 30000, 4217, 870},
		{2026, 40000, 7209, 3140},
		{2026, 50000, 10548, 5700},
		{2026, 69878, 18213, 11302},
		{2026, 80000, 22464, 14418},
		{2026, 100000, 30864, 21096},
		{2026, 277825, 105550, 94414},
		{2026, 300000, 115529, 103728},
	}
	for _, c := range cases {
		tr := mustParams(t, c.year).Tariff
		x := decimal.NewFromInt(c.zvE)
		if got := tr.Tax(x); !got.Equal(decimal.NewFromInt(c.grund)) {
			t.Errorf("%d Grundtarif(%d) = %s, want %d", c.year, c.zvE, got, c.grund)
		}
		if got := tr.Splitting(x); !got.Equal(decimal.NewFromInt(c.splitting)) {
			t.Errorf("%d Splitting(%d) = %s, want %d", c.year, c.zvE, got, c.splitting)
		}
	}
}

func TestTariffRounding(t *testing.T) {
	tr := mustParams(t, 2025).Tariff
	// zvE is floored before the formula: 40,000.99 is taxed like 40,000.
	if got := tr.Tax(dec("40000.99")); !got.Equal(decimal.NewFromInt(7320)) {
		t.Errorf("Tax(40000.99) = %s", got)
	}
	if got := tr.Tax(dec("-5000")); !got.IsZero() {
		t.Errorf("negative zvE taxed: %s", got)
	}
	// Splitting halves the whole-euro zvE and floors again: 80,001 → 2 × Tax(40,000).
	if got := tr.Splitting(dec("80001")); !got.Equal(decimal.NewFromInt(14640)) {
		t.Errorf("Splitting(80001) = %s", got)
	}
}

// The coefficients are continuous at the zone boundaries (within a euro of rounding): a typo in
// one coefficient shows up as a jump.
func TestTariffContinuity(t *testing.T) {
	for _, year := range SupportedYears() {
		tr := mustParams(t, year).Tariff
		for _, b := range []int64{tr.Zone2End, tr.Zone3End, tr.Zone4End} {
			lo, hi := tr.Tax(decimal.NewFromInt(b)), tr.Tax(decimal.NewFromInt(b+1))
			if d := hi.Sub(lo); d.IsNegative() || d.GreaterThan(decimal.NewFromInt(2)) {
				t.Errorf("%d: jump of %s at %d", year, d, b)
			}
		}
		// Monotonic over a wide range.
		prev := decimal.Zero
		for x := int64(0); x <= 400000; x += 997 {
			got := tr.Tax(decimal.NewFromInt(x))
			if got.LessThan(prev) {
				t.Fatalf("%d: tax falls at %d", year, x)
			}
			prev = got
		}
	}
}

func TestSoli(t *testing.T) {
	fg := dec("19950")
	cases := []struct {
		est, want string
	}{
		{"0", "0"},
		{"19950", "0"},
		{"20000", "5.95"},    // milder zone: 11.9 % of 50
		{"30000", "1195.95"}, // 11.9 % × 10,050 = 1,195.95 < 5.5 % × 30,000 = 1,650
		{"40000", "2200"},    // full 5.5 %
		{"100000", "5500"},   // full 5.5 %
		{"20000.40", "5.99"}, // cents truncated: 11.9 % × 50.40 = 5.9976
	}
	for _, c := range cases {
		if got := Soli(dec(c.est), fg); !got.Equal(dec(c.want)) {
			t.Errorf("Soli(%s) = %s, want %s", c.est, got, c.want)
		}
	}
	// Joint: twice the Freigrenze.
	if got := Soli(dec("39900"), fg.Mul(two)); !got.IsZero() {
		t.Errorf("joint Soli below 39,900 = %s", got)
	}
}

func TestChurchRate(t *testing.T) {
	for state, want := range map[string]string{"BY": "0.08", "BW": "0.08", "BE": "0.09", "NW": "0.09", "": "0.09"} {
		if got := ChurchRate(state); !got.Equal(dec(want)) {
			t.Errorf("ChurchRate(%q) = %s", state, got)
		}
	}
}

func TestMarginalRate(t *testing.T) {
	tr := mustParams(t, 2026).Tariff
	if got := tr.MarginalRate(dec("100000"), false); !got.Equal(dec("0.42")) {
		t.Errorf("marginal at 100k = %s", got)
	}
	if got := tr.MarginalRate(dec("10000"), false); !got.IsZero() {
		t.Errorf("marginal below Grundfreibetrag = %s", got)
	}
	// Splitting halves the income: 100k joint has the marginal rate of 50k single.
	joint, single := tr.MarginalRate(dec("100000"), true), tr.MarginalRate(dec("50000"), false)
	if joint.Sub(single).Abs().GreaterThan(dec("0.01")) {
		t.Errorf("joint marginal %s vs single(50k) %s", joint, single)
	}
}

func TestParamsAndDeadlines(t *testing.T) {
	if got := SupportedYears(); len(got) != 2 || got[0] != 2025 || got[1] != 2026 {
		t.Fatalf("years = %v", got)
	}
	p25, p26 := mustParams(t, 2025), mustParams(t, 2026)
	if !p25.EntfernungFirst20.Value.Equal(dec("0.30")) || !p26.EntfernungFirst20.Value.Equal(dec("0.38")) {
		t.Error("Entfernungspauschale rates")
	}
	if p25.UnionFeesOnTop || !p26.UnionFeesOnTop {
		t.Error("union fees on top only from 2026")
	}
	for _, p := range []Params{p25, p26} {
		for _, np := range p.List() {
			if np.Source.URL == "" || np.Source.Label == "" {
				t.Errorf("%d %s has no source", p.Year, np.Key)
			}
		}
	}
	want := map[DeadlineKind]string{
		DeadlineLossCertif: "2025-12-15",
		DeadlineFiling:     "2026-07-31",
		DeadlineAdvisor:    "2027-03-01", // 28.02.2027 is a Sunday (§108 Abs. 3 AO)
		DeadlineVoluntary:  "2029-12-31",
	}
	for _, d := range Deadlines(2025) {
		if got := date(d.Due); got != want[d.Kind] {
			t.Errorf("2025 %s = %s, want %s", d.Kind, got, want[d.Kind])
		}
	}
	for _, d := range Deadlines(2026) {
		// 31.07.2027 is a Saturday: the deadline moves to Monday (§108 Abs. 3 AO).
		if d.Kind == DeadlineFiling && date(d.Due) != "2027-08-02" {
			t.Errorf("2026 filing = %s", date(d.Due))
		}
	}
}
