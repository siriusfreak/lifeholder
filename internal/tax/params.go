package tax

import (
	"slices"
	"time"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/region"
)

// Per-year tax parameters as versioned Go data (ARCHITECTURE.md §5: "each value with source URL +
// verified flag"). Values marked Verified were confirmed against the cited source during research
// (docs: scratchpad reports/tax.md, 2026-11-19); the others come from the research notes'
// "[verify]" list and are shown with a "to verify" marker in the UI. A new tax year is a new
// entry in paramsByYear, never an edit of an old one.

// ParamsVersion is the version of this parameter set; findings record it next to the rule version.
const ParamsVersion = "2026-11-19"

// Source is where a value comes from.
type Source struct {
	Label    string `json:"label"`
	URL      string `json:"url"`
	Verified bool   `json:"verified"`
}

// Param is one numeric parameter with its source.
type Param struct {
	Value  decimal.Decimal
	Unit   string // "EUR", "EUR/km", "EUR/day", "days", "rate"
	Source Source
}

// Tariff holds the §32a EStG zones of one year: zone 1 up to Grundfreibetrag is tax-free, zone 2
// is (A2·y + 1400)·y, zone 3 (A3·z + 2397)·z + C3, zone 4 0.42·x − S4, zone 5 0.45·x − S5.
type Tariff struct {
	Grundfreibetrag int64
	Zone2End        int64
	Zone3End        int64
	Zone4End        int64
	A2, A3, C3      decimal.Decimal
	S4, S5          decimal.Decimal
	Source          Source
}

// Params is everything the deterministic maths needs for one year.
type Params struct {
	Year   int
	Tariff Tariff

	SoliFreigrenze Param // per person; doubled for joint assessment (§3 Abs. 3 SolZG)

	ArbeitnehmerPauschbetrag Param // §9a Nr. 1a EStG
	UnionFeesOnTop           bool  // 2026: union fees deductible on top of the lump sum (StÄndG 2025)
	UnionFeesSource          Source
	EntfernungFirst20        Param // per km per working day, km 1..20
	EntfernungFrom21         Param // per km per working day, from km 21
	// EntfernungCap is the yearly cap of the Entfernungspauschale; car days may exceed it (§9 Abs. 1
	// S. 3 Nr. 4 S. 2 EStG, unchanged by the StÄndG 2025).
	EntfernungCap           Param
	HomeofficePerDay        Param // §4 Abs. 5 Nr. 6c EStG
	HomeofficeMaxDays       Param
	ArbeitsmittelSofort     Param // GWG limit (net), immediate deduction
	SparerPauschbetrag      Param // per person; 2,000 for a joint assessment
	SonderausgabenPausch    Param // per person
	AltersvorsorgeCap       Param // per person; doubled for joint assessment (§10 Abs. 3)
	SonstigeVorsorgeCap     Param // employee with tax-free employer health share (§10 Abs. 4)
	SonstigeVorsorgeCapSelf Param // a person who pays KV entirely alone (§10 Abs. 4 S. 1)
	SpendenNachweisGrenze   Param // bank statement suffices up to this amount (§50 Abs. 4 EStDV)
	BAVTaxFree              Param // §3 Nr. 63 EStG (8 % of BBG West)
	Rate35a                 Param // 20 % of labour cost
	Cap35aHaushaltsnah      Param // §35a Abs. 2 (services incl. employment subject to social insurance)
	Cap35aHandwerker        Param // §35a Abs. 3
	Cap35aMinijob           Param // §35a Abs. 1
	AbgeltungRate           Param // §32d Abs. 1 EStG
}

