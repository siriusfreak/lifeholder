package rent

import (
	"errors"
	"strings"
	"testing"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes/rentlaw"
)

func TestEurDE(t *testing.T) {
	for in, want := range map[string]string{"1234.5": "1.234,50 €", "920": "920,00 €", "-12.3": "-12,30 €", "1000000": "1.000.000,00 €"} {
		if got := eurDE(decimal.RequireFromString(in)); got != want {
			t.Errorf("%s → %s, want %s", in, got, want)
		}
	}
}

func letterLease() Lease {
	l := berlinLease(step("2022-03-01", "800", StepStart), step("2024-06-01", "880", Step558))
	l.TenantNames, l.PropertyAddress = "Anna Muster, Boris Muster", "Musterstraße 1, 10115 Berlin"
	l.Landlord, l.LandlordAddress = "Hausverwaltung Muster GmbH", "Postfach 1, 10117 Berlin"
	l.MS = Mietspiegel{Edition: "Berliner Mietspiegel 2026", Field: "H4", Mid: dp("13.50"), Upper: dp("15.90")}
	return l
}

func TestRequestLetters(t *testing.T) {
	l := letterLease()
	r := Request{Kind: Req558, ReceivedOn: day("2025-11-20"), LetterDate: dayPtr(day("2025-11-17")),
		RequestedRent: decimal.RequireFromString("960")}
	c := de.CheckRequest(l, r)
	today := day("2025-12-01")
	rej, err := de.RequestLetter(LetterReject, l, r, c, today, "ru")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Anna Muster, Boris Muster", "Hausverwaltung Muster GmbH", "Berlin, den 01.12.2025",
		"vom 17.11.2025, zugegangen am 20.11.2025", "Wir stimmen der Erhöhung nicht zu", "Kappungsgrenze",
		"Kappungsgrenzen-Verordnung des Landes Berlin", "920,00 €", "Berliner Mietspiegel 2026 (Feld H4)", "945,00 €",
		"13,71 €/m²", "(70 m²) 13,50 €/m²",
		"Mit freundlichen Grüßen"} {
		if !strings.Contains(rej.Body, want) {
			t.Errorf("refusal lacks %q:\n%s", want, rej.Body)
		}
	}
	if !strings.Contains(rej.Explanation, "31.01.2026") || !strings.Contains(rej.Explanation, "§561") {
		t.Errorf("explanation: %s", rej.Explanation)
	}
	part, err := de.RequestLetter(LetterPartial, l, r, c, today, "en")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(part.Body, "teilweise zu, und zwar auf eine Nettokaltmiete von 920,00 € monatlich ab dem 01.02.2026") ||
		!strings.Contains(part.Explanation, "Partial consent") {
		t.Errorf("partial:\n%s\n%s", part.Body, part.Explanation)
	}
	agree, err := de.RequestLetter(LetterAgree, l, r, c, today, "ru")
	if err != nil || !strings.Contains(agree.Body, "von 880,00 € auf 960,00 € monatlich ab dem 01.02.2026 zu") {
		t.Errorf("agree %v:\n%s", err, agree.Body)
	}
	// Nothing to cut: no partial consent.
	r.RequestedRent = decimal.RequireFromString("900")
	if _, err := de.RequestLetter(LetterPartial, l, r, de.CheckRequest(l, r), today, "ru"); !errors.Is(err, rentlaw.ErrInvalid) {
		t.Errorf("partial without a cut: %v", err)
	}
	if _, err := de.RequestLetter("nope", l, r, de.CheckRequest(l, r), today, "ru"); !errors.Is(err, rentlaw.ErrInvalid) {
		t.Errorf("unknown kind: %v", err)
	}
	// A void request names the Sperrfrist.
	r = Request{Kind: Req558, ReceivedOn: day("2025-03-01"), RequestedRent: decimal.RequireFromString("900")}
	rej, _ = de.RequestLetter(LetterReject, l, r, de.CheckRequest(l, r), today, "ru")
	if !strings.Contains(rej.Body, "§ 558 Abs. 1 Satz 2 BGB") || !strings.Contains(rej.Body, "unwirksam") {
		t.Errorf("sperrfrist:\n%s", rej.Body)
	}
	// Placeholders when the names are missing.
	l.TenantNames = ""
	rej, _ = de.RequestLetter(LetterReject, l, r, de.CheckRequest(l, r), today, "ru")
	if !strings.Contains(rej.Body, "[Ihre Namen]") {
		t.Error("placeholder")
	}
}

