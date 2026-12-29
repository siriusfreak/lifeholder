package payroll

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/payroll/port"
	"github.com/siriusfreak/lifeholder/internal/platform/payrollsys"
)

// The German payroll as a payrollsys.Pack (ADR 0007 §1): the DATEV layout parser, the schemas of
// the LLM fallback, the plausibility checks, the line mapping of the wage summary and the specs of
// the German figures. The resolver around it (wages.go, reparse.go, salary*.go) is the module's.
//
// The German columns of payslips and wage_certificates map one to one onto figures and attrs
// (slipFigureFields, certFigureFields): the parser's reading converts to the generic shape and
// back without loss, and the store writes the figures next to the columns they came from (the
// expand step of ADR 0007 §2). The SQL functions of migration 20270204030000 compute the same
// figures from a row's columns; the two are tested against each other.

// dePayroll is the payroll pack of every household while all of them are German (the packs become
// selectable per installation with K4, ADR 0004 §3).
var dePayroll payrollsys.Pack = dePack{}

const deJurisdiction = "DE"

// The German figure and attribute keys.
const (
	figLohnsteuer    = "de:lohnsteuer"
	figSoli          = "de:soli"
	figKirchensteuer = "de:kirchensteuer"
	figKV            = "de:kv"
	figPV            = "de:pv"
	figRV            = "de:rv"
	figAV            = "de:av"
	figBAV           = "de:bav"
	figBAVEmployer   = "de:bav_employer"
	figYTDLohnsteuer = "de:ytd_lohnsteuer"
	attrTaxClass     = "de:tax_class"
	attrFaktor       = "de:faktor"
	// attrUnpaidPeriods is line 2 of a certificate (Zeiträume ohne Anspruch auf Arbeitslohn).
	attrUnpaidPeriods = "de:lstb.2"
	// The wage summary's own totals.
	figKiStOneOff         = "de:kirchensteuer_oneoff"
	figRVEmployerEstimate = "de:rv_employer_estimate"
	figBAVInGross         = "de:bav_in_gross"
)

// certLine is the figure key of a Lohnsteuerbescheinigung line ("22a" → "de:lstb.22a").
func certLine(line string) string { return "de:lstb." + line }

type figField struct {
	key string
	v   **decimal.Decimal
}

// slipFigureFields are the German columns of a payslip that are figures, by key: the taxes, the
// employee's social insurance shares, the bAV lines and the year-to-date Lohnsteuer. The other
// columns are generic (payrollsys.Payslip), tax class and Faktor are attrs.
func slipFigureFields(p *PayslipData) []figField {
	return []figField{{figLohnsteuer, &p.Lohnsteuer}, {figSoli, &p.Soli}, {figKirchensteuer, &p.Kirchensteuer},
		{figKV, &p.KV}, {figPV, &p.PV}, {figRV, &p.RV}, {figAV, &p.AV}, {figBAV, &p.BAV}, {figBAVEmployer, &p.BAVEmployer},
		{figYTDLohnsteuer, &p.YTDLohnsteuer}}
}

// certFigureFields are the lines of a certificate that are figures besides line 4 (Lohnsteuer,
// always printed) and line 3 (the generic Gross).
func certFigureFields(c *CertificateData) []figField {
	return []figField{{certLine("5"), &c.Soli}, {certLine("6"), &c.Kirchensteuer}, {certLine("7"), &c.KirchensteuerSpouse},
		{certLine("13"), &c.KirchensteuerOneOff}, {certLine("14"), &c.KirchensteuerOneOffSpouse},
		{certLine("15"), &c.WageReplacement}, {certLine("17"), &c.CommuteTaxFree}, {certLine("18"), &c.CommuteFlatTaxed},
		{certLine("22a"), &c.RVEmployer}, {certLine("22b"), &c.RVEmployerProf}, {certLine("23a"), &c.RVEmployee},
		{certLine("23b"), &c.RVEmployeeProf}, {certLine("24a"), &c.KVEmployerFree}, {certLine("24b"), &c.PKVEmployerFree},
		{certLine("24c"), &c.PVEmployerFree}, {certLine("25"), &c.KVEmployee}, {certLine("26"), &c.PVEmployee},
		{certLine("27"), &c.AVEmployee}, {certLine("28"), &c.PKVReported}}
}

