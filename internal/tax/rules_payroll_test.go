package tax

import (
	"maps"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// TestTextsComplete reads workRuleVariants; the payroll checks join it here.
func init() { maps.Copy(workRuleVariants, payrollRuleVariants) }

// slipWage is a payslip-only wage summary: the given months summed, each with gross and the employee
// contributions kv, pv, rv, av ("" = not printed). Synthetic values.
func slipWage(user uuid.UUID, employer string, months []int, gross, lst, kv, pv, rv, av string) WageSummary {
	w := WageSummary{UserID: user, Employer: employer, Visibility: scope.Household}
	for _, m := range months {
		sm := SlipMonth{Month: m, Summed: true, Gross: dec(gross), Lohnsteuer: dec(lst)}
		for _, f := range []struct {
			key, v string
			dst    *decimal.Decimal
		}{{"kv", kv, &sm.KV}, {"pv", pv, &sm.PV}, {"rv", rv, &sm.RV}, {"av", av, &sm.AV}} {
			if f.v == "" {
				sm.Unprinted = append(sm.Unprinted, f.key)
				continue
			}
			*f.dst = dec(f.v)
		}
		w.SlipMonths = append(w.SlipMonths, sm)
		w.PayslipMonths = append(w.PayslipMonths, m)
		w.Gross = w.Gross.Add(sm.Gross)
		w.Lohnsteuer = w.Lohnsteuer.Add(sm.Lohnsteuer)
		w.KVEmployee, w.PVEmployee = w.KVEmployee.Add(sm.KV), w.PVEmployee.Add(sm.PV)
		w.RVEmployee, w.AVEmployee = w.RVEmployee.Add(sm.RV), w.AVEmployee.Add(sm.AV)
	}
	return w
}

var allMonths = []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}

func TestR131SVPlausibility(t *testing.T) {
	// 2026: 15,000 € a month, far above both BBG; the payslips were read without KV and PV (a
	// Firmenzahler's Gesamtbeitrag the old parser dropped). RV and AV are complete (BBG RV / 12 ×
	// 9.3 % and 1.3 %).
	w := slipWage(ownerID, "Muster Arbeitgeber GmbH", allMonths, "15000", "4000", "", "", "785.85", "109.85")
	s := withWages(snapshot(2026), w)
	rc := NewRuleContext(s)
	ds := ruleSVPlausibility(rc)
	if len(ds) != 1 || ds[0].Variant != "missing" || ds[0].Severity != SevWarn || ds[0].Params["fields"] != "KV, PV" ||
		ds[0].Params["missing"] != "KV: 01–12; PV: 01–12" || ds[0].Params["affected"] != "R036, R037" || *ds[0].Person != ownerID {
		t.Fatalf("drafts %+v", ds)
	}
	// The minimum is 7.3 % of the BBG KV 69,750 € (5,091.75 €) plus 0.8 % for PV (558 €).
	if ds[0].Params["min_eur"] != "5649.75" || !strings.Contains(ds[0].Params["amounts"], "KV 0 € / ≥ 5092 €") {
		t.Errorf("params %v", ds[0].Params)
	}
	// R037 says its Basis is unreliable instead of showing a headroom.
	s.Facts.Insurances = []InsuranceView{{Insurance: Insurance{ID: uuid.New(), OwnerID: ownerID, Visibility: scope.Household,
		Insurer: "Beispiel Versicherung", Name: "Haftpflicht", Type: InsHaftpflicht, Status: InsuranceConfirmed}}}
	cap := ruleVorsorgeCap(NewRuleContext(s))
	if len(cap) != 1 || cap[0].Variant != "unreliable" || cap[0].Effect != nil || cap[0].Params["persons"] != "Vera" {
		t.Fatalf("R037 %+v", cap)
	}

	// Complete contributions: nothing to say, and R037 is back to normal.
	ok := slipWage(ownerID, "Muster Arbeitgeber GmbH", allMonths, "15000", "4000", "508.41", "104.63", "785.85", "109.85")
	s2 := withWages(snapshot(2026), ok)
	s2.Facts.Insurances = s.Facts.Insurances
	if ds := run(ruleSVPlausibility, s2); len(ds) != 0 {
		t.Errorf("complete payslips flagged %+v", ds)
	}
	if cap := ruleVorsorgeCap(NewRuleContext(s2)); len(cap) != 1 || cap[0].Variant == "unreliable" {
		t.Errorf("R037 %+v", cap)
	}

	// A PKV in the register: no KV/PV on the payslips is right.
	s3 := withWages(snapshot(2026), w)
	s3.Facts.Insurances = []InsuranceView{{Insurance: Insurance{ID: uuid.New(), OwnerID: ownerID, Visibility: scope.Household,
		Insurer: "Beispiel PKV", Name: "Krankheitskosten", Type: InsPKVBasis, Status: InsuranceConfirmed}}}
	if ds := run(ruleSVPlausibility, s3); len(ds) != 0 {
		t.Errorf("PKV member flagged %+v", ds)
	}

	// Printed but far too low (only the S row of each month was read): «low».
	low := slipWage(ownerID, "Muster Arbeitgeber GmbH", allMonths, "15000", "4000", "60", "104.63", "785.85", "109.85")
	if ds := run(ruleSVPlausibility, withWages(snapshot(2026), low)); len(ds) != 1 || ds[0].Variant != "low" ||
		ds[0].Params["fields"] != "KV" {
		t.Errorf("low %+v", ds)
	}

	// Below the BBG nothing is checked: the wage alone does not say what is due.
	small := slipWage(ownerID, "Muster Arbeitgeber GmbH", allMonths, "4000", "500", "", "", "", "")
	if ds := run(ruleSVPlausibility, withWages(snapshot(2026), small)); len(ds) != 0 {
		t.Errorf("small wage flagged %+v", ds)
	}

	// Certificate months are not checked here (lines 23a, 25–27 come from the certificate).
	cert := w
	for i := range cert.SlipMonths {
		cert.SlipMonths[i].Summed, cert.SlipMonths[i].Covered = false, true
	}
	cert.SlipMonths = append([]SlipMonth(nil), cert.SlipMonths...)
	if ds := run(ruleSVPlausibility, withWages(snapshot(2026), cert)); len(ds) != 0 {
		t.Errorf("covered months flagged %+v", ds)
	}
}

