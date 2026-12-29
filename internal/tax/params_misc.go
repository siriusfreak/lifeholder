package tax

// Parameters of the misc checks R135–R137 (rules_misc.go): the §35a window around a move, the
// December loss-harvesting hint and the Fünftelregelung. Versioned Go data like params_small.go;
// the legal values (§35a rate and caps, Abgeltungsteuer, tariff) stay in Params, these are the
// checks' own thresholds. The same values apply in 2025 and 2026: §35a Abs. 2/3 (20 %, 4,000 € /
// 1,200 €) and §34 Abs. 1 EStG are unchanged by the Steuerfortentwicklungsgesetz and the
// StÄndG 2025 (BMF Monatsbericht 02/2026, srcBMF0226); the Fünftelregelung left the payroll from
// 2025 (Wachstumschancengesetz, srcWachstumschancen).

// MiscParams are one year's values of the misc checks.
type MiscParams struct {
	Year int
	// MoveWindowMonths: payments this many months before or after a moving day count as possible
	// move services (Umzug, Montage, Reinigung of the old or new home, BMF §35a Rn. 16: both homes
	// belong to the household around the move).
	MoveWindowMonths int
	// MoveMinAmount: smaller payments are left out (a service invoice with a labour part is rarely
	// below it).
	MoveMinAmount Param
	// HarvestFromMonth: the loss-harvesting hint shows from this month of the running year on.
	HarvestFromMonth int
	// HarvestMinLoss: unrealised losses below it are left out of the hint.
	HarvestMinLoss Param
	// FuenftelMaterial: a Fünftelregelung effect from this amount is flagged as an opportunity;
	// below it the finding stays informational.
	FuenftelMaterial Param
}

var (
	srcEStG35aAbs2 = Source{"§35a Abs. 2 EStG (haushaltsnahe Dienstleistungen: 20 % der Arbeitskosten, max. 4.000 €)", "https://www.gesetze-im-internet.de/estg/__35a.html", true}
	srcEStG35aAbs3 = Source{"§35a Abs. 3 EStG (Handwerkerleistungen: 20 % der Arbeitskosten, max. 1.200 €)", "https://www.gesetze-im-internet.de/estg/__35a.html", true}
	srcEStG20Abs6  = Source{"§20 Abs. 6 Satz 4 EStG (Verluste aus Aktienveräußerungen nur mit Gewinnen aus Aktienveräußerungen)", "https://www.gesetze-im-internet.de/estg/__20.html", true}
	// Spouses assessed jointly: the Finanzamt offsets one spouse's share losses against the other's
	// share gains (§26b EStG: the incomes are added; §20 Abs. 6 Satz 4 still keeps the Aktientopf
	// apart) and grants the Sparer-Pauschbetrag of 2,000 € jointly (§20 Abs. 9 Satz 2 EStG); a bank
	// offsets across the spouses' accounts with it only under a joint Freistellungsauftrag at year end
	// (§43a Abs. 3 Satz 2 Halbsatz 2 EStG), otherwise the return does it (§32d Abs. 4 EStG).
	srcEStG43aSpouses = Source{"§43a Abs. 3 Satz 2 Halbsatz 2 EStG (ehegattenübergreifende Verlustverrechnung bei gemeinsamem Freistellungsauftrag)", "https://www.gesetze-im-internet.de/estg/__43a.html", true}
	srcBVerfG2BvL     = Source{"BVerfG 2 BvL 3/21 (Vorlage BFH VIII R 11/18: Verlustverrechnungsbeschränkung für Aktien)", "https://www.bundesverfassungsgericht.de/SiteGlobals/Forms/Suche/Entscheidungensuche_Formular.html?searchtype=aktenzeichen&input_=2+BvL+3%2F21", false}
	srcAO363          = Source{"§363 Abs. 2 Satz 2 AO (Ruhen des Einspruchsverfahrens bei anhängigem Verfahren)", "https://www.gesetze-im-internet.de/ao_1977/__363.html", true}
	srcEStG34         = Source{"§34 Abs. 1, Abs. 2 Nr. 2 und 4 EStG (Fünftelregelung: Entschädigungen, Vergütungen für mehrjährige Tätigkeiten)", "https://www.gesetze-im-internet.de/estg/__34.html", true}
	// §34 Abs. 2 Nr. 4 Hs. 2 EStG: a Vergütung für mehrjährige Tätigkeit only «soweit sie sich über
	// mindestens zwei Veranlagungszeiträume erstreckt und einen Zeitraum von mehr als zwölf Monaten
	// umfasst» — for an RSU tranche the time from the grant (vesting start) to its vest.
	srcEStG34Abs2Nr4 = Source{"§34 Abs. 2 Nr. 4 Hs. 2 EStG (mehrjährig: mindestens zwei Veranlagungszeiträume und mehr als zwölf Monate)", "https://www.gesetze-im-internet.de/estg/__34.html", true}
	// BFH 19.12.2006 VI R 136/01 (BStBl. II 2007, 456): the benefit of employee stock options is
	// Arbeitslohn für mehrjährige Tätigkeit when more than twelve months of service lie between
	// grant and exercise (and the employee works for the employer in that time); the same
	// reasoning applies to each RSU tranche from grant to vest.
	srcBFHVIR13601 = Source{"BFH 19.12.2006 VI R 136/01 (Aktienoptionen: Vergütung für mehrjährige Tätigkeit bei mehr als zwölf Monaten zwischen Einräumung und Ausübung)", "https://www.bundesfinanzhof.de/de/entscheidung/entscheidungen-online/", false}
	// BFH 18.12.2007 VI R 62/05 (BStBl. II 2008, 294): options exercised in tranches over several
	// years keep the tariff relief for each tranche with more than twelve months from grant to
	// exercise — recurring tranches of one grant are no reason to deny it.
	srcBFHVIR6205 = Source{"BFH 18.12.2007 VI R 62/05 (Aktienoptionen: Ausübung in mehreren Tranchen/Jahren schließt §34 nicht aus)", "https://www.bundesfinanzhof.de/de/entscheidung/entscheidungen-online/", false}
	// The Wachstumschancengesetz (BGBl. 2024 I Nr. 108, Art. 3) struck the Fünftelregelung from the
	// Lohnsteuerabzug (§39b Abs. 3 Satz 9 EStG a.F.) for wages paid after 31 December 2024.
	srcWachstumschancen = Source{"Wachstumschancengesetz (BGBl. 2024 I Nr. 108): keine Fünftelregelung im Lohnsteuerabzug ab 2025 — nur in der Veranlagung", "https://www.recht.bund.de/bgbl/1/2024/108/VO.html", false}
)

var miscParamsBase = MiscParams{
	MoveWindowMonths: 3,
	MoveMinAmount:    eur("30", srcBMF35a2016),
	HarvestFromMonth: 11,
	HarvestMinLoss:   eur("50", srcEStG20Abs6),
	FuenftelMaterial: eur("100", srcEStG34),
}

// MiscParamsFor returns the misc checks' values of a year (the same since 2025; 2026 confirmed
// unchanged, see the package comment above).
func MiscParamsFor(year int) (MiscParams, bool) {
	if year < 2025 {
		return MiscParams{}, false
	}
	p := miscParamsBase
	p.Year = year
	return p, true
}
