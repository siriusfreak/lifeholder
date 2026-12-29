package tax

import (
	"testing"

	"github.com/shopspring/decimal"
)

// Ten payslip months of a Firmenzahler far above the BBG: four months read without KV/PV (the
// Netto-Abzug rows after the Verdienstbescheinigung were dropped), one with the Gesamtbeitrag taken
// for the share, one without RV/AV. The sums stay above 75 % of the minimum, so the sum check alone
// was silent; every month with wage and no contribution is flagged now. Synthetic values.
func TestR131MonthsMissingSumMasked(t *testing.T) {
	months := []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	w := slipWage(ownerID, "Muster Arbeitgeber GmbH", months, "11000", "2200", "508.32", "145.37", "785.85", "109.85")
	for _, i := range []int{0, 1, 2} { // January to March
		w.SlipMonths[i].KV, w.SlipMonths[i].PV = decimal.Zero, decimal.Zero
		w.SlipMonths[i].Unprinted = []string{"kv", "pv"}
	}
	sep := &w.SlipMonths[8] // September: a summary transcription without any contribution
	sep.KV, sep.PV, sep.RV, sep.AV = decimal.Zero, decimal.Zero, decimal.Zero, decimal.Zero
	sep.Unprinted = []string{"kv", "pv", "rv", "av"}
	w.SlipMonths[4].KV, w.SlipMonths[4].PV = dec("1016.63"), dec("250.00") // May: the Gesamtbeitrag
	w.SlipMonths[3].Gross = dec("210000")                                  // April: an RSU vest
	ds := run(ruleSVPlausibility, withWages(snapshot(2026), w))
	if len(ds) != 1 || ds[0].Variant != "missing" || ds[0].Params["fields"] != "KV, PV, RV, AV" ||
		ds[0].Params["missing"] != "KV: 01–03, 09; PV: 01–03, 09; RV: 09; AV: 09" {
		t.Fatalf("drafts %+v", ds)
	}
	// The same months all read: nothing to say.
	ok := slipWage(ownerID, "Muster Arbeitgeber GmbH", months, "11000", "2200", "508.32", "145.37", "785.85", "109.85")
	ok.SlipMonths[3].Gross = dec("210000")
	if ds := run(ruleSVPlausibility, withWages(snapshot(2026), ok)); len(ds) != 0 {
		t.Errorf("complete months flagged %+v", ds)
	}
}

// A voluntary member whose employer pays the Kasse (Firmenzahler): LStB lines 25/26 hold the whole
// contribution, lines 24a/24c the employer's tax-free subsidy. Only the difference is his own
// (§10 Abs. 2 S. 1 Nr. 1 EStG), the 4 % Krankengeld reduction on its KV part. Synthetic values
// around the 2025 BBG KV.
func TestVorsorgeFirmenzahlerCertificate(t *testing.T) {
	p, _ := ParamsFor(2025)
	pi := PersonInput{UserID: ownerID, Gross: dec("150000"), RVEmployee: dec("8900"),
		KVEmployee: dec("11200"), PVEmployee: dec("2780"), KVSubsidy: dec("5600").Add(dec("1190")), PVSubsidy: dec("1190")}
	r := Compute(p, vorsInput(pi))
	// (11,200 − 5,600) × 0.96 + (2,780 − 1,190) = 5,376 + 1,590.
	if b := r.Persons[0].VorsBasis; !b.Equal(dec("6966")) {
		t.Fatalf("basis %s, want 6966", b)
	}
	if !r.Persons[0].KVSubsidyEstimate.IsZero() || !r.Persons[0].VorsCap.Equal(dec("1900")) {
		t.Errorf("est %s cap %s", r.Persons[0].KVSubsidyEstimate, r.Persons[0].VorsCap)
	}
	// A compulsory member (no line 24): lines 25/26 are his share as they stand.
	c := Compute(p, vorsInput(PersonInput{UserID: ownerID, Gross: dec("150000"), RVEmployee: dec("8900"),
		KVEmployee: dec("5600"), PVEmployee: dec("1590")}))
	if b := c.Persons[0].VorsBasis; !b.Equal(dec("6966")) {
		t.Errorf("compulsory basis %s", b)
	}
	// A Selbstzahler with the voluntary GKV in the register: the subsidy reduces those premiums
	// first, the certificate's lines 25/26 (here a compulsory first half-year) stay.
	s := Compute(p, vorsInput(PersonInput{UserID: ownerID, Gross: dec("150000"), RVEmployee: dec("8900"),
		KVEmployee: dec("2800"), PVEmployee: dec("800"), GKVBasisSelf: dec("6000"), KVSubsidy: dec("3000")}))
	// 2,800 × 0.96 + 800 + 6,000 × 0.96 − 3,000.
	if b := s.Persons[0].VorsBasis; !b.Equal(dec("6248")) {
		t.Errorf("selbstzahler basis %s", b)
	}
	// The Lohnsteuer's Vorsorgepauschale and the Unterhalt net income see the own share as well.
	kv, pv := pi.ownKVPVLStB()
	if !kv.Equal(dec("5600")) || !pv.Equal(dec("1590")) {
		t.Errorf("own kv %s pv %s", kv, pv)
	}
}

// The simulator scales lines 25/26 with the wage below the BBG KV: a Firmenzahler's subsidy that
// sets them off scales with them, so the own share halves with them instead of vanishing.
func TestScaleContributionsFirmenzahler(t *testing.T) {
	bp, ok := BescheidParamsFor(2025)
	if !ok {
		t.Skip("no 2025 params")
	}
	pi := PersonInput{UserID: ownerID, Gross: dec("150000"), KVEmployee: dec("11200"), PVEmployee: dec("2780"),
		KVSubsidy: dec("6790"), PVSubsidy: dec("1190")}
	half := bp.BBGKV.Value.Div(dec("2"))
	s := scaleContributions(bp, pi, half)
	kv, pv := s.ownKVPVLStB()
	if !kv.Sub(dec("2800")).Abs().LessThan(dec("0.05")) || !pv.Sub(dec("795")).Abs().LessThan(dec("0.05")) {
		t.Errorf("scaled own kv %s pv %s (subsidy %s / %s)", kv, pv, s.KVSubsidy, s.PVSubsidy)
	}
	// Directly paid premiums take their part of the subsidy whatever the wage.
	d := scaleContributions(bp, PersonInput{UserID: ownerID, Gross: dec("150000"), PKVBasis: dec("6000"), KVSubsidy: dec("3000")}, half)
	if !d.KVSubsidy.Equal(dec("3000")) {
		t.Errorf("pkv subsidy scaled to %s", d.KVSubsidy)
	}
}
