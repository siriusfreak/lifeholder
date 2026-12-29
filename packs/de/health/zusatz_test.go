package health

import (
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	payde "github.com/siriusfreak/lifeholder/internal/payroll/port/de"
	socialinsurance "github.com/siriusfreak/lifeholder/packs/de/data/social_insurance"
)

func month(y int, m time.Month) time.Time { return time.Date(y, m, 1, 0, 0, 0, 0, time.UTC) }

// kvFor is the employee KV contribution DATEV prints for a base and a Zusatzbeitrag.
func kvFor(base, zusatz string) decimal.Decimal {
	rate := generalRate.Add(d(zusatz)).Div(two)
	return d(base).Mul(rate).Div(hundred).Round(2)
}

// slip is a payslip month above the Beitragsbemessungsgrenze (the household's usual case).
func slip(p time.Time, zusatz string) payport.KVContribution {
	bbg, _ := paramsFor(p.Year())
	return payport.KVContribution{PayslipID: uuid.New(), Period: p, Employer: "Muster GmbH", Gross: d("7400.00"),
		TaxableGross: d("7200.00"), Figures: deFigs{BAV: d("200.00"), KV: kvFor(bbg.KVBBGMonth.String(), zusatz)}.m()}
}

// deFigs are a payslip month's German figures as payroll fills them (zero: not printed); the module
// reads them through payroll/port/de.
type deFigs struct{ KV, RV, AV, BAV decimal.Decimal }

func (f deFigs) m() map[string]decimal.Decimal {
	out := map[string]decimal.Decimal{}
	for k, v := range map[string]decimal.Decimal{payde.KeyKV: f.KV, payde.KeyRV: f.RV, payde.KeyAV: f.AV, payde.KeyBAV: f.BAV} {
		if !v.IsZero() {
			out[k] = v
		}
	}
	return out
}

// rvFor is the employee RV contribution (9.3 %) of a base.
func rvFor(base string) decimal.Decimal { return d(base).Mul(d("0.093")).Round(2) }

func TestParamsTable(t *testing.T) {
	for _, tc := range []struct {
		year       int
		avg, kvBBG string
	}{{2025, "2.5", "5512.5"}, {2026, "2.9", "5812.5"}, {2027, "2.9", "6375"}} {
		p, known := paramsFor(tc.year)
		if !known || !p.AverageZusatz.Equal(d(tc.avg)) || !p.KVBBGMonth.Equal(d(tc.kvBBG)) {
			t.Errorf("%d: %+v", tc.year, p)
		}
	}
	if p, known := paramsFor(2031); known || p.Year != 2027 {
		t.Errorf("later year: %+v %v", p, known)
	}
	// The averages are the German pack's social insurance catalogue's (in % here, a fraction there).
	for _, p := range yearParams {
		z, exact := socialinsurance.ZusatzAverage(p.Year)
		if !exact || !p.AverageZusatz.Equal(z.Value.Mul(hundred)) {
			t.Errorf("%d: average %s, catalogue %s", p.Year, p.AverageZusatz, z.Value)
		}
	}
	if p, _ := paramsFor(2024); !p.AverageZusatz.Equal(d("1.7")) {
		t.Errorf("2024: %+v", p)
	}
}