// slipOf is a German payslip reading in the generic shape.
func slipOf(p PayslipData) payrollsys.Payslip {
	g := payrollsys.Payslip{Employer: p.Employer, Period: p.Period, Currency: p.Currency, Kind: string(p.Kind),
		IssuedOn: p.IssuedOn, Gross: p.Gross, Net: p.Net, TaxableGross: p.TaxGross, Payout: p.Payout, OneOff: p.OneOff,
		Equity: p.Equity, EquityKind: p.EquityKind, EquitySold: p.EquitySold, EquityFree: p.EquityFree,
		YTDTaxableGross: p.YTDTaxGross, VacationTaken: p.VacationTaken}
	for _, f := range slipFigureFields(&p) {
		if *f.v != nil {
			if g.Figures == nil {
				g.Figures = map[string]decimal.Decimal{}
			}
			g.Figures[f.key] = **f.v
		}
	}
	g.Attrs = slipAttrs(p)
	g.WithheldTax, g.SocialContrib = slipTotals(p)
	for _, b := range p.Benefits {
		g.Benefits = append(g.Benefits, payrollsys.Benefit(b))
	}
	return g
}

// slipDataOf is the German payslip of a generic one: slipOf's inverse.
func slipDataOf(g payrollsys.Payslip) PayslipData {
	p := PayslipData{Employer: g.Employer, Period: g.Period, Currency: g.Currency, Kind: PayslipKind(g.Kind),
		IssuedOn: g.IssuedOn, Gross: g.Gross, Net: g.Net, TaxGross: g.TaxableGross, Payout: g.Payout, OneOff: g.OneOff,
		Equity: g.Equity, EquityKind: g.EquityKind, EquitySold: g.EquitySold, EquityFree: g.EquityFree,
		YTDTaxGross: g.YTDTaxableGross, VacationTaken: g.VacationTaken}
	for _, f := range slipFigureFields(&p) {
		if v, ok := g.Figures[f.key]; ok {
			*f.v = &v
		}
	}
	if c, err := strconv.Atoi(g.Attrs[attrTaxClass]); err == nil && c >= 1 && c <= 6 {
		p.TaxClass = c
	}
	if s, ok := g.Attrs[attrFaktor]; ok {
		if f, err := decimal.NewFromString(s); err == nil {
			p.Faktor = &f
		}
	}
	for _, b := range g.Benefits {
		p.Benefits = append(p.Benefits, Benefit(b))
	}
	return p
}

// slipAttrs are the tax class (1..6, the stored range) and the Faktor (as numeric(4,3) prints it).
func slipAttrs(p PayslipData) map[string]string {
	var a map[string]string
	set := func(k, v string) {
		if a == nil {
			a = map[string]string{}
		}
		a[k] = v
	}
	if p.TaxClass >= 1 && p.TaxClass <= 6 {
		set(attrTaxClass, strconv.Itoa(p.TaxClass))
	}
	// The range of the old column's CHECK (payslips.faktor numeric(4, 3), 0 < faktor <= 1), which no longer
	// guards the value since the contract release writes it to attrs only (T10).
	if p.Faktor != nil && p.Faktor.IsPositive() && !p.Faktor.GreaterThan(decimal.NewFromInt(1)) {
		set(attrFaktor, p.Faktor.StringFixed(3))
	}
	return a
}

// slipTotals are a German payslip's withheld taxes (Lohnsteuer + Soli + Kirchensteuer) and the
// employee's social insurance shares (KV + PV + RV + AV), each nil when none of its parts is
// printed. Parts are taken at cents, as the columns hold them.
func slipTotals(p PayslipData) (withheld, social *decimal.Decimal) {
	return sumCents(p.Lohnsteuer, p.Soli, p.Kirchensteuer), sumCents(p.KV, p.PV, p.RV, p.AV)
}

