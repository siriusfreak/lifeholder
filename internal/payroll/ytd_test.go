package payroll

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/payroll/port"
)

// Audit 2026-11 (payroll F1–F4, F2): the year-to-date chain of DATEV payslips and the sell-to-cover
// line. All numbers are made up.

// ytdSlips builds months from..to of 10.000 each with a running total that starts at base (wages
// before the first payslip).
func ytdSlips(from, to int, base string) []Payslip {
	var out []Payslip
	run := d(base)
	for m := from; m <= to; m++ {
		p := wslip(ownerA, "Muster GmbH", m, "10000", "6000")
		run = run.Add(d("10000"))
		y := run
		p.YTDTaxGross = &y
		out = append(out, p)
	}
	return out
}

func summaryOf(t *testing.T, slips []Payslip, certs []Certificate) port.WageSummary {
	t.Helper()
	slips, certs = resolveYear(slips, certs)
	ws := summarize(2025, slips, certs)
	if len(ws) != 1 {
		t.Fatalf("summaries = %d", len(ws))
	}
	return ws[0]
}

// F1: the certificate covers Feb–Dec, the payslips' running total also holds January (a previous
// employer's or a missing month): the gap is reported, before February.
func TestUncoveredWagesFromYTD(t *testing.T) {
	slips := ytdSlips(2, 12, "10000")
	cert := wcert(ownerA, "Muster GmbH", "2025-02-01", "2025-12-31", "110000", "22000")
	w := summaryOf(t, slips, []Certificate{cert})
	if !w.Uncovered.Equal(d("10000")) || w.UncoveredBefore != 2 || w.UncoveredMonth != 12 {
		t.Errorf("uncovered %s before %d month %d", w.Uncovered, w.UncoveredBefore, w.UncoveredMonth)
	}
	if !w.Gross.Equal(d("110000")) || !w.Mismatch.IsZero() {
		t.Errorf("gross %s mismatch %s", w.Gross, w.Mismatch)
	}
	// A whole year from payslips that adds up: nothing.
	w = summaryOf(t, ytdSlips(1, 12, "0"), nil)
	if !w.Uncovered.IsZero() || w.UncoveredBefore != 0 {
		t.Errorf("complete year: uncovered %s", w.Uncovered)
	}
	// Below 10 % of a month: noise, not a gap.
	w = summaryOf(t, ytdSlips(1, 12, "500"), nil)
	if !w.Uncovered.IsZero() {
		t.Errorf("small difference reported: %s", w.Uncovered)
	}
	// A month without any source in the middle (June missing): shown before July.
	gap := keepSlips(ytdSlips(1, 12, "0"), func(p Payslip) bool { return p.Period.Month() != time.June })
	w = summaryOf(t, gap, nil)
	if !w.Uncovered.Equal(d("10000")) || w.UncoveredBefore != 7 {
		t.Errorf("june gap: uncovered %s before %d", w.Uncovered, w.UncoveredBefore)
	}
	// A running total read by the LLM or under review is no evidence.
	llm := ytdSlips(2, 12, "10000")
	for i := range llm {
		llm[i].Parser = ParserLLM
	}
	if w := summaryOf(t, llm, []Certificate{cert}); !w.Uncovered.IsZero() {
		t.Errorf("llm chain: %s", w.Uncovered)
	}
}

// D2: once the previous employer's January certificate is there, the new employer's running total
// that took January over is explained; a parallel job or another person's January is not.
func TestUncoveredPriorEmployer(t *testing.T) {
	slips := ytdSlips(2, 12, "10000")
	cert := wcert(ownerA, "Muster GmbH", "2025-02-01", "2025-12-31", "110000", "22000")
	prev := wcert(ownerA, "Vorher AG", "2025-01-01", "2025-01-31", "10000", "2000")
	rs, rc := resolveYear(slips, []Certificate{cert, prev})
	for _, w := range summarize(2025, rs, rc) {
		if !w.Uncovered.IsZero() {
			t.Errorf("%s: uncovered %s with the previous employer's certificate", w.Employer, w.Uncovered)
		}
	}
	// Only part of the month: the rest stays a gap.
	half := wcert(ownerA, "Vorher AG", "2025-01-01", "2025-01-31", "4000", "800")
	rs, rc = resolveYear(slips, []Certificate{cert, half})
	if w := byEmployer(t, summarize(2025, rs, rc), "Muster GmbH"); !w.Uncovered.Equal(d("6000")) || w.UncoveredBefore != 2 {
		t.Errorf("partial: uncovered %s before %d", w.Uncovered, w.UncoveredBefore)
	}
	// Another person's certificate explains nothing.
	other := wcert(ownerB, "Vorher AG", "2025-01-01", "2025-01-31", "10000", "2000")
	rs, rc = resolveYear(slips, []Certificate{cert, other})
	if w := byEmployer(t, summarize(2025, rs, rc), "Muster GmbH"); !w.Uncovered.Equal(d("10000")) {
		t.Errorf("other person: uncovered %s", w.Uncovered)
	}
	// A job that runs alongside (from January on, past the first month here) explains nothing.
	parallel := wcert(ownerA, "Neben GmbH", "2025-01-01", "2025-12-31", "6000", "0")
	rs, rc = resolveYear(slips, []Certificate{cert, parallel})
	if w := byEmployer(t, summarize(2025, rs, rc), "Muster GmbH"); !w.Uncovered.Equal(d("10000")) {
		t.Errorf("parallel job: uncovered %s", w.Uncovered)
	}
	// The previous employer's January payslip counts as well.
	jan := wslip(ownerA, "Vorher AG", 1, "10000", "6000")
	rs, rc = resolveYear(append(slices.Clone(slips), jan), []Certificate{cert})
	if w := byEmployer(t, summarize(2025, rs, rc), "Muster GmbH"); !w.Uncovered.IsZero() {
		t.Errorf("january payslip: uncovered %s", w.Uncovered)
	}
}

