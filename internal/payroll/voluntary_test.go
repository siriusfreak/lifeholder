package payroll

import (
	"context"
	"strings"
	"testing"

	"github.com/shopspring/decimal"
)

// Synthetic Firmenzahler payslips (ParserVersion 7). All names and numbers are made up.

const firmenzahlerRows = "9983 AG-Zuschuss zur PV 104,63\n9984 Gesamtbeitrag zur PV 250,00-\n9994 Sachbezug 50,00-\n" +
	"9995 AG-Zuschuss zur KV 485,00\n9996 Gesamtbeitrag zur KV 980,00-"

// headlessFirmenzahler is datevMarch without the Netto-Bezüge heading: the coded Firmenzahler rows
// follow the Verdienstbescheinigung directly, as some DATEV prints have it.
var headlessFirmenzahler = strings.Replace(datevMarch,
	"Netto-Bezüge/Netto-Abzüge\n9979 Reisekostenerstattung 180,00\n9994 Sachbezug 50,00-\n9996 Gesamtbeitrag zur KV 942,64-",
	"9979 Reisekostenerstattung 180,00\n"+firmenzahlerRows, 1)

func TestParseFirmenzahlerAfterYTDBlock(t *testing.T) {
	if headlessFirmenzahler == datevMarch {
		t.Fatal("fixture not replaced")
	}
	p, err := ParsePayslip(headlessFirmenzahler)
	if err != nil {
		t.Fatal(err)
	}
	if !eq(p.KV, "495.00") || !eq(p.PV, "145.37") {
		t.Errorf("headless netto block: kv %v pv %v", p.KV, p.PV)
	}
	// The year-to-date values stay what they were and the month's are not overwritten.
	if !eq(p.YTDTaxGross, "28500") || !eq(p.RV, "748.65") || !eq(p.Payout, "6159.81") {
		t.Errorf("ytd %v rv %v payout %v", p.YTDTaxGross, p.RV, p.Payout)
	}

	// The English twin with the Statement of earnings on one line and the rows after it.
	en := strings.Replace(datevMarchEN, "Non-taxable/non-contributory payments and deductions\n9979 Reisekostenerstattung 180,00\n9994 Sachbezug 50,00-",
		"9979 Reisekostenerstattung 180,00\n"+firmenzahlerRows, 1)
	if en == datevMarchEN {
		t.Fatal("english fixture not replaced")
	}
	q, err := ParsePayslip(en)
	if err != nil {
		t.Fatal(err)
	}
	if !eq(q.KV, "495.00") || !eq(q.PV, "145.37") || !eq(q.YTDTaxGross, "28500") {
		t.Errorf("english headless: kv %v pv %v ytd %v", q.KV, q.PV, q.YTDTaxGross)
	}
}

// prosePayslip is a transcription that ran the payslip into prose: the LLM reads it, and a later
// page repeats an earlier month's rows without labels.
const prosePayslip = "Abrechnung der Brutto/Netto-Bezüge für Mai 2026, Muster Werke GmbH. Gesamt-Brutto 9.550,00. " +
	"SV: RV-Beitrag 785,85, AV-Beitrag 109,85. Netto-Verdienst 6.896,70. Netto-Bezüge/Abzüge: 9983 AG-Zuschuss zur PV 104,63; " +
	"9984 Gesamtbeitrag zur PV 250,00-; 9995 AG-Zuschuss zur KV 485,00; 9996 Gesamtbeitrag zur KV 980,00-. Auszahlungsbetrag 6.159,81. " +
	"Seite 2: Abrechnung für Apr 2026: 9983 104,63; 9984 250,00-; 9995 485,00; 9996 980,00-. Auszahlungsbetrag 0,00."

