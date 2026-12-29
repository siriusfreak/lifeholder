package payroll

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// slip is a plausible regular payslip (Steuer-Brutto = gross, Lohnsteuer 20 %).
func wslip(owner uuid.UUID, employer string, month int, gross, net string) Payslip {
	g := d(gross)
	tg, lst := g, g.Mul(d("0.2"))
	return Payslip{PayslipData: PayslipData{Employer: employer, Period: time.Date(2025, time.Month(month), 1, 0, 0, 0, 0, time.UTC),
		Currency: "EUR", Gross: g, TaxGross: &tg, Lohnsteuer: &lst, Net: d(net), Kind: PayslipRegular},
		ID: uuid.New(), OwnerID: owner, DocumentID: uuid.New(), Parser: ParserDATEV, CreatedAt: t0, Visibility: scope.Private}
}

func wcert(owner uuid.UUID, employer, from, to, gross, lst string) Certificate {
	c := Certificate{CertificateData: CertificateData{Employer: employer, Year: 2025, Gross: d(gross), Lohnsteuer: d(lst)},
		ID: uuid.New(), OwnerID: owner, DocumentID: uuid.New(), Parser: ParserDATEV, CreatedAt: t0, Visibility: scope.Private}
	if from != "" {
		f, _ := time.Parse(time.DateOnly, from)
		tt, _ := time.Parse(time.DateOnly, to)
		c.PeriodFrom, c.PeriodTo = &f, &tt
	}
	return c
}

func total(t *testing.T, slips []Payslip, certs []Certificate) decimal.Decimal {
	t.Helper()
	slips, certs = resolveYear(slips, certs)
	sum := decimal.Zero
	for _, w := range summarize(2025, slips, certs) {
		sum = sum.Add(w.Gross)
	}
	return sum
}

// The certificate and the payslips spell the employer differently ("Muster GmbH" vs "Muster AI
// GmbH", a Steuernummer-only match): the payslips are still covered, the year counts once.
func TestEmployerSpellingsCountOnce(t *testing.T) {
	var slips []Payslip
	for m := 1; m <= 12; m++ {
		slips = append(slips, wslip(ownerA, "Muster AI GmbH", m, "5000", "3000"))
	}
	if got := total(t, slips, []Certificate{wcert(ownerA, "Muster GmbH", "2025-01-01", "2025-12-31", "60000", "12000")}); !got.Equal(d("60000")) {
		t.Errorf("name variant: %s, want 60000", got)
	}
	// Different names, same Steuernummer on two certificates of one employer (renamed): one employer.
	a := wcert(ownerA, "Alpha Daten AG", "2025-01-01", "2025-06-30", "30000", "6000")
	b := wcert(ownerA, "Omega Systems GmbH", "2025-07-01", "2025-12-31", "30000", "6000")
	a.EmployerTaxNo, b.EmployerTaxNo = "11/270/12345", "1127012345"
	ids := func() []string { _, c := identifyEmployers(nil, []Certificate{a, b}); return c }()
	if ids[0] != ids[1] {
		t.Error("certificates with one Steuernummer are two employers")
	}
	// Different employers stay apart.
	if sameEmployer("Alpha Daten AG", "Alpha Werk GmbH") || !sameEmployer("Delta", "Delta Logistik Ltd.") {
		t.Error("prefix match")
	}
}

// Copies of one payslip whose readings found different employers (none, the form title, a branch
// name) are one payslip.
func TestCopiesWithDifferentEmployerStrings(t *testing.T) {
	good := wslip(ownerA, "Muster GmbH", 3, "10000", "6000")
	blank := wslip(ownerA, "", 3, "10000", "6000")
	title := wslip(ownerA, "Abrechnung der Brutto/Netto-Be", 3, "10000", "6000")
	branch := wslip(ownerA, "Muster Ltd, Dublin Branch", 3, "10000", "6000")
	res := resolvePayslips([]Payslip{good, blank, title, branch})
	canon := 0
	for _, p := range res {
		if p.Status == SlipCanonical {
			canon++
		}
	}
	if canon != 1 {
		t.Errorf("%d canonical", canon)
	}
	if got := total(t, []Payslip{good, blank, title, branch}, nil); !got.Equal(d("10000")) {
		t.Errorf("summed %s, want 10000", got)
	}
	// A payslip without an employer in a year with one employer belongs to it; with two it stays
	// apart (and never takes in the other employers' payslips).
	other := wslip(ownerA, "", 4, "10000", "6100")
	sums := summarize(2025, resolvePayslips([]Payslip{good, other}), nil)
	if len(sums) != 1 || sums[0].Months != 2 {
		t.Errorf("one employer: %+v", sums)
	}
	mini := wslip(ownerA, "Bäckerei Korn", 4, "520", "520")
	sums = summarize(2025, resolvePayslips([]Payslip{good, other, mini}), nil)
	if len(sums) != 3 {
		t.Errorf("two employers: %d summaries", len(sums))
	}
}

