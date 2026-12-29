package payroll

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

// datevPayslip is a synthetic text layer in the DATEV "Abrechnung der Brutto/Netto-Bezüge" layout
// (header with tax data, wage types with St/SV/GB markers, statutory deductions, net, payout and
// the year-to-date block that repeats the labels).
const datevPayslip = `Muster Software GmbH · Hauptstraße 1 · 10115 Berlin

Herrn
Max Mustermann
Beispielweg 5
12345 Musterstadt

Abrechnung der Brutto/Netto-Bezüge für Oktober 2026

Pers.-Nr. 00123   Geb.-Datum 01.01.1990   Eintritt 01. April 2021
StKl 3   Faktor   Ki.Frbtr. 1,0   Konf. ev   SV-Nr. 12 010190 M 123
Steuer-ID 12 345 678 901   KK Beispiel BKK   BGRS 1111   KV-Zus. 2,90 %

Lohnart Bezeichnung                         Betrag  St SV GB
2000    Gehalt                            6.250,00  L  L  J
2100    Firmenwagen 1% Regelung             420,00  L  L  J
2300    Jobticket geldw. Vorteil             58,00  L  L  J
3100    Entgeltumwandlung bAV               200,00- L  L  J

Gesamt-Brutto                             6.528,00
Steuer-Brutto                             6.328,00
KV-Brutto  5.512,50   RV-Brutto  6.328,00

Lohnsteuer                                1.051,25
Solidaritätszuschlag                          0,00
Kirchensteuer                                84,10
Krankenversicherung                         482,34
Rentenversicherung                          588,50
Arbeitslosenversicherung                     82,26
Pflegeversicherung                          115,77
Netto-Verdienst                           4.123,78
Firmenwagen 1% Regelung                     420,00-
Jobticket geldw. Vorteil                     58,00-
Auszahlungsbetrag                         3.645,78

Jahreswerte
Steuer-Brutto  60.912,00   Lohnsteuer  10.120,40
Lohnsteuer                               10.120,40
Netto-Verdienst                          40.001,00
`

// transcribed is the same kind of payslip as an LLM transcription renders it: table pipes,
// numeric period, a Faktor, codes before deduction labels and minus signs in front.
const transcribed = `| Arbeitgeber: Beispiel AG |
| Abrechnungsmonat: 03/2025 |
| Steuerklasse: IV | Faktor 0,912 |
| 1000 | Gehalt | 4.000,00 |
| Gesamtbrutto | 4.000,00 |
| /550 Lohnsteuer | 512,08 |
| /551 Solidaritätszuschlag | 0,00 |
| KV-Beitrag | 326,00 |
| RV-Beitrag | 372,00 |
| AV-Beitrag | 52,00 |
| PV-Beitrag | 72,00 |
| Nettoverdienst | 2.665,92 |
| Überweisung | -2.665,92 |`

const certificate = `Ausdruck der elektronischen Lohnsteuerbescheinigung für 2025
Muster Software GmbH, Hauptstraße 1, 10115 Berlin
Identifikationsnummer 12 345 678 901
1. Dauer des Dienstverhältnisses 01.01.-31.12.2025
2. Zeiträume ohne Anspruch auf Arbeitslohn Anzahl "U" 0
3. Bruttoarbeitslohn einschl. Sachbezüge ohne 9. und 10. 74.400,00
4. Einbehaltene Lohnsteuer von 3. 12.380,50
5. Einbehaltener Solidaritätszuschlag von 3. 0,00
6. Einbehaltene Kirchensteuer des Arbeitnehmers von 3. 990,44
7. Einbehaltene Kirchensteuer des Ehegatten von 3. (nur bei Konfessionsverschiedenheit) 0,00
15. Kurzarbeitergeld, Zuschuss zum Mutterschaftsgeld 0,00
17. Steuerfreie Arbeitgeberleistungen für Fahrten zwischen Wohnung und erster Tätigkeitsstätte 696,00
22. Arbeitgeberanteil a) zur gesetzlichen Rentenversicherung 6.919,20
23. Arbeitnehmeranteil a) zur gesetzlichen Rentenversicherung 6.919,20
25. Arbeitnehmerbeiträge zur gesetzlichen Krankenversicherung 5.812,20
26. Arbeitnehmerbeiträge zur sozialen Pflegeversicherung 1.338,00
27. Arbeitnehmerbeiträge zur Arbeitslosenversicherung 967,20
`

