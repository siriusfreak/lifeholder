package tax

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

// sampleBescheid is a transcription in the layout of an ELSTER Einkommensteuerbescheid (Berlin,
// joint assessment, two employees); the figures are made up.
const sampleBescheid = `Finanzamt Musterstadt
Steuernummer: 13/456/78901
Datum: 12.05.2026

Bescheid für 2025
über Einkommensteuer, Solidaritätszuschlag und Kirchensteuer
Zusammenveranlagung

Festsetzung
                                   Einkommensteuer   Solidaritätszuschlag   Kirchensteuer
festgesetzt werden                      14.320,00              0,00                0,00
abzüglich Steuerabzug vom Lohn          15.580,00              0,00                0,00
verbleibende Beträge                    -1.260,00              0,00                0,00

Der Erstattungsbetrag von 1.260,00 € wird auf Ihr Konto überwiesen.

Berechnung der Besteuerungsgrundlagen                Ehemann/Person A   Ehefrau/Person B
Einkünfte aus nichtselbständiger Arbeit
Bruttoarbeitslohn                                         62.000            41.500
abzüglich Werbungskosten                                  -1.230            -2.140
Einkünfte aus nichtselbständiger Arbeit                   60.770            39.360
Summe der Einkünfte                                                 100.130
Gesamtbetrag der Einkünfte                                          100.130
Vorsorgeaufwendungen                                                -17.450
Sonderausgaben-Pauschbetrag                                              -72
zu versteuerndes Einkommen                                           82.608

Die Festsetzung ist nach § 165 Abs. 1 Satz 2 Nr. 3 AO teilweise vorläufig hinsichtlich
der Verfassungsmäßigkeit des Solidaritätszuschlags.

Vorauszahlungen
Die Vorauszahlungen für 2026 und die folgenden Kalenderjahre werden festgesetzt auf
10.03.2026          250            0             0
10.06.2026          250            0             0
10.09.2026          250            0             0
10.12.2026          250            0             0

Erläuterungen
Bei den Werbungskosten der Ehefrau wurden die Aufwendungen für das Arbeitszimmer nicht anerkannt,
da kein Mittelpunkt der gesamten Tätigkeit vorliegt. Insoweit wurde von der Erklärung abgewichen.

Rechtsbehelfsbelehrung
Der Bescheid kann mit dem Einspruch angefochten werden.`

const samplePrepayment = `Finanzamt Musterstadt Nord
Steuernummer 31/222/33333
Bescheid über Vorauszahlungen zur Einkommensteuer
Die Vorauszahlungen werden wie folgt festgesetzt:
Fälligkeit      Einkommensteuer  Solidaritätszuschlag  Kirchensteuer
10.03.2026      1.000,00         0,00                  90,00
10.06.2026      1.000,00         0,00                  90,00
10.09.2026      1.000,00         0,00                  90,00
10.12.2026      1.000,00         0,00                  90,00`