func byEmployer(t *testing.T, ws []port.WageSummary, employer string) port.WageSummary {
	t.Helper()
	for _, w := range ws {
		if w.Employer == employer {
			return w
		}
	}
	t.Fatalf("no summary for %s in %d", employer, len(ws))
	return port.WageSummary{}
}

// F3: the months' own columns are 800 below line 3 (later payslips restated them), but the running
// total matches the certificate: no mismatch, an informational restatement instead.
func TestRestatedMonthsAreNoMismatch(t *testing.T) {
	slips := ytdSlips(2, 12, "10000")
	low := d("9200")
	slips[3].TaxGross = &low // May read short; the running total has the restated value
	cert := wcert(ownerA, "Muster GmbH", "2025-02-01", "2025-12-31", "110000", "22000")
	w := summaryOf(t, slips, []Certificate{cert})
	if !w.Mismatch.IsZero() || !w.Restated.Equal(d("-800")) || !w.MismatchChecked {
		t.Errorf("mismatch %s restated %s", w.Mismatch, w.Restated)
	}
	// When the chain does not match line 3 either, it stays a mismatch.
	cert2 := wcert(ownerA, "Muster GmbH", "2025-02-01", "2025-12-31", "111000", "22000")
	w = summaryOf(t, slips, []Certificate{cert2})
	if !w.Mismatch.Equal(d("-1800")) || !w.Restated.IsZero() {
		t.Errorf("real mismatch %s restated %s", w.Mismatch, w.Restated)
	}
}

// F4: a month read without a Steuer-Brutto takes it from its neighbours' running totals, marked
// derived; without both neighbours it keeps the gross.
func TestDerivedTaxGross(t *testing.T) {
	slips := ytdSlips(1, 10, "0")
	slips[8].TaxGross = nil // September
	slips[8].Gross = d("10077")
	slips[8].YTDTaxGross = nil
	slips[8].Parser = ParserLLM
	w := summaryOf(t, slips, nil)
	if !w.Gross.Equal(d("100000")) || len(w.DerivedMonths) != 1 || w.DerivedMonths[0] != 9 || !w.Uncovered.IsZero() {
		t.Errorf("gross %s derived %v uncovered %s", w.Gross, w.DerivedMonths, w.Uncovered)
	}
	// A reading that missed a taxable benefit: the running totals win, a little above the gross.
	low := keepSlips(slips, func(Payslip) bool { return true })
	low[8].Gross = d("9923")
	if w := summaryOf(t, low, nil); !w.Gross.Equal(d("100000")) || len(w.DerivedMonths) != 1 {
		t.Errorf("above gross: gross %s derived %v", w.Gross, w.DerivedMonths)
	}
	// Far off (the neighbours' totals do not fit the month): the gross counts.
	low[8].Gross = d("5000")
	if w := summaryOf(t, low, nil); len(w.DerivedMonths) != 0 {
		t.Errorf("implausible derivation used: %v", w.DerivedMonths)
	}
	// October missing too: no next neighbour, the gross counts.
	short := keepSlips(slips, func(p Payslip) bool { return p.Period.Month() != time.October })
	w = summaryOf(t, short, nil)
	if !w.Gross.Equal(d("90077")) || len(w.DerivedMonths) != 0 {
		t.Errorf("no neighbour: gross %s derived %v", w.Gross, w.DerivedMonths)
	}
}