// certTotals are a certificate's withheld taxes (lines 4 to 7) and the employee's social insurance
// contributions (lines 23a, 23b and 25 to 27).
func certTotals(c CertificateData) (withheld, social *decimal.Decimal) {
	lst := c.Lohnsteuer
	return sumCents(&lst, c.Soli, c.Kirchensteuer, c.KirchensteuerSpouse),
		sumCents(c.RVEmployee, c.RVEmployeeProf, c.KVEmployee, c.PVEmployee, c.AVEmployee)
}

func sumCents(parts ...*decimal.Decimal) *decimal.Decimal {
	var sum *decimal.Decimal
	for _, d := range parts {
		if d == nil {
			continue
		}
		s := d.Round(2)
		if sum != nil {
			s = s.Add(*sum)
		}
		sum = &s
	}
	return sum
}

// certOf is a German certificate reading in the generic shape.
func certOf(c CertificateData) payrollsys.Certificate {
	g := payrollsys.Certificate{Employer: c.Employer, EmployerTaxNo: c.EmployerTaxNo, Year: c.Year, PeriodFrom: c.PeriodFrom,
		PeriodTo: c.PeriodTo, Currency: "EUR", IssuedOn: c.IssuedOn, Corrected: c.Corrected, Gross: c.Gross,
		Figures: map[string]decimal.Decimal{certLine("4"): c.Lohnsteuer}}
	for _, f := range certFigureFields(&c) {
		if *f.v != nil {
			g.Figures[f.key] = **f.v
		}
	}
	if c.UnpaidPeriods != "" {
		g.Attrs = map[string]string{attrUnpaidPeriods: c.UnpaidPeriods}
	}
	g.WithheldTax, g.SocialContrib = certTotals(c)
	return g
}

// certDataOf is certOf's inverse.
func certDataOf(g payrollsys.Certificate) CertificateData {
	c := CertificateData{Employer: g.Employer, EmployerTaxNo: g.EmployerTaxNo, Year: g.Year, PeriodFrom: g.PeriodFrom,
		PeriodTo: g.PeriodTo, IssuedOn: g.IssuedOn, Corrected: g.Corrected, Gross: g.Gross, Lohnsteuer: g.Figures[certLine("4")],
		UnpaidPeriods: g.Attrs[attrUnpaidPeriods]}
	for _, f := range certFigureFields(&c) {
		if v, ok := g.Figures[f.key]; ok {
			*f.v = &v
		}
	}
	return c
}

// storedSlipFigures are what the store writes next to a payslip's German columns: figures and attrs
// as JSON objects and the two totals, from the values as the columns hold them (amounts at cents,
// the Faktor at three places), so they equal what payroll_payslip_de_figures,
// payroll_payslip_de_attrs, payroll_payslip_de_withheld_tax and payroll_payslip_de_social_contrib
// (migration 20270204030000) compute from the stored row.
func storedSlipFigures(p PayslipData) (figures, attrs string, withheld, social *decimal.Decimal) {
	fs := map[string]json.Number{}
	for _, f := range slipFigureFields(&p) {
		if *f.v != nil {
			fs[f.key] = json.Number((*f.v).StringFixed(2))
		}
	}
	withheld, social = slipTotals(p)
	return jsonObject(fs), jsonObject(slipAttrs(p)), withheld, social
}

// storedCertificateFigures are the figures the store writes next to a certificate's line columns
// (payroll_certificate_de_figures computes the same from the stored row).
func storedCertificateFigures(c CertificateData) string {
	fs := map[string]json.Number{certLine("4"): json.Number(c.Lohnsteuer.StringFixed(2))}
	for _, f := range certFigureFields(&c) {
		if *f.v != nil {
			fs[f.key] = json.Number((*f.v).StringFixed(2))
		}
	}
	return jsonObject(fs)
}

