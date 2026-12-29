package rent

import (
	"strings"
	"testing"

	"time"

	"github.com/shopspring/decimal"
)

const sampleStatement = `Betriebskostenabrechnung 2024
Abrechnungszeitraum 01.01.2024 - 31.12.2024
Ihre Wohnfläche: 70,00 m²
Kostenart              Gesamtkosten   Schlüssel        Ihr Anteil
Grundsteuer            12.345,67 €    70/1.500 m²      288,00 €
Wasserversorgung        4.000,00 €    Personen          210,00 €
Entwässerung Schmutzwasser 3.000,00 € 70/1.500 m²      150,00 €
Müllbeseitigung BSR     2.500,00 €    70/1.500 m²      180,00 €
Hausreinigung           3.100,00 €    70/1.500 m²      160,00 €
Gartenpflege            1.000,00 €    70/1.500 m²       90,00 €
Kabelfernsehen          2.200,00 €    Wohneinheiten     96,00 €
Verwaltungskosten       1.800,00 €    Wohneinheiten     60,00 €
Gebäudeversicherung     5.000,00 €    70/1.500 m²      240,00 €
Heizkosten nach Wohnfläche 30.000,00 € 70/1.500 m²   1.400,00 €
Summe                                                 2.874,00 €
Vorauszahlungen                                       2.640,00 €
Nachzahlung                                             234,00 €
`

func dayPtr(t time.Time) *time.Time { return &t }

func TestParseCostLines(t *testing.T) {
	ls := de.ParseCostLines(sampleStatement)
	got := map[string]string{}
	for _, l := range ls {
		got[l.Cat] = l.Amount.StringFixed(2)
	}
	want := map[string]string{CatGrundsteuer: "288.00", CatWasser: "210.00", CatEntwaesserung: "150.00", CatStrasse: "",
		CatMuell: "180.00", CatReinigung: "160.00", CatGarten: "90.00", CatAntenne: "96.00", CatVerwaltung: "60.00",
		CatVersicherung: "240.00", CatHeizung: "1400.00"}
	for cat, amt := range want {
		if amt == "" {
			if _, ok := got[cat]; ok {
				t.Errorf("%s should not be there", cat)
			}
			continue
		}
		if got[cat] != amt {
			t.Errorf("%s = %q, want %s (lines %+v)", cat, got[cat], amt, ls)
		}
	}
	if len(ls) != 10 {
		t.Errorf("lines %d: %+v", len(ls), ls)
	}
	if mode, _ := de.DetectHeating(sampleStatement); mode != HeatFlat {
		t.Errorf("heating mode %s", mode)
	}
	if mode, remote := de.DetectHeating("Heizkostenabrechnung\nVerbrauchskosten 70 %\nFunkablesung der Heizkostenverteiler"); mode != HeatConsumption || remote != Yes {
		t.Errorf("consumption: %s %s", mode, remote)
	}
	if mode, _ := de.DetectHeating("Grundsteuer 100,00"); mode != HeatUnknown {
		t.Errorf("no heating: %s", mode)
	}
	for label, cat := range map[string]string{"Warmwasser": CatWarmwasser, "Wartung Heizung": CatHeizSonstige,
		"Straßenreinigung": CatStrasse, "Allgemeinstrom": CatBeleuchtung, "Aufzug": CatAufzug, "Reparatur Tür": CatInstandhaltung,
		"Rauchwarnmelder Miete": CatSonstige, "Hausmeister": CatHauswart, "Winterdienst": CatWinterdienst, "foo": CatUnknown} {
		if got := de.ClassifyLine(label); got != cat {
			t.Errorf("%s → %s, want %s", label, got, cat)
		}
	}
}

