package tax

// Parameters of the small tax checks (ARCHITECTURE.md §9.64): the bAV employer subsidy, the §39a
// Freibetrag projection, the Freistellungsauftrag split. Versioned Go data like params_bescheid.go;
// every value was checked on 2026-11-22 against the cited primary source.

// SmallParams are one year's values of the small checks.
type SmallParams struct {
	Year int
	// BAVSubsidyRate: the employer passes on 15 % of the converted wage to a Pensionsfonds,
	// Pensionskasse or Direktversicherung, «soweit er durch die Entgeltumwandlung
	// Sozialversicherungsbeiträge einspart» (§1a Abs. 1a BetrAVG; for agreements made before 2019
	// from 1 January 2022, §26a BetrAVG). A Tarifvertrag may deviate (§19 Abs. 1 BetrAVG).
	BAVSubsidyRate Param
	// BAVWorthRate: the consumer centres' rule of thumb — below about 20 % employer money an
	// Entgeltumwandlung rarely pays off (later tax and contributions, lower statutory pension).
	BAVWorthRate Param
	// BAVSVFreeRate: the conversion is free of social insurance only up to 4 % of the BBG RV a year
	// (§1 Abs. 1 Satz 1 Nr. 9 SvEV); only that part saves the employer contributions.
	BAVSVFreeRate Param
	// BAVEmployerRVAV: the employer's RV + AV share (9.3 % + 1.3 %): all an employer saves for a wage
	// above the BBG KV, where the KV/PV share stops.
	BAVEmployerRVAV Param
	// LStErmLimit: the §39a application for Werbungskosten, Sonderausgaben and agB is admissible only
	// above 600 € (§39a Abs. 2 Satz 4 EStG).
	LStErmLimit Param
	// LStErmSAPausch: Sonderausgaben count above 36 € (§39a Abs. 1 Satz 1 Nr. 2), doubled for spouses
	// (§39a Abs. 3 Satz 1).
	LStErmSAPausch Param
	// LStErm35aFactor: four times the §35a credit becomes a Freibetrag (§39a Abs. 1 Satz 1 Nr. 5c).
	LStErm35aFactor Param
}

var (
	srcBetrAVG1a  = Source{"§1a Abs. 1a BetrAVG (15 % Arbeitgeberzuschuss, soweit SV-Beiträge eingespart)", "https://www.gesetze-im-internet.de/betravg/__1a.html", true}
	srcBetrAVG26a = Source{"§26a BetrAVG (Altverträge vor 2019: ab 1. Januar 2022)", "https://www.gesetze-im-internet.de/betravg/__26a.html", true}
	srcBetrAVG19  = Source{"§19 Abs. 1 BetrAVG (Tarifverträge dürfen abweichen)", "https://www.gesetze-im-internet.de/betravg/__19.html", true}
	srcVZbAV      = Source{"Verbraucherzentrale: Betriebliche Altersvorsorge per Entgeltumwandlung — wann lohnt sich das? (Faustregel ab ca. 20 % Zuschuss)", "https://www.verbraucherzentrale.de/wissen/geld-versicherungen/altersvorsorge/betriebliche-gehaltsumwandlung-wann-lohnt-sich-das-7675", true}
	srcSvEV1Nr9   = Source{"§1 Abs. 1 Satz 1 Nr. 9 SvEV (beitragsfrei bis 4 % der BBG RV)", "https://www.gesetze-im-internet.de/svev/__1.html", true}
	srcSVRates    = Source{"Beitragssätze RV 18,6 % (§158 SGB VI), AV 2,6 % (§341 SGB III): Arbeitgeberanteil 9,3 % + 1,3 %", "https://www.gesetze-im-internet.de/sgb_3/__341.html", true}
	srcEStG39aA1  = Source{"§39a Abs. 1 Satz 1 Nr. 1–5 EStG (Werbungskosten über dem Arbeitnehmer-Pauschbetrag, Sonderausgaben über 36 €, agB, 4 × §35a)", "https://www.gesetze-im-internet.de/estg/__39a.html", true}
	srcEStG39aA2  = Source{"§39a Abs. 2 EStG (Antrag 1. November des Vorjahres bis 30. November; Verteilung auf die folgenden Monate; 600 €)", "https://www.gesetze-im-internet.de/estg/__39a.html", true}
	srcEStG39aA3  = Source{"§39a Abs. 3 EStG (Ehegatten: Nr. 2–5 gemeinsam, je zur Hälfte)", "https://www.gesetze-im-internet.de/estg/__39a.html", true}
	srcEStG46Nr4  = Source{"§46 Abs. 2 Nr. 4 EStG (Pflichtveranlagung bei einem Freibetrag)", "https://www.gesetze-im-internet.de/estg/__46.html", true}
	srcEStG20Abs9 = Source{"§20 Abs. 9 EStG (Sparer-Pauschbetrag 1.000 €, Ehegatten 2.000 €)", "https://www.gesetze-im-internet.de/estg/__20.html", true}
	srcEStG44a    = Source{"§44a Abs. 2 Satz 1 Nr. 1 EStG (Freistellungsauftrag; Ehegatten gemeinsam)", "https://www.gesetze-im-internet.de/estg/__44a.html", true}
	srcEStG39e    = Source{"§39e Abs. 2 Satz 1 Nr. 1, Satz 2 EStG (Religionsmerkmal: Meldebehörde → BZSt → ELStAM)", "https://www.gesetze-im-internet.de/estg/__39e.html", true}
	srcEStG51a    = Source{"§51a EStG (Kirchensteuer als Zuschlagsteuer)", "https://www.gesetze-im-internet.de/estg/__51a.html", true}
	srcAO122a     = Source{"§122a Abs. 4 Satz 1 AO (zum Abruf bereitgestellt: bekannt gegeben am vierten Tag nach der Bereitstellung)", "https://www.gesetze-im-internet.de/ao_1977/__122a.html", true}
)

var smallParamsBase = SmallParams{
	BAVSubsidyRate:  rateParam("0.15", srcBetrAVG1a),
	BAVWorthRate:    rateParam("0.20", srcVZbAV),
	BAVSVFreeRate:   rateParam("0.04", srcSvEV1Nr9),
	BAVEmployerRVAV: rateParam("0.106", srcSVRates),
	LStErmLimit:     eur("600", srcEStG39aA2),
	LStErmSAPausch:  eur("36", srcEStG39aA1),
	LStErm35aFactor: Param{Value: dec("4"), Unit: "factor", Source: srcEStG39aA1},
}

// SmallParamsFor returns the small checks' values of a year (the same rules since 2025).
func SmallParamsFor(year int) (SmallParams, bool) {
	if year < 2025 {
		return SmallParams{}, false
	}
	p := smallParamsBase
	p.Year = year
	return p, true
}
