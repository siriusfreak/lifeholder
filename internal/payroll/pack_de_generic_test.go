package payroll

import (
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/payroll/port"
	"github.com/siriusfreak/lifeholder/internal/payroll/port/de"
	"github.com/siriusfreak/lifeholder/internal/platform/payrollsys"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// genericSources are a certificate for January to June and two payslip months (September with a
// Steuer-Brutto, October without one), every line and figure with its own value.
func genericSources(t *testing.T) ([]Payslip, []Certificate) {
	t.Helper()
	c := fullCertificateData(t)
	c.PeriodFrom, c.PeriodTo = ptrTime(time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)), ptrTime(time.Date(2025, 6, 30, 0, 0, 0, 0, time.UTC))
	cert := Certificate{CertificateData: c, ID: uuid.New(), OwnerID: ownerA, DocumentID: uuid.New(), Parser: ParserDATEV,
		Visibility: scope.Household, Status: SlipCanonical}
	p := fullPayslip(t)
	p.Period, p.Kind, p.Employer = time.Date(2025, 9, 1, 0, 0, 0, 0, time.UTC), PayslipRegular, c.Employer
	slip := Payslip{PayslipData: p, ID: uuid.New(), OwnerID: ownerA, DocumentID: uuid.New(), Parser: ParserDATEV,
		Visibility: scope.Household, Status: SlipCanonical}
	noTax := p
	noTax.Period, noTax.TaxGross = time.Date(2025, 10, 1, 0, 0, 0, 0, time.UTC), nil
	slip2 := Payslip{PayslipData: noTax, ID: uuid.New(), OwnerID: ownerA, DocumentID: uuid.New(), Parser: ParserDATEV,
		Visibility: scope.Household, Status: SlipCanonical}
	return []Payslip{slip, slip2}, []Certificate{cert}
}

// reviewBefore is how the year review (reports) went from gross to net over the German fields
// before it read the generic amounts: the generic amounts must give the same.
func reviewBefore(w port.WageSummary) (gross, taxes, social, bav decimal.Decimal) {
	own := func(total, subsidy decimal.Decimal) decimal.Decimal {
		return total.Sub(decimal.Max(decimal.Zero, decimal.Min(subsidy, total)))
	}
	gross = w.Gross.Add(w.BAV).Sub(w.BAVInGross)
	taxes = w.Lohnsteuer.Add(w.Soli).Add(w.Kirchensteuer).Add(w.KirchensteuerOneOff)
	social = w.RVEmployee.Add(own(w.KVEmployee, w.KVEmployerFree)).Add(own(w.PVEmployee, w.PVEmployerFree)).Add(w.AVEmployee)
	return gross, taxes, social, w.BAV
}

// The generic amounts of a German summary are the year review's sums of the German fields, the
// figures are the pack's totals, and every German accessor reads what its field holds.
func TestGermanSummaryGenericAmounts(t *testing.T) {
	slips, certs := genericSources(t)
	ws := summarize(2025, slips, certs)
	if len(ws) != 1 {
		t.Fatalf("summaries %d", len(ws))
	}
	w := ws[0]
	checkGeneric(t, "full", w)
	if !w.Payout.Equal(d("1480.17").Mul(d("2"))) || w.MonthsCovered() != 8 {
		t.Errorf("payout %s, months covered %d", w.Payout, w.MonthsCovered())
	}
	for k := range w.Figures {
		if s, ok := payrollsys.Spec(dePayroll.FigureSpecs(), k); !ok || !slices.Contains(s.In, payrollsys.InSummary) {
			t.Errorf("figure %s of the summary has no summary spec", k)
		}
	}

	// A Firmenzahler whose subsidy exceeds the contribution counts nothing of it, never less than zero.
	certs[0].KVEmployerFree = ptrDec(d("20000"))
	if w := summarize(2025, slips, certs)[0]; !w.SocialContrib.Equal(w.RVEmployee.Add(w.PVEmployee.Sub(w.PVEmployerFree)).Add(w.AVEmployee)) {
		t.Errorf("subsidy above the contribution: social %s", w.SocialContrib)
	}

	// No source counts: everything zero, no figure but the empty map.
	slips[0].Review, slips[1].Review, certs[0].Review = "x", "x", "x"
	if w := summarize(2025, slips, certs)[0]; !w.GrossPay.IsZero() || !w.WithheldTax.IsZero() || w.MonthsCovered() != 0 ||
		len(w.Figures) != 0 {
		t.Errorf("nothing counts: %+v", w)
	}
}

