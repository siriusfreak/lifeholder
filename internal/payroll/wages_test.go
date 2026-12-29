package payroll

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/payroll/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestDetectPayrollPrints(t *testing.T) {
	for name, tc := range map[string]struct {
		text, docType string
		want          Kind
	}{
		"german payslip":       {datevMarch, "payslip", KindPayslip},
		"english pay advice":   {datevMarchEN, "payslip", KindPayslip},
		"german LStB":          {lstb("", "01.02.", "31.12.", "120.000,00", "30.000,00", "18.12.2025"), "payslip", KindCertificate},
		"english LStB":         {lstbEN, "payslip", KindCertificate},
		"meldebescheinigung":   {meldebescheinigung, "payslip", KindNone},
		"meldebescheinigung 2": {meldebescheinigung, "", KindNone},
	} {
		if got := Detect(tc.text, tc.docType); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

func TestParseDATEVMonthlyColumns(t *testing.T) {
	p, err := ParsePayslip(datevMarch)
	if err != nil {
		t.Fatal(err)
	}
	// The monthly column, not the Verdienstbescheinigung's year-to-date values; the employer from the
	// return address, not the form's title.
	if p.Employer != "Muster Werke GmbH" || p.Period.Month() != time.March || !p.Gross.Equal(d("9550")) ||
		!eq(p.TaxGross, "9500") || !eq(p.Lohnsteuer, "1700") || !p.Net.Equal(d("6896.70")) || !eq(p.Payout, "6159.81") {
		t.Errorf("march = %q %v %s tg %v lst %v net %s pay %v", p.Employer, p.Period, p.Gross, p.TaxGross, p.Lohnsteuer, p.Net, p.Payout)
	}
	// A Firmenzahler: the SV block prints no KV, the «Gesamtbeitrag zur KV» is deducted from the net
	// and no subsidy line is printed, so the employee's share is half of it (§257 SGB V).
	if !eq(p.RV, "748.65") || !eq(p.AV, "104.65") || p.PV != nil || !eq(p.KV, "471.32") {
		t.Errorf("sv = rv %v av %v pv %v kv %v", p.RV, p.AV, p.PV, p.KV)
	}
	if !eq(p.YTDTaxGross, "28500") || !eq(p.YTDLohnsteuer, "5100") || p.TaxClass != 1 || p.Kind != PayslipRegular ||
		p.IssuedOn == nil || p.IssuedOn.Format(time.DateOnly) != "2025-03-25" || p.OneOff != nil || p.Equity != nil {
		t.Errorf("ytd %v/%v class %d kind %s issued %v", p.YTDTaxGross, p.YTDLohnsteuer, p.TaxClass, p.Kind, p.IssuedOn)
	}
	if r := checkPayslip(p); r != "" {
		t.Errorf("review %q", r)
	}

	// The English twin reads the same values.
	en, err := ParsePayslip(datevMarchEN)
	if err != nil {
		t.Fatal(err)
	}
	if en.Employer != p.Employer || !en.Period.Equal(p.Period) || !en.Gross.Equal(p.Gross) || !en.Net.Equal(p.Net) ||
		!eq(en.TaxGross, "9500") || !eq(en.Lohnsteuer, "1700") || !eq(en.Payout, "6159.81") || !eq(en.RV, "748.65") ||
		!eq(en.YTDTaxGross, "28500") || en.IssuedOn == nil || !en.IssuedOn.Equal(*p.IssuedOn) || en.TaxClass != 1 {
		t.Errorf("english = %+v", en)
	}
	// Transcription variants of the Steuer block read the same.
	for _, row := range []string{"Taxable gross income L 9.500,00 Wage tax 1.700,00",
		"Tax deductions: Tx L Taxable gross income 9.500,00 Wage tax 1.700,00; Tax deductions 1.700,00",
		"L taxable gross 9.500,00, wage tax 1.700,00; Tax deductions 1.700,00"} {
		v, err := ParsePayslip(strings.Replace(datevMarchEN, "L Taxable gross income 9.500,00 Wage tax 1.700,00", row, 1))
		if err != nil || !eq(v.TaxGross, "9500") || !eq(v.Lohnsteuer, "1700") {
			t.Errorf("%q: tg %v lst %v %v", row, v.TaxGross, v.Lohnsteuer, err)
		}
	}
	// A transcription run together into prose has no layout: the LLM reads it.
	if _, err := ParsePayslip(strings.Join(lines(datevMarch), " ")); !errors.Is(err, ErrUnparsed) {
		t.Errorf("prose = %v", err)
	}
	if contentKey(Payslip{PayslipData: en}) != contentKey(Payslip{PayslipData: p}) {
		t.Error("the English twin is not recognised as the same payslip")
	}
}

func TestParseDATEVSonstigeBezuege(t *testing.T) {
	p, err := ParsePayslip(datevJuly)
	if err != nil {
		t.Fatal(err)
	}
	// Steuer-Brutto and Lohnsteuer are L + S; the S row is the month's sonstige Bezüge.
	if !eq(p.TaxGross, "16500") || !eq(p.Lohnsteuer, "4500") || !eq(p.OneOff, "7000") || p.Equity != nil {
		t.Errorf("july tg %v lst %v one-off %v", p.TaxGross, p.Lohnsteuer, p.OneOff)
	}

	r, err := ParsePayslip(datevRSU)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Gross.Equal(d("51550")) || !eq(r.TaxGross, "49500") || !eq(r.Lohnsteuer, "18500") || !eq(r.Soli, "924") ||
		!eq(r.Equity, "42000") || !eq(r.OneOff, "40000") || !eq(r.Payout, "1480") || !eq(r.YTDTaxGross, "78000") {
		t.Errorf("rsu = gross %s tg %v lst %v soli %v equity %v one-off %v pay %v", r.Gross, r.TaxGross, r.Lohnsteuer, r.Soli,
			r.Equity, r.OneOff, r.Payout)
	}
	if rev := checkPayslip(r); rev != "" {
		t.Errorf("RSU month flagged: %q", rev)
	}
	// A payout below zero (Überzahlung after a vesting) keeps its sign.
	neg, err := ParsePayslip(strings.Replace(datevRSU, "Auszahlungsbetrag 1.480,00", "Auszahlungsbetrag 2.000,00-", 1))
	if err != nil || !eq(neg.Payout, "-2000") {
		t.Errorf("negative payout = %v %v", neg.Payout, err)
	}
}

func TestParseDATEVKinds(t *testing.T) {
	corr, err := ParsePayslip(strings.Replace(datevMarch, "Abrechnung der Brutto/Netto-Bezüge für März 2025",
		"Korrekturabrechnung der Brutto/Netto-Bezüge für März 2025", 1))
	if err != nil || corr.Kind != PayslipCorrection {
		t.Errorf("correction = %s %v", corr.Kind, err)
	}
	sup, err := ParsePayslip(strings.Replace(datevMarch, "Abrechnung der Brutto/Netto-Bezüge für März 2025",
		"Sonderabrechnung der Brutto/Netto-Bezüge für März 2025", 1))
	if err != nil || sup.Kind != PayslipSupplement {
		t.Errorf("supplement = %s %v", sup.Kind, err)
	}
}

func TestCheckPayslip(t *testing.T) {
	good, _ := ParsePayslip(datevMarch)
	ytdAsMonth := good
	v := d("28500") // the old misreading: the YTD Steuer-Brutto as the month's
	ytdAsMonth.TaxGross = &v
	tooMuchTax := good
	l := d("5000")
	tooMuchTax.Lohnsteuer = &l
	ytdLow := good
	y := d("9000")
	ytdLow.YTDTaxGross = &y
	noNet := good
	noNet.Net = d("0")
	for name, tc := range map[string]struct {
		p    PayslipData
		want string
	}{
		"plausible":         {good, ""},
		"ytd as month":      {ytdAsMonth, ReviewTaxGrossTooHigh},
		"month above ytd":   {ytdLow, ReviewYTDBelowMonth},
		"lohnsteuer > 45 %": {tooMuchTax, ReviewLohnsteuerTooHigh},
		"no net":            {noNet, ReviewNetZero},
	} {
		if got := checkPayslip(tc.p); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

func TestParseDATEVCertificate(t *testing.T) {
	c, err := ParseCertificate(lstb("", "01.02.", "31.12.", "120.000,00", "30.000,00", "18.12.2025"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Employer != "Muster Werke GmbH" || c.EmployerTaxNo != "1127012345678" || c.Year != 2025 || c.PeriodFrom == nil ||
		c.PeriodFrom.Format(time.DateOnly) != "2025-02-01" || c.PeriodTo.Format(time.DateOnly) != "2025-12-31" ||
		!c.Gross.Equal(d("120000")) || !c.Lohnsteuer.Equal(d("30000")) || c.IssuedOn == nil ||
		c.IssuedOn.Format(time.DateOnly) != "2025-12-18" || c.Corrected {
		t.Errorf("lstb = %q %q %d %v %v %s %s %v %v", c.Employer, c.EmployerTaxNo, c.Year, c.PeriodFrom, c.PeriodTo, c.Gross,
			c.Lohnsteuer, c.IssuedOn, c.Corrected)
	}
	if !eq(c.RVEmployer, "7000") || !eq(c.KVEmployerFree, "4000") || !eq(c.PVEmployerFree, "900") || !eq(c.KVEmployee, "8000") {
		t.Errorf("lines = %v %v %v %v", c.RVEmployer, c.KVEmployerFree, c.PVEmployerFree, c.KVEmployee)
	}
	en, err := ParseCertificate(lstbEN)
	if err != nil {
		t.Fatal(err)
	}
	if en.Employer != "Muster Werke GmbH" || en.EmployerTaxNo != "1127012345678" || en.Year != 2025 ||
		en.PeriodFrom.Format(time.DateOnly) != "2025-02-01" || !en.Gross.Equal(d("120000")) || !en.Lohnsteuer.Equal(d("30000")) ||
		en.IssuedOn == nil || !eq(en.PVEmployerFree, "900") {
		t.Errorf("english lstb = %+v", en)
	}
	corr, _ := ParseCertificate(lstb("Korrigierte ", "01.02.", "31.12.", "121.000,00", "30.200,00", "10.02.2026"))
	if !corr.Corrected {
		t.Error("corrected certificate not recognised")
	}
	// Line 2 periods without wage claim are kept as printed.
	gap, _ := ParseCertificate(strings.Replace(lstb("", "01.01.", "31.12.", "60.000,00", "9.000,00", "01.02.2026"),
		"3. Bruttoarbeitslohn", "2. Zeiträume ohne Anspruch auf Arbeitslohn: 01.03.-31.03.\n3. Bruttoarbeitslohn", 1))
	if gap.UnpaidPeriods != "01.03.-31.03." {
		t.Errorf("line 2 = %q", gap.UnpaidPeriods)
	}
}

var (
	ownerA = uuid.MustParse("00000000-0000-0000-0000-00000000000a")
	ownerB = uuid.MustParse("00000000-0000-0000-0000-00000000000b")
)

// mk builds a stored payslip from parsed text.
func mk(t *testing.T, text string, owner uuid.UUID, parser Parser, created time.Time, vis scope.Visibility) Payslip {
	t.Helper()
	p, err := ParsePayslip(text)
	if err != nil {
		t.Fatal(err)
	}
	return Payslip{PayslipData: p, ID: uuid.New(), OwnerID: owner, DocumentID: uuid.New(), Parser: parser, CreatedAt: created,
		Visibility: vis, Review: checkPayslip(p)}
}

func cert(t *testing.T, text string, owner uuid.UUID, created time.Time) Certificate {
	t.Helper()
	c, err := ParseCertificate(text)
	if err != nil {
		t.Fatal(err)
	}
	return Certificate{CertificateData: c, ID: uuid.New(), OwnerID: owner, DocumentID: uuid.New(), Parser: ParserDATEV,
		CreatedAt: created, Visibility: scope.Private, Review: checkCertificate(c)}
}

func TestResolvePayslipsDuplicates(t *testing.T) {
	de := mk(t, datevMarch, ownerA, ParserDATEV, t0, scope.Private)
	en := mk(t, datevMarchEN, ownerA, ParserDATEV, t0.Add(time.Minute), scope.Private)
	again := mk(t, datevMarch, ownerA, ParserDATEV, t0.Add(time.Hour), scope.Private) // uploaded twice
	// The other parser's reading of a third copy, with the old misread Steuer-Brutto: same gross and
	// net, so the same payslip; the plausible reading represents it.
	llm := mk(t, datevMarch, ownerA, ParserLLM, t0.Add(2*time.Hour), scope.Private)
	v := d("28500")
	llm.TaxGross, llm.Review = &v, checkPayslip(PayslipData{Gross: llm.Gross, Net: llm.Net, TaxGross: &v})
	spouse := mk(t, datevMarch, ownerB, ParserDATEV, t0, scope.Household) // same text, other person
	res := resolvePayslips([]Payslip{de, en, again, llm, spouse})
	canon := 0
	for _, p := range res[:4] {
		if p.Status == SlipCanonical {
			canon++
			if p.Copies != 3 || p.Review != "" {
				t.Errorf("canonical = %+v", p)
			}
		} else if p.Status != SlipDuplicate || p.CanonicalID == uuid.Nil {
			t.Errorf("copy = %s %v", p.Status, p.CanonicalID)
		}
	}
	if canon != 1 || res[3].Status != SlipDuplicate || res[4].Status != SlipCanonical {
		t.Errorf("canonical %d, llm %s, spouse %s", canon, res[3].Status, res[4].Status)
	}
	sums := summarize(2025, res, nil)
	if len(sums) != 2 {
		t.Fatalf("summaries %d", len(sums))
	}
	for _, w := range sums {
		if !w.Gross.Equal(d("9500")) || w.Months != 1 || w.PayslipMonths != 1 {
			t.Errorf("%v summed %s over %d months (dups %d)", w.PersonID, w.Gross, w.Months, w.Duplicates)
		}
		if w.PersonID == ownerA && (w.Duplicates != 3 || len(w.DocumentIDs) != 4) {
			t.Errorf("A: duplicates %d docs %d", w.Duplicates, len(w.DocumentIDs))
		}
	}
}

func TestResolvePayslipsCorrection(t *testing.T) {
	orig := mk(t, datevMarch, ownerA, ParserDATEV, t0, scope.Private)
	fixedText := strings.NewReplacer("Abrechnung der Brutto/Netto-Bezüge für März 2025",
		"Korrekturabrechnung der Brutto/Netto-Bezüge für März 2025", "Gesamt-Brutto 9.550,00", "Gesamt-Brutto 9.750,00",
		"St L Steuer-Brutto 9.500,00", "St L Steuer-Brutto 9.700,00", "Netto-Verdienst 6.896,70", "Netto-Verdienst 7.000,00").
		Replace(datevMarch)
	// The correction was uploaded BEFORE the original: the Korrektur mark still wins.
	corr := mk(t, fixedText, ownerA, ParserDATEV, t0.Add(-time.Hour), scope.Private)
	july := mk(t, datevJuly, ownerA, ParserDATEV, t0, scope.Private)
	sup := mk(t, strings.Replace(datevJuly, "Abrechnung der Brutto/Netto-Bezüge", "Sonderabrechnung der Brutto/Netto-Bezüge", 1),
		ownerA, ParserDATEV, t0, scope.Private)
	sup.Gross, sup.Net = d("7000"), d("4200")
	res := resolvePayslips([]Payslip{orig, corr, july, sup})
	if res[0].Status != SlipReplaced || res[0].CanonicalID != corr.ID || res[1].Status != SlipCanonical || res[1].Copies != 1 {
		t.Errorf("correction: orig %s→%v, corr %s", res[0].Status, res[0].CanonicalID, res[1].Status)
	}
	if res[2].Status != SlipCanonical || res[3].Status != SlipCanonical {
		t.Errorf("supplement next to the month: %s %s", res[2].Status, res[3].Status)
	}
	w := summarize(2025, res, nil)[0]
	// March counts with the corrected 9.700; July regular 16.500 plus the supplement's gross.
	if !w.Gross.Equal(d("9700").Add(d("16500")).Add(d("16500"))) || w.Months != 3 || w.Duplicates != 1 {
		t.Errorf("gross %s months %d dups %d", w.Gross, w.Months, w.Duplicates)
	}

	// Two different payslips for a month without a mark: the later print wins.
	later := orig
	later.ID, later.Gross, later.Net, later.Kind = uuid.New(), d("9600"), d("6900"), PayslipRegular
	iss := time.Date(2025, 4, 2, 0, 0, 0, 0, time.UTC)
	later.IssuedOn = &iss
	res = resolvePayslips([]Payslip{later, orig})
	if res[0].Status != SlipCanonical || res[1].Status != SlipReplaced {
		t.Errorf("later print: %s %s", res[0].Status, res[1].Status)
	}
	// A manual fix always wins.
	man := orig
	man.ID, man.Parser, man.Gross, man.Net = uuid.New(), ParserManual, d("9551"), d("6897")
	res = resolvePayslips([]Payslip{later, orig, man})
	if res[2].Status != SlipCanonical {
		t.Errorf("manual = %s", res[2].Status)
	}
}

func TestResolveCertificates(t *testing.T) {
	// Employer change mid-year: two certificates, distinct periods, both count.
	alpha := cert(t, strings.NewReplacer("Muster Werke GmbH", "Alpha Daten AG", "1127012345678", "1127099999999").
		Replace(lstb("", "01.01.", "30.06.", "40.000,00", "8.000,00", "15.07.2025")), ownerA, t0)
	beta := cert(t, strings.Replace(lstb("", "01.07.", "31.12.", "50.000,00", "11.000,00", "18.12.2025"),
		"Muster Werke GmbH", "Beta Werk GmbH", -1), ownerA, t0)
	// A second employment period at Beta and a corrected certificate replacing the first one.
	betaCorr := cert(t, strings.Replace(lstb("Korrigierte ", "01.07.", "31.12.", "51.000,00", "11.200,00", "10.02.2026"),
		"Muster Werke GmbH", "Beta Werk GmbH", -1), ownerA, t0.Add(-time.Hour))
	betaEN := beta
	betaEN.ID, betaEN.DocumentID = uuid.New(), uuid.New() // the English print of the first one
	res := resolveCertificates([]Certificate{alpha, beta, betaCorr, betaEN})
	if res[0].Status != SlipCanonical || res[2].Status != SlipCanonical || res[1].Status != SlipReplaced ||
		res[1].CanonicalID != betaCorr.ID || res[3].Status != SlipReplaced {
		t.Errorf("statuses %s %s %s %s", res[0].Status, res[1].Status, res[2].Status, res[3].Status)
	}
	sums := summarize(2025, nil, res)
	if len(sums) != 2 {
		t.Fatalf("summaries = %d", len(sums))
	}
	total := sums[0].Gross.Add(sums[1].Gross)
	if !total.Equal(d("91000")) {
		t.Errorf("total %s, want 40.000 + 51.000", total)
	}

	// Same employer, two periods (left and came back): both add up.
	p1 := cert(t, lstb("", "01.01.", "31.03.", "20.000,00", "4.000,00", "05.04.2025"), ownerA, t0)
	p2 := cert(t, lstb("", "01.09.", "31.12.", "25.000,00", "5.000,00", "18.12.2025"), ownerA, t0)
	res = resolveCertificates([]Certificate{p1, p2})
	w := summarize(2025, nil, res)[0]
	if res[0].Status != SlipCanonical || res[1].Status != SlipCanonical || !w.Gross.Equal(d("45000")) || len(w.Basis) != 2 {
		t.Errorf("two periods: %s %s gross %s basis %+v", res[0].Status, res[1].Status, w.Gross, w.Basis)
	}
}

func TestSummarizeCertificateAndUncoveredPayslips(t *testing.T) {
	// LStB for Jan–Jun (the employer issued it at an exit and re-hire, or the first entity), payslips for
	// every month Jan–Nov, December's payslip not yet there.
	c := cert(t, lstb("", "01.01.", "30.06.", "57.000,00", "10.200,00", "15.07.2025"), ownerA, t0)
	var slips []Payslip
	names := []string{"Januar", "Februar", "März", "April", "Mai", "Juni", "Juli", "August", "September", "Oktober", "November"}
	for i, n := range names {
		mm := []string{"01", "02", "03", "04", "05", "06", "07", "08", "09", "10", "11"}[i]
		text := datevSlip(n+" 2025", mm, "9.550,00", "9.500,00", "1.700,00", "", "6.896,70", "6.159,81",
			"99.000,00", "18.000,00", "")
		slips = append(slips, mk(t, text, ownerA, ParserDATEV, t0, scope.Private))
	}
	// A misread October copy (implausible, a duplicate anyway) and a misread November-only reading.
	bad := slips[10]
	bad.ID = uuid.New()
	v := d("150000")
	bad.TaxGross, bad.Review = &v, ReviewTaxGrossTooHigh
	bad.Gross, bad.Net = d("9551"), d("6896.70")
	slips = append(slips, bad)
	res, certs := resolvePayslips(slips), resolveCertificates([]Certificate{c})
	markCovered(res, certs)
	if !res[0].Covered || res[6].Covered {
		t.Errorf("covered: jan %v jul %v", res[0].Covered, res[6].Covered)
	}
	w := summarize(2025, res, certs)[0]
	// 57.000 (certificate, Jan–Jun) + 5 × 9.500 (Jul–Nov) — never both for Jan–Jun.
	if !w.Certificate || w.PayslipMonths != 5 || !w.Gross.Equal(d("104500")) || !w.Lohnsteuer.Equal(d("18700")) || w.Months != 11 {
		t.Errorf("gross %s lst %s payslip months %d months %d", w.Gross, w.Lohnsteuer, w.PayslipMonths, w.Months)
	}
	if len(w.Basis) != 2 || w.Basis[0].Kind != port.BasisCertificate || w.Basis[0].From != 1 || w.Basis[0].To != 6 ||
		w.Basis[1].Kind != port.BasisPayslips || w.Basis[1].From != 7 || w.Basis[1].To != 11 || len(w.Basis[1].Months) != 5 {
		t.Errorf("basis = %+v", w.Basis)
	}
	// Jan–Jun payslips sum to 57.000 = line 3: checked, no mismatch.
	if !w.MismatchChecked || !w.Mismatch.IsZero() {
		t.Errorf("mismatch %v %s", w.MismatchChecked, w.Mismatch)
	}
	// The misread November reading is the canonical one only when nothing better exists.
	if w.NeedsReview != 0 {
		t.Errorf("needs review %d", w.NeedsReview)
	}

	// Line 3 lower than the payslips: reported.
	c2 := c
	c2.Gross = d("56000")
	w = summarize(2025, res, resolveCertificates([]Certificate{c2}))[0]
	if !w.Mismatch.Equal(d("1000")) {
		t.Errorf("mismatch = %s", w.Mismatch)
	}

	// An implausible payslip alone for its month stays out of the sum until fixed.
	solo := slips[6]
	solo.Review = ReviewTaxGrossTooHigh
	w = summarize(2025, resolvePayslips([]Payslip{solo}), nil)[0]
	if !w.Gross.IsZero() || w.NeedsReview != 1 || w.Months != 0 {
		t.Errorf("review month summed: %s %d", w.Gross, w.NeedsReview)
	}
}

// BAVInGross is the Entgeltumwandlung still inside Gross: only payslip months summed with their
// Gesamt-Brutto (no Steuer-Brutto printed); a Steuer-Brutto already leaves it out.
func TestSummarizeBAVInGross(t *testing.T) {
	text := datevSlip("Juli 2025", "07", "9.550,00", "9.500,00", "1.700,00", "", "6.896,70", "6.159,81",
		"99.000,00", "18.000,00", "")
	withTax := mk(t, text, ownerA, ParserDATEV, t0, scope.Private)
	bav := d("200")
	withTax.BAV = &bav
	noTax := withTax
	noTax.ID, noTax.Period, noTax.TaxGross = uuid.New(), withTax.Period.AddDate(0, 1, 0), nil
	w := summarize(2025, resolvePayslips([]Payslip{withTax, noTax}), nil)[0]
	if w.Months != 2 || !w.BAV.Equal(d("400")) || !w.BAVInGross.Equal(d("200")) {
		t.Errorf("months %d bav %s in gross %s", w.Months, w.BAV, w.BAVInGross)
	}
}

func TestEmployerKey(t *testing.T) {
	for _, tc := range [][2]string{{"Muster Werke GmbH", "MUSTER WERKE GMBH, Berlin"}, {"Delta GmbH", "DELTA"},
		{"Beispiel AG", "Beispiel Aktiengesellschaft"}} {
		if !sameEmployer(tc[0], tc[1]) {
			t.Errorf("%q vs %q: %q %q", tc[0], tc[1], employerKey(tc[0]), employerKey(tc[1]))
		}
	}
	if sameEmployer("Alpha Daten AG", "Beta Werk GmbH") {
		t.Error("different employers match")
	}
}

// Regression (review, §9.64): the bAV subsidy check reads only payslips the layout parser read,
// which tells the employer's line apart; an LLM-read month counts in BAV but not in BAVChecked.
func TestSummarizeBAVCheckedLayoutOnly(t *testing.T) {
	text := datevSlip("Juli 2025", "07", "9.550,00", "9.500,00", "1.700,00", "", "6.896,70", "6.159,81",
		"99.000,00", "18.000,00", "")
	datev := mk(t, text, ownerA, ParserDATEV, t0, scope.Private)
	bav, emp := d("200"), d("30")
	datev.BAV, datev.BAVEmployer = &bav, &emp
	llm := datev
	llm.ID, llm.Period, llm.Parser, llm.BAVEmployer = uuid.New(), datev.Period.AddDate(0, 1, 0), ParserLLM, nil
	w := summarize(2025, resolvePayslips([]Payslip{datev, llm}), nil)[0]
	if !w.BAV.Equal(d("400")) || !w.BAVChecked.Equal(d("200")) || !w.BAVEmployer.Equal(d("30")) || w.BAVMonths != 1 {
		t.Errorf("bav %s checked %s employer %s months %d", w.BAV, w.BAVChecked, w.BAVEmployer, w.BAVMonths)
	}
}