// jsonObject encodes a map as a JSON object; an empty or nil map is {} (the columns' default).
func jsonObject[V any](m map[string]V) string {
	if len(m) == 0 {
		return "{}"
	}
	b, err := json.Marshal(m)
	if err != nil {
		panic("payroll: figures: " + err.Error()) // numbers and strings only
	}
	return string(b)
}

type dePack struct{}

var _ payrollsys.Pack = dePack{}

func (dePack) Jurisdiction() string { return deJurisdiction }

// Parsers is the DATEV layout parser (German and English prints of the payslip and the
// Lohnsteuerbescheinigung).
func (dePack) Parsers() []payrollsys.Parser { return []payrollsys.Parser{datevParser{}} }

// LLMSchemas are the schemas of the fallback extraction (extract.go); they do not depend on the
// reader's language.
func (dePack) LLMSchemas(string) (payslip, certificate json.RawMessage) {
	return payslipSchema, certificateSchema
}

// Plausible is checkPayslip over the German reading.
func (dePack) Plausible(p payrollsys.Payslip) []string {
	codes := checkPayslip(slipDataOf(p))
	if codes == "" {
		return nil
	}
	return strings.Split(codes, ",")
}

// Summarize is the line mapping of the wage summary (port.WageSummary): certificate lines and
// payslip figures onto the year's totals. Line 4 and the payslips' Lohnsteuer make de:lohnsteuer,
// lines 6 and 7 and the payslips' Kirchensteuer de:kirchensteuer, line 23a and the payslips' RV
// de:rv (25, 26, 27 and KV, PV, AV likewise); lines 13 and 14 make de:kirchensteuer_oneoff; the
// certificate-only lines keep their keys (de:lstb.22a, ...). The payslips' RV is also the
// employer's estimated share (de:rv_employer_estimate, borne half each, §168 Abs. 1 Nr. 1 SGB VI),
// and the bAV of a payslip summed with its Gesamt-Brutto (no Steuer-Brutto) is de:bav_in_gross.
// A value not printed adds zero, so every source adds to every key it maps to.
func (dePack) Summarize(_ int, slips []payrollsys.Payslip, certs []payrollsys.Certificate) payrollsys.Figures {
	var f payrollsys.Figures
	v := map[string]decimal.Decimal{}
	add := func(k string, d decimal.Decimal) { v[k] = v[k].Add(d) }
	at := func(fs map[string]decimal.Decimal, k string) decimal.Decimal {
		if d, ok := fs[k]; ok {
			return d
		}
		return decimal.Zero
	}
	for _, c := range certs {
		f.Gross, f.TaxableGross = f.Gross.Add(c.Gross), f.TaxableGross.Add(c.Gross)
		f.WithheldTax, f.SocialContrib = f.WithheldTax.Add(val(c.WithheldTax)), f.SocialContrib.Add(val(c.SocialContrib))
		add(figLohnsteuer, at(c.Figures, certLine("4")))
		add(figSoli, at(c.Figures, certLine("5")))
		add(figKirchensteuer, at(c.Figures, certLine("6")))
		add(figKirchensteuer, at(c.Figures, certLine("7")))
		add(figKiStOneOff, at(c.Figures, certLine("13")))
		add(figKiStOneOff, at(c.Figures, certLine("14")))
		add(figRV, at(c.Figures, certLine("23a")))
		add(figKV, at(c.Figures, certLine("25")))
		add(figPV, at(c.Figures, certLine("26")))
		add(figAV, at(c.Figures, certLine("27")))
		for _, l := range certOnlyLines {
			add(certLine(l), at(c.Figures, certLine(l)))
		}
	}
	for _, s := range slips {
		gross := s.Gross
		if s.TaxableGross != nil {
			gross = *s.TaxableGross
		} else {
			add(figBAVInGross, at(s.Figures, figBAV))
		}
		f.Gross, f.TaxableGross = f.Gross.Add(s.Gross), f.TaxableGross.Add(gross)
		f.WithheldTax, f.SocialContrib = f.WithheldTax.Add(val(s.WithheldTax)), f.SocialContrib.Add(val(s.SocialContrib))
		f.Payout = f.Payout.Add(val(s.Payout))
		add(figLohnsteuer, at(s.Figures, figLohnsteuer))
		add(figSoli, at(s.Figures, figSoli))
		add(figKirchensteuer, at(s.Figures, figKirchensteuer))
		add(figRV, at(s.Figures, figRV))
		add(figRVEmployerEstimate, at(s.Figures, figRV))
		add(figKV, at(s.Figures, figKV))
		add(figPV, at(s.Figures, figPV))
		add(figAV, at(s.Figures, figAV))
	}
	f.Values = v
	return f
}

