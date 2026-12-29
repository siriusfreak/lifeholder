package tax

import (
	"strings"

	"github.com/shopspring/decimal"
)

// Per-year parameters of Unterhalt (§33a Abs. 1 EStG, roadmap #6 / T14) and the donation proof limit
// check (T17), kept apart from params.go like params_extra.go. Same rules: versioned Go data per
// year, each value with its source and a verified flag. Checked on 2026-11-21 against:
//
//   - §33a EStG (gesetze-im-internet.de): Abs. 1 S. 1 Höchstbetrag = Grundfreibetrag (§32a Abs. 1
//     S. 2 Nr. 1), S. 2 plus Basis-KV/PV of the recipient, S. 4 "kein oder nur ein geringes
//     Vermögen", S. 5 own Einkünfte und Bezüge above 624 € reduce it, S. 6 ausländische
//     Verhältnisse, S. 7 several supporters share it, S. 12 (JStG 2024, from VZ 2025) money only
//     "durch Überweisung auf das Konto der unterhaltenen Person"; Abs. 3 one twelfth less per full
//     month without the requirements, rounded up to whole euros.
//   - BMF 15.10.2025 IV C 3 - S 2285/00031/001/024 (Unterhalt an Personen im Ausland, from VZ 2025;
//     replaces BMF 06.04.2022): Rn. 1–2 recipients, Rn. 6–9 Unterhaltserklärung, Rn. 10–12
//     Erwerbsobliegenheit, Rn. 13–19 payments (Rn. 18 Zahlungsdienstleister to the recipient's
//     account count, Rn. 19 e-wallets do not), Rn. 20–21 per-head split, Rn. 22–23 several
//     supporters, Rn. 24–29 months, Rn. 30–33 Bezüge (Kostenpauschale 180 €), Rn. 34–36
//     Ländergruppe (cuts the Höchstbetrag and the 624 €, not the KV/PV), Rn. 37 Opfergrenze;
//     worked examples 3–13 are the table tests in unterhalt_calc_test.go.
//   - BMF 15.10.2025 IV C 3 - S 2285/00031/001/025 (Allgemeine Hinweise, from VZ 2025): Rn. 1
//     unterhaltsberechtigt = Verwandte in gerader Linie (BGB), Rn. 16–23 verfügbares
//     Nettoeinkommen and Opfergrenze (1 % je volle 500 €, höchstens 50 %, −5 %-Punkte je Ehegatte
//     und Kind, höchstens −25), Rn. 29–36 own income.
//   - BMF 02.12.2025 IV C 3 - S 2285/00019/007/068 (Ländergruppeneinteilung ab 1. Januar 2025,
//     BStBl I 2025, 2039; replaces BMF 18.12.2023 from VZ 2025): Russische Föderation and
//     Kasachstan group 3 (½), Ukraine group 4 (¼).
//   - R 33a.1 Abs. 2 S. 3 EStR: Vermögen up to 15,500 € (Verkehrswert) counts as gering; BFH
//     29.02.2024 VI R 21/21 upheld the limit.
//   - §32a Abs. 1 S. 2 Nr. 1 EStG: Grundfreibetrag 12,096 € (2025) and 12,348 € (2026).
//   - §50 Abs. 4 S. 1 Nr. 2 EStDV: a bank statement proves a donation of at most 300 €.

// UnterhaltParams are the year's §33a Abs. 1 values.
type UnterhaltParams struct {
	Year int
	// Hoechstbetrag is the cap per supported person (the year's Grundfreibetrag).
	Hoechstbetrag Param
	// Anrechnungsfrei is the recipient's own Einkünfte und Bezüge that do not reduce the cap.
	Anrechnungsfrei Param
	// Kostenpauschale is deducted from Bezüge unless higher costs are shown (BMF Rn. 32).
	Kostenpauschale Param
	// WKPauschRente is the Werbungskosten-Pauschbetrag of a pension (§9a S. 1 Nr. 3 EStG), applied
	// to a foreign pension as if it were domestic (BMF Ausland Rn. 30, example 12).
	WKPauschRente Param
	// Vermoegensgrenze is what counts as "geringes Vermögen" (R 33a.1 Abs. 2 S. 3 EStR).
	Vermoegensgrenze Param
	// Opfergrenze: OpferPerStep percent per full OpferStep of net income, at most OpferMax, minus
	// OpferCut per spouse and child, at most OpferCutMax.
	OpferStep    Param
	OpferPerStep Param
	OpferMax     Param
	OpferCut     Param
	OpferCutMax  Param
	// CashExcluded: money must go by transfer to the recipient's account (§33a Abs. 1 S. 12, VZ 2025+).
	CashExcluded bool
	CashSource   Source
	// Laendergruppen maps an ISO 3166-1 alpha-2 code to the group (1 = full, 2 = ¾, 3 = ½, 4 = ¼).
	Laendergruppen       map[string]int
	LaendergruppenSource Source
}