func d(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func eq(p *decimal.Decimal, want string) bool { return p != nil && p.Equal(d(want)) }

func TestDetect(t *testing.T) {
	tests := []struct {
		name, text, docType string
		want                Kind
	}{
		{"datev payslip", datevPayslip, "", KindPayslip},
		{"transcribed payslip", transcribed, "", KindPayslip},
		{"certificate", certificate, "", KindCertificate},
		{"doc type hint", "Lohnabrechnung März", "payslip", KindPayslip},
		{"invoice", "Rechnung Nr. 4711\nGesamtbetrag 119,00", "invoice", KindNone},
		{"empty with hint", "", "payslip", KindNone},
	}
	for _, tc := range tests {
		if got := Detect(tc.text, tc.docType); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestParsePayslip(t *testing.T) {
	p, err := ParsePayslip(datevPayslip)
	if err != nil {
		t.Fatal(err)
	}
	if p.Employer != "Muster Software GmbH" || !p.Period.Equal(time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)) || p.Currency != "EUR" {
		t.Errorf("head = %q %v", p.Employer, p.Period)
	}
	if !p.Gross.Equal(d("6528")) || !p.Net.Equal(d("4123.78")) || !eq(p.Payout, "3645.78") || !eq(p.TaxGross, "6328") {
		t.Errorf("totals = %s %s %v %v", p.Gross, p.Net, p.Payout, p.TaxGross)
	}
	// The year-to-date block must not overwrite the month's Lohnsteuer.
	if !eq(p.Lohnsteuer, "1051.25") || !eq(p.Soli, "0") || !eq(p.Kirchensteuer, "84.10") {
		t.Errorf("taxes = %v %v %v", p.Lohnsteuer, p.Soli, p.Kirchensteuer)
	}
	if !eq(p.KV, "482.34") || !eq(p.RV, "588.50") || !eq(p.AV, "82.26") || !eq(p.PV, "115.77") {
		t.Errorf("sv = %v %v %v %v", p.KV, p.RV, p.AV, p.PV)
	}
	if p.TaxClass != 3 || p.Faktor != nil || !eq(p.BAV, "200") {
		t.Errorf("class %d faktor %v bav %v", p.TaxClass, p.Faktor, p.BAV)
	}
	if len(p.Benefits) != 2 || p.Benefits[0].Code != "2100" || !p.Benefits[0].Amount.Equal(d("420")) || p.Benefits[1].Label != "Jobticket geldw. Vorteil" {
		t.Errorf("benefits = %+v", p.Benefits)
	}

	p, err = ParsePayslip(transcribed)
	if err != nil {
		t.Fatal(err)
	}
	if p.Employer != "Beispiel AG" || !p.Period.Equal(time.Date(2025, 3, 1, 0, 0, 0, 0, time.UTC)) || p.TaxClass != 4 || !eq(p.Faktor, "0.912") {
		t.Errorf("transcribed head = %+v", p)
	}
	if !p.Gross.Equal(d("4000")) || !eq(p.Lohnsteuer, "512.08") || !eq(p.KV, "326") || !eq(p.PV, "72") || !p.Net.Equal(d("2665.92")) ||
		!eq(p.Payout, "-2665.92") || p.TaxGross != nil || p.BAV != nil || len(p.Benefits) != 0 {
		t.Errorf("transcribed values = %+v", p)
	}

	for name, text := range map[string]string{
		"no period":  "Gesamt-Brutto 100,00\nNetto-Verdienst 80,00",
		"no net":     "Abrechnung Oktober 2026\nGesamt-Brutto 100,00",
		"no gross":   "Abrechnung Oktober 2026\nNetto-Verdienst 80,00",
		"percentage": "Abrechnung Oktober 2026\nGesamt-Brutto 8,55%\nNetto-Verdienst 80,00",
	} {
		if _, err := ParsePayslip(text); !errors.Is(err, ErrUnparsed) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestParseCertificate(t *testing.T) {
	c, err := ParseCertificate(certificate)
	if err != nil {
		t.Fatal(err)
	}
	if c.Year != 2025 || c.Employer != "Muster Software GmbH" || c.PeriodFrom == nil || !c.PeriodFrom.Equal(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)) ||
		!c.PeriodTo.Equal(time.Date(2025, 12, 31, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("head = %d %q %v %v", c.Year, c.Employer, c.PeriodFrom, c.PeriodTo)
	}
	if !c.Gross.Equal(d("74400")) || !c.Lohnsteuer.Equal(d("12380.50")) || !eq(c.Soli, "0") || !eq(c.Kirchensteuer, "990.44") ||
		!eq(c.KirchensteuerSpouse, "0") || !eq(c.WageReplacement, "0") || !eq(c.CommuteTaxFree, "696") || c.CommuteFlatTaxed != nil {
		t.Errorf("tax lines = %+v", c)
	}
	if !eq(c.RVEmployer, "6919.20") || !eq(c.RVEmployee, "6919.20") || !eq(c.KVEmployee, "5812.20") || !eq(c.PVEmployee, "1338") ||
		!eq(c.AVEmployee, "967.20") {
		t.Errorf("sv lines = %+v", c)
	}
	if _, err := ParseCertificate("Lohnsteuerbescheinigung für 2025\n4. Lohnsteuer 1,00"); !errors.Is(err, ErrUnparsed) {
		t.Errorf("missing line 3: %v", err)
	}
}

func TestLastAmount(t *testing.T) {
	tests := []struct {
		line string
		want string
		ok   bool
	}{
		{"Lohnsteuer 1.051,25", "1051.25", true},
		{"Firmenwagen 420,00-", "-420", true},
		{"Überweisung -2.665,92", "-2665.92", true},
		{"KV-Brutto 5.512,50 RV-Brutto 6.328,00", "6328", true},
		{"KV-Zus. 2,90 %", "2.9", true},
		{"KV-Zus. 2,90%", "", false},
		{"Steuer-ID 12 345 678 901", "", false},
	}
	for _, tc := range tests {
		got, ok := lastAmount(tc.line)
		if ok != tc.ok || (ok && !got.Equal(d(tc.want))) {
			t.Errorf("%q = %s %v", tc.line, got, ok)
		}
	}
}

// fullCertificate prints every line tax reads beyond the first cut: KiSt on line 9/10 wages (13,
// 14), the Fahrtkostenzuschüsse (17 steuerfrei, 18 pauschal 15 %), berufsständische Versorgung
// (22b, 23b), the tax-free employer subsidies of line 24 as a header with a) b) c) sub-lines, and
// line 28 (private Kranken- und Pflege-Pflichtversicherung).
const fullCertificate = `Ausdruck der elektronischen Lohnsteuerbescheinigung für 2025
Beispiel AG · Allee 2 · 10117 Berlin
1. Dauer des Dienstverhältnisses 01.03.2025 - 31.12.2025
3. Bruttoarbeitslohn einschl. Sachbezüge ohne 9. und 10. 61.250,00
4. Einbehaltene Lohnsteuer von 3. 9.870,00
5. Einbehaltener Solidaritätszuschlag von 3. 0,00
6. Einbehaltene Kirchensteuer des Arbeitnehmers von 3. 788,40
7. Einbehaltene Kirchensteuer des Ehegatten von 3. (nur bei Konfessionsverschiedenheit) 101,10
10. Ermäßigt besteuerter Arbeitslohn für mehrere Kalenderjahre und Entschädigungen 5.000,00
11. Einbehaltene Lohnsteuer von 9. und 10. 1.500,00
13. Einbehaltene Kirchensteuer des Arbeitnehmers von 9. und 10. 120,00
14. Einbehaltene Kirchensteuer des Ehegatten von 9. und 10. 15,00
17. Steuerfreie Arbeitgeberleistungen für Fahrten zwischen Wohnung und erster Tätigkeitsstätte 348,00
18. Pauschal mit 15 % besteuerte Arbeitgeberleistungen für Fahrten zwischen Wohnung und erster Tätigkeitsstätte 600,00
22. Arbeitgeberanteil a) zur gesetzlichen Rentenversicherung 5.696,25
b) an berufsständische Versorgungseinrichtungen 0,00
23. Arbeitnehmeranteil a) zur gesetzlichen Rentenversicherung 5.696,25
b) an berufsständische Versorgungseinrichtungen 0,00
24. Steuerfreie Arbeitgeberzuschüsse
a) zur gesetzlichen Krankenversicherung 0,00
b) zur privaten Krankenversicherung 3.150,00
c) zur gesetzlichen Pflegeversicherung 410,40
25. Arbeitnehmerbeiträge zur gesetzlichen Krankenversicherung 0,00
26. Arbeitnehmerbeiträge zur sozialen Pflegeversicherung 0,00
27. Arbeitnehmerbeiträge zur Arbeitslosenversicherung 796,25
28. Beiträge zur privaten Kranken- und Pflege-Pflichtversicherung 7.420,80
33. Ausgezahltes Kindergeld 0,00
`

func TestParseCertificateAllLines(t *testing.T) {
	c, err := ParseCertificate(fullCertificate)
	if err != nil {
		t.Fatal(err)
	}
	if c.Year != 2025 || c.Employer != "Beispiel AG" || !c.PeriodFrom.Equal(time.Date(2025, 3, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("head = %d %q %v", c.Year, c.Employer, c.PeriodFrom)
	}
	checks := []struct {
		name string
		got  *decimal.Decimal
		want string
	}{
		{"6", c.Kirchensteuer, "788.40"}, {"7", c.KirchensteuerSpouse, "101.10"},
		{"13", c.KirchensteuerOneOff, "120"}, {"14", c.KirchensteuerOneOffSpouse, "15"},
		{"17", c.CommuteTaxFree, "348"}, {"18", c.CommuteFlatTaxed, "600"},
		{"22a", c.RVEmployer, "5696.25"}, {"22b", c.RVEmployerProf, "0"},
		{"23a", c.RVEmployee, "5696.25"}, {"23b", c.RVEmployeeProf, "0"},
		{"24a", c.KVEmployerFree, "0"}, {"24b", c.PKVEmployerFree, "3150"}, {"24c", c.PVEmployerFree, "410.40"},
		{"25", c.KVEmployee, "0"}, {"27", c.AVEmployee, "796.25"}, {"28", c.PKVReported, "7420.80"},
	}
	for _, ch := range checks {
		if !eq(ch.got, ch.want) {
			t.Errorf("line %s = %v, want %s", ch.name, ch.got, ch.want)
		}
	}
	// Line 4 is not overwritten by line 11, nor line 3 by line 10.
	if !c.Lohnsteuer.Equal(d("9870")) || !c.Gross.Equal(d("61250")) {
		t.Errorf("3/4 = %s %s", c.Gross, c.Lohnsteuer)
	}

	// Sub-letters on the numbered line itself ("24. a) …", "22a …") read the same.
	inline := "Lohnsteuerbescheinigung 2025\n3. Brutto 100,00\n4. Lohnsteuer 10,00\n24. a) zur gesetzlichen Krankenversicherung 12,00\n" +
		"24b zur privaten Krankenversicherung 13,00\nc) zur gesetzlichen Pflegeversicherung 14,00\n22a Arbeitgeberanteil 15,00\n"
	c, err = ParseCertificate(inline)
	if err != nil {
		t.Fatal(err)
	}
	if !eq(c.KVEmployerFree, "12") || !eq(c.PKVEmployerFree, "13") || !eq(c.PVEmployerFree, "14") || !eq(c.RVEmployer, "15") {
		t.Errorf("inline letters = %v %v %v %v", c.KVEmployerFree, c.PKVEmployerFree, c.PVEmployerFree, c.RVEmployer)
	}
	// A lettered line without a number above it is ignored.
	c, _ = ParseCertificate("Lohnsteuerbescheinigung 2025\nb) zur privaten Krankenversicherung 99,00\n3. Brutto 100,00\n4. Lohnsteuer 10,00")
	if c.PKVEmployerFree != nil {
		t.Errorf("orphan sub-line read as %v", c.PKVEmployerFree)
	}
}

func TestParsePayslipOneOff(t *testing.T) {
	text := strings.Replace(datevPayslip, "2300    Jobticket geldw. Vorteil             58,00  L  L  J",
		"2300    Jobticket geldw. Vorteil             58,00  L  L  J\n2400    Urlaubsgeld                       1.500,00  L  L  J\n"+
			"2410    Prämie Q3                           750,00  L  L  J", 1)
	p, err := ParsePayslip(text)
	if err != nil {
		t.Fatal(err)
	}
	if !eq(p.OneOff, "2250") || len(p.Benefits) != 2 {
		t.Errorf("one-off = %v, benefits %+v", p.OneOff, p.Benefits)
	}
	if p, _ := ParsePayslip(datevPayslip); p.OneOff != nil {
		t.Errorf("regular month has one-off %v", p.OneOff)
	}
}

// The employer's bAV line («AG-Zuschuss bAV») is the subsidy of §1a Abs. 1a BetrAVG, not the
// employee's Entgeltumwandlung (ParserVersion 5, §9.64).
func TestParsePayslipBAVEmployer(t *testing.T) {
	text := strings.Replace(datevPayslip, "3100    Entgeltumwandlung bAV               200,00- L  L  J\n",
		"3100    Entgeltumwandlung bAV               200,00- L  L  J\n"+
			"3110    AG-Zuschuss bAV §1a BetrAVG          30,00  F  F  J\n"+
			"3120    Direktversicherung Allianz AG       10,00  F  F  J\n", 1)
	p, err := ParsePayslip(text)
	if err != nil {
		t.Fatal(err)
	}
	if !eq(p.BAV, "210") || !eq(p.BAVEmployer, "30") {
		t.Errorf("bav %v employer %v", p.BAV, p.BAVEmployer)
	}
	if p, _ := ParsePayslip(datevPayslip); p.BAVEmployer != nil {
		t.Errorf("no employer line: %v", p.BAVEmployer)
	}
}

// The vacation counter (ParserVersion 6): labelled or under a column header; the entitlement, the
// remainder and Urlaubsgeld are not it.
func TestParsePayslipVacationTaken(t *testing.T) {
	header := "Pers.-Nr. 00123   Geb.-Datum 01.01.1990   Eintritt 01. April 2021"
	for _, tc := range []struct {
		name, insert, want string
	}{
		{"labelled", header + "\nUrlaubsanspruch 30,0   Url.Tg.gen. 12,5   Resturlaub 17,5", "12.5"},
		{"words", header + "\nUrlaub genommen: 9", "9"},
		{"column header", header + "\nUrl.Anspr. Url.Tg.gen. Resturlaub\n30,0 14,0 16,0", "14"},
		{"english", header + "\nVacation days taken 7", "7"},
		{"implausible", header + "\nUrl.Tg.gen. 400", ""},
		{"none", header, ""},
	} {
		p, err := ParsePayslip(strings.Replace(datevPayslip, header, tc.insert, 1))
		if err != nil {
			t.Fatal(tc.name, err)
		}
		switch {
		case tc.want == "" && p.VacationTaken != nil:
			t.Errorf("%s: %v", tc.name, p.VacationTaken)
		case tc.want != "" && !eq(p.VacationTaken, tc.want):
			t.Errorf("%s: %v, want %s", tc.name, p.VacationTaken, tc.want)
		}
	}
	// Urlaubsgeld is a wage line, not a counter.
	text := strings.Replace(datevPayslip, "2300    Jobticket geldw. Vorteil             58,00  L  L  J",
		"2300    Jobticket geldw. Vorteil             58,00  L  L  J\n2400    Urlaubsgeld                       1.500,00  L  L  J", 1)
	if p, _ := ParsePayslip(text); p.VacationTaken != nil {
		t.Errorf("Urlaubsgeld read as counter %v", p.VacationTaken)
	}
}
