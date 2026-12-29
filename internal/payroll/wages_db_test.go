package payroll

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func parseOK(t *testing.T, f *fixture, s scope.Scope, doc uuid.UUID) Result {
	t.Helper()
	res, err := f.svc.ParseDocument(context.Background(), s, doc)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// The same payslip arrives four times: uploaded twice, its English twin, and a copy the layout parser
// cannot read (the LLM reads it). Wages count it once; the list shows one canonical payslip and
// collapses the others into it.
func TestDuplicateUploadsSumOnce(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	for _, text := range []string{datevMarch, datevMarch, datevMarchEN} {
		parseOK(t, f, f.hh.A, addDocument(t, f.db, f.hh.A, scope.Private, "payslip", text))
	}
	f.ex.res = &llm.Extraction{Provider: "fake", Model: "m", JSON: json.RawMessage(`{"employer": "Muster Werke GmbH",
		"period": "2025-03", "gross": "9550.00", "tax_gross": "9500.00", "lohnsteuer": "1700.00", "net": "6896.70",
		"payout": "6159.81"}`)}
	scan := addDocument(t, f.db, f.hh.A, scope.Private, "payslip", "Lohnabrechnung März 2025 (Scan, unleserlich)")
	if res := parseOK(t, f, f.hh.A, scan); res.Parser != ParserLLM {
		t.Fatalf("scan parsed by %s", res.Parser)
	}
	slips, err := f.svc.Payslips(ctx, f.hh.A, 2025, ListAll)
	if err != nil || len(slips) != 4 {
		t.Fatalf("payslips = %d %v", len(slips), err)
	}
	canon := 0
	for _, p := range slips {
		if p.Status == SlipCanonical {
			canon++
			if p.Copies != 3 || p.Parser != ParserDATEV {
				t.Errorf("canonical = %+v", p)
			}
		}
	}
	if canon != 1 {
		t.Errorf("%d canonical payslips", canon)
	}
	sums, err := f.svc.AnnualWageSummary(ctx, f.hh.A, 2025)
	if err != nil || len(sums) != 1 {
		t.Fatalf("summaries = %+v %v", sums, err)
	}
	if w := sums[0]; !w.Gross.Equal(d("9500")) || !w.Lohnsteuer.Equal(d("1700")) || w.Months != 1 || w.Duplicates != 3 ||
		len(w.DocumentIDs) != 4 {
		t.Errorf("summed = gross %s lst %s months %d dups %d docs %d", w.Gross, w.Lohnsteuer, w.Months, w.Duplicates, len(w.DocumentIDs))
	}
}

// A layout reading that fails the plausibility checks is replaced by a plausible LLM reading; when the
// LLM is not plausible either, the layout reading is stored for review and feeds no tax.
func TestParseDocumentSanityFallback(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	misread := strings.Replace(datevMarch, "St L Steuer-Brutto 9.500,00", "St L Steuer-Brutto 95.000,00", 1)
	f.ex.res = &llm.Extraction{Provider: "fake", Model: "m", JSON: json.RawMessage(`{"employer": "Muster Werke GmbH",
		"period": "2025-03", "gross": "9550.00", "tax_gross": "9500.00", "lohnsteuer": "1700.00", "net": "6896.70"}`)}
	if res := parseOK(t, f, f.hh.A, addDocument(t, f.db, f.hh.A, scope.Private, "payslip", misread)); res.Parser != ParserLLM {
		t.Errorf("implausible layout reading kept: %s", res.Parser)
	}
	f.ex.res = &llm.Extraction{Provider: "fake", Model: "m", JSON: json.RawMessage(`{"employer": "Muster Werke GmbH",
		"period": "2025-04", "gross": "9550.00", "tax_gross": "95000.00", "lohnsteuer": "1700.00", "net": "6896.70"}`)}
	april := strings.Replace(misread, "März 2025", "April 2025", 1)
	if res := parseOK(t, f, f.hh.A, addDocument(t, f.db, f.hh.A, scope.Private, "payslip", april)); res.Parser != ParserDATEV {
		t.Errorf("parser = %s", res.Parser)
	}
	slips, _ := f.svc.Payslips(ctx, f.hh.A, 2025, ListMine)
	var rev Payslip
	for _, p := range slips {
		if p.Period.Month() == 4 {
			rev = p
		}
	}
	if !strings.Contains(rev.Review, ReviewTaxGrossTooHigh) {
		t.Fatalf("april review = %q", rev.Review)
	}
	w, _ := f.svc.AnnualWageSummary(ctx, f.hh.A, 2025)
	if len(w) != 1 || !w[0].Gross.Equal(d("9500")) || w[0].NeedsReview != 1 {
		t.Errorf("summary = %+v", w)
	}

	// The owner fixes April: it counts, and no parser overwrites it.
	tg, lst := d("9500"), d("1700")
	if err := f.svc.FixPayslip(ctx, f.hh.B, rev.ID, PayslipFix{Gross: d("9550"), Net: d("6896.70"), TaxGross: &tg}); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse fixed the owner's payslip: %v", err)
	}
	if err := f.svc.FixPayslip(ctx, f.hh.A, rev.ID, PayslipFix{Gross: d("9550"), Net: d("6896.70"), TaxGross: &tg, Lohnsteuer: &lst}); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.FixPayslip(ctx, f.hh.A, rev.ID, PayslipFix{Gross: d("0"), Net: d("1")}); !errors.Is(err, ErrInvalid) {
		t.Errorf("zero gross = %v", err)
	}
	parseOK(t, f, f.hh.A, rev.DocumentID)
	w, _ = f.svc.AnnualWageSummary(ctx, f.hh.A, 2025)
	if !w[0].Gross.Equal(d("19000")) || w[0].NeedsReview != 0 {
		t.Errorf("after fix = gross %s review %d", w[0].Gross, w[0].NeedsReview)
	}
}