func d(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func TestParseGermanAmount(t *testing.T) {
	for in, want := range map[string]string{"1.234,56": "1234.56", "866,00-": "-866", "-1.230": "-1230", "72": "72",
		"1 234,00": "1234", "100.130": "100130"} {
		got, ok := ParseGermanAmount(in)
		if !ok || !got.Equal(d(want)) {
			t.Errorf("%q: got %s %v, want %s", in, got, ok, want)
		}
	}
}

func TestParseNoticeAssessment(t *testing.T) {
	n, ok := ParseNotice(sampleBescheid, nil)
	if !ok || n.Kind != NoticeAssessment {
		t.Fatalf("not read as an assessment: %+v", n)
	}
	if n.TaxYear != 2025 || n.IssuedOn == nil || !n.IssuedOn.Equal(time.Date(2026, 5, 12, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("year %d issued %v", n.TaxYear, n.IssuedOn)
	}
	if n.Joint == nil || !*n.Joint || n.Steuernummer != "13/456/78901" || n.Finanzamt != "Finanzamt Musterstadt" {
		t.Errorf("joint %v stnr %q fa %q", n.Joint, n.Steuernummer, n.Finanzamt)
	}
	want := map[string][]string{
		FigBrutto: {"62000", "41500"}, FigWerbungskosten: {"1230", "2140"}, FigEinkuenfteN: {"60770", "39360"},
		FigGdE: {"100130"}, FigVorsorge: {"17450"}, FigSonderausgaben: {"72"}, FigZvE: {"82608"},
		FigFestgesetzt: {"14320", "0", "0"}, FigSteuerabzugLohn: {"15580", "0", "0"},
	}
	for k, vs := range want {
		got := n.Figures[k]
		if len(got) != len(vs) {
			t.Errorf("%s: got %v want %v", k, got, vs)
			continue
		}
		for i, v := range vs {
			if !got[i].Equal(d(v)) {
				t.Errorf("%s[%d]: got %s want %s", k, i, got[i], v)
			}
		}
	}
	if n.Refund == nil || !n.Refund.Equal(d("1260")) {
		t.Errorf("refund %v", n.Refund)
	}
	if !n.Provisional || n.ReviewReserve || !n.Deviation || n.DeviationText == "" {
		t.Errorf("provisional %v review %v deviation %v %q", n.Provisional, n.ReviewReserve, n.Deviation, n.DeviationText)
	}
	if len(n.Prepayments) != 4 || !n.Prepayments[0].Amount.Equal(d("250")) ||
		!n.Prepayments[3].Due.Equal(time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("prepayments %+v", n.Prepayments)
	}
}

func TestParseNoticePrepayment(t *testing.T) {
	n, ok := ParseNotice(samplePrepayment, nil)
	if !ok || n.Kind != NoticePrepayment {
		t.Fatalf("not a prepayment notice: %+v", n)
	}
	if len(n.Prepayments) != 4 || !n.Prepayments[1].Amount.Equal(d("1090")) {
		t.Errorf("prepayments %+v", n.Prepayments)
	}
	if n.Refund != nil || len(n.Figures) != 0 {
		t.Errorf("a prepayment notice has no Festsetzung: %+v", n)
	}
}

func TestParseNoticeBackpayAndReserve(t *testing.T) {
	text := `Bescheid für 2024 über Einkommensteuer und Solidaritätszuschlag
Einzelveranlagung
Die Steuerfestsetzung steht unter dem Vorbehalt der Nachprüfung (§ 164 AO).
festgesetzt werden   9.100   0
abzüglich Steuerabzug vom Lohn   8.700   0
verbleibende Beträge   400   0
Bitte zahlen Sie den Betrag von 400,00 € bis zum 20.06.2025.`
	n, ok := ParseNotice(text, ptr(time.Date(2025, 5, 14, 0, 0, 0, 0, time.UTC)))
	if !ok || n.Kind != NoticeAssessment || n.TaxYear != 2024 {
		t.Fatalf("%+v %v", n, ok)
	}
	if n.Refund == nil || !n.Refund.Equal(d("-400")) || !n.ReviewReserve || n.Provisional || n.Deviation {
		t.Errorf("refund %v reserve %v provisional %v deviation %v", n.Refund, n.ReviewReserve, n.Provisional, n.Deviation)
	}
	if n.Joint == nil || *n.Joint {
		t.Errorf("joint %v", n.Joint)
	}
}

func TestParseNoticeNotATaxNotice(t *testing.T) {
	if _, ok := ParseNotice("Rechnung Nr. 123 über 45,00 €", nil); ok {
		t.Error("an invoice is no tax notice")
	}
	if _, ok := ParseNotice("Bescheinigung über Einkommensteuer-relevante Beiträge", nil); ok {
		t.Error("a certificate without Festsetzung or prepayments is no notice")
	}
}

func TestParseNoticeExcerpts(t *testing.T) {
	n, _ := ParseNotice(sampleBescheid, nil)
	if n.Provisions != "der Verfassungsmäßigkeit des Solidaritätszuschlags." {
		t.Errorf("provisions %q", n.Provisions)
	}
	if want := "Bei den Werbungskosten der Ehefrau wurden die Aufwendungen für das Arbeitszimmer nicht anerkannt, da kein Mittelpunkt der gesamten Tätigkeit vorliegt. Insoweit wurde von der Erklärung abgewichen."; n.DeviationText != want {
		t.Errorf("deviation %q", n.DeviationText)
	}
}
