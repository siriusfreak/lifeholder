package tax

import socialinsurance "github.com/siriusfreak/lifeholder/packs/de/data/social_insurance"

// Parameters of the payroll plausibility checks R131 and R132 (§9.78): the employee's share of the
// social insurance contributions. Versioned Go data like params_bescheid.go; the
// Beitragsbemessungsgrenzen come from BescheidParams (SV-Rechengrößenverordnung 2025 / 2026). The
// average Zusatzbeitrag is the German pack's social insurance catalogue's
// (packs/de/data/social_insurance, ADR 0007 §3), which payroll and health read too.

// PayrollParams are one year's employee contribution rates.
type PayrollParams struct {
	Year int
	// KVRate is the employee's half of the allgemeiner Beitragssatz 14.6 % (§241, §249 Abs. 1 SGB V)
	// without the Zusatzbeitrag: the lowest share a statutory member pays. KVZusatzAvg is the
	// durchschnittlicher Zusatzbeitragssatz (§242a SGB V), half of which the employee pays on top.
	KVRate      Param
	KVZusatzAvg Param
	// PVRate is the employee's half of the PV rate 3.6 % (§55 Abs. 1 SGB XI since 1 January 2025,
	// unchanged for 2026). PVRateMin is the lowest employee share: 1.8 % less 0.25 points for the
	// second to fifth child under 25 (§55 Abs. 3 SGB XI), 0.8 %.
	PVRate    Param
	PVRateMin Param
	// RVRate and AVRate are the employee's halves of RV 18.6 % (§158 SGB VI; 2025 and 2026) and AV
	// 2.6 % (§341 Abs. 2 SGB III).
	RVRate Param
	AVRate Param
	// SVShortfall: R131 warns when a contribution summed from the payslips is below this share of the
	// lowest contribution the Beitragsbemessungsgrenze implies. SVAboveBBG: only when the wage is at
	// least this multiple of the (pro-rata) Beitragsbemessungsgrenze («well above»).
	SVShortfall Param
	SVAboveBBG  Param
}

var (
	srcSGBV249     = Source{"§241, §249 Abs. 1 SGB V (allgemeiner Beitragssatz 14,6 %, Arbeitnehmer die Hälfte)", "https://www.gesetze-im-internet.de/sgb_5/__249.html", true}
	srcSGBXI55     = Source{"§55 Abs. 1, 3 SGB XI (Beitragssatz 3,6 % seit 01.01.2025; Abschlag 0,25 Punkte ab dem 2. Kind)", "https://www.gesetze-im-internet.de/sgb_11/__55.html", true}
	srcSGBVI158    = Source{"§158 SGB VI, Beitragssatzverordnung (RV 18,6 % in 2025 und 2026)", "https://www.gesetze-im-internet.de/sgb_6/__158.html", true}
	srcSGBIII341   = Source{"§341 Abs. 2 SGB III (AV 2,6 %)", "https://www.gesetze-im-internet.de/sgb_3/__341.html", true}
	srcSVHeuristic = Source{"lifeholder: Plausibilitätsschwelle der Beitragsprüfung (keine Rechtsnorm)", "", false}
)

var payrollParamsBase = PayrollParams{
	KVRate:      rateParam("0.073", srcSGBV249),
	PVRate:      rateParam("0.018", srcSGBXI55),
	PVRateMin:   rateParam("0.008", srcSGBXI55),
	RVRate:      rateParam("0.093", srcSGBVI158),
	AVRate:      rateParam("0.013", srcSGBIII341),
	SVShortfall: rateParam("0.75", srcSVHeuristic),
	SVAboveBBG:  Param{Value: dec("1.1"), Unit: "factor", Source: srcSVHeuristic},
}

// payrollYears are the years payrollParamsBase holds for (PV 3,6 % since 2025, RV 18,6 % in 2025
// and 2026): a year the catalogue has an average for but the base rates were not checked for has no
// payroll parameters.
var payrollYears = map[int]bool{2025: true, 2026: true}

// PayrollParamsFor returns the year's contribution rates (2025 and 2026).
func PayrollParamsFor(year int) (PayrollParams, bool) {
	z, ok := socialinsurance.ZusatzAverage(year)
	if !ok || !payrollYears[year] {
		return PayrollParams{}, false
	}
	p := payrollParamsBase
	p.Year = year
	p.KVZusatzAvg = Param{Value: z.Value, Unit: "rate", Source: Source{Label: z.Source.Label, URL: z.Source.URL,
		Verified: z.Source.Verified}}
	return p, true
}