func TestIndexLetter(t *testing.T) {
	l := letterLease()
	l.RentKind = KindIndex
	l.Steps = []Step{step("2023-01-01", "950", StepStart), step("2025-06-01", "1000", Step557b)}
	r := Request{Kind: Req557b, ReceivedOn: day("2026-07-10"), RequestedRent: decimal.RequireFromString("1060"),
		IndexOld: dp("110"), IndexNew: dp("115.5")}
	lt, err := de.RequestLetter(LetterIndex, l, r, de.CheckRequest(l, r), day("2026-07-12"), "en")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(lt.Body, "Verbraucherpreisindex") || !strings.Contains(lt.Body, "1.050,00 € ab dem 01.09.2026 werden wir zahlen") {
		t.Errorf("index letter:\n%s", lt.Body)
	}
}

func TestRuegeAndObjectionLetters(t *testing.T) {
	l := Lease{City: CityBerlin, AreaM2: dp("60"), StartOn: dayPtr(day("2023-04-01")), StartRef: dp("10.00"),
		TenantNames: "Anna Muster", MS: Mietspiegel{Edition: "Berliner Mietspiegel 2023"},
		Steps: []Step{step("2023-04-01", "750", StepStart)}}
	today := day("2025-01-10")
	lt, err := de.RuegeLetter(l, de.CheckStart(l, today), today, "ru")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"§ 556g Abs. 2 BGB", "01.04.2023", "750,00 €", "660,00 €", "90,00 €", "seit Beginn des Mietverhältnisses", "§ 556g Abs. 3 BGB"} {
		if !strings.Contains(lt.Body, want) {
			t.Errorf("Rüge lacks %q:\n%s", want, lt.Body)
		}
	}
	late := day("2026-02-01")
	if lt, _ = de.RuegeLetter(l, de.CheckStart(l, late), late, "en"); !strings.Contains(lt.Body, "ab Zugang dieser Rüge") {
		t.Errorf("late Rüge:\n%s", lt.Body)
	}
	l.StartRef = dp("13")
	if _, err := de.RuegeLetter(l, de.CheckStart(l, today), today, "ru"); !errors.Is(err, rentlaw.ErrInvalid) {
		t.Errorf("no excess: %v", err)
	}

	st := Statement{PeriodFrom: dayPtr(day("2024-01-01")), PeriodTo: dayPtr(day("2024-12-31")), ReceivedOn: dayPtr(day("2025-09-15")),
		Lines: de.ParseCostLines(sampleStatement), HeatingMode: HeatFlat}
	ll := letterLease()
	ob, err := de.ObjectionLetter(ll, st, de.CheckStatement(st, CityBerlin, dp("70")), day("2025-10-01"), "ru")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"01.01.2024 bis 31.12.2024", "§ 12 Abs. 1 Satz 1 HeizkostenV um 15 Prozent, also um 210,00 €",
		"§ 1 Abs. 2 BetrKV", "30. Juni 2024", "§ 556 Abs. 3 Satz 5 BGB"} {
		if !strings.Contains(ob.Body, want) {
			t.Errorf("objection lacks %q:\n%s", want, ob.Body)
		}
	}
	if !strings.Contains(ob.Explanation, "15.09.2026") {
		t.Errorf("explanation %s", ob.Explanation)
	}
	if _, err := de.ObjectionLetter(ll, Statement{}, de.CheckStatement(Statement{}, CityBerlin, nil), today, "ru"); !errors.Is(err, rentlaw.ErrInvalid) {
		t.Errorf("nothing to object: %v", err)
	}
}