// Shared sources. Laws link to gesetze-im-internet.de, which always shows the current version; the
// year-specific values were checked against the research sources listed per value.
var (
	srcEStG32a       = Source{"§32a EStG (Steuerfortentwicklungsgesetz, BGBl. 2024 I Nr. 449)", "https://www.gesetze-im-internet.de/estg/__32a.html", false}
	srcBMF0226       = Source{"BMF Monatsbericht 02/2026 – wichtigste steuerliche Änderungen 2026", "https://www.bundesfinanzministerium.de/Monatsberichte/Ausgabe/2026/02/Inhalte/Kapitel-2-Analysen/2-5-wichtigste-steuerliche-aenderungen-2026.html", true}
	srcSolZG         = Source{"§3, §4 SolZG 1995", "https://www.gesetze-im-internet.de/solzg_1995/__3.html", false}
	srcPausch        = Source{"steuertipps – Pauschbeträge 2025/2026", "https://www.steuertipps.de/steuererklaerung-finanzamt/themen/pauschbetraege-freibetraege-und-hoechstbetraege-fuer-die-steuererklaerung", true}
	srcStAendG25     = Source{"Steueränderungsgesetz 2025 (BGBl. I 2025 Nr. 363)", "https://www.bundestag.de/dokumente/textarchiv/2025/kw49-de-steueraenderungsgesetz-1128142", true}
	srcEStG9         = Source{"§9 Abs. 2 EStG", "https://www.gesetze-im-internet.de/estg/__9.html", true}
	srcEStG9Cap      = Source{"§9 Abs. 1 Satz 3 Nr. 4 Satz 2 EStG (Höchstbetrag 4 500 €, außer Kraftwagen)", "https://www.gesetze-im-internet.de/estg/__9.html", true}
	srcHomeoffice    = Source{"§4 Abs. 5 Satz 1 Nr. 6c EStG", "https://www.gesetze-im-internet.de/estg/__4.html", false}
	srcGWG           = Source{"§6 Abs. 2 EStG (GWG)", "https://www.gesetze-im-internet.de/estg/__6.html", true}
	srcEStG20        = Source{"§20 Abs. 9 EStG", "https://www.gesetze-im-internet.de/estg/__20.html", true}
	srcEStG10c       = Source{"§10c EStG", "https://www.gesetze-im-internet.de/estg/__10c.html", true}
	srcAV2025        = Source{"Haufe – Höchstbeträge Altersvorsorge", "https://www.haufe.de/id/beitrag/spenden-und-beitraege-zur-altersvorsorge-estb-2026-heft-2-hoechstbetraege-und-abzugsfaehigkeit-HI17122780.html", true}
	srcAV2026        = Source{"DRV – Vorsorgen und Steuern sparen 2026", "https://www.deutsche-rentenversicherung.de/DRV/DE/Ueber-uns-und-Presse/Presse/Meldungen/2026/260420-vorsorgen-und-steuern-sparen.html", true}
	srcEStG10Abs4    = Source{"§10 Abs. 4 EStG", "https://www.gesetze-im-internet.de/estg/__10.html", true}
	srcEStG10Abs3    = Source{"§10 Abs. 3 EStG (Höchstbetrag Altersvorsorge, bei Zusammenveranlagung verdoppelt; abzüglich steuerfreier Arbeitgeberanteil)", "https://www.gesetze-im-internet.de/estg/__10.html", true}
	srcEStG11Abs2    = Source{"§11 Abs. 2 EStG (Abfluss im Kalenderjahr der Zahlung)", "https://www.gesetze-im-internet.de/estg/__11.html", true}
	srcEStDV50       = Source{"§50 Abs. 4 EStDV", "https://www.gesetze-im-internet.de/estdv_1955/__50.html", false}
	srcEStG3Nr63     = Source{"§3 Nr. 63 EStG (8 % der BBG West)", "https://www.gesetze-im-internet.de/estg/__3.html", false}
	srcEStG35a       = Source{"§35a EStG", "https://www.gesetze-im-internet.de/estg/__35a.html", true}
	srcEStG32d       = Source{"§32d Abs. 1 EStG", "https://www.gesetze-im-internet.de/estg/__32d.html", true}
	srcEStG26        = Source{"§26, §26a, §26b EStG", "https://www.gesetze-im-internet.de/estg/__26.html", true}
	srcEStG35aAbs5   = Source{"§35a Abs. 5 Satz 3 EStG (unbare Zahlung)", "https://www.gesetze-im-internet.de/estg/__35a.html", true}
	srcEStG43a       = Source{"§43a Abs. 3 Satz 4 EStG (Verlustbescheinigung bis 15.12.)", "https://www.gesetze-im-internet.de/estg/__43a.html", true}
	srcEStG32dAbs6   = Source{"§32d Abs. 6 EStG (Günstigerprüfung)", "https://www.gesetze-im-internet.de/estg/__32d.html", true}
	srcEStG32dAbs4   = Source{"§32d Abs. 4 EStG (Antrag auf Überprüfung des Steuereinbehalts, z. B. nicht ausgeschöpfter Sparer-Pauschbetrag)", "https://www.gesetze-im-internet.de/estg/__32d.html", true}
	srcEStG46        = Source{"§46 Abs. 2 Nr. 3a EStG (Pflichtveranlagung)", "https://www.gesetze-im-internet.de/estg/__46.html", true}
	srcAO149         = Source{"§149 Abs. 2, 3 AO (Abgabefristen)", "https://www.gesetze-im-internet.de/ao_1977/__149.html", true}
	srcAO108         = Source{"§108 Abs. 3 AO (Fristende am Wochenende)", "https://www.gesetze-im-internet.de/ao_1977/__108.html", true}
	srcKiSt          = Source{"Kirchensteuergesetze der Länder: 8 % in BY und BW, sonst 9 %", "https://www.gesetze-im-internet.de/estg/__51a.html", true}
	srcStKlassen     = Source{"§38b EStG, §39f EStG (Steuerklassen, Faktorverfahren)", "https://www.gesetze-im-internet.de/estg/__39f.html", true}
	srcEStG10Abs1Nr4 = Source{"§10 Abs. 1 Nr. 4 EStG (Kirchensteuer als Sonderausgabe)", "https://www.gesetze-im-internet.de/estg/__10.html", true}
	srcEStG10b       = Source{"§10b EStG (Zuwendungen)", "https://www.gesetze-im-internet.de/estg/__10b.html", false}
)