var (
	srcEStG33aAbs1         = Source{"§33a Abs. 1 EStG", "https://www.gesetze-im-internet.de/estg/__33a.html", true}
	srcEStG33aAbs1S12      = Source{"§33a Abs. 1 S. 12 EStG (JStG 2024: nur Überweisung auf das Konto, ab VZ 2025)", "https://www.gesetze-im-internet.de/estg/__33a.html", true}
	srcEStG33aAbs3         = Source{"§33a Abs. 3 EStG (Zwölftelung)", "https://www.gesetze-im-internet.de/estg/__33a.html", true}
	srcEStG9a              = Source{"§9a S. 1 Nr. 3 EStG", "https://www.gesetze-im-internet.de/estg/__9a.html", true}
	srcEStR33a1            = Source{"R 33a.1 Abs. 2 S. 3 EStR (geringes Vermögen); BFH 29.02.2024 VI R 21/21", "https://www.haufe.de/id/norm/einkommensteuer-richtlinien-2012-r-33a1-aufwendungen-fuer-den-unterhalt-und-eine-etwaige-berufsausbildung-HI3679679_p33a.1.html", true}
	srcBMFUnterhaltAusland = Source{"BMF 15.10.2025 IV C 3 - S 2285/00031/001/024 (Unterhalt an Personen im Ausland)", "https://www.steuerschroeder.de/blog/wp-content/uploads/2025/10/2025-10-15-ausland-hinweise-unterhaltsaufw.pdf", true}
	srcBMFUnterhaltAllg    = Source{"BMF 15.10.2025 IV C 3 - S 2285/00031/001/025 (Allgemeine Hinweise, Opfergrenze Rn. 22–23)", "https://www.steuerschroeder.de/blog/wp-content/uploads/2025/10/2025-10-15-allgemeine-hinweise-unterhaltsaufw.pdf", true}
	srcBMFLaendergruppen   = Source{"BMF 02.12.2025 IV C 3 - S 2285/00019/007/068 (Ländergruppeneinteilung ab 1. Januar 2025)", "https://www.bundesfinanzministerium.de/Content/DE/Downloads/BMF_Schreiben/Steuerarten/Einkommensteuer/2025-12-02-beruecks-auslaendischer-verhaeltnisse.pdf?__blob=publicationFile&v=3", true}
	srcEStDV50Nr2          = Source{"§50 Abs. 4 S. 1 Nr. 2 EStDV (vereinfachter Zuwendungsnachweis bis 300 €)", "https://www.gesetze-im-internet.de/estdv_1955/__50.html", true}
	srcSGB6_235            = Source{"§235 Abs. 2 SGB VI (Regelaltersgrenze)", "https://www.gesetze-im-internet.de/sgb_6/__235.html", true}
)