func TestDeriveMonth(t *testing.T) {
	tests := []struct {
		name   string
		c      payport.KVContribution
		zusatz string
		base   string
		ok     bool
	}{
		{"above the BBG 2026", slip(month(2026, 3), "2.9"), "2.90", "5812.50", true},
		{"above the BBG 2025", slip(month(2025, 11), "2.45"), "2.45", "5512.50", true},
		{"below the BBG, base from RV", payport.KVContribution{Period: month(2026, 2), Gross: d("4500"),
			Figures: deFigs{BAV: d("200"), KV: kvFor("4300", "2.5"), RV: rvFor("4300")}.m()}, "2.50", "4300.00", true},
		{"below the BBG, base from AV", payport.KVContribution{Period: month(2026, 2), Gross: d("3900"),
			Figures: deFigs{KV: kvFor("3900", "3.29"), AV: d("3900").Mul(d("0.013")).Round(2)}.m()}, "3.29", "3900.00", true},
		{"tax-free Zuschläge in the gross, base from RV", payport.KVContribution{Period: month(2026, 2), Gross: d("4000"),
			Figures: deFigs{KV: d("341.60"), RV: rvFor("3904")}.m()}, "2.90", "3904.00", true},
		{"RV above the KV BBG", payport.KVContribution{Period: month(2026, 2), Gross: d("6500"),
			Figures: deFigs{KV: kvFor("5812.50", "2.45"), RV: rvFor("6500")}.m()}, "2.45", "5812.50", true},
		{"below the BBG without RV or AV: base unknown", payport.KVContribution{Period: month(2026, 2), Gross: d("3900"),
			Figures: deFigs{KV: kvFor("3900", "3.29")}.m()}, "", "", false},
		{"gross above the BBG but Steuer-Brutto below, no RV", payport.KVContribution{Period: month(2026, 2), Gross: d("6000"),
			TaxableGross: d("5600"), Figures: deFigs{KV: kvFor("5812.50", "2.9")}.m()}, "", "", false},
		{"private insurance subsidy", payport.KVContribution{Period: month(2026, 2), Gross: d("8000"),
			Figures: deFigs{KV: d("123.45")}.m()}, "", "", false},
		{"no contribution", payport.KVContribution{Period: month(2026, 2), Gross: d("8000")}, "", "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m, ok := deriveMonth(tc.c)
			if ok != tc.ok {
				t.Fatalf("ok = %v (%+v)", ok, m)
			}
			if ok && (m.Zusatz.StringFixed(2) != tc.zusatz || m.Base.Sub(d(tc.base)).Abs().GreaterThan(d("0.10"))) {
				t.Errorf("zusatz %s base %s", m.Zusatz.StringFixed(2), m.Base.StringFixed(2))
			}
		})
	}
}

func TestZusatzRiseTask(t *testing.T) {
	// 2025: 2.90 % all year (above the 2.5 % average); from January 2026 the insurer charges 3.30 %.
	var cs []payport.KVContribution
	for m := time.September; m <= time.December; m++ {
		cs = append(cs, slip(month(2025, m), "2.9"))
	}
	cs = append(cs, slip(month(2026, 1), "3.3"))
	st := zusatzStatus(cs)
	if !st.Rose || st.Previous == nil || !st.Previous.Equal(d("2.9")) || !st.Current.Zusatz.Equal(d("3.3")) {
		t.Fatalf("status %+v", st)
	}
	// 0.4 points / 2 × 5 812.50 € × 12 = 139.50 € → 140 €.
	if st.PerYearChange.String() != "140" || st.PerYearVsAverage.String() != "140" {
		t.Errorf("per year change %s vs average %s", st.PerYearChange, st.PerYearVsAverage)
	}
	today := time.Date(2026, 1, 28, 0, 0, 0, 0, time.UTC)
	key, title, notes, due, ok := zusatzTask(st, today, "ru")
	if !ok || key != "health.zusatz:2026:3.30" || due == nil || !due.Equal(time.Date(2026, 1, 31, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("task %q %v %v", key, due, ok)
	}
	for _, want := range []string{"2,90 % → 3,30 %"} {
		if !strings.Contains(title, want) {
			t.Errorf("title %q lacks %q", title, want)
		}
	}
	for _, want := range []string{"140\u00a0€", "31.01.2026", "31.03.2026", "Sonderkündigungsrecht", "не рекомендация"} {
		if !strings.Contains(notes, want) {
			t.Errorf("notes lack %q:\n%s", want, notes)
		}
	}
	_, title, notes, _, _ = zusatzTask(st, today, "en")
	if !strings.Contains(title, "2.90% → 3.30%") || !strings.Contains(notes, "€140") || !strings.Contains(notes, "not a recommendation") {
		t.Errorf("en %q\n%s", title, notes)
	}
	// Late payslip: the special right is over, the to-do has no due day but says when it ended.
	_, _, _, due, ok = zusatzTask(st, time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC), "en")
	if !ok || due != nil {
		t.Errorf("late: due %v ok %v", due, ok)
	}
	// An old payslip opens nothing.
	if _, _, _, _, ok := zusatzTask(st, time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC), "en"); ok {
		t.Error("stale payslip opened a to-do")
	}
}

func TestZusatzAboveAverageAndDecrease(t *testing.T) {
	today := time.Date(2026, 4, 20, 0, 0, 0, 0, time.UTC)
	above := zusatzStatus([]payport.KVContribution{slip(month(2026, 2), "3.1"), slip(month(2026, 3), "3.1")})
	key, title, _, due, ok := zusatzTask(above, today, "en")
	if !ok || key != "health.zusatz:2026:3.10" || due != nil || !strings.Contains(title, "above the average (2.90% in 2026)") {
		t.Errorf("above: %q %q %v %v", key, title, due, ok)
	}
	// 0.2 points / 2 × 5 812.50 × 12 = 69.75 → 70 €.
	if above.PerYearVsAverage.String() != "70" {
		t.Errorf("per year %s", above.PerYearVsAverage)
	}
	down := zusatzStatus([]payport.KVContribution{slip(month(2026, 2), "3.1"), slip(month(2026, 3), "2.6")})
	if _, _, _, _, ok := zusatzTask(down, today, "en"); ok || down.Rose {
		t.Error("a decrease below the average opened a to-do")
	}
	avg := zusatzStatus([]payport.KVContribution{slip(month(2026, 3), "2.9")})
	if _, _, _, _, ok := zusatzTask(avg, today, "en"); ok {
		t.Error("the average rate opened a to-do")
	}
}