func dec(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func eur(v string, src Source) Param { return Param{Value: dec(v), Unit: "EUR", Source: src} }

var paramsByYear = map[int]Params{
	2025: {
		Year: 2025,
		// 2025 zones: ≤12,096 | ≤17,443 | ≤68,480 | ≤277,825 | above. Continuity at every zone
		// boundary checked in tariff_test.go.
		Tariff: Tariff{Grundfreibetrag: 12096, Zone2End: 17443, Zone3End: 68480, Zone4End: 277825,
			A2: dec("932.30"), A3: dec("176.64"), C3: dec("1015.13"), S4: dec("10911.92"), S5: dec("19246.67"),
			Source: srcEStG32a},
		SoliFreigrenze:           eur("19950", srcSolZG),
		ArbeitnehmerPauschbetrag: eur("1230", srcPausch),
		UnionFeesOnTop:           false,
		UnionFeesSource:          srcStAendG25,
		EntfernungFirst20:        Param{dec("0.30"), "EUR/km", srcEStG9},
		EntfernungFrom21:         Param{dec("0.38"), "EUR/km", srcEStG9},
		EntfernungCap:            eur("4500", srcEStG9Cap),
		HomeofficePerDay:         Param{dec("6"), "EUR/day", srcHomeoffice},
		HomeofficeMaxDays:        Param{dec("210"), "days", srcHomeoffice},
		ArbeitsmittelSofort:      eur("800", srcGWG),
		SparerPauschbetrag:       eur("1000", srcEStG20),
		SonderausgabenPausch:     eur("36", srcEStG10c),
		AltersvorsorgeCap:        eur("29344", srcAV2025),
		SonstigeVorsorgeCap:      eur("1900", srcEStG10Abs4),
		SonstigeVorsorgeCapSelf:  eur("2800", srcEStG10Abs4),
		SpendenNachweisGrenze:    eur("300", srcEStDV50),
		BAVTaxFree:               eur("7728", srcEStG3Nr63),
		Rate35a:                  Param{dec("0.20"), "rate", srcEStG35a},
		Cap35aHaushaltsnah:       eur("4000", srcEStG35a),
		Cap35aHandwerker:         eur("1200", srcEStG35a),
		Cap35aMinijob:            eur("510", srcEStG35a),
		AbgeltungRate:            Param{dec("0.25"), "rate", srcEStG32d},
	},
	2026: {
		Year: 2026,
		// 2026 zones: ≤12,348 | ≤17,799 | ≤69,878 | ≤277,825 | above (Grundfreibetrag per BMF
		// Monatsbericht 02/2026).
		Tariff: Tariff{Grundfreibetrag: 12348, Zone2End: 17799, Zone3End: 69878, Zone4End: 277825,
			A2: dec("914.51"), A3: dec("173.10"), C3: dec("1034.87"), S4: dec("11135.63"), S5: dec("19470.38"),
			Source: Source{srcEStG32a.Label + "; Grundfreibetrag: BMF Monatsbericht 02/2026", srcEStG32a.URL, false}},
		SoliFreigrenze:           eur("20350", srcSolZG),
		ArbeitnehmerPauschbetrag: eur("1230", srcPausch),
		UnionFeesOnTop:           true,
		UnionFeesSource:          srcStAendG25,
		// StÄndG 2025: 0.38 €/km from the first km (also for double household).
		EntfernungFirst20:       Param{dec("0.38"), "EUR/km", srcStAendG25},
		EntfernungFrom21:        Param{dec("0.38"), "EUR/km", srcStAendG25},
		EntfernungCap:           eur("4500", srcEStG9Cap),
		HomeofficePerDay:        Param{dec("6"), "EUR/day", srcHomeoffice},
		HomeofficeMaxDays:       Param{dec("210"), "days", srcHomeoffice},
		ArbeitsmittelSofort:     eur("800", srcGWG),
		SparerPauschbetrag:      eur("1000", srcEStG20),
		SonderausgabenPausch:    eur("36", srcEStG10c),
		AltersvorsorgeCap:       eur("30826", srcAV2026),
		SonstigeVorsorgeCap:     eur("1900", srcEStG10Abs4),
		SonstigeVorsorgeCapSelf: eur("2800", srcEStG10Abs4),
		SpendenNachweisGrenze:   eur("300", srcEStDV50),
		// 8 % of BBG West 101,400.
		BAVTaxFree:         eur("8112", srcEStG3Nr63),
		Rate35a:            Param{dec("0.20"), "rate", srcEStG35a},
		Cap35aHaushaltsnah: eur("4000", srcEStG35a),
		Cap35aHandwerker:   eur("1200", srcEStG35a),
		Cap35aMinijob:      eur("510", srcEStG35a),
		AbgeltungRate:      Param{dec("0.25"), "rate", srcEStG32d},
	},
}

// ParamsFor returns the parameters of year.
func ParamsFor(year int) (Params, bool) {
	p, ok := paramsByYear[year]
	return p, ok
}

// SupportedYears lists the years with parameters, ascending.
func SupportedYears() []int {
	out := make([]int, 0, len(paramsByYear))
	for y := range paramsByYear {
		out = append(out, y)
	}
	slices.Sort(out)
	return out
}

// NamedParam is a parameter with its key, for the "year parameters" view.
type NamedParam struct {
	Key string
	Param
}

// List returns the parameters in display order.
func (p Params) List() []NamedParam {
	t := p.Tariff
	return []NamedParam{
		{"grundfreibetrag", Param{decimal.NewFromInt(t.Grundfreibetrag), "EUR", t.Source}},
		{"soli_freigrenze", p.SoliFreigrenze},
		{"arbeitnehmer_pauschbetrag", p.ArbeitnehmerPauschbetrag},
		{"entfernung_km_1_20", p.EntfernungFirst20},
		{"entfernung_km_21", p.EntfernungFrom21},
		{"entfernung_cap", p.EntfernungCap},
		{"homeoffice_per_day", p.HomeofficePerDay},
		{"homeoffice_max_days", p.HomeofficeMaxDays},
		{"arbeitsmittel_sofort", p.ArbeitsmittelSofort},
		{"sparer_pauschbetrag", p.SparerPauschbetrag},
		{"sonderausgaben_pauschbetrag", p.SonderausgabenPausch},
		{"altersvorsorge_cap", p.AltersvorsorgeCap},
		{"sonstige_vorsorge_cap", p.SonstigeVorsorgeCap},
		{"sonstige_vorsorge_cap_self", p.SonstigeVorsorgeCapSelf},
		{"spenden_nachweis_grenze", p.SpendenNachweisGrenze},
		{"bav_tax_free", p.BAVTaxFree},
		{"rate_35a", p.Rate35a},
		{"cap_35a_haushaltsnah", p.Cap35aHaushaltsnah},
		{"cap_35a_handwerker", p.Cap35aHandwerker},
		{"cap_35a_minijob", p.Cap35aMinijob},
		{"abgeltung_rate", p.AbgeltungRate},
	}
}

// DeadlineKind names a filing deadline.
type DeadlineKind string

const (
	DeadlineFiling     DeadlineKind = "filing"       // without an advisor (§149 Abs. 2 AO)
	DeadlineAdvisor    DeadlineKind = "advisor"      // with a Steuerberater/Lohnsteuerhilfeverein (§149 Abs. 3 AO)
	DeadlineVoluntary  DeadlineKind = "voluntary"    // Antragsveranlagung: 4 years (§169 AO)
	DeadlineLossCertif DeadlineKind = "verlustbesch" // Verlustbescheinigung request by 15.12. of the year
)

// Deadline is one dated deadline of a tax year.
type Deadline struct {
	Kind   DeadlineKind
	Due    time.Time // date in UTC midnight
	Source Source
}

// Deadlines of a tax year with the installation's default deadline rules (region.Default(): Berlin
// while Germany is the only country); DeadlinesWith takes a household's.
func Deadlines(year int) []Deadline { return DeadlinesWith(year, nil) }

// DeadlinesWith are the deadlines of a tax year: the filing deadline (31.07. of year+1, without
// advisor), the advisor deadline (end of February of year+2) and the Antragsveranlagung horizon
// (31.12. of year+4), each moved to the next working day when it falls on a weekend or a public
// holiday of the household's region (§108 Abs. 3 AO; rules nil = the installation default), plus
// the Verlustbescheinigung request date 15.12. of the year itself.
func DeadlinesWith(year int, rules region.DeadlineRules) []Deadline {
	rules = rulesOr(rules)
	day := func(y int, m time.Month, d int) time.Time {
		return rollTax(rules, time.Date(y, m, d, 0, 0, 0, 0, time.UTC))
	}
	lastFeb := time.Date(year+2, time.March, 0, 0, 0, 0, 0, time.UTC)
	return []Deadline{
		{DeadlineLossCertif, time.Date(year, time.December, 15, 0, 0, 0, 0, time.UTC), srcEStG43a},
		{DeadlineFiling, day(year+1, time.July, 31), srcAO149},
		{DeadlineAdvisor, rollTax(rules, lastFeb), Source{srcAO149.Label + "; " + srcAO108.Label, srcAO149.URL, true}},
		{DeadlineVoluntary, day(year+4, time.December, 31), Source{"§46 Abs. 2 Nr. 8 EStG, §169 Abs. 2 AO", "https://www.gesetze-im-internet.de/ao_1977/__169.html", true}},
	}
}