func TestExtractPayslipGesamtbeitragAsKV(t *testing.T) {
	// The model put the Gesamtbeitrag (employee and employer share) into kv and pv.
	ans := `{"employer": "Muster Werke GmbH", "period": "2026-05", "gross": "9550.00", "tax_gross": "9500.00",
		"lohnsteuer": "1700.00", "soli": "", "kirchensteuer": "", "kv": "980.00", "pv": "250.00", "rv": "785.85", "av": "109.85",
		"net": "6896.70", "payout": "6159.81", "tax_class": "1", "bav": "", "one_off": "", "equity": "",
		"equity_kind": "", "ytd_tax_gross": "", "kind": "regular", "kv_voluntary": "", "pv_voluntary": "",
		"kv_subsidy": "", "pv_subsidy": ""}`
	p, _, err := extractPayslip(context.Background(), cannedExtractor{ans}, prosePayslip)
	if err != nil {
		t.Fatal(err)
	}
	if !eq(p.KV, "495.00") || !eq(p.PV, "145.37") {
		t.Errorf("gesamtbeitrag as kv: kv %v pv %v", p.KV, p.PV)
	}
	// The model missed the rows altogether: the text fills them.
	miss := strings.NewReplacer(`"kv": "980.00"`, `"kv": ""`, `"pv": "250.00"`, `"pv": ""`).Replace(ans)
	p, _, err = extractPayslip(context.Background(), cannedExtractor{miss}, prosePayslip)
	if err != nil || !eq(p.KV, "495.00") || !eq(p.PV, "145.37") {
		t.Errorf("missed rows: kv %v pv %v %v", p.KV, p.PV, err)
	}
	// kv repeating kv_voluntary without a text to check: the share, not the total.
	both := strings.NewReplacer(`"kv_voluntary": ""`, `"kv_voluntary": "980.00"`, `"kv_subsidy": ""`, `"kv_subsidy": "485.00"`).Replace(ans)
	p, _, err = extractPayslip(context.Background(), cannedExtractor{both}, "text")
	if err != nil || !eq(p.KV, "495.00") || !eq(p.PV, "250.00") {
		t.Errorf("kv = kv_voluntary: kv %v pv %v %v", p.KV, p.PV, err)
	}
	// A statutory member's own KV below a printed total (no subsidy printed) stays.
	own := strings.Replace(ans, `"kv": "980.00"`, `"kv": "480.00"`, 1)
	noSubsidy := strings.NewReplacer("9983 AG-Zuschuss zur PV 104,63; ", "", "9995 AG-Zuschuss zur KV 485,00; ", "").Replace(prosePayslip)
	p, _, err = extractPayslip(context.Background(), cannedExtractor{own}, noSubsidy)
	if err != nil || !eq(p.KV, "480") {
		t.Errorf("own kv replaced: %v %v", p.KV, err)
	}
	// With the subsidy printed the member is a Firmenzahler: a smaller reading (another field the
	// model put in pv) gives way to the text's share.
	stray := strings.Replace(ans, `"pv": "250.00"`, `"pv": "78.59"`, 1)
	p, _, err = extractPayslip(context.Background(), cannedExtractor{stray}, prosePayslip)
	if err != nil || !eq(p.PV, "145.37") || !eq(p.KV, "495.00") {
		t.Errorf("stray pv: kv %v pv %v %v", p.KV, p.PV, err)
	}
}

func TestVoluntaryFromTextJoint(t *testing.T) {
	kv, pv, _, _ := voluntaryFromText("Netto-Abzüge: 9996 Gesamtbeitrag KV/PV 1.234,51-; 9995 Zuschuss KV/PV 590,00", 2026)
	if kv == nil || pv == nil || !kv.Add(*pv).Equal(d("644.51")) || !pv.IsPositive() || !kv.GreaterThan(*pv) {
		t.Errorf("joint: kv %v pv %v", kv, pv)
	}
	// Statutory members print no Firmenzahler rows.
	if kv, pv, _, _ := voluntaryFromText(datevMarch, 2025); kv == nil || pv != nil {
		// datevMarch carries a Gesamtbeitrag zur KV row without a subsidy: half of it.
		t.Errorf("datevMarch: kv %v pv %v", kv, pv)
	}
	if kv, pv, _, _ := voluntaryFromText(datevMarchEN, 2025); kv != nil || pv != nil {
		t.Errorf("no rows: kv %v pv %v", kv, pv)
	}
}

// Of a German print and its English twin (equal gross and net) the one with KV/PV read counts.
func TestCopyWithContributionsWins(t *testing.T) {
	a := wslip(ownerA, "Muster Werke GmbH", 3, "9000", "6000")
	b := wslip(ownerA, "Muster Werke GmbH", 3, "9000", "6000")
	kv, pv := d("495.00"), d("145.37")
	b.KV, b.PV = &kv, &pv
	a.CreatedAt = b.CreatedAt.Add(1) // the newer upload lacks the contributions
	out := resolvePayslips([]Payslip{a, b})
	if out[1].Status != SlipCanonical || out[0].Status != SlipDuplicate {
		t.Errorf("statuses %v %v", out[0].Status, out[1].Status)
	}
}

// The KV part of a joint KV/PV line takes the year's average Zusatzbeitrag from the German pack's
// social insurance catalogue from 2025 on (the PV rate's first year; an earlier payslip keeps 2025's
// split, as before the catalogue), the latest year's after it.
func TestJointKVShareFromCatalogue(t *testing.T) {
	share := func(zusatz string) decimal.Decimal {
		kv := d("0.146").Add(d(zusatz))
		return kv.Div(kv.Add(d("0.036")))
	}
	for year, zusatz := range map[int]string{2024: "0.025", 2025: "0.025", 2026: "0.029", 2027: "0.029", 2031: "0.029",
		2019: "0.025"} {
		if got := jointKVShare(year); !got.Equal(share(zusatz)) {
			t.Errorf("%d: share %s, want %s (Zusatzbeitrag %s)", year, got, share(zusatz), zusatz)
		}
	}
}