func checkGeneric(t *testing.T, name string, w port.WageSummary) {
	t.Helper()
	gross, taxes, social, bav := reviewBefore(w)
	if !w.TaxableGross.Equal(w.Gross) || !w.GrossPay.Equal(gross) || !w.WithheldTax.Equal(taxes) ||
		!w.SocialContrib.Equal(social) || !w.PensionDeferral.Equal(bav) {
		t.Errorf("%s: generic %s %s %s %s %s, from the German fields %s %s %s %s %s", name, w.TaxableGross, w.GrossPay,
			w.WithheldTax, w.SocialContrib, w.PensionDeferral, w.Gross, gross, taxes, social, bav)
	}
	for _, a := range []struct {
		name       string
		got, field decimal.Decimal
	}{
		{"Lohnsteuer", de.Lohnsteuer(w), w.Lohnsteuer},
		{"Soli", de.Soli(w), w.Soli},
		{"Kirchensteuer", de.Kirchensteuer(w), w.Kirchensteuer},
		{"KirchensteuerOneOff", de.KirchensteuerOneOff(w), w.KirchensteuerOneOff},
		{"KV", de.KV(w), w.KVEmployee},
		{"PV", de.PV(w), w.PVEmployee},
		{"RV", de.RV(w), w.RVEmployee},
		{"AV", de.AV(w), w.AVEmployee},
		{"RVEmployer", de.RVEmployer(w), w.RVEmployer},
		{"RVEmployerProf", de.RVEmployerProf(w), w.RVEmployerProf},
		{"RVEmployeeProf", de.RVEmployeeProf(w), w.RVEmployeeProf},
		{"KVEmployerFree", de.KVEmployerFree(w), w.KVEmployerFree},
		{"PKVEmployerFree", de.PKVEmployerFree(w), w.PKVEmployerFree},
		{"PVEmployerFree", de.PVEmployerFree(w), w.PVEmployerFree},
		{"PKVReported", de.PKVReported(w), w.PKVReported},
		{"TaxFreeCommute", de.TaxFreeCommute(w), w.TaxFreeCommute},
		{"FlatTaxedCommute", de.FlatTaxedCommute(w), w.FlatTaxedCommute},
		{"RVEmployerEstimate", de.RVEmployerEstimate(w), w.RVEmployerEstimate},
		{"BAVInGross", de.BAVInGross(w), w.BAVInGross},
	} {
		if !a.got.Equal(a.field) {
			t.Errorf("%s: de.%s = %s, the field %s", name, a.name, a.got, a.field)
		}
	}
}

// Every summary of the stored fixtures: the generic amounts and the accessors agree with the
// German fields.
func TestGermanSummaryGenericAmountsOfFixtures(t *testing.T) {
	var slips []Payslip
	var certs []Certificate
	for _, text := range payrollFixtures() {
		switch Detect(text, "") {
		case KindPayslip:
			p, err := ParsePayslip(text)
			if err != nil {
				continue
			}
			slips = append(slips, Payslip{PayslipData: p, ID: uuid.New(), OwnerID: ownerA, DocumentID: uuid.New(),
				Parser: ParserDATEV, Visibility: scope.Household, Status: SlipCanonical})
		case KindCertificate:
			c, err := ParseCertificate(text)
			if err != nil {
				continue
			}
			certs = append(certs, Certificate{CertificateData: c, ID: uuid.New(), OwnerID: ownerA, DocumentID: uuid.New(),
				Parser: ParserDATEV, Visibility: scope.Household, Status: SlipCanonical})
		}
	}
	years := map[int]bool{}
	for _, p := range slips {
		years[p.Period.Year()] = true
	}
	for _, c := range certs {
		years[c.Year] = true
	}
	n := 0
	for y := range years {
		for _, w := range summarize(y, slips, certs) {
			checkGeneric(t, w.Employer, w)
			n++
		}
	}
	if n == 0 {
		t.Fatal("no summary")
	}
}