func TestR131RSUMonth(t *testing.T) {
	// 4,000 € a month and an RSU vest of 200,000 € in January: the vest is liable only up to the
	// pro-rata annual BBG, so the base is one month's BBG KV plus eleven regular months.
	ms := []SlipMonth{{Month: 1, Gross: dec("204000")}}
	for m := 2; m <= 12; m++ {
		ms = append(ms, SlipMonth{Month: m, Gross: dec("4000")})
	}
	if got := svBase(ms, dec("69750")).StringFixed(2); got != "49812.50" {
		t.Fatalf("base %s", got)
	}
	// The same vest in December, after eleven months of 4,000 €: the unused headroom of the year
	// takes it up to the annual BBG KV.
	dec12 := []SlipMonth{}
	for m := 1; m <= 11; m++ {
		dec12 = append(dec12, SlipMonth{Month: m, Gross: dec("4000")})
	}
	dec12 = append(dec12, SlipMonth{Month: 12, Gross: dec("204000"), OneOff: dec("200000")})
	if got := svBase(dec12, dec("69750")).StringFixed(2); got != "69750.00" {
		t.Errorf("december vest base %s", got)
	}
	// Laufendes Entgelt does not carry unused headroom on: a low first month and 10,000 € after it
	// make 2,000 € plus the monthly BBG KV, not the running sum.
	if got := svBase([]SlipMonth{{Month: 1, Gross: dec("2000")}, {Month: 2, Gross: dec("10000")}}, dec("69750")).StringFixed(2); got != "7812.50" {
		t.Errorf("laufend base %s", got)
	}
	// Contributions on that base (8.75 % KV, 1.8 % PV, RV/AV on the BBG RV analogue) are plausible.
	w := slipWage(ownerID, "Muster Arbeitgeber GmbH", allMonths, "4000", "600", "350", "72", "372", "52")
	w.SlipMonths[0].Gross = dec("204000")
	w.SlipMonths[0].KV, w.SlipMonths[0].PV = dec("508.59"), dec("104.63")
	w.SlipMonths[0].RV, w.SlipMonths[0].AV = dec("785.85"), dec("109.85")
	if ds := run(ruleSVPlausibility, withWages(snapshot(2026), w)); len(ds) != 0 {
		t.Errorf("RSU month flagged %+v", ds)
	}
	// The vest month's contributions dropped (read as zero): the sum is still within 75 % of the
	// minimum, but a month with wage and no KV is a reading gap of its own (the sum check alone let
	// a third of a year's months go missing), and so is every month's KV dropped.
	w.SlipMonths[0].KV = decimal.Zero
	w.SlipMonths[0].Unprinted = []string{"kv"}
	if ds := run(ruleSVPlausibility, withWages(snapshot(2026), w)); len(ds) != 1 || ds[0].Variant != "missing" ||
		ds[0].Params["missing"] != "KV: 01" || ds[0].Params["fields"] != "KV" {
		t.Errorf("one month %+v", ds)
	}
	for i := range w.SlipMonths {
		w.SlipMonths[i].KV, w.SlipMonths[i].Unprinted = decimal.Zero, []string{"kv"}
	}
	if ds := run(ruleSVPlausibility, withWages(snapshot(2026), w)); len(ds) != 1 || ds[0].Params["missing"] != "KV: 01–12" {
		t.Errorf("all months %+v", ds)
	}
}

