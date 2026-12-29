package tax

// Parameters of the Steuerbescheid check, the prepayment check and the Steuerklassen simulator
// (roadmap #12, T23, T27, T29, T30; ARCHITECTURE.md §9.37), kept apart from params.go like
// params_extra.go: versioned Go data per year, each value with its source and a verified flag.
// Every value below was checked on 2026-11-21 against the cited primary source.

// BescheidParams are one year's values for the Lohnsteuer approximation and the procedural rules.
type BescheidParams struct {
	Year int
	// StKl5W1..W3 are the amounts of §39b Abs. 2 Satz 7 zweiter Halbsatz EStG (Steuerklassen V
	// and VI): above W1 at most 42 %, above W2 42 %, above W3 45 %. 2025: 13,785 / 34,240 /
	// 222,260 €; 2026: 14,071 / 34,939 / 222,260 € (Steuerfortentwicklungsgesetz, BGBl. 2024 I
	// Nr. 449, Art. 1 / Art. 2).
	StKl5W1 Param
	StKl5W2 Param
	StKl5W3 Param
	// StKl5MinRate: the Lohnsteuer in V/VI is at least 14 % of the zvE (§39b Abs. 2 Satz 7).
	StKl5MinRate Param
	// MindestVSP: the Mindestvorsorgepauschale for KV/PV (12 % of the wage, at most 1,900 €,
	// 3,000 € in Steuerklasse III) of §39b Abs. 2 Satz 5 Nr. 3 in the version until 2025. It was
	// removed from 1 January 2026; from then a Teilbetrag for the Arbeitslosenversicherung counts
	// while KV + PV + AV stay within 1,900 € (§39b Abs. 2 Satz 5 Nr. 3 Buchst. e EStG).
	MindestVSPRate   Param // 0 = abolished
	MindestVSPCap    Param
	MindestVSPCapIII Param
	AVCap            Param // 0 = no AV Teilbetrag in this year
	// Beitragsbemessungsgrenzen (SV-Rechengrößenverordnung) to scale contributions when the
	// simulator is given another gross wage: RV (bundeseinheitlich since 2025) and KV/PV.
	BBGRV Param
	BBGKV Param
	// RVRate is the GRV contribution rate (employee + employer share, §158 SGB VI): 18.6 % in 2025
	// and 2026 (unchanged for 2026, Rentenversicherungsbericht 2025). With BBGRV it bounds a year's
	// GRV contributions (R030/R130 projection, rules_vorsorge.go).
	RVRate Param
	// PrepayMinYear / PrepayMinQuarter: prepayments are set only from 400 € a year and 100 € a
	// due date (§37 Abs. 5 Satz 1 EStG).
	PrepayMinYear    Param
	PrepayMinQuarter Param
	// SaeumnisRate is the Säumniszuschlag per started month (§240 Abs. 1 Satz 1 AO), SchonfristDays
	// the days a late transfer stays free of it (§240 Abs. 3 Satz 1 AO).
	SaeumnisRate   Param
	SchonfristDays Param
}

var (
	srcEStG39bS7  = Source{"§39b Abs. 2 Satz 7 EStG (Steuerklassen V/VI; Beträge nach StFeG, BGBl. 2024 I Nr. 449)", "https://www.gesetze-im-internet.de/estg/__39b.html", true}
	srcEStG39bVSP = Source{"§39b Abs. 2 Satz 5 Nr. 3 EStG (Vorsorgepauschale)", "https://www.gesetze-im-internet.de/estg/__39b.html", true}
	srcVSP2026    = Source{"BMF-Schreiben 14.08.2025 Vorsorgepauschale ab 2026 (Mindestvorsorgepauschale entfällt; Teilbetrag AV)", "https://www.haufe.de/steuern/finanzverwaltung/vorsorgepauschale-im-lohnsteuerabzugsverfahren-ab-2026_164_658714.html", true}
	srcSVRG2025   = Source{"SV-Rechengrößenverordnung 2025 (BBG RV 96,600 €, KV 66,150 €)", "https://www.deutsche-rentenversicherung.de/DRV/DE/Ueber-uns-und-Presse/Presse/Meldungen/2025/250910-sv-rechengroessen-vo-2026.html", true}
	srcSVRG2026   = Source{"SV-Rechengrößenverordnung 2026, BGBl. 2025 I Nr. 278 (BBG RV 101,400 €, KV 69,750 €)", "https://www.gesetze-im-internet.de/svbezgrv_2026/BJNR1160A0025.html", true}
	srcEStG37Abs5 = Source{"§37 Abs. 5 Satz 1 EStG (mindestens 400 € im Jahr, 100 € je Termin)", "https://www.gesetze-im-internet.de/estg/__37.html", true}
	srcEStG37Abs3 = Source{"§37 Abs. 3 Satz 3 EStG (Anpassung der Vorauszahlungen)", "https://www.gesetze-im-internet.de/estg/__37.html", true}
	srcAO240      = Source{"§240 Abs. 1, 3 AO (Säumniszuschlag 1 % je angefangenen Monat; 3 Tage Schonfrist)", "https://www.gesetze-im-internet.de/ao_1977/__240.html", true}
	srcAO122      = Source{"§122 Abs. 2 Nr. 1 AO (Bekanntgabe am vierten Tag nach Aufgabe zur Post, seit 2025); Fristende am Wochenende/Feiertag: §108 Abs. 3 AO, BFH 14.10.2003 IX R 68/98", "https://www.gesetze-im-internet.de/ao_1977/__122.html", true}
	srcAO355      = Source{"§355 Abs. 1 AO (Einspruchsfrist ein Monat nach Bekanntgabe)", "https://www.gesetze-im-internet.de/ao_1977/__355.html", true}
	srcAO165      = Source{"§165 AO (vorläufige Steuerfestsetzung)", "https://www.gesetze-im-internet.de/ao_1977/__165.html", true}
	srcAO164      = Source{"§164 AO (Vorbehalt der Nachprüfung)", "https://www.gesetze-im-internet.de/ao_1977/__164.html", true}
	srcEStG36Abs4 = Source{"§36 Abs. 4 EStG (Abschlusszahlung innerhalb eines Monats nach Bekanntgabe; Erstattung nach Bekanntgabe)", "https://www.gesetze-im-internet.de/estg/__36.html", true}
	srcAO226      = Source{"§226 AO (Aufrechnung mit anderen Steuerschulden)", "https://www.gesetze-im-internet.de/ao_1977/__226.html", true}
	srcAO361      = Source{"§361 AO (Aussetzung der Vollziehung)", "https://www.gesetze-im-internet.de/ao_1977/__361.html", true}
	srcEStG39f    = Source{"§39f Abs. 1 EStG (Faktor = Y : X, drei Nachkommastellen ohne Rundung, nur < 1)", "https://www.gesetze-im-internet.de/estg/__39f.html", true}
	srcEStG46Nr3a = Source{"§46 Abs. 2 Nr. 3a EStG (Pflichtveranlagung bei Steuerklasse V/VI oder IV mit Faktor)", "https://www.gesetze-im-internet.de/estg/__46.html", true}
	srcSolZG3Abs4 = Source{"§3 Abs. 4 SolZG (Lohnsteuer: Freigrenze, in Steuerklasse III doppelt)", "https://www.gesetze-im-internet.de/solzg_1995/__3.html", true}
)