// certOnlyLines are the certificate lines the summary sums under their own keys.
var certOnlyLines = []string{"17", "18", "22a", "22b", "23b", "24a", "24b", "24c", "28"}

// FigureSpecs are the German figures: the payslip columns, the certificate lines and the summary's
// own totals.
func (dePack) FigureSpecs() []payrollsys.FigureSpec { return slices.Clone(deFigureSpecs) }

var (
	inSlipSum = []string{payrollsys.InPayslip, payrollsys.InSummary}
	inSlip    = []string{payrollsys.InPayslip}
	inCert    = []string{payrollsys.InCertificate}
	inCertSum = []string{payrollsys.InCertificate, payrollsys.InSummary}
	inSum     = []string{payrollsys.InSummary}
)

var deFigureSpecs = []payrollsys.FigureSpec{
	{Key: figLohnsteuer, Label: "Wage tax (Lohnsteuer)", Unit: "EUR", Group: payrollsys.GroupTax, In: inSlipSum},
	{Key: figSoli, Label: "Solidarity surcharge", Unit: "EUR", Group: payrollsys.GroupTax, In: inSlipSum},
	{Key: figKirchensteuer, Label: "Church tax", Unit: "EUR", Group: payrollsys.GroupTax, In: inSlipSum},
	{Key: figKV, Label: "Health insurance, employee share", Unit: "EUR", Group: payrollsys.GroupSocial, In: inSlipSum},
	{Key: figPV, Label: "Long-term care insurance, employee share", Unit: "EUR", Group: payrollsys.GroupSocial, In: inSlipSum},
	{Key: figRV, Label: "Pension insurance, employee share", Unit: "EUR", Group: payrollsys.GroupSocial, In: inSlipSum},
	{Key: figAV, Label: "Unemployment insurance, employee share", Unit: "EUR", Group: payrollsys.GroupSocial, In: inSlipSum},
	{Key: figBAV, Label: "Salary conversion into a company pension (Entgeltumwandlung)", Unit: "EUR", Group: payrollsys.GroupPension, In: inSlip},
	{Key: figBAVEmployer, Label: "Employer's company pension contribution", Unit: "EUR", Group: payrollsys.GroupPension, In: inSlip},
	{Key: figYTDLohnsteuer, Label: "Wage tax, year to date", Unit: "EUR", Group: payrollsys.GroupTax, In: inSlip},
	{Key: certLine("4"), Label: "Line 4: wage tax withheld", Unit: "EUR", Group: payrollsys.GroupTax, In: inCert},
	{Key: certLine("5"), Label: "Line 5: solidarity surcharge", Unit: "EUR", Group: payrollsys.GroupTax, In: inCert},
	{Key: certLine("6"), Label: "Line 6: church tax", Unit: "EUR", Group: payrollsys.GroupTax, In: inCert},
	{Key: certLine("7"), Label: "Line 7: church tax of the spouse", Unit: "EUR", Group: payrollsys.GroupTax, In: inCert},
	{Key: certLine("13"), Label: "Line 13: church tax on lines 9 and 10", Unit: "EUR", Group: payrollsys.GroupTax, In: inCert},
	{Key: certLine("14"), Label: "Line 14: church tax of the spouse on lines 9 and 10", Unit: "EUR", Group: payrollsys.GroupTax, In: inCert},
	{Key: certLine("15"), Label: "Line 15: wage replacement benefits", Unit: "EUR", Group: payrollsys.GroupOther, In: inCert},
	{Key: certLine("17"), Label: "Line 17: tax-free commuting allowance", Unit: "EUR", Group: payrollsys.GroupOther, In: inCertSum},
	{Key: certLine("18"), Label: "Line 18: flat-taxed commuting allowance", Unit: "EUR", Group: payrollsys.GroupOther, In: inCertSum},
	{Key: certLine("22a"), Label: "Line 22a: employer's statutory pension insurance share", Unit: "EUR", Group: payrollsys.GroupSocial, In: inCertSum},
	{Key: certLine("22b"), Label: "Line 22b: employer's professional pension scheme share", Unit: "EUR", Group: payrollsys.GroupPension, In: inCertSum},
	{Key: certLine("23a"), Label: "Line 23a: employee's statutory pension insurance share", Unit: "EUR", Group: payrollsys.GroupSocial, In: inCert},
	{Key: certLine("23b"), Label: "Line 23b: employee's professional pension scheme share", Unit: "EUR", Group: payrollsys.GroupPension, In: inCertSum},
	{Key: certLine("24a"), Label: "Line 24a: tax-free employer subsidy to statutory health insurance", Unit: "EUR", Group: payrollsys.GroupSocial, In: inCertSum},
	{Key: certLine("24b"), Label: "Line 24b: tax-free employer subsidy to private health insurance", Unit: "EUR", Group: payrollsys.GroupSocial, In: inCertSum},
	{Key: certLine("24c"), Label: "Line 24c: tax-free employer subsidy to statutory care insurance", Unit: "EUR", Group: payrollsys.GroupSocial, In: inCertSum},
	{Key: certLine("25"), Label: "Line 25: employee's statutory health insurance contributions", Unit: "EUR", Group: payrollsys.GroupSocial, In: inCert},
	{Key: certLine("26"), Label: "Line 26: employee's care insurance contributions", Unit: "EUR", Group: payrollsys.GroupSocial, In: inCert},
	{Key: certLine("27"), Label: "Line 27: employee's unemployment insurance contributions", Unit: "EUR", Group: payrollsys.GroupSocial, In: inCert},
	{Key: certLine("28"), Label: "Line 28: private health and care insurance contributions", Unit: "EUR", Group: payrollsys.GroupSocial, In: inCertSum},
	{Key: figKiStOneOff, Label: "Church tax on lines 9 and 10, both spouses", Unit: "EUR", Group: payrollsys.GroupTax, In: inSum},
	{Key: figRVEmployerEstimate, Label: "Employer's pension insurance share, estimated from payslips", Unit: "EUR", Group: payrollsys.GroupSocial, In: inSum},
	{Key: figBAVInGross, Label: "Salary conversion still inside the summed gross", Unit: "EUR", Group: payrollsys.GroupPension, In: inSum},
}