func TestR132PayrollGap(t *testing.T) {
	// A previous employer's LStB for January without payslips, and the new employer's payslips from
	// February with April missing.
	prev := WageSummary{UserID: ownerID, Employer: "Alte Beispiel AG", Certificate: true, Gross: dec("6000"),
		Lohnsteuer: dec("1200"), Visibility: scope.Household,
		CertificateSpans: []MonthSpan{{From: 1, To: 1, FromDay: 1, ToDay: 31, Gross: dec("6000"), Lohnsteuer: dec("1200")}}}
	months := []int{2, 3, 5, 6, 7, 8, 9, 10}
	cur := slipWage(ownerID, "Muster Arbeitgeber GmbH", months, "6000", "1100", "400", "100", "558", "78")
	// The spouse keeps no payslips: her certificate is not questioned.
	spouse := WageSummary{UserID: spouseID, Employer: "Beispiel GmbH", Certificate: true, Gross: dec("40000"),
		Lohnsteuer: dec("5000"), Visibility: scope.Household,
		CertificateSpans: []MonthSpan{{From: 1, To: 12, Gross: dec("40000"), Lohnsteuer: dec("5000")}}}
	ds := run(rulePayrollGap, withWages(snapshot(2026), prev, cur, spouse))
	if len(ds) != 2 {
		t.Fatalf("drafts %+v", ds)
	}
	c, m := ds[0], ds[1]
	if c.Variant != "certificate" || c.Params["months"] != "01" || c.Params["lst_eur"] != "1200.00" ||
		c.Params["open_eur"] != "1200.00" || c.Params["cert_months"] != "01.01.–31.01." || c.Severity != SevHint ||
		c.Params["slip_months"] != "01/2026" || c.Params["year"] != "2026" || len(c.Cites) != 2 {
		t.Errorf("certificate %+v", c)
	}
	if m.Variant != "months" || m.Params["months"] != "04" || m.Params["first"] != "02/2026" || m.Params["last"] != "10/2026" {
		t.Errorf("months %+v", m)
	}

	// A certificate for the whole year with payslips for ten months: November and December cannot be
	// reconciled; the Lohnsteuer open is the certificate's minus the payslips'.
	full := slipWage(ownerID, "Muster Arbeitgeber GmbH", allMonths[:10], "6000", "1100", "400", "100", "558", "78")
	for i := range full.SlipMonths {
		full.SlipMonths[i].Summed, full.SlipMonths[i].Covered = false, true
	}
	full.Certificate, full.PayslipMonths = true, nil
	full.CertificateSpans = []MonthSpan{{From: 1, To: 12, Gross: dec("72000"), Lohnsteuer: dec("13200")}}
	ds = run(rulePayrollGap, withWages(snapshot(2026), full))
	if len(ds) != 1 || ds[0].Variant != "certificate" || ds[0].Params["months"] != "11–12" ||
		ds[0].Params["slips_lst_eur"] != "11000.00" || ds[0].Params["open_eur"] != "2200.00" {
		t.Errorf("year certificate %+v", ds)
	}
	// Every month has its payslip: nothing.
	whole := slipWage(ownerID, "Muster Arbeitgeber GmbH", allMonths, "6000", "1100", "400", "100", "558", "78")
	if ds := run(rulePayrollGap, withWages(snapshot(2026), whole)); len(ds) != 0 {
		t.Errorf("complete year %+v", ds)
	}
}

func TestR131ZeroWageMonths(t *testing.T) {
	// Six months of Elternzeit with payslips of 0 € and six months of 15,000 € with full
	// contributions at the monthly BBG: the empty months have no SV-Tage and no headroom, so
	// nothing is flagged.
	w := slipWage(ownerID, "Muster Arbeitgeber GmbH", allMonths, "15000", "4000", "508.59", "104.63", "785.85", "109.85")
	for i := 0; i < 6; i++ {
		w.SlipMonths[i].Gross, w.SlipMonths[i].Lohnsteuer = decimal.Zero, decimal.Zero
		w.SlipMonths[i].KV, w.SlipMonths[i].PV, w.SlipMonths[i].RV, w.SlipMonths[i].AV = decimal.Zero, decimal.Zero, decimal.Zero, decimal.Zero
		w.SlipMonths[i].Unprinted = []string{"kv", "pv", "rv", "av"}
	}
	if ds := run(ruleSVPlausibility, withWages(snapshot(2026), w)); len(ds) != 0 {
		t.Errorf("Elternzeit months flagged %+v", ds)
	}
}