func rateParam(v string, src Source) Param { return Param{Value: dec(v), Unit: "rate", Source: src} }

var bescheidParamsByYear = map[int]BescheidParams{
	2025: {
		Year:             2025,
		StKl5W1:          eur("13785", srcEStG39bS7),
		StKl5W2:          eur("34240", srcEStG39bS7),
		StKl5W3:          eur("222260", srcEStG39bS7),
		StKl5MinRate:     rateParam("0.14", srcEStG39bS7),
		MindestVSPRate:   rateParam("0.12", srcEStG39bVSP),
		MindestVSPCap:    eur("1900", srcEStG39bVSP),
		MindestVSPCapIII: eur("3000", srcEStG39bVSP),
		AVCap:            eur("0", srcEStG39bVSP),
		BBGRV:            eur("96600", srcSVRG2025),
		BBGKV:            eur("66150", srcSVRG2025),
		RVRate:           rateParam("0.186", srcSVRates),
		PrepayMinYear:    eur("400", srcEStG37Abs5),
		PrepayMinQuarter: eur("100", srcEStG37Abs5),
		SaeumnisRate:     rateParam("0.01", srcAO240),
		SchonfristDays:   Param{dec("3"), "days", srcAO240},
	},
	2026: {
		Year:             2026,
		StKl5W1:          eur("14071", srcEStG39bS7),
		StKl5W2:          eur("34939", srcEStG39bS7),
		StKl5W3:          eur("222260", srcEStG39bS7),
		StKl5MinRate:     rateParam("0.14", srcEStG39bS7),
		MindestVSPRate:   rateParam("0", srcVSP2026),
		MindestVSPCap:    eur("0", srcVSP2026),
		MindestVSPCapIII: eur("0", srcVSP2026),
		AVCap:            eur("1900", srcVSP2026),
		BBGRV:            eur("101400", srcSVRG2026),
		BBGKV:            eur("69750", srcSVRG2026),
		RVRate:           rateParam("0.186", srcSVRates),
		PrepayMinYear:    eur("400", srcEStG37Abs5),
		PrepayMinQuarter: eur("100", srcEStG37Abs5),
		SaeumnisRate:     rateParam("0.01", srcAO240),
		SchonfristDays:   Param{dec("3"), "days", srcAO240},
	},
}

// BescheidParamsFor returns the year's Bescheid and simulator parameters.
func BescheidParamsFor(year int) (BescheidParams, bool) {
	p, ok := bescheidParamsByYear[year]
	return p, ok
}

// List returns the parameters in display order (keys continue Params.List).
func (p BescheidParams) List() []NamedParam {
	return []NamedParam{
		{"stkl5_w1", p.StKl5W1},
		{"stkl5_w2", p.StKl5W2},
		{"stkl5_w3", p.StKl5W3},
		{"stkl5_min_rate", p.StKl5MinRate},
		{"mindest_vsp_rate", p.MindestVSPRate},
		{"mindest_vsp_cap", p.MindestVSPCap},
		{"mindest_vsp_cap_iii", p.MindestVSPCapIII},
		{"vsp_av_cap", p.AVCap},
		{"bbg_rv", p.BBGRV},
		{"bbg_kv", p.BBGKV},
		{"rv_rate", p.RVRate},
		{"prepay_min_year", p.PrepayMinYear},
		{"prepay_min_quarter", p.PrepayMinQuarter},
		{"saeumnis_rate", p.SaeumnisRate},
		{"schonfrist_days", p.SchonfristDays},
	}
}