// laendergruppen2025 is the BMF letter of 02.12.2025 (from VZ 2025, until a later letter replaces
// it, so also 2026). Every state of the letter whose column is unambiguous in the published table;
// a country missing here is asked of the owner (UI: choose the group).
var laendergruppen2025 = func() map[string]int {
	m := map[string]int{}
	add := func(group int, codes string) {
		for _, c := range strings.Fields(codes) {
			m[c] = group
		}
	}
	// Gruppe 1 (in voller Höhe), incl. Spanien, Zypern, Saudi-Arabien since 2025.
	add(1, "VI AD AU BS BE BM VG BN DK FO FI FR GI GL GU HK IM IE IS IL IT JP KY CA JE GG QA KR KW LI LU MO MT "+
		"MC NC NZ NL NO AT SM SA SE CH SG ES SX TW TC VA AE US GB CY")
	// Gruppe 2 (¾), incl. Rumänien since 2025.
	add(2, "AS AG AW BH BB CK CW EE PF GR GY HR CU LV LT NR MP OM PA PL PT PR RO SC SK SI KN MF TT CZ HU UY")
	// Gruppe 3 (½): e.g. Russische Föderation, Kasachstan, Belarus, Türkei, Georgien, Armenien.
	add(3, "AL AR AM AZ BY BZ BA BW BR BG CL CN CR DM DO EC FJ GA GE GD GT IQ JM KZ CO XK LY MY MV MH MU MX "+
		"MD ME NU MK PW PY PE RU RS LC VC ZA SR TH TO TR TM TV")
	// Gruppe 4 (¼): e.g. Ukraine, Usbekistan, Kirgisistan, Tadschikistan, Indien, Vietnam.
	add(4, "AF EG DZ AO GQ ET BD BJ BT BO BF BI CV CI DJ SV ER SZ GM GH GN GW HT HN IN ID IR YE JO KH CM KE KG "+
		"KI KM CG CD KP LA LS LB LR MG MW ML MA MR FM MN MZ MM NA NP NI NE NG PK PG PH RW SB ZM WS ST SN SL ZW SO "+
		"LK SD SS SY TJ TZ TL TG TD TN UG UA UZ VU VE VN CF")
	return m
}()

var unterhaltParamsByYear = map[int]UnterhaltParams{
	2025: unterhaltBase(2025, "12096"),
	2026: unterhaltBase(2026, "12348"),
}

func unterhaltBase(year int, hoechst string) UnterhaltParams {
	return UnterhaltParams{
		Year:                 year,
		Hoechstbetrag:        eur(hoechst, Source{"§33a Abs. 1 S. 1 EStG i. V. m. §32a Abs. 1 S. 2 Nr. 1 (Grundfreibetrag " + hoechst + " €)", srcEStG33aAbs1.URL, true}),
		Anrechnungsfrei:      eur("624", Source{"§33a Abs. 1 S. 5 EStG (anrechnungsfreier Betrag)", srcEStG33aAbs1.URL, true}),
		Kostenpauschale:      eur("180", Source{"BMF 15.10.2025 (Ausland) Rn. 32; R 33a.1 Abs. 3 S. 5 EStR (Kostenpauschale)", srcBMFUnterhaltAusland.URL, true}),
		WKPauschRente:        eur("102", srcEStG9a),
		Vermoegensgrenze:     eur("15500", srcEStR33a1),
		OpferStep:            eur("500", srcBMFUnterhaltAllg),
		OpferPerStep:         Param{dec("1"), "percent", srcBMFUnterhaltAllg},
		OpferMax:             Param{dec("50"), "percent", srcBMFUnterhaltAllg},
		OpferCut:             Param{dec("5"), "percent", srcBMFUnterhaltAllg},
		OpferCutMax:          Param{dec("25"), "percent", srcBMFUnterhaltAllg},
		CashExcluded:         true,
		CashSource:           srcEStG33aAbs1S12,
		Laendergruppen:       laendergruppen2025,
		LaendergruppenSource: srcBMFLaendergruppen,
	}
}

// UnterhaltParamsFor returns the §33a parameters of year.
func UnterhaltParamsFor(year int) (UnterhaltParams, bool) {
	p, ok := unterhaltParamsByYear[year]
	return p, ok
}

// Laendergruppe returns the group of a country (0 = not in the table: the owner chooses). Germany
// and an unknown code are not in the table; a domestic recipient has no reduction (group 1).
func (p UnterhaltParams) Laendergruppe(country string) int {
	c := strings.ToUpper(strings.TrimSpace(country))
	if c == "DE" {
		return 1
	}
	return p.Laendergruppen[c]
}

// LaendergruppeFactor is the share of the Höchstbetrag for a group (1, ¾, ½, ¼).
func LaendergruppeFactor(group int) decimal.Decimal {
	switch group {
	case 2:
		return dec("0.75")
	case 3:
		return dec("0.5")
	case 4:
		return dec("0.25")
	}
	return decimal.NewFromInt(1)
}

// List returns the parameters in display order (keys continue Params.List).
func (p UnterhaltParams) List() []NamedParam {
	return []NamedParam{
		{"unterhalt_anrechnungsfrei", p.Anrechnungsfrei},
		{"unterhalt_kostenpauschale", p.Kostenpauschale},
		{"unterhalt_vermoegensgrenze", p.Vermoegensgrenze},
		{"unterhalt_opfer_max", p.OpferMax},
	}
}