// deSummary fills the German totals of a wage summary from the pack's figures: German accessors
// over the generic Figures (ADR 0007 §2), so the summary's fields keep their meaning. The figures
// themselves and the generic amounts go onto the summary too (deGeneric).
func deSummary(w *port.WageSummary, f payrollsys.Figures) {
	w.Gross = f.TaxableGross
	w.Lohnsteuer, w.Soli, w.Kirchensteuer = f.Value(figLohnsteuer), f.Value(figSoli), f.Value(figKirchensteuer)
	w.KirchensteuerOneOff = f.Value(figKiStOneOff)
	w.RVEmployee, w.KVEmployee, w.PVEmployee, w.AVEmployee = f.Value(figRV), f.Value(figKV), f.Value(figPV), f.Value(figAV)
	w.RVEmployer, w.RVEmployerProf, w.RVEmployeeProf = f.Value(certLine("22a")), f.Value(certLine("22b")), f.Value(certLine("23b"))
	w.KVEmployerFree, w.PKVEmployerFree, w.PVEmployerFree = f.Value(certLine("24a")), f.Value(certLine("24b")), f.Value(certLine("24c"))
	w.PKVReported = f.Value(certLine("28"))
	w.TaxFreeCommute, w.FlatTaxedCommute = f.Value(certLine("17")), f.Value(certLine("18"))
	w.RVEmployerEstimate, w.BAVInGross = f.Value(figRVEmployerEstimate), f.Value(figBAVInGross)
	deGeneric(w, f)
}