// A Sonderabrechnung read once as a supplement (layout parser) and once as a regular payslip (LLM,
// English twin): one supplement next to the month's regular payslip.
func TestSupplementTwinReadAsRegular(t *testing.T) {
	reg := wslip(ownerA, "Muster GmbH", 4, "10000", "6000")
	sup := wslip(ownerA, "Muster GmbH", 4, "45000", "4000")
	sup.Kind = PayslipSupplement
	twin := sup
	twin.ID, twin.DocumentID, twin.Kind, twin.Parser = uuid.New(), uuid.New(), PayslipRegular, ParserLLM
	res := resolvePayslips([]Payslip{reg, sup, twin})
	if res[0].Status != SlipCanonical || res[1].Status != SlipCanonical || res[2].Status != SlipDuplicate {
		t.Errorf("statuses %s %s %s", res[0].Status, res[1].Status, res[2].Status)
	}
	if got := total(t, []Payslip{reg, sup, twin}, nil); !got.Equal(d("55000")) {
		t.Errorf("summed %s, want 55000", got)
	}
}

// An LStB whose period was not read never replaces or hides a dated one of the same employer.
func TestUndatedCertificate(t *testing.T) {
	undated := wcert(ownerA, "Muster GmbH", "", "", "60000", "12000")
	h2 := wcert(ownerA, "Muster GmbH", "2025-07-01", "2025-12-31", "70000", "14000")
	var slips []Payslip
	for m := 1; m <= 6; m++ {
		slips = append(slips, wslip(ownerA, "Muster GmbH", m, "10000", "6000"))
	}
	res, certs := resolveYear(slips, []Certificate{undated, h2})
	if certs[1].Status != SlipCanonical || certs[1].Review != "" || !strings.Contains(certs[0].Review, ReviewPeriodMissing) {
		t.Errorf("certs %s %q / %s %q", certs[0].Status, certs[0].Review, certs[1].Status, certs[1].Review)
	}
	w := summarize(2025, res, certs)[0]
	// Jul–Dec from the dated certificate, Jan–Jun from the payslips; the undated one waits.
	if !w.Gross.Equal(d("130000")) || w.NeedsReview != 1 || w.PayslipMonths != 6 {
		t.Errorf("gross %s review %d payslip months %d", w.Gross, w.NeedsReview, w.PayslipMonths)
	}
	// Alone, it covers the year.
	if got := total(t, slips, []Certificate{undated}); !got.Equal(d("60000")) {
		t.Errorf("alone: %s", got)
	}
}

// Two certificates of one employer whose periods meet inside a month both count; the basis keeps
// their days.
func TestCertificatesSplitWithinAMonth(t *testing.T) {
	a := wcert(ownerA, "Muster GmbH", "2025-01-01", "2025-06-15", "50000", "10000")
	b := wcert(ownerA, "Muster GmbH", "2025-06-16", "2025-12-31", "60000", "12000")
	_, certs := resolveYear(nil, []Certificate{a, b})
	if certs[0].Status != SlipCanonical || certs[1].Status != SlipCanonical {
		t.Fatalf("statuses %s %s", certs[0].Status, certs[1].Status)
	}
	w := summarize(2025, nil, certs)[0]
	if !w.Gross.Equal(d("110000")) || len(w.Basis) != 2 || w.Basis[0].PeriodTo.Day() != 15 || w.Basis[1].PeriodFrom.Day() != 16 {
		t.Errorf("gross %s basis %+v", w.Gross, w.Basis)
	}
	// A corrected one overlapping by date still replaces.
	b2 := wcert(ownerA, "Muster GmbH", "2025-06-16", "2025-12-31", "61000", "12100")
	b2.Corrected = true
	if got := total(t, nil, []Certificate{a, b, b2}); !got.Equal(d("111000")) {
		t.Errorf("corrected: %s", got)
	}
	// Payslips for every month: June is covered by both; the check compares all twelve.
	var slips []Payslip
	for m := 1; m <= 12; m++ {
		g := "9000"
		if m > 6 {
			g = "10000"
		}
		slips = append(slips, wslip(ownerA, "Muster GmbH", m, g, "6000"))
	}
	res, certs := resolveYear(slips, []Certificate{a, b})
	w = summarize(2025, res, certs)[0]
	if !w.Gross.Equal(d("110000")) || !w.MismatchChecked || !w.Mismatch.Equal(d("4000")) {
		t.Errorf("gross %s mismatch %v %s", w.Gross, w.MismatchChecked, w.Mismatch)
	}
}