func TestCheckStatement(t *testing.T) {
	st := Statement{PeriodFrom: dayPtr(day("2024-01-01")), PeriodTo: dayPtr(day("2024-12-31")),
		ReceivedOn: dayPtr(day("2025-09-15")), Lines: de.ParseCostLines(sampleStatement), HeatingMode: HeatFlat}
	c := de.CheckStatement(st, CityBerlin, dp("70"))
	if c.Months != 12 || !c.Total.Equal(decimal.RequireFromString("2874")) {
		t.Fatalf("months %d total %s", c.Months, c.Total)
	}
	flags := map[string]string{}
	for _, cc := range c.Cats {
		flags[cc.Cat] = cc.Flag
	}
	// Grundsteuer 288 / 70 / 12 = 0.34 €/m² (mean 0.27, upper 0.46): above average.
	if flags[CatGrundsteuer] != FlagAboveAvg || flags[CatVerwaltung] != FlagNotAllowed || flags[CatAntenne] != FlagCableAfter {
		t.Errorf("flags %v", flags)
	}
	// Versicherung 240 / 840 = 0.29 (mean 0.30): fine. Heizung 1400 / 840 = 1.67 (mean 1.13, upper 1.82): above average.
	if flags[CatVersicherung] != "" || flags[CatHeizung] != FlagAboveAvg {
		t.Errorf("flags %v", flags)
	}
	if !c.HeatCut.Equal(decimal.NewFromInt(210)) || !c.HeatCutPct.Equal(decimal.NewFromInt(15)) || c.HeatCutMaybe {
		t.Errorf("heat cut %s %s%%", c.HeatCut, c.HeatCutPct)
	}
	if !c.NotAllowed.Equal(decimal.NewFromInt(60)) || c.ObjectionBy == nil || !c.ObjectionBy.Equal(day("2026-09-15")) {
		t.Errorf("not allowed %s objection %v", c.NotAllowed, c.ObjectionBy)
	}
	eqAmt(t, "cold", c.ColdPerM2, "1.68") // (2874 - 1400 - 60) / 840
	// Not remotely readable meters, a 2024 period: 3 %, only if installed from 01.12.2021 on.
	st.HeatingMode, st.RemoteReadable = HeatConsumption, No
	c = de.CheckStatement(st, CityBerlin, dp("70"))
	if !c.HeatCut.Equal(decimal.NewFromInt(42)) || !c.HeatCutMaybe {
		t.Errorf("3%%: %s maybe %v", c.HeatCut, c.HeatCutMaybe)
	}
	// Elsewhere the DMB means (Wasser and Entwässerung together: (210 + 150) / 840 = 0.43 > 0.29).
	st.RemoteReadable = Unknown
	c = de.CheckStatement(st, CityOther, dp("70"))
	for _, cc := range c.Cats {
		if cc.Cat == CatWasser && (cc.Flag != FlagAboveAvg || !cc.PerM2Month.Equal(decimal.RequireFromString("0.43"))) {
			t.Errorf("DMB water %+v", cc)
		}
		if cc.Cat == CatEntwaesserung && cc.Mean != nil {
			t.Errorf("compared under Wasser: %+v", cc)
		}
	}
	if !c.HeatCut.IsZero() || !strings.Contains(c.Benchmark, "Mieterbund") {
		t.Errorf("other: %s %s", c.HeatCut, c.Benchmark)
	}
	// Without an area there is no per-m² comparison.
	c = de.CheckStatement(Statement{Lines: []CostLine{{Cat: CatGrundsteuer, Amount: decimal.NewFromInt(500)}}}, CityBerlin, nil)
	if c.Cats[0].PerM2Month != nil || c.Cats[0].Flag != "" {
		t.Errorf("no area: %+v", c.Cats[0])
	}
}

func TestMonthsOf(t *testing.T) {
	for _, c := range []struct {
		from, to string
		n        int
	}{{"2024-01-01", "2024-12-31", 12}, {"2024-03-15", "2025-03-14", 12}, {"2024-07-01", "2024-12-31", 6}} {
		from, to := day(c.from), day(c.to)
		if got := monthsOf(&from, &to); got != c.n {
			t.Errorf("%s–%s: %d, want %d", c.from, c.to, got, c.n)
		}
	}
	if monthsOf(nil, nil) != 12 {
		t.Error("default 12")
	}
}

// §2 Nr. 15 a–c BetrKV: after 30.06.2024 only the cable TV user fees / broadband basic fees end;
// antenna electricity and checks and the fibre §72 TKG Bereitstellungsentgelt stay chargeable.
func TestCableAfterOnlyFees(t *testing.T) {
	period := func(ls ...CostLine) Statement {
		return Statement{PeriodFrom: dayPtr(day("2025-01-01")), PeriodTo: dayPtr(day("2025-12-31")),
			ReceivedOn: dayPtr(day("2026-05-01")), Lines: ls}
	}
	line := func(label, amt string) CostLine {
		return CostLine{Cat: de.ClassifyLine(label), Label: label, Amount: decimal.RequireFromString(amt)}
	}
	st := period(line("Betriebsstrom Gemeinschaftsantenne", "12.00"), line("Glasfaser Bereitstellungsentgelt (Breitband)", "60.00"))
	for _, l := range st.Lines {
		if l.Cat != CatAntenne {
			t.Fatalf("%s → %s", l.Label, l.Cat)
		}
	}
	c := de.CheckStatement(st, CityBerlin, dp("70"))
	if c.HasFlag(FlagCableAfter) {
		t.Errorf("chargeable antenna lines flagged: %v", c.Flags)
	}
	if lt, err := de.ObjectionLetter(letterLease(), st, c, day("2026-05-10"), "ru"); err == nil && strings.Contains(lt.Body, "Kabelfernsehen") {
		t.Errorf("letter objects to chargeable lines: %s", lt.Body)
	}
	st = period(line("Betriebsstrom Gemeinschaftsantenne", "12.00"), line("Kabelfernsehen Nutzungsentgelt", "96.00"))
	c = de.CheckStatement(st, CityBerlin, dp("70"))
	if !c.HasFlag(FlagCableAfter) {
		t.Fatalf("cable fee not flagged: %v", c.Flags)
	}
	lt, err := de.ObjectionLetter(letterLease(), st, c, day("2026-05-10"), "ru")
	if err != nil || !strings.Contains(lt.Body, "„Kabelfernsehen Nutzungsentgelt“ (96,00 €)") || strings.Contains(lt.Body, "Betriebsstrom Gemeinschaftsantenne") {
		t.Errorf("letter: %v %s", err, lt.Body)
	}
}