func TestFormat(t *testing.T) {
	if got := eur(d("1234"), "ru"); got != "1\u00a0234\u00a0€" {
		t.Errorf("ru %q", got)
	}
	if got := eur(d("1234.5"), "en"); got != "€1,234.50" {
		t.Errorf("en %q", got)
	}
	if got := pct(d("2.9"), "ru"); got != "2,90 %" {
		t.Errorf("pct %q", got)
	}
}

// Regression (review finding 1): below the Beitragsbemessungsgrenze, with a KV base none of the gross
// figures names (tax- and SV-free Zuschläge, Jobticket in the Gesamt-Brutto), the rate is read from
// the RV base — never a wrong grid rate — and a steady 2.9 % over a year opens no "rise".
func TestDeriveMonthUncappedBaseNeverWrong(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	wrong, found := 0, 0
	for range 2000 {
		gross := decimal.NewFromInt(int64(2500 + rng.IntN(3000)))
		base := gross.Sub(decimal.NewFromInt(int64(20 + rng.IntN(151))))
		c := payport.KVContribution{Period: month(2026, 5), Gross: gross, Figures: deFigs{KV: kvFor(base.String(), "2.9")}.m()}
		if m, ok := deriveMonth(c); ok && !m.Zusatz.Equal(d("2.9")) {
			wrong++
		}
		c.Figures[payde.KeyRV] = rvFor(base.String())
		m, ok := deriveMonth(c)
		if !ok || !m.Zusatz.Equal(d("2.9")) {
			wrong++
			continue
		}
		found++
	}
	if wrong != 0 || found != 2000 {
		t.Fatalf("wrong %d found %d of 2000", wrong, found)
	}
	var cs []payport.KVContribution
	for m := time.January; m <= time.December; m++ {
		gross := decimal.NewFromInt(int64(3800 + rng.IntN(400)))
		base := gross.Sub(decimal.NewFromInt(int64(20 + rng.IntN(151)))).String()
		cs = append(cs, payport.KVContribution{Period: month(2026, m), Gross: gross,
			Figures: deFigs{KV: kvFor(base, "2.9"), RV: rvFor(base)}.m()})
	}
	st := zusatzStatus(cs)
	if st.Previous != nil || st.Rose || len(st.Months) != 12 {
		t.Fatalf("steady rate: %+v", st)
	}
	if _, _, _, _, ok := zusatzTask(st, time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC), "en"); ok {
		t.Error("steady average rate opened a to-do")
	}
}

// Regression (review finding 2): the on-start backfill in November finds the January rise in the
// payslips; it is no news any more and its Sonderkündigungsrecht ended in January — no to-do (the
// rate is the average). A rate above the average still opens one, without the expired deadline.
func TestZusatzOldRiseIsQuiet(t *testing.T) {
	today := time.Date(2026, 11, 21, 0, 0, 0, 0, time.UTC)
	run := func(newRate string) ZusatzStatus {
		cs := []payport.KVContribution{slip(month(2025, 12), "2.5")}
		for m := time.January; m <= time.October; m++ {
			cs = append(cs, slip(month(2026, m), newRate))
		}
		return zusatzStatus(cs)
	}
	st := run("2.9")
	if !st.Rose {
		t.Fatal("the status still shows the rise")
	}
	if key, _, _, _, ok := zusatzTask(st, today, "en"); ok {
		t.Errorf("old rise opened %q", key)
	}
	st = run("3.2")
	key, title, notes, due, ok := zusatzTask(st, today, "en")
	if !ok || key != "health.zusatz:2026:3.20" || due != nil || strings.Contains(title, "went up") ||
		strings.Contains(notes, "31 January 2026") || strings.Contains(notes, "Jan 31, 2026") || strings.Contains(notes, "Sonderkündigungsrecht") {
		t.Errorf("above average after an old rise: %q %q %v\n%s", key, title, due, notes)
	}
}