// Without a korrigiert mark or a print date, the later upload of a certificate wins.
func TestCertificateLaterUploadWins(t *testing.T) {
	orig := wcert(ownerA, "Muster GmbH", "2025-01-01", "2025-12-31", "72000", "14000")
	re := wcert(ownerA, "Muster GmbH", "2025-01-01", "2025-12-31", "72450", "14100")
	re.CreatedAt = t0.Add(48 * time.Hour)
	res := resolveCertificates([]Certificate{orig, re})
	if res[1].Status != SlipCanonical || res[0].Status != SlipReplaced {
		t.Errorf("statuses %s %s", res[0].Status, res[1].Status)
	}
}

// A certificate without an employer, while its person had two employers, covers nobody's months.
func TestUnnamedCertificateWithSeveralEmployers(t *testing.T) {
	var slips []Payslip
	for m := 1; m <= 12; m++ {
		slips = append(slips, wslip(ownerA, "Muster GmbH", m, "5000", "3000"), wslip(ownerA, "Bäckerei Korn", m, "520", "520"))
	}
	c := wcert(ownerA, "", "2025-01-01", "2025-12-31", "60000", "12000")
	res, certs := resolveYear(slips, []Certificate{c})
	if !strings.Contains(certs[0].Review, ReviewEmployerUnknown) {
		t.Errorf("review %q", certs[0].Review)
	}
	sum, review := decimal.Zero, 0
	for _, w := range summarize(2025, res, certs) {
		sum, review = sum.Add(w.Gross), review+w.NeedsReview
	}
	if !sum.Equal(d("66240")) || review != 1 {
		t.Errorf("summed %s review %d, want 66240 and 1", sum, review)
	}
	// With one employer it is that employer's.
	one := keepSlips(slips, func(p Payslip) bool { return p.Employer == "Muster GmbH" })
	if got := total(t, one, []Certificate{c}); !got.Equal(d("60000")) {
		t.Errorf("one employer: %s", got)
	}
}

func keepSlips(in []Payslip, keep func(Payslip) bool) []Payslip {
	var out []Payslip
	for _, p := range in {
		if keep(p) {
			out = append(out, p)
		}
	}
	return out
}

// Year-to-date breaks flag the misread month, not its correct neighbour; a manually fixed payslip
// is never flagged.
func TestYTDBreaks(t *testing.T) {
	ytd := []string{"10000", "20000", "300000", "40000", "50000"} // March misread
	var slips []Payslip
	for i, v := range ytd {
		p := wslip(ownerA, "Muster GmbH", i+1, "10000", "6000")
		y := d(v)
		p.YTDTaxGross = &y
		slips = append(slips, p)
	}
	res := resolvePayslips(slips)
	for i, p := range res {
		if flagged := strings.Contains(p.Review, ReviewYTDNotMonotonic); flagged != (i == 2) {
			t.Errorf("month %d flagged %v", i+1, flagged)
		}
	}
	// The owner fixes March (the stored year-to-date stays): it counts.
	slips[2].Parser = ParserManual
	res = resolvePayslips(slips)
	for i, p := range res {
		if p.Review != "" {
			t.Errorf("after fix: month %d review %q", i+1, p.Review)
		}
	}
	if got := total(t, slips, nil); !got.Equal(d("50000")) {
		t.Errorf("summed %s", got)
	}
}

// A correction that carries only the difference does not replace the month's wages; it waits for
// review. One with full values replaces it.
func TestCorrectionDelta(t *testing.T) {
	reg := wslip(ownerA, "Muster GmbH", 3, "10000", "6000")
	delta := wslip(ownerA, "Muster GmbH", 3, "300", "150")
	delta.Kind, delta.Parser = PayslipCorrection, ParserLLM
	slips, _ := resolveYear([]Payslip{reg, delta}, nil)
	if slips[0].Status != SlipCanonical || !strings.Contains(slips[1].Review, ReviewCorrectionDelta) {
		t.Errorf("statuses %s / %s %q", slips[0].Status, slips[1].Status, slips[1].Review)
	}
	w := summarize(2025, slips, nil)[0]
	if !w.Gross.Equal(d("10000")) || w.NeedsReview != 1 {
		t.Errorf("gross %s review %d", w.Gross, w.NeedsReview)
	}
	neg := delta
	neg.Gross, neg.Net = d("-300"), d("-150")
	if r := checkPayslip(neg.PayslipData); r != ReviewCorrectionDelta {
		t.Errorf("negative correction review %q", r)
	}
	full := wslip(ownerA, "Muster GmbH", 3, "10276.64", "6557.20")
	full.Kind = PayslipCorrection
	if got := total(t, []Payslip{reg, full}, nil); !got.Equal(d("10276.64")) {
		t.Errorf("full correction: %s", got)
	}
}
