package payroll

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/llm"
)

// Synthetic 2026 payslips: the SV block of an Einmalbezug month (RSU vest) with an L and an S row,
// separately printed Zusatzbeitrag and Kinderlosenzuschlag, and a voluntary member whose employer
// pays the Kasse (Firmenzahler). All names and numbers are made up.

const svRowMarch = "SV L RV-Brutto 8.050,00 AV-Brutto 8.050,00 RV-Beitrag 748,65 AV-Beitrag 104,65 PV-Beitrag Z 853,30"

// rsuSV is the RSU month with a statutory member's SV block: the L row at the monthly BBG, the S row
// the part of the vest within the annual BBG still open.
var rsuSV = strings.Replace(datevRSU, svRowMarch,
	"SV L KV-Beitrag 424,31 RV-Beitrag 785,85 AV-Beitrag 109,85 PV-Beitrag 104,63\n"+
		"SV S KV-Beitrag 60,00 RV-Beitrag 95,00 AV-Beitrag 13,00 PV-Beitrag 15,00\n"+
		"KV-Zusatzbeitrag 84,28\n"+
		"PV-Zuschlag Kinderlose 34,88", 1)

func TestParseSVRowsSummed(t *testing.T) {
	p, err := ParsePayslip(rsuSV)
	if err != nil {
		t.Fatal(err)
	}
	// L + S rows, plus the separately printed Zusatzbeitrag and Kinderlosenzuschlag.
	if !eq(p.KV, "568.59") || !eq(p.PV, "154.51") || !eq(p.RV, "880.85") || !eq(p.AV, "122.85") {
		t.Errorf("sv = kv %v pv %v rv %v av %v", p.KV, p.PV, p.RV, p.AV)
	}
	// The Steuer block is untouched: the RSU month still reads its L + S rows and the vest.
	if !eq(p.TaxGross, "49500") || !eq(p.Equity, "42000") || checkPayslip(p) != "" {
		t.Errorf("rsu tg %v equity %v review %q", p.TaxGross, p.Equity, checkPayslip(p))
	}
	// A rate in the header is no Zusatzbeitrag.
	h, err := ParsePayslip(strings.Replace(rsuSV, "KV-Zusatzbeitrag 84,28", "KV-Zusatzbeitrag 2,90 %", 1))
	if err != nil || !eq(h.KV, "484.31") {
		t.Errorf("rate read as amount: kv %v %v", h.KV, err)
	}
}

func TestParseFirmenzahler(t *testing.T) {
	// The employer's subsidies are printed as Netto-Bezüge: the share is total − subsidy.
	text := strings.Replace(datevRSU, "9996 Gesamtbeitrag zur KV 942,64-",
		"9997 Zuschuss zur KV 452,20\n9996 Gesamtbeitrag zur KV 975,40-\n9998 AG-Zuschuss PV 104,63\n9995 Gesamtbeitrag zur PV 236,90-", 1)
	p, err := ParsePayslip(text)
	if err != nil {
		t.Fatal(err)
	}
	if !eq(p.KV, "523.20") || !eq(p.PV, "132.27") {
		t.Errorf("firmenzahler kv %v pv %v", p.KV, p.PV)
	}
	// A joint KV/PV line is split by the 2026 rates: KV 14,6 % + 2,9 %, PV 3,6 % (17,5 : 3,6), the
	// share without a printed subsidy half of each part.
	j, err := ParsePayslip(strings.Replace(datevRSU, "9996 Gesamtbeitrag zur KV 942,64-", "9996 Gesamtbeitrag KV/PV 1.234,51-", 1))
	if err != nil || !eq(j.KV, "511.94") || !eq(j.PV, "105.32") {
		t.Errorf("joint kv %v pv %v %v", j.KV, j.PV, err)
	}
	// With a joint subsidy too: each part's total less its part of the subsidy.
	js, err := ParsePayslip(strings.Replace(datevRSU, "9996 Gesamtbeitrag zur KV 942,64-",
		"9995 Zuschuss KV/PV 590,00\n9996 Gesamtbeitrag KV/PV 1.234,51-", 1))
	if err != nil || js.KV == nil || js.PV == nil || !js.KV.Add(*js.PV).Equal(d("644.51")) || !js.PV.IsPositive() {
		t.Errorf("joint with subsidy kv %v pv %v %v", js.KV, js.PV, err)
	}
	// An SV block that prints the KV share wins over the Netto-Abzug (no double count).
	s, err := ParsePayslip(strings.Replace(text, svRowMarch, "SV L KV-Beitrag 500,00 RV-Beitrag 785,85 AV-Beitrag 109,85 PV-Beitrag 120,00", 1))
	if err != nil || !eq(s.KV, "500") || !eq(s.PV, "120") {
		t.Errorf("sv block kv %v pv %v %v", s.KV, s.PV, err)
	}
}

type cannedExtractor struct{ answer string }

func (f cannedExtractor) Extract(context.Context, llm.ExtractRequest) (*llm.Extraction, error) {
	return &llm.Extraction{JSON: json.RawMessage(f.answer)}, nil
}

