package tax

// Parameters of the RSU cost basis check (R133). Versioned Go data like params_small.go; the legal
// values follow the cited statutes as amended by the Zukunftsfinanzierungsgesetz (no later change
// to §3 Nr. 39 EStG for 2025 or 2026 is known; sources without a check are marked unverified).

// RSUParams are one year's values of the RSU check.
type RSUParams struct {
	Year int
	// TaxFreeMax: §3 Nr. 39 Satz 1 EStG exempts the benefit of a Vermögensbeteiligung up to 2 000 € a
	// year (from 2024, Zukunftsfinanzierungsgesetz, BGBl. 2023 I Nr. 354; 2025 and 2026 unchanged).
	// The exempt part is still part of the shares' Anschaffungskosten.
	TaxFreeMax Param
	// BasisTolerance: a lot's cost per share may differ from the value per share at vest by this
	// share before R133 flags it (rounding, a plan's closing vs. opening price, fees).
	BasisTolerance Param
	// MarkTolerance replaces BasisTolerance when the value per share at vest is only a price mark
	// near the vest (no plan confirmation): the mark may lie up to 20 days off the vest day, and a
	// share price moves more than 2 % in that time.
	MarkTolerance Param
}

var (
	srcEStG3Nr39 = Source{"§3 Nr. 39 EStG (Vermögensbeteiligung steuerfrei bis 2.000 € im Jahr, ab 2024)", "https://www.gesetze-im-internet.de/estg/__3.html", true}
	srcEStG20A4  = Source{"§20 Abs. 4 Satz 1 EStG (Gewinn = Einnahmen − Anschaffungskosten; Fremdwährung zum Kurs des Anschaffungs- bzw. Veräußerungszeitpunkts)", "https://www.gesetze-im-internet.de/estg/__20.html", true}
	srcEStG20A2  = Source{"§20 Abs. 2 Satz 1 Nr. 1 EStG (Veräußerung von Aktien)", "https://www.gesetze-im-internet.de/estg/__20.html", true}
	srcEStG32dA3 = Source{"§32d Abs. 3 EStG (Kapitalerträge ohne Kapitalertragsteuerabzug sind in der Erklärung anzugeben)", "https://www.gesetze-im-internet.de/estg/__32d.html", true}
	srcBMFMAKB   = Source{"BMF-Schreiben vom 16.11.2021 (IV C 5 - S 2347/21/10001 :006), Lohnsteuerliche Behandlung der Überlassung von Vermögensbeteiligungen: der als Arbeitslohn angesetzte Wert (einschließlich des steuerfreien Teils) sind die Anschaffungskosten", "https://www.bundesfinanzministerium.de/Content/DE/Downloads/BMF_Schreiben/Steuerarten/Lohnsteuer/2021-11-16-lohnsteuerliche-behandlung-der-ueberlassung-von-vermoegensbeteiligungen.html", false}
	srcR133Tol   = Source{"lifeholder: Toleranz für Rundung, Schluss- vs. Eröffnungskurs und Gebühren (keine Rechtsnorm)", "", false}
	srcR133Mark  = Source{"lifeholder: Toleranz eines Kurses bis 20 Tage neben dem Vest-Tag (keine Rechtsnorm)", "", false}
)

var rsuParamsByYear = map[int]RSUParams{
	2025: {Year: 2025, TaxFreeMax: eur("2000", srcEStG3Nr39), BasisTolerance: rateParam("0.02", srcR133Tol),
		MarkTolerance: rateParam("0.10", srcR133Mark)},
	// 2026: §3 Nr. 39 Satz 1 EStG unchanged since the Zukunftsfinanzierungsgesetz (BGBl. 2023 I Nr. 354):
	// 2 000 € as in 2024 and 2025.
	2026: {Year: 2026, TaxFreeMax: eur("2000", srcEStG3Nr39), BasisTolerance: rateParam("0.02", srcR133Tol),
		MarkTolerance: rateParam("0.10", srcR133Mark)},
}

// RSUParamsFor returns the RSU check's values of a year.
func RSUParamsFor(year int) (RSUParams, bool) {
	p, ok := rsuParamsByYear[year]
	return p, ok
}
