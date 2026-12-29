package inventory

import (
	"slices"
	"strings"
	"testing"

	"github.com/shopspring/decimal"
)

// check is the German check under test.
var check Check

func dec(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func decp(s string) *decimal.Decimal { d := dec(s); return &d }

func codes(a Assessment) []string {
	var out []string
	for _, f := range a.Findings {
		out = append(out, f.Code)
	}
	return out
}

func TestAssess(t *testing.T) {
	base := func() HausratSettings {
		s := HausratSettings{PerM2: DefaultPerM2, ValuablesCapPct: DefaultValuablesCap}
		s.Configured = true
		return s
	}
	tot := func(total, valuables string) Totals {
		return Totals{ItemsCount: 3, HouseholdTotal: dec(total), HouseholdValuables: dec(valuables)}
	}
	t.Run("no sum", func(t *testing.T) {
		a := check.Assess(base(), tot("12000", "0"))
		if got := codes(a); !slices.Equal(got, []string{FindNoSum, FindNoArea}) {
			t.Fatalf("codes %v", got)
		}
		if a.Suggested == nil || !a.Suggested.Equal(dec("12000")) {
			t.Errorf("suggested %v", a.Suggested)
		}
		if len(a.Actionable()) != 0 {
			t.Error("no sum must not open a to-do")
		}
	})
	t.Run("underinsured against the items", func(t *testing.T) {
		s := base()
		s.InsuredSum = decp("30000")
		s.LivingArea = decp("80")
		a := check.Assess(s, tot("40000", "0"))
		got := codes(a)
		// 80 m² × 650 = 52 000 > 30 000 and the items are worth 40 000.
		if !slices.Equal(got, []string{FindBelowItems, FindBelowRule}) {
			t.Fatalf("codes %v", got)
		}
		if !a.Ratio.Equal(dec("0.75")) {
			t.Errorf("ratio %s", a.Ratio)
		}
		if !a.Recommended.Equal(dec("52000")) || !a.Suggested.Equal(dec("52000")) {
			t.Errorf("recommended %s suggested %s", a.Recommended, a.Suggested)
		}
		if act := a.Actionable(); len(act) != 2 || act[0].Code != FindBelowItems || act[1].Code != FindBelowRule {
			t.Errorf("actionable %+v", act)
		}
	})
	t.Run("verzicht void below 650 per m2", func(t *testing.T) {
		s := base()
		s.InsuredSum = decp("50000")
		s.LivingArea = decp("80")
		s.Verzicht = true
		a := check.Assess(s, tot("20000", "0"))
		if got := codes(a); !slices.Equal(got, []string{FindVerzichtVoid}) {
			t.Fatalf("codes %v", got)
		}
	})
	// Review #2: a valid waiver (sum ≥ area × 650) keeps §75 VVG away: no ratio, no «86 % of any
	// claim», no request to add a waiver the policy already has; only the total-loss cap remains.
	t.Run("below items with a valid verzicht", func(t *testing.T) {
		s := base()
		s.InsuredSum = decp("60000")
		s.LivingArea = decp("80") // 52 000
		s.Verzicht = true
		a := check.Assess(s, tot("70000", "0"))
		if got := codes(a); !slices.Equal(got, []string{FindBelowItemsWaived}) {
			t.Fatalf("codes %v", got)
		}
		if a.Ratio != nil || a.Findings[0].Severity != SevWarning {
			t.Errorf("ratio %v severity %s", a.Ratio, a.Findings[0].Severity)
		}
		for _, loc := range []string{"ru", "en"} {
			_, notes := check.TaskText(s, tot("70000", "0"), a, loc)
			if strings.Contains(notes, "%") || strings.Contains(notes, "§75") || strings.Contains(notes, "Unterversicherungsverzicht;") ||
				strings.Contains(notes, "include the Unterversicherungsverzicht") || strings.Contains(notes, "включить Unterversicherungsverzicht") {
				t.Errorf("%s notes %q", loc, notes)
			}
		}
		// Without the waiver the same numbers are critical with the §75 share.
		s.Verzicht = false
		a = check.Assess(s, tot("70000", "0"))
		if got := codes(a); !slices.Equal(got, []string{FindBelowItems, FindAskVerzicht}) || a.Ratio == nil {
			t.Fatalf("no verzicht: codes %v ratio %v", got, a.Ratio)
		}
	})
	t.Run("fine, ask for verzicht", func(t *testing.T) {
		s := base()
		s.InsuredSum = decp("60000")
		s.LivingArea = decp("80")
		a := check.Assess(s, tot("20000", "1000"))
		if got := codes(a); !slices.Equal(got, []string{FindOK, FindAskVerzicht}) {
			t.Fatalf("codes %v", got)
		}
		s.Verzicht = true
		if got := codes(check.Assess(s, tot("20000", "1000"))); !slices.Equal(got, []string{FindOK}) {
			t.Fatalf("codes with verzicht %v", got)
		}
	})
	t.Run("valuables cap", func(t *testing.T) {
		s := base()
		s.InsuredSum = decp("60000")
		s.LivingArea = decp("80")
		s.Verzicht = true
		a := check.Assess(s, tot("30000", "15000")) // cap 20 % = 12 000
		if got := codes(a); !slices.Equal(got, []string{FindValuablesCap}) {
			t.Fatalf("codes %v", got)
		}
		f := a.Findings[0]
		if !f.Limit.Equal(dec("12000")) || !f.Amount.Equal(dec("15000")) {
			t.Errorf("finding %+v", f)
		}
	})
	t.Run("private amounts count", func(t *testing.T) {
		s := base()
		s.InsuredSum = decp("30000")
		tt := tot("20000", "0")
		tt.SharedPrivateTotal = dec("15000")
		if got := codes(check.Assess(s, tt)); !slices.Contains(got, FindBelowItems) {
			t.Fatalf("codes %v", got)
		}
	})
}

func TestTaskText(t *testing.T) {
	s := HausratSettings{PerM2: DefaultPerM2, ValuablesCapPct: DefaultValuablesCap}
	s.InsuredSum = decp("30000")
	s.LivingArea = decp("80")
	tt := Totals{HouseholdTotal: dec("40000")}
	a := check.Assess(s, tt)
	for _, loc := range []string{"ru", "en"} {
		title, notes := check.TaskText(s, tt, a, loc)
		if !strings.Contains(title, "Hausrat") || !strings.Contains(notes, "§75 VVG") || !strings.Contains(notes, "Unterversicherungsverzicht") {
			t.Errorf("%s: %q / %q", loc, title, notes)
		}
	}
	if title, _ := check.TaskText(s, tt, a, "ru"); title != "Hausrat: сумма 30 000 € ниже стоимости вещей 40 000 €" {
		t.Errorf("ru title %q", title)
	}
	if title, _ := check.TaskText(s, tt, a, "en"); title != "Hausrat: sum €30,000 below the items' value €40,000" {
		t.Errorf("en title %q", title)
	}
}

func TestParseDocuments(t *testing.T) {
	cases := []struct {
		text string
		sum  string
	}{
		{"Versicherungsschein Hausrat\nVersicherungssumme: 65.000,00 EUR\nBeitrag 120,00 €", "65000"},
		{"Die Versicherungssumme beträgt 52 000 €.", "52000"},
		{"Versicherungssumme EUR 48 500", "48500"},
		{"Versicherungssumme 1.200 € (Fahrrad)\nVersicherungssumme Hausrat 70000 €", "70000"},
		{"Kein Betrag hier", ""},
	}
	for _, c := range cases {
		got := check.ReadInsuredSum(c.text)
		if (got == nil) != (c.sum == "") || (got != nil && !got.Equal(dec(c.sum))) {
			t.Errorf("%q: %v, want %s", c.text, got, c.sum)
		}
	}
	areas := []struct {
		text, area string
	}{
		{"§1 Mietsache: Wohnung im 2. OG, Wohnfläche ca. 78,5 m²", "78.5"},
		{"Wohnflaeche: 64 qm", "64"},
		{"Die Wohnfläche beträgt 102 Quadratmeter", "102"},
		{"Wohnfläche 3 m²", ""},
	}
	for _, c := range areas {
		got := check.ReadLivingArea(c.text)
		if (got == nil) != (c.area == "") || (got != nil && !got.Equal(dec(c.area))) {
			t.Errorf("%q: %v, want %s", c.text, got, c.area)
		}
	}
	if !check.IsPolicy("Hausratversicherung Premium") || check.IsPolicy("Haftpflicht") {
		t.Error("IsPolicy")
	}
}