// F2: the «Sell to Cover» credit of the Netto-Bezüge is read next to the share line, and the vest
// carries it; without a share line it is not a vest's.
func TestSellToCover(t *testing.T) {
	text := strings.Replace(datevRSU, "9979 Reisekostenerstattung 180,00", "8841 Sell to Cover 17.000,00\n8842 RSU Gebühren 12,50-\n8843 GWV RSU 42.000,00-", 1)
	p, err := ParsePayslip(text)
	if err != nil {
		t.Fatal(err)
	}
	if !eq(p.EquitySold, "17000") || !eq(p.Equity, "42000") || !eq(equitySoldOf(p), "17000") {
		t.Errorf("sold %v equity %v", p.EquitySold, p.Equity)
	}
	de, err := ParsePayslip(strings.Replace(datevRSU, "9979 Reisekostenerstattung 180,00", "8841 Verkauf zur Steuerdeckung 17.000,00", 1))
	if err != nil || !eq(de.EquitySold, "17000") {
		t.Errorf("german label: %v %v", de.EquitySold, err)
	}
	plain, err := ParsePayslip(strings.Replace(datevMarch, "9979 Reisekostenerstattung 180,00", "8841 Sell to Cover 17.000,00", 1))
	if err != nil || plain.EquitySold != nil {
		t.Errorf("without shares: %v %v", plain.EquitySold, err)
	}
	// D1: a print without the Netto-Bezüge heading runs from the Verdienstbescheinigung straight into
	// the coded row; it still counts, and the YTD values above it are kept.
	headless, err := ParsePayslip(strings.Replace(datevRSU, "Netto-Bezüge/Netto-Abzüge\n9979 Reisekostenerstattung 180,00", "8841 Sell to Cover 17.000,00\n9979 Reisekostenerstattung 180,00", 1))
	if err != nil || !eq(headless.EquitySold, "17000") || !eq(headless.YTDTaxGross, "78000") || !eq(headless.YTDLohnsteuer, "23600") {
		t.Errorf("headless netto block: sold %v ytd %v/%v err %v", headless.EquitySold, headless.YTDTaxGross, headless.YTDLohnsteuer, err)
	}
	// An uncoded mention inside the YTD block is not the Netto-Bezüge row.
	uncoded, err := ParsePayslip(strings.Replace(datevRSU, "Steuerfreie Bezüge 975,00", "Sell to Cover 17.000,00", 1))
	if err != nil || uncoded.EquitySold != nil {
		t.Errorf("uncoded in YTD: %v %v", uncoded.EquitySold, err)
	}
	none, _ := ParsePayslip(datevRSU)
	if none.EquitySold != nil {
		t.Errorf("no line: %v", none.EquitySold)
	}

	// The vest takes the sell-to-cover of any copy of its month (the LLM copy has none).
	slip := Payslip{PayslipData: p, ID: uuid.New(), OwnerID: ownerA, DocumentID: uuid.New(), Parser: ParserDATEV, CreatedAt: t0}
	llm := slip
	llm.ID, llm.Parser, llm.EquitySold = uuid.New(), ParserLLM, nil
	vs := equityVests(resolvePayslips([]Payslip{llm, slip}))
	if len(vs) != 1 || vs[0].SoldToCover == nil || !vs[0].SoldToCover.Equal(d("17000")) {
		t.Fatalf("vests = %+v", vs)
	}
}

// F5 (latent): DATEV prints the share benefit as a share line plus the Aktienfreibetrag; equityRe takes both,
// so Equity is the full value at vest.
func TestEquityIncludesAktienfreibetrag(t *testing.T) {
	if !equityRe.MatchString("Aktienfreibetrag F F J") {
		t.Error("Aktienfreibetrag is not a share line")
	}
}

// R133: the Aktienfreibetrag line (§3 Nr. 39) stays in the full value at vest and is kept apart as
// its tax-free part; the vest carries it, and a negative print (a note on the full-value line) adds
// nothing to Equity.
func TestEquityFreePart(t *testing.T) {
	p, err := ParsePayslip(datevRSU)
	if err != nil {
		t.Fatal(err)
	}
	if !eq(p.Equity, "42000") || !eq(p.EquityFree, "2000") || !eq(equityFreeOf(p), "2000") {
		t.Fatalf("equity %v free %v", p.Equity, p.EquityFree)
	}
	neg, err := ParsePayslip(strings.Replace(datevRSU, "232 Aktienfreibetrag F F J 2.000,00", "232 Aktienfreibetrag F F J 2.000,00-", 1))
	if err != nil || !eq(neg.Equity, "40000") || !eq(neg.EquityFree, "2000") {
		t.Fatalf("negative print: equity %v free %v err %v", neg.Equity, neg.EquityFree, err)
	}
	slip := Payslip{PayslipData: p, ID: uuid.New(), OwnerID: ownerA, DocumentID: uuid.New(), Parser: ParserDATEV, CreatedAt: t0}
	vs := equityVests(resolvePayslips([]Payslip{slip}))
	if len(vs) != 1 || vs[0].TaxFree == nil || !vs[0].TaxFree.Equal(d("2000")) || !vs[0].Amount.Equal(d("42000")) {
		t.Fatalf("vests = %+v", vs)
	}
	if !vs[0].Withheld.IsPositive() || !vs[0].Net.IsPositive() || vs[0].Payout == nil {
		t.Errorf("net/withheld not carried: %+v", vs[0])
	}
	if !equityFreeRe.MatchString("Freibetrag Vermögensbeteiligung §3 Nr. 39") || equityFreeRe.MatchString("GWV RSU Zuteilung") {
		t.Error("equityFreeRe")
	}
}