// insertStale writes a row as the old parser did (parser_version 1).
func insertStale(t *testing.T, f *fixture, s scope.Scope, doc uuid.UUID, employer, period, gross, taxGross, net, parser string) {
	t.Helper()
	err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		_, err := tx.Exec(context.Background(), `INSERT INTO payslips (owner_id, household_id, document_id, employer, period, gross,
				tax_gross, net, parser) VALUES ($1, $2, $3, $4, $5::date, $6::numeric, NULLIF($7, '')::numeric, $8::numeric, $9)`,
			s.UserID, s.HouseholdID, doc, employer, period, gross, taxGross, net, parser)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// The retro-clean: rows an older parser wrote are read again — the form title as employer and the
// YTD Steuer-Brutto as the month's are fixed, a Meldebescheinigung read as a payslip disappears, an
// English LStB read as a payslip becomes a certificate — and a second run changes nothing.
func TestReparseRetroClean(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	march := addDocument(t, f.db, f.hh.A, scope.Private, "payslip", datevMarch)
	insertStale(t, f, f.hh.A, march, "Abrechnung der Brutto/Netto-Be", "2025-03-01", "9550", "28500", "6896.70", "datev")
	marchEN := addDocument(t, f.db, f.hh.A, scope.Private, "payslip", datevMarchEN)
	insertStale(t, f, f.hh.A, marchEN, "Muster Werke GmbH", "2025-03-01", "9550", "9500", "6896.70", "llm")
	melde := addDocument(t, f.db, f.hh.A, scope.Private, "payslip", meldebescheinigung)
	insertStale(t, f, f.hh.A, melde, "Muster Werke GmbH", "2025-12-01", "64250", "", "0", "llm")
	certEN := addDocument(t, f.db, f.hh.A, scope.Private, "payslip", lstbEN)
	insertStale(t, f, f.hh.A, certEN, "Muster Werke GmbH", "2025-12-01", "120000", "", "0", "llm")
	// A payslip the owner fixed by hand stays as it is.
	manual := addDocument(t, f.db, f.hh.A, scope.Private, "payslip", datevJuly)
	insertStale(t, f, f.hh.A, manual, "Muster Werke GmbH", "2025-07-01", "16550", "16400", "10296.70", "manual")

	before, _ := f.svc.AnnualWageSummary(ctx, f.hh.A, 2025)
	if len(before) == 0 {
		t.Fatal("no summary before")
	}
	run, err := f.svc.Reparse(ctx, f.hh.A)
	if err != nil {
		t.Fatal(err)
	}
	if run.Documents != 4 || run.Removed != 1 || run.Updated != 3 || run.Queued != 0 {
		t.Errorf("run = %+v", run)
	}
	slips, _ := f.svc.Payslips(ctx, f.hh.A, 2025, ListMine)
	if len(slips) != 3 {
		t.Fatalf("payslips after = %d", len(slips))
	}
	for _, p := range slips {
		if p.Period.Month() == 3 && (p.Employer != "Muster Werke GmbH" || !eq(p.TaxGross, "9500") || p.Parser != ParserDATEV) {
			t.Errorf("march = %q %v %s", p.Employer, p.TaxGross, p.Parser)
		}
		if p.Period.Month() == 7 && (p.Parser != ParserManual || !eq(p.TaxGross, "16400")) {
			t.Errorf("manual july overwritten: %s %v", p.Parser, p.TaxGross)
		}
	}
	certs, _ := f.svc.Certificates(ctx, f.hh.A, 2025)
	if len(certs) != 1 || certs[0].DocumentID != certEN || certs[0].PeriodFrom == nil || certs[0].Employer != "Muster Werke GmbH" {
		t.Fatalf("certificates = %+v", certs)
	}
	sums, _ := f.svc.AnnualWageSummary(ctx, f.hh.A, 2025)
	// Feb–Dec certificate (120.000); March and July are covered by it.
	if len(sums) != 1 || !sums[0].Gross.Equal(d("120000")) || sums[0].PayslipMonths != 0 || !sums[0].Certificate {
		t.Errorf("after = %+v", sums)
	}
	run, err = f.svc.Reparse(ctx, f.hh.A)
	if err != nil || run.Documents != 0 {
		t.Errorf("second run = %+v %v", run, err)
	}
}

// Two certificates in a year (employer change), a corrected one replacing the first, and a month no
// certificate covers yet, read through the service.
func TestCertificatesAndPayslipsByService(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	alpha := strings.NewReplacer("Muster Werke GmbH", "Alpha Daten AG", "1127012345678", "1127099999999").
		Replace(lstb("", "01.01.", "30.06.", "40.000,00", "8.000,00", "15.07.2025"))
	parseOK(t, f, f.hh.A, addDocument(t, f.db, f.hh.A, scope.Private, "", alpha))
	parseOK(t, f, f.hh.A, addDocument(t, f.db, f.hh.A, scope.Private, "", lstb("", "01.07.", "30.11.", "47.000,00", "9.000,00", "05.12.2025")))
	parseOK(t, f, f.hh.A, addDocument(t, f.db, f.hh.A, scope.Private, "",
		lstb("Korrigierte ", "01.07.", "30.11.", "47.500,00", "9.100,00", "20.01.2026")))
	dec := datevSlip("Dezember 2025", "12", "9.550,00", "9.500,00", "1.700,00", "", "6.896,70", "6.159,81", "99.000,00", "18.000,00", "")
	parseOK(t, f, f.hh.A, addDocument(t, f.db, f.hh.A, scope.Private, "payslip", dec))
	nov := strings.Replace(dec, "Dezember 2025", "November 2025", 1)
	parseOK(t, f, f.hh.A, addDocument(t, f.db, f.hh.A, scope.Private, "payslip", nov))
	sums, err := f.svc.AnnualWageSummary(ctx, f.hh.A, 2025)
	if err != nil || len(sums) != 2 {
		t.Fatalf("summaries = %+v %v", sums, err)
	}
	var total = d("0")
	for _, w := range sums {
		total = total.Add(w.Gross)
		if strings.HasPrefix(w.Employer, "Muster") && (w.PayslipMonths != 1 || w.Months != 2 || len(w.Basis) != 2) {
			t.Errorf("muster = %+v", w)
		}
	}
	// 40.000 + 47.500 (corrected) + December's 9.500; November is covered by the certificate.
	if !total.Equal(d("97000")) {
		t.Errorf("total = %s", total)
	}
	slips, _ := f.svc.Payslips(ctx, f.hh.A, 2025, ListAll)
	for _, p := range slips {
		if p.Covered != (p.Period.Month() == 11) {
			t.Errorf("%v covered %v", p.Period, p.Covered)
		}
	}
}

// Duplicates and corrections are resolved from what the caller sees: the spouse's view uses only
// the shared payslip and learns nothing of the owner's private correction.
func TestResolutionPrivacy(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	parseOK(t, f, f.hh.A, addDocument(t, f.db, f.hh.A, scope.Household, "payslip", datevMarch))
	corr := strings.NewReplacer("Abrechnung der Brutto/Netto-Bezüge", "Korrekturabrechnung der Brutto/Netto-Bezüge",
		"Gesamt-Brutto 9.550,00", "Gesamt-Brutto 9.750,00", "St L Steuer-Brutto 9.500,00", "St L Steuer-Brutto 9.700,00",
		"Netto-Verdienst 6.896,70", "Netto-Verdienst 7.000,00").Replace(datevMarch)
	parseOK(t, f, f.hh.A, addDocument(t, f.db, f.hh.A, scope.Private, "payslip", corr))
	parseOK(t, f, f.hh.A, addDocument(t, f.db, f.hh.A, scope.Private, "payslip", datevMarchEN))

	mine, _ := f.svc.AnnualWageSummary(ctx, f.hh.A, 2025)
	if len(mine) != 1 || !mine[0].Gross.Equal(d("9700")) || mine[0].Visibility != scope.Private || mine[0].Duplicates != 2 {
		t.Errorf("owner = %+v", mine)
	}
	spouse, _ := f.svc.AnnualWageSummary(ctx, f.hh.B, 2025)
	if len(spouse) != 1 || !spouse[0].Gross.Equal(d("9500")) || spouse[0].Duplicates != 0 || len(spouse[0].DocumentIDs) != 1 ||
		spouse[0].Visibility != scope.Household {
		t.Errorf("spouse = %+v", spouse)
	}
	slips, _ := f.svc.Payslips(ctx, f.hh.B, 2025, ListAll)
	if len(slips) != 1 || slips[0].Status != SlipCanonical || slips[0].Copies != 0 {
		t.Errorf("spouse list = %+v", slips)
	}
}

// An old DATEV row the current layout parser cannot read again (its text is prose) feeds nothing
// until the full parse replaces it or the owner fixes it — also its employer and month.
func TestReparsePendingAndFixEmployer(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	feb := datevSlip("Februar 2025", "02", "9.550,00", "9.500,00", "1.700,00", "", "6.896,70", "6.159,81", "19.000,00", "3.400,00", "")
	parseOK(t, f, f.hh.A, addDocument(t, f.db, f.hh.A, scope.Private, "payslip", feb))
	prose := addDocument(t, f.db, f.hh.A, scope.Private, "payslip", strings.Join(lines(datevMarch), " "))
	// The old misreading: the form title as employer, the wrong month; the values pass the checks.
	insertStale(t, f, f.hh.A, prose, "Abrechnung der Brutto/Netto-Be", "2025-01-01", "9550", "785.85", "6896.70", "datev")
	run, err := f.svc.Reparse(ctx, f.hh.A)
	if err != nil || run.Queued != 1 {
		t.Fatalf("run = %+v %v", run, err)
	}
	slips, _ := f.svc.Payslips(ctx, f.hh.A, 2025, ListMine)
	var stale Payslip
	for _, p := range slips {
		if p.DocumentID == prose {
			stale = p
		}
	}
	if !strings.Contains(stale.Review, ReviewReparsePending) {
		t.Fatalf("stale row review = %q", stale.Review)
	}
	sums, _ := f.svc.AnnualWageSummary(ctx, f.hh.A, 2025)
	gross, review := d("0"), 0
	for _, w := range sums {
		gross, review = gross.Add(w.Gross), review+w.NeedsReview
	}
	if !gross.Equal(d("9500")) || review != 1 {
		t.Errorf("pending row counted: gross %s review %d", gross, review)
	}
	// The owner fixes employer, month and values: one employer, two months.
	emp, march := "Muster Werke GmbH", time.Date(2025, 3, 1, 0, 0, 0, 0, time.UTC)
	tg := d("9500")
	if err := f.svc.FixPayslip(ctx, f.hh.A, stale.ID, PayslipFix{Gross: d("9550"), Net: d("6896.70"), TaxGross: &tg,
		Employer: &emp, Period: &march}); err != nil {
		t.Fatal(err)
	}
	sums, _ = f.svc.AnnualWageSummary(ctx, f.hh.A, 2025)
	if len(sums) != 1 || !sums[0].Gross.Equal(d("19000")) || sums[0].Months != 2 || sums[0].NeedsReview != 0 {
		t.Errorf("after fix = %+v", sums)
	}
}

// Re-reading a certificate never replaces a plausible LLM reading with an implausible layout one.
func TestReparseKeepsPlausibleLLMCertificate(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	// The layout reading has Lohnsteuer above 45 % of line 3 (a misread line).
	doc := addDocument(t, f.db, f.hh.A, scope.Private, "", lstb("", "01.02.", "31.12.", "10.000,00", "9.000,00", "18.12.2025"))
	err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO wage_certificates (owner_id, household_id, document_id, employer, year, period_from,
				period_to, gross, figures, parser) VALUES ($1, $2, $3, 'Muster Werke GmbH', 2025, '2025-02-01', '2025-12-31',
				100000, '{"de:lstb.4": 9000.00}', 'llm')`, f.hh.A.UserID, f.hh.A.HouseholdID, doc)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Reparse(ctx, f.hh.A); err != nil {
		t.Fatal(err)
	}
	certs, _ := f.svc.Certificates(ctx, f.hh.A, 2025)
	if len(certs) != 1 || certs[0].Parser != ParserLLM || !certs[0].Gross.Equal(d("100000")) || certs[0].Review != "" {
		t.Errorf("certificate = %+v", certs)
	}
	run, err := f.svc.Reparse(ctx, f.hh.A)
	if err != nil || run.Documents != 0 {
		t.Errorf("second run = %+v %v", run, err)
	}
}

// The employer's bAV line is stored and summed apart from the Entgeltumwandlung (§9.64).
func TestBAVEmployerStoredAndSummed(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	text := strings.Replace(datevPayslip, "3100    Entgeltumwandlung bAV               200,00- L  L  J\n",
		"3100    Entgeltumwandlung bAV               200,00- L  L  J\n3110    AG-Zuschuss bAV                      30,00  F  F  J\n", 1)
	parseOK(t, f, f.hh.A, addDocument(t, f.db, f.hh.A, scope.Private, "payslip", text))
	slips, err := f.svc.Payslips(ctx, f.hh.A, 2026, ListAll)
	if err != nil || len(slips) != 1 || slips[0].BAVEmployer == nil || !slips[0].BAVEmployer.Equal(d("30")) {
		t.Fatalf("payslips %+v %v", slips, err)
	}
	sums, err := f.svc.AnnualWageSummary(ctx, f.hh.A, 2026)
	if err != nil || len(sums) != 1 || !sums[0].BAVEmployer.Equal(d("30")) || !sums[0].BAV.Equal(d("200")) || sums[0].BAVMonths != 1 {
		t.Fatalf("summary %+v %v", sums, err)
	}
}

// The vacation counter is stored and the latest month's value reaches the summary (R134).
func TestVacationTakenStoredAndSummed(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	header := "Pers.-Nr. 00123   Geb.-Datum 01.01.1990   Eintritt 01. April 2021"
	for _, m := range []struct{ month, taken string }{{"September", "10,0"}, {"Oktober", "12,5"}} {
		text := strings.Replace(strings.Replace(datevPayslip, "Oktober 2026", m.month+" 2026", 1), header,
			header+"\nUrlaubsanspruch 30,0   Url.Tg.gen. "+m.taken+"   Resturlaub 0,0", 1)
		parseOK(t, f, f.hh.A, addDocument(t, f.db, f.hh.A, scope.Private, "payslip", text))
	}
	slips, err := f.svc.Payslips(ctx, f.hh.A, 2026, ListAll)
	if err != nil || len(slips) != 2 || slips[0].VacationTaken == nil {
		t.Fatalf("payslips %+v %v", slips, err)
	}
	sums, err := f.svc.AnnualWageSummary(ctx, f.hh.A, 2026)
	if err != nil || len(sums) != 1 || !sums[0].VacationTaken.Equal(d("12.5")) || sums[0].VacationMonth != 10 {
		t.Fatalf("summary %+v %v", sums, err)
	}
	// Every month's counter (§9.80): R134 compares month by month.
	if c := sums[0].VacationCounters; len(c) != 2 || !c[9].Equal(d("10")) || !c[10].Equal(d("12.5")) {
		t.Errorf("counters %v", c)
	}
}