func TestExtractPayslipFirmenzahler(t *testing.T) {
	ans := `{"employer": "Beispiel AG", "period": "2026-05", "gross": "51550.00", "tax_gross": "49500.00",
		"lohnsteuer": "18500.00", "soli": "", "kirchensteuer": "", "kv": "", "pv": "", "rv": "880.85", "av": "122.85",
		"net": "-1200.00", "payout": "", "tax_class": "1", "bav": "", "one_off": "40000.00", "equity": "42000.00",
		"equity_kind": "rsu", "ytd_tax_gross": "", "kind": "regular", "kv_voluntary": "975.40", "pv_voluntary": "236.90",
		"kv_subsidy": "452.20", "pv_subsidy": ""}`
	p, _, err := extractPayslip(context.Background(), cannedExtractor{ans}, "text")
	if err != nil {
		t.Fatal(err)
	}
	// Without a printed PV subsidy half the total: a lower bound of the share.
	if !eq(p.KV, "523.20") || !eq(p.PV, "118.45") || !eq(p.RV, "880.85") || !p.Net.Equal(d("-1200")) {
		t.Errorf("llm kv %v pv %v rv %v net %s", p.KV, p.PV, p.RV, p.Net)
	}
}

// The summary hands tax every canonical payslip month with its contributions and the ones it does
// not print; a certificate's span carries its Lohnsteuer (R131, R132).
func TestSummarySlipMonths(t *testing.T) {
	jan := wslip(ownerA, "Muster Werke GmbH", 1, "9000", "6000")
	kv, rv := d("508.59"), d("785.85")
	jan.KV, jan.RV = &kv, &rv
	feb := wslip(ownerA, "Muster Werke GmbH", 2, "9000", "6000")
	feb.RV = &rv
	// April is covered by a certificate for April to December.
	apr := wslip(ownerA, "Muster Werke GmbH", 4, "9000", "6000")
	c := wcert(ownerA, "Muster Werke GmbH", "2025-04-01", "2025-12-31", "81000", "16200")
	slips, certs := resolveYear([]Payslip{jan, feb, apr}, []Certificate{c})
	ws := summarize(2025, slips, certs)
	if len(ws) != 1 {
		t.Fatalf("summaries %+v", ws)
	}
	w := ws[0]
	if len(w.SlipMonths) != 3 {
		t.Fatalf("slip months %+v", w.SlipMonths)
	}
	m1, m2, m4 := w.SlipMonths[0], w.SlipMonths[1], w.SlipMonths[2]
	if m1.Month != 1 || !m1.Summed || !m1.KV.Equal(kv) || strings.Join(m1.Unprinted, ",") != "pv,av" || !m1.Lohnsteuer.Equal(d("1800")) {
		t.Errorf("january %+v", m1)
	}
	if m2.Month != 2 || strings.Join(m2.Unprinted, ",") != "kv,pv,av" {
		t.Errorf("february %+v", m2)
	}
	if m4.Month != 4 || m4.Summed || !m4.Covered {
		t.Errorf("april %+v", m4)
	}
	var lst string
	for _, b := range w.Basis {
		if b.Kind == "certificate" {
			lst = b.Lohnsteuer.String()
		}
	}
	if lst != "16200" {
		t.Errorf("certificate Lohnsteuer %q", lst)
	}
}

func TestParseSVRowWithZusatzColumn(t *testing.T) {
	// A Zusatzbeitrag column on an SV row: the row's RV and AV stay, the Zusatzbeitrag adds to KV.
	p, err := ParsePayslip(strings.Replace(datevRSU, svRowMarch,
		"SV L KV-Beitrag 424,31 KV-Zusatzbeitrag 84,28 RV-Beitrag 785,85 AV-Beitrag 109,85 PV-Beitrag 104,63", 1))
	if err != nil || !eq(p.KV, "508.59") || !eq(p.RV, "785.85") || !eq(p.AV, "109.85") || !eq(p.PV, "104.63") {
		t.Errorf("sv row kv %v rv %v av %v pv %v %v", p.KV, p.RV, p.AV, p.PV, err)
	}
}

func TestKrankengeldzuschussNoSubsidy(t *testing.T) {
	// A Krankengeldzuschuss is wage, not the employer's KV subsidy of a Firmenzahler.
	vol := func(l string) map[string]decimal.Decimal {
		got := map[string]decimal.Decimal{}
		voluntaryLine(l, func(k string, v decimal.Decimal) { got[k] = got[k].Add(v) })
		return got
	}
	for _, l := range []string{"Zuschuss zum Krankengeld 312,40", "Krankengeldzuschuss 312,40"} {
		if got := vol(l); len(got) != 0 {
			t.Errorf("%q read as %v", l, got)
		}
	}
	if got := vol("Zuschuss zur KV 452,20"); !got["kv_subsidy"].Equal(decimal.RequireFromString("452.20")) {
		t.Errorf("subsidy %v", got)
	}
}
