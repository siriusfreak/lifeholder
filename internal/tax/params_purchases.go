package tax

// Parameters of the Werbungskosten purchase classes «steuerberatung» and «telekommunikation_20»
// (purchase_calc.go). Versioned Go data like params.go: one entry per year, each value with its
// source. The administrative rules below did not change between 2025 and 2026 (no amendment of
// R 9.1 Abs. 5 LStR by the LStÄR 2024/2025; the BMF letter of 21.12.2007 still applies); the 2026
// values are the 2025 ones, not verified online in this build (no network), hence Verified=false.

// WKClassParams are one year's values of the two purchase classes.
type WKClassParams struct {
	Year int
	// TelecomFlatShare: without itemised records 20 % of each phone/internet bill counts as
	// Werbungskosten (R 9.1 Abs. 5 Satz 4 LStR) …
	TelecomFlatShare Param
	// TelecomMonthlyCap: … at most 20 € a month, for all contracts of the month together.
	TelecomMonthlyCap Param
	// AdviceSimplifyLimit: mixed tax advice costs (software, Lohnsteuerhilfeverein, a Steuerberater
	// for the whole return) up to 100 € in a year follow the taxpayer's own assignment, so they may
	// go to Werbungskosten in full (BMF 21.12.2007, IV B 2 - S 2144/07/0002, BStBl 2008 I S. 256).
	AdviceSimplifyLimit Param
	// AdviceMixedShare: above that, Lohnsteuerhilfeverein fees, tax software and literature are not
	// objected to at 50 % Werbungskosten (same letter); a Steuerberater's invoice splits as billed.
	AdviceMixedShare Param
}

var (
	srcLStR91Abs5 = Source{"R 9.1 Abs. 5 LStR (Telekommunikation: ohne Einzelnachweis 20 % des Rechnungsbetrags, höchstens 20 € monatlich)",
		"https://lsth.bundesfinanzministerium.de/", false}
	srcBMFSteuerberatung = Source{"BMF-Schreiben vom 21.12.2007, IV B 2 - S 2144/07/0002, BStBl 2008 I S. 256 (Zuordnung gemischter Steuerberatungskosten: bis 100 € nach Wahl, sonst 50 %)",
		"https://www.bundesfinanzministerium.de/Web/DE/Service/Publikationen/BMF_Schreiben/bmf_schreiben.html", false}
	srcEStG3Nr50 = Source{"§3 Nr. 50 EStG, R 3.50 Abs. 2 LStR (steuerfreier Auslagenersatz für Telekommunikation; mindert die Werbungskosten, §3c EStG)", "https://www.gesetze-im-internet.de/estg/__3.html", true}
	srcEStG40Nr5 = Source{"§40 Abs. 2 Satz 1 Nr. 5 EStG, R 40.2 Abs. 5 LStR (pauschal versteuerter Internetzuschuss)", "https://www.gesetze-im-internet.de/estg/__40.html", true}
	wkClassBase  = WKClassParams{
		TelecomFlatShare:    rateParam("0.20", srcLStR91Abs5),
		TelecomMonthlyCap:   eur("20", srcLStR91Abs5),
		AdviceSimplifyLimit: eur("100", srcBMFSteuerberatung),
		AdviceMixedShare:    rateParam("0.50", srcBMFSteuerberatung),
	}
)

var wkClassParamsByYear = map[int]WKClassParams{
	2025: withYear(wkClassBase, 2025),
	// 2026: unchanged (R 9.1 Abs. 5 LStR and the BMF letter of 21.12.2007 still in force).
	2026: withYear(wkClassBase, 2026),
}

func withYear(p WKClassParams, y int) WKClassParams {
	p.Year = y
	return p
}

// WKClassParamsFor returns the purchase classes' values of a year.
func WKClassParamsFor(year int) (WKClassParams, bool) {
	p, ok := wkClassParamsByYear[year]
	return p, ok
}

// wkClassParamsNear is the year's values, else the nearest supported year's (a line paid in 2024
// or 2027 is still shown with a tax view).
func wkClassParamsNear(year int) WKClassParams {
	if p, ok := wkClassParamsByYear[year]; ok {
		return p
	}
	best := 0
	for y := range wkClassParamsByYear {
		if best == 0 || abs(y-year) < abs(best-year) || (abs(y-year) == abs(best-year) && y > best) {
			best = y
		}
	}
	return wkClassParamsByYear[best]
}

// List returns the values in display order (keys continue Params.List).
func (p WKClassParams) List() []NamedParam {
	return []NamedParam{
		{"telecom_flat_share", p.TelecomFlatShare},
		{"telecom_monthly_cap", p.TelecomMonthlyCap},
		{"tax_advice_simplify_limit", p.AdviceSimplifyLimit},
		{"tax_advice_mixed_share", p.AdviceMixedShare},
	}
}