// deGeneric fills a summary's generic amounts and figures (ADR 0007 §4) the way a German year adds
// up from gross to net: the taxes are every tax withheld, the church tax of lines 13 and 14
// included (Figures.WithheldTax, the certificates' lines 4 to 7, leaves it out); the social
// contributions are what the employee bore, so a Firmenzahler's lines 25 and 26 count without the
// employer's tax-free subsidy of lines 24a and 24c in them (line 23b, a professional pension
// scheme, is a pension figure); the pension deferral is the Entgeltumwandlung of every canonical
// payslip (w.BAV, the resolver's), which line 3 and the Steuer-Brutto leave out. The year review
// (reports) computed exactly this from the German fields before it read the generic amounts.
func deGeneric(w *port.WageSummary, f payrollsys.Figures) {
	own := func(total, subsidy decimal.Decimal) decimal.Decimal {
		return total.Sub(decimal.Max(decimal.Zero, decimal.Min(subsidy, total)))
	}
	w.Figures = f.Values
	w.TaxableGross, w.Payout = f.TaxableGross, f.Payout
	w.PensionDeferral = w.BAV
	w.GrossPay = f.TaxableGross.Add(w.BAV).Sub(f.Value(figBAVInGross))
	w.WithheldTax = f.Value(figLohnsteuer).Add(f.Value(figSoli)).Add(f.Value(figKirchensteuer)).Add(f.Value(figKiStOneOff))
	w.SocialContrib = f.Value(figRV).Add(own(f.Value(figKV), f.Value(certLine("24a")))).
		Add(own(f.Value(figPV), f.Value(certLine("24c")))).Add(f.Value(figAV))
}

// datevParser is the DATEV layout parser (parse.go) behind payrollsys.Parser. Its id is the legacy
// bare key "datev": rows store it and the previous release branches on it (ADR 0007 §1).
type datevParser struct{}

var _ payrollsys.Parser = datevParser{}

func (datevParser) ID() string   { return string(ParserDATEV) }
func (datevParser) Version() int { return ParserVersion }

func (datevParser) Detect(text, docType string) payrollsys.Kind {
	return payrollsys.Kind(Detect(text, docType))
}

func (datevParser) ParsePayslip(text string) (payrollsys.Payslip, error) {
	p, err := ParsePayslip(text)
	if err != nil {
		return payrollsys.Payslip{}, err
	}
	return slipOf(p), nil
}

func (datevParser) ParseCertificate(text string) (payrollsys.Certificate, error) {
	c, err := ParseCertificate(text)
	if err != nil {
		return payrollsys.Certificate{}, err
	}
	return certOf(c), nil
}

// detect finds the layout parser of the household's pack that recognises text; nil and KindNone
// when none does.
func detect(text, docType string) (payrollsys.Parser, Kind) {
	for _, pr := range dePayroll.Parsers() {
		if k := pr.Detect(text, docType); k != payrollsys.KindNone {
			return pr, Kind(k)
		}
	}
	return nil, KindNone
}

// parsePayslipWith reads a payslip with a layout parser, in the module's shape.
func parsePayslipWith(pr payrollsys.Parser, text string) (PayslipData, error) {
	g, err := pr.ParsePayslip(text)
	if err != nil {
		return PayslipData{}, err
	}
	return slipDataOf(g), nil
}

// parseCertificateWith reads a certificate with a layout parser, in the module's shape.
func parseCertificateWith(pr payrollsys.Parser, text string) (CertificateData, error) {
	g, err := pr.ParseCertificate(text)
	if err != nil {
		return CertificateData{}, err
	}
	return certDataOf(g), nil
}