// The keys of port/de are the German pack's: each has a spec, in the places its accessor reads.
func TestGermanAccessorKeys(t *testing.T) {
	specs := dePayroll.FigureSpecs()
	for _, k := range []struct {
		key, pack string
		in        string
	}{
		{de.KeyLohnsteuer, figLohnsteuer, payrollsys.InSummary},
		{de.KeySoli, figSoli, payrollsys.InSummary},
		{de.KeyKirchensteuer, figKirchensteuer, payrollsys.InSummary},
		{de.KeyKV, figKV, payrollsys.InSummary},
		{de.KeyPV, figPV, payrollsys.InSummary},
		{de.KeyRV, figRV, payrollsys.InSummary},
		{de.KeyAV, figAV, payrollsys.InSummary},
		{de.KeyKV, figKV, payrollsys.InPayslip},
		{de.KeyRV, figRV, payrollsys.InPayslip},
		{de.KeyAV, figAV, payrollsys.InPayslip},
		{de.KeyBAV, figBAV, payrollsys.InPayslip},
		{de.KeyBAVEmployer, figBAVEmployer, payrollsys.InPayslip},
		{de.KeyYTDLohnsteuer, figYTDLohnsteuer, payrollsys.InPayslip},
		{de.KeyKirchensteuerOneOff, figKiStOneOff, payrollsys.InSummary},
		{de.KeyRVEmployerEstimate, figRVEmployerEstimate, payrollsys.InSummary},
		{de.KeyBAVInGross, figBAVInGross, payrollsys.InSummary},
		{de.Line("22a"), certLine("22a"), payrollsys.InSummary},
		{de.Line("24c"), certLine("24c"), payrollsys.InSummary},
	} {
		s, ok := payrollsys.Spec(specs, k.key)
		if k.key != k.pack || !ok || !slices.Contains(s.In, k.in) {
			t.Errorf("%s (pack %s): spec %+v %v, want it %s", k.key, k.pack, s, ok, k.in)
		}
	}
}

// A payslip month carries its figures: the accessors read what the German fields hold, the
// generic taxable gross is the Steuer-Brutto.
func TestKVContributionFigures(t *testing.T) {
	p := fullPayslip(t)
	p.Kind = PayslipRegular
	noTax := p
	noTax.Period, noTax.TaxGross, noTax.AV = time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC), nil, nil
	sc := scope.Scope{UserID: ownerA}
	cs := kvContributions([]Payslip{{PayslipData: p, ID: uuid.New(), OwnerID: ownerA, Parser: ParserDATEV, Status: SlipCanonical},
		{PayslipData: noTax, ID: uuid.New(), OwnerID: ownerA, Parser: ParserDATEV, Status: SlipCanonical}}, sc)
	if len(cs) != 2 {
		t.Fatalf("contributions %d", len(cs))
	}
	for _, c := range cs {
		if !de.KV(c).Equal(c.KV) || !de.RV(c).Equal(c.RV) || !de.AV(c).Equal(c.AV) || !de.BAV(c).Equal(c.BAV) ||
			!c.TaxableGross.Equal(c.TaxGross) || !de.PV(c).Equal(d("120.14")) || !de.BAVEmployer(c).Equal(d("30.19")) {
			t.Errorf("%s: kv %s/%s rv %s/%s av %s/%s bav %s/%s taxable %s/%s", c.Period.Format("2006-01"), de.KV(c), c.KV,
				de.RV(c), c.RV, de.AV(c), c.AV, de.BAV(c), c.BAV, c.TaxableGross, c.TaxGross)
		}
	}
	if _, printed := cs[1].Figures[de.KeyAV]; printed || !cs[1].TaxableGross.IsZero() {
		t.Errorf("May: unprinted AV or Steuer-Brutto in %+v", cs[1])
	}
}

func ptrDec(v decimal.Decimal) *decimal.Decimal { return &v }
