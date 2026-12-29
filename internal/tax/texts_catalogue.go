package tax

import (
	"maps"
	"slices"

	"github.com/siriusfreak/lifeholder/sdk/i18n"
)

// The labels of the German tax catalogue (catalogue.go), by a key local to the system
// ("category.wk.arbeitsmittel"): what the web app showed from its own dictionaries before the
// catalogue (web/src/modules/tax/i18n.ts), word for word. German tax terms stay German in every
// language (§9.8): such a label is a term, and the catalogue gives its language ("de") so a client
// marks it; the other labels are texts in each locale.

// catalogueLabel is a legal term (German in every locale) or a text per locale.
type catalogueLabel struct {
	term string
	text i18n.Text
}

func term(s string) catalogueLabel    { return catalogueLabel{term: s} }
func said(t i18n.Text) catalogueLabel { return catalogueLabel{text: t} }
func (l catalogueLabel) isTerm() bool { return l.term != "" }

var catalogueTexts = map[string]catalogueLabel{
	// Registers.
	"register.purchases":  said(i18n.Text{i18n.RU: "Покупки", i18n.EN: "Purchases"}),
	"register.insurances": said(i18n.Text{i18n.RU: "Страховки", i18n.EN: "Insurances"}),
	"register.trips":      said(i18n.Text{i18n.RU: "Поездки", i18n.EN: "Trips"}),
	"register.donations":  term("Spenden"),
	"register.notices":    term("Steuerbescheide"),

	// Item categories.
	"category.wk.arbeitsmittel":    term("Arbeitsmittel"),
	"category.wk.fortbildung":      term("Fortbildungskosten"),
	"category.wk.gewerkschaft":     term("Gewerkschaftsbeiträge"),
	"category.wk.other":            term("Weitere Werbungskosten"),
	"category.sa.spende":           term("Spende"),
	"category.vors.ruerup":         term("Basisrente (Rürup)"),
	"category.vors.versicherung":   term("Weitere Versicherungen"),
	"category.vors.pkv_basis":      term("PKV Basisabsicherung"),
	"category.vors.ppv_basis":      term("Private Pflege-Pflicht"),
	"category.vors.gkv_basis_self": term("GKV/PV (nicht in der LStB)"),
	"category.vors.kv_refund":      term("Beitragsrückerstattung KV/PV"),
	"category.vors.kv_zusatz":      term("Zusatz-KV"),
	"category.vors.pflege_zusatz":  term("Pflegezusatz"),
	"category.vors.bu":             term("Berufsunfähigkeit"),
	"category.vors.kapital_lv_alt": term("Kapital-LV (vor 2005)"),
	"category.vors.rente_alt":      term("Rentenversicherung (vor 2005)"),
	"category.35a.haushaltsnah":    term("Haushaltsnahe Dienstleistung"),
	"category.35a.handwerker":      term("Handwerkerleistung"),
	"category.35a.minijob":         term("Minijob im Haushalt"),
	"category.ag.unterhalt":        term("Unterhalt (§33a)"),
	"category.agb.krankheit":       term("Krankheitskosten"),
	"category.agb.pflege":          term("Pflege-Pauschbetrag"),

	// Forms (Anlagen).
	"form.main":            term("Mantelbogen"),
	"form.N":               term("Anlage N"),
	"form.KAP":             term("Anlage KAP"),
	"form.KAP-INV":         term("Anlage KAP-INV"),
	"form.Vorsorgeaufwand": term("Vorsorgeaufwand"),
	"form.Sonderausgaben":  term("Sonderausgaben"),
	"form.Haushaltsnahe":   term("Haushaltsnahe Aufwendungen"),
	"form.AV":              term("Anlage AV"),
	"form.Unterhalt":       term("Anlage Unterhalt"),
	"form.AgB":             term("Außergewöhnliche Belastungen"),

	// Choices: the year's assessment, a person's tax class, church and Land, the commute claim.
	"choice.assessment":          said(i18n.Text{i18n.RU: "Вид оценки", i18n.EN: "Assessment"}),
	"choice.assessment.auto":     said(i18n.Text{i18n.RU: "автоматически (что дешевле)", i18n.EN: "automatic (whichever is cheaper)"}),
	"choice.assessment.joint":    said(i18n.Text{i18n.RU: "совместная (Zusammenveranlagung)", i18n.EN: "joint (Zusammenveranlagung)"}),
	"choice.assessment.separate": said(i18n.Text{i18n.RU: "раздельная (Einzelveranlagung)", i18n.EN: "separate (Einzelveranlagung)"}),
	"choice.tax_class":           term("Steuerklasse"),
	"choice.tax_class.I":         term("I"),
	"choice.tax_class.II":        term("II"),
	"choice.tax_class.III":       term("III"),
	"choice.tax_class.IV":        term("IV"),
	"choice.tax_class.IV_F":      term("IV mit Faktor"),
	"choice.tax_class.V":         term("V"),
	"choice.tax_class.VI":        term("VI"),
	"choice.church":              term("Kirchensteuer"),
	"choice.church.none":         said(i18n.Text{i18n.RU: "нет", i18n.EN: "none"}),
	"choice.church.ev":           term("evangelisch"),
	"choice.church.rk":           term("römisch-katholisch"),
	"choice.church.other":        said(i18n.Text{i18n.RU: "другая", i18n.EN: "other"}),
	"choice.state":               term("Bundesland"),
	"choice.state.BW":            term("Baden-Württemberg"),
	"choice.state.BY":            term("Bayern"),
	"choice.state.BE":            term("Berlin"),
	"choice.state.BB":            term("Brandenburg"),
	"choice.state.HB":            term("Bremen"),
	"choice.state.HH":            term("Hamburg"),
	"choice.state.HE":            term("Hessen"),
	"choice.state.MV":            term("Mecklenburg-Vorpommern"),
	"choice.state.NI":            term("Niedersachsen"),
	"choice.state.NW":            term("Nordrhein-Westfalen"),
	"choice.state.RP":            term("Rheinland-Pfalz"),
	"choice.state.SL":            term("Saarland"),
	"choice.state.SN":            term("Sachsen"),
	"choice.state.ST":            term("Sachsen-Anhalt"),
	"choice.state.SH":            term("Schleswig-Holstein"),
	"choice.state.TH":            term("Thüringen"),
	"choice.commute_mode":        said(i18n.Text{i18n.RU: "Дорога на работу", i18n.EN: "Commute claim"}),
	"choice.commute_mode.auto":   said(i18n.Text{i18n.RU: "Авто: проездные, если выгоднее", i18n.EN: "Automatic: passes when higher"}),
	"choice.commute_mode.pauschale": said(i18n.Text{i18n.RU: "Только Entfernungspauschale",
		i18n.EN: "Entfernungspauschale only"}),
	"choice.commute_mode.auto.hint": said(i18n.Text{
		i18n.RU: "Фактические расходы на проездные из банковских списаний заменяют Entfernungspauschale, если за год они выше (§9 Abs. 2 S. 2 EStG).",
		i18n.EN: "The actual transit pass costs from the bank bookings replace the Entfernungspauschale when higher for the year (§9 Abs. 2 S. 2 EStG)."}),
	"choice.commute_mode.pauschale.hint": said(i18n.Text{
		i18n.RU: "Только Entfernungspauschale: дни в офисе × км. Проездные не заявляются.",
		i18n.EN: "The Entfernungspauschale only: office days × km. Transit passes are not claimed."}),

	// Purchase line categories (the deductible ones are the item categories' terms).
	"line_category.wk.arbeitsmittel": term("Arbeitsmittel"),
	"line_category.wk.fortbildung":   term("Fortbildungskosten"),
	"line_category.wk.gewerkschaft":  term("Gewerkschaftsbeiträge"),
	"line_category.wk.other":         term("Weitere Werbungskosten"),
	"line_category.sa.spende":        term("Spende"),
	"line_category.35a.handwerker":   term("Handwerkerleistung"),
	"line_category.35a.haushaltsnah": term("Haushaltsnahe Dienstleistung"),
	"line_category.agb.krankheit":    said(i18n.Text{i18n.RU: "Krankheitskosten (§33, личное)", i18n.EN: "Krankheitskosten (§33, private)"}),
	"line_category.none":             said(i18n.Text{i18n.RU: "Не вычитается", i18n.EN: "Not deductible"}),
	"line_category.unclassified":     said(i18n.Text{i18n.RU: "Ещё не классифицировано", i18n.EN: "Not classified yet"}),
	"line_category.insurance":        said(i18n.Text{i18n.RU: "Страховки", i18n.EN: "Insurances"}),

	// Subcategories a person picks for a line.
	"subcategory.computer":             said(i18n.Text{i18n.RU: "компьютер", i18n.EN: "computer"}),
	"subcategory.peripheral":           said(i18n.Text{i18n.RU: "периферия", i18n.EN: "peripheral"}),
	"subcategory.software_cloud":       said(i18n.Text{i18n.RU: "облако / SaaS", i18n.EN: "cloud / SaaS"}),
	"subcategory.software_licence":     said(i18n.Text{i18n.RU: "лицензия ПО", i18n.EN: "software licence"}),
	"subcategory.phone":                said(i18n.Text{i18n.RU: "телефон", i18n.EN: "phone"}),
	"subcategory.furniture":            said(i18n.Text{i18n.RU: "мебель", i18n.EN: "furniture"}),
	"subcategory.literature":           said(i18n.Text{i18n.RU: "литература", i18n.EN: "literature"}),
	"subcategory.clothing":             said(i18n.Text{i18n.RU: "спецодежда", i18n.EN: "workwear"}),
	"subcategory.tools":                said(i18n.Text{i18n.RU: "инструменты", i18n.EN: "tools"}),
	"subcategory.course":               said(i18n.Text{i18n.RU: "курс", i18n.EN: "course"}),
	"subcategory.exam":                 said(i18n.Text{i18n.RU: "экзамен", i18n.EN: "exam"}),
	"subcategory.union":                said(i18n.Text{i18n.RU: "профсоюз", i18n.EN: "union"}),
	"subcategory.steuerberatung":       said(i18n.Text{i18n.RU: "налоговая помощь", i18n.EN: "tax advice"}),
	"subcategory.telekommunikation_20": said(i18n.Text{i18n.RU: "телефон и интернет (20 %)", i18n.EN: "phone and internet (20 %)"}),
	"subcategory.application":          said(i18n.Text{i18n.RU: "поиск работы", i18n.EN: "job application"}),
	"subcategory.moving":               said(i18n.Text{i18n.RU: "переезд", i18n.EN: "moving"}),
	"subcategory.service_labour":       said(i18n.Text{i18n.RU: "работа мастера", i18n.EN: "craftsman labour"}),
	"subcategory.cleaning":             said(i18n.Text{i18n.RU: "уборка", i18n.EN: "cleaning"}),
	"subcategory.gardening":            said(i18n.Text{i18n.RU: "сад", i18n.EN: "gardening"}),
	"subcategory.other":                said(i18n.Text{i18n.RU: "другое", i18n.EN: "other"}),

	// Depreciation methods (linear names its years where a line is shown, as the web does).
	"depreciation.immediate": said(i18n.Text{i18n.RU: "сразу", i18n.EN: "immediate"}),
	"depreciation.gwg":       term("GWG"),
	"depreciation.one_year":  term("AfA 1 Jahr"),
	"depreciation.linear":    term("AfA linear"),

	// Insurance types.
	"insurance.haftpflicht":           term("Privathaftpflicht"),
	"insurance.kfz":                   term("Kfz-Versicherung"),
	"insurance.unfall":                term("Unfallversicherung"),
	"insurance.bu":                    term("Berufsunfähigkeit (BU)"),
	"insurance.rechtsschutz":          term("Rechtsschutz"),
	"insurance.berufshaftpflicht":     term("Berufshaftpflicht"),
	"insurance.tierhalter_hp":         term("Tierhalterhaftpflicht"),
	"insurance.haus_grund_hp":         term("Haus- und Grundbesitzerhaftpflicht"),
	"insurance.risiko_lv":             term("Risikolebensversicherung"),
	"insurance.kv_zusatz":             said(i18n.Text{i18n.RU: "Zusatz-KV (Zahn, Klinik)", i18n.EN: "Zusatz-KV (dental, hospital)"}),
	"insurance.pflege_zusatz":         term("Pflegezusatz"),
	"insurance.reise_kv":              term("Auslandsreise-KV"),
	"insurance.kv_pkv_basis":          said(i18n.Text{i18n.RU: "PKV (Basisabsicherung)", i18n.EN: "PKV (basic cover)"}),
	"insurance.pv_ppv":                term("Private Pflege-Pflicht"),
	"insurance.kv_gkv_voluntary":      said(i18n.Text{i18n.RU: "GKV добровольно, сам", i18n.EN: "GKV voluntary, self-paid"}),
	"insurance.gkv_statutory":         said(i18n.Text{i18n.RU: "GKV через зарплату", i18n.EN: "GKV via payroll"}),
	"insurance.kapital_lv_alt":        said(i18n.Text{i18n.RU: "Kapital-LV до 2005", i18n.EN: "Kapital-LV before 2005"}),
	"insurance.rente_alt_kapitalwahl": said(i18n.Text{i18n.RU: "Rentenvers. до 2005 с Kapitalwahl", i18n.EN: "Pension policy before 2005 with Kapitalwahl"}),
	"insurance.rente_alt":             said(i18n.Text{i18n.RU: "Rentenvers. до 2005 без Kapitalwahl", i18n.EN: "Pension policy before 2005 without Kapitalwahl"}),
	"insurance.kapital_lv_neu":        said(i18n.Text{i18n.RU: "Kapital-LV с 2005", i18n.EN: "Kapital-LV from 2005"}),
	"insurance.ruerup":                term("Rürup (Basisrente)"),
	"insurance.riester":               term("Riester"),
	"insurance.bav":                   said(i18n.Text{i18n.RU: "bAV (Entgeltumwandlung)", i18n.EN: "bAV (salary conversion)"}),
	"insurance.hausrat":               term("Hausrat"),
	"insurance.wohngebaeude":          term("Wohngebäude"),
	"insurance.reise":                 said(i18n.Text{i18n.RU: "Reiserücktritt", i18n.EN: "Travel cancellation"}),
	"insurance.geraete":               said(i18n.Text{i18n.RU: "Geräteversicherung", i18n.EN: "Device insurance"}),
	"insurance.unknown":               said(i18n.Text{i18n.RU: "неизвестно", i18n.EN: "unknown"}),

	// Deadline kinds.
	"deadline.filing":           said(i18n.Text{i18n.RU: "Подача без консультанта", i18n.EN: "Filing without an advisor"}),
	"deadline.advisor":          said(i18n.Text{i18n.RU: "Подача с консультантом", i18n.EN: "Filing with an advisor"}),
	"deadline.voluntary":        said(i18n.Text{i18n.RU: "Antragsveranlagung до", i18n.EN: "Antragsveranlagung until"}),
	"deadline.verlustbesch":     term("Verlustbescheinigung"),
	"deadline.lst_ermaessigung": term("Antrag auf Lohnsteuer-Ermäßigung (§39a EStG)"),
	"deadline.vz_q1":            term("Vorauszahlung 1. Quartal"),
	"deadline.vz_q2":            term("Vorauszahlung 2. Quartal"),
	"deadline.vz_q3":            term("Vorauszahlung 3. Quartal"),
	"deadline.vz_q4":            term("Vorauszahlung 4. Quartal"),
	"deadline.basisrente":       said(i18n.Text{i18n.RU: "Взнос Basisrente до", i18n.EN: "Basisrente payment by"}),

	// Summary lines (Variant.Lines).
	"line.zve":              term("zu versteuerndes Einkommen"),
	"line.est":              term("Einkommensteuer"),
	"line.credit_35a":       term("§35a EStG"),
	"line.soli":             term("Solidaritätszuschlag"),
	"line.kist":             term("Kirchensteuer"),
	"line.capital_tax":      term("Abgeltungsteuer"),
	"line.capital_withheld": term("Kapitalertragsteuer (einbehalten)"),

	// Sections of the tax pages.
	"section.expenses.purchases":   said(i18n.Text{i18n.RU: "Покупки", i18n.EN: "Purchases"}),
	"section.expenses.workroom":    said(i18n.Text{i18n.RU: "Кабинет", i18n.EN: "Home office"}),
	"section.expenses.trips":       said(i18n.Text{i18n.RU: "Поездки", i18n.EN: "Trips"}),
	"section.expenses.insurances":  said(i18n.Text{i18n.RU: "Страховки", i18n.EN: "Insurances"}),
	"section.expenses.medical":     said(i18n.Text{i18n.RU: "Медицина", i18n.EN: "Medical"}),
	"section.expenses.unterhalt":   term("Unterhalt"),
	"section.expenses.nebenkosten": term("Nebenkosten"),
	"section.declaration.items":    said(i18n.Text{i18n.RU: "Позиции", i18n.EN: "Items"}),
	"section.declaration.sheet":    said(i18n.Text{i18n.RU: "Лист", i18n.EN: "Sheet"}),
	"section.declaration.checks":   said(i18n.Text{i18n.RU: "Проверки", i18n.EN: "Checks"}),
	"section.year.params":          said(i18n.Text{i18n.RU: "Параметры", i18n.EN: "Parameters"}),
	"section.year.bescheid":        term("Bescheid"),
	"section.year.simulator":       said(i18n.Text{i18n.RU: "Симулятор", i18n.EN: "Simulator"}),
	// Parameters (ListTaxParams): their names in the law, German in every locale.
	"param.grundfreibetrag":             term("Grundfreibetrag"),
	"param.soli_freigrenze":             term("Soli-Freigrenze (Einzel)"),
	"param.arbeitnehmer_pauschbetrag":   term("Arbeitnehmer-Pauschbetrag"),
	"param.entfernung_km_1_20":          term("Entfernungspauschale km 1–20"),
	"param.entfernung_km_21":            term("Entfernungspauschale ab km 21"),
	"param.entfernung_cap":              term("Entfernungspauschale: Höchstbetrag ohne eigenen Pkw"),
	"param.homeoffice_per_day":          term("Homeoffice-Pauschale je Tag"),
	"param.homeoffice_max_days":         term("Homeoffice max. Tage"),
	"param.arbeitsmittel_sofort":        term("GWG-Grenze Arbeitsmittel (netto)"),
	"param.sparer_pauschbetrag":         term("Sparer-Pauschbetrag"),
	"param.sonderausgaben_pauschbetrag": term("Sonderausgaben-Pauschbetrag"),
	"param.altersvorsorge_cap":          term("Höchstbetrag Altersvorsorge"),
	"param.sonstige_vorsorge_cap":       term("Höchstbetrag sonstige Vorsorge"),
	"param.sonstige_vorsorge_cap_self":  term("Höchstbetrag sonstige Vorsorge (KV allein bezahlt)"),
	"param.spenden_nachweis_grenze":     term("Spenden: vereinfachter Nachweis bis"),
	"param.bav_tax_free":                term("bAV steuerfrei (§3 Nr. 63)"),
	"param.rate_35a":                    term("§35a Steuerermäßigung"),
	"param.cap_35a_haushaltsnah":        term("§35a Höchstbetrag Dienstleistungen"),
	"param.cap_35a_handwerker":          term("§35a Höchstbetrag Handwerker"),
	"param.cap_35a_minijob":             term("§35a Höchstbetrag Minijob"),
	"param.abgeltung_rate":              term("Abgeltungsteuersatz"),
	"param.kontofuehrung_pauschale":     term("Kontoführungspauschale"),
	"param.verpflegung_8h":              term("Verpflegungsmehraufwand > 8 h / An- und Abreisetag"),
	"param.verpflegung_24h":             term("Verpflegungsmehraufwand 24 h"),
	"param.verpflegung_months":          term("Verpflegung: Dreimonatsfrist"),
	"param.pflege_pauschbetrag_pg2":     term("Pflege-Pauschbetrag Pflegegrad 2"),
	"param.pflege_pauschbetrag_pg3":     term("Pflege-Pauschbetrag Pflegegrad 3"),
	"param.pflege_pauschbetrag_pg4_5":   term("Pflege-Pauschbetrag Pflegegrad 4–5"),
	"param.unterhalt_hoechstbetrag":     term("Unterhalt §33a Höchstbetrag"),
	"param.zumutbar_band1_end":          term("Zumutbare Belastung: Stufe 1 bis"),
	"param.zumutbar_band2_end":          term("Zumutbare Belastung: Stufe 2 bis"),
	"param.zumutbar_grund_rate1":        term("Zumutbare Belastung Grundtarif Stufe 1"),
	"param.zumutbar_grund_rate2":        term("Zumutbare Belastung Grundtarif Stufe 2"),
	"param.zumutbar_grund_rate3":        term("Zumutbare Belastung Grundtarif Stufe 3"),
	"param.zumutbar_split_rate1":        term("Zumutbare Belastung Splitting Stufe 1"),
	"param.zumutbar_split_rate2":        term("Zumutbare Belastung Splitting Stufe 2"),
	"param.zumutbar_split_rate3":        term("Zumutbare Belastung Splitting Stufe 3"),
	"param.kv_bonus_free":               term("Krankenkassen-Bonus ohne Beitragserstattung"),
	"param.telecom_flat_share":          term("Telefon/Internet: pauschaler beruflicher Anteil"),
	"param.telecom_monthly_cap":         term("Telefon/Internet: Höchstbetrag je Monat"),
	"param.tax_advice_simplify_limit":   term("Steuerberatungskosten: Vereinfachungsgrenze"),
	"param.tax_advice_mixed_share":      term("Steuerberatungskosten: Werbungskosten-Anteil (gemischt)"),
	"param.unterhalt_anrechnungsfrei":   term("Unterhalt §33a: anrechnungsfreie eigene Einkünfte"),
	"param.unterhalt_kostenpauschale":   term("Unterhalt §33a: Kostenpauschale"),
	"param.unterhalt_vermoegensgrenze":  term("Unterhalt §33a: Vermögensgrenze"),
	"param.unterhalt_opfer_max":         term("Unterhalt §33a: Opfergrenze höchstens"),
}

// deTexts is the German system's text catalogue (taxsys.TextCatalogue) over catalogueTexts.
type deTexts struct{}

// Keys lists every label key, sorted.
func (deTexts) Keys() []string { return slices.Sorted(maps.Keys(catalogueTexts)) }

// Label is key's label in loc. A term's language is German, unless loc is; a text in a locale it
// has no entry for falls back along loc's chain (ADR 0009 §1), and its language is the one it
// fell back to (German asks for en: "Not deductible" is English).
func (deTexts) Label(key string, loc i18n.Locale) (label, lang string, ok bool) {
	localized()
	l, ok := catalogueTexts[key]
	if !ok {
		return "", "", false
	}
	if l.isTerm() {
		if loc.Language() != i18n.DE {
			lang = string(i18n.DE)
		}
		return l.term, lang, true
	}
	for _, c := range i18n.Chain(loc) {
		if l.text.Has(c) {
			if c.Language() != loc.Language() {
				lang = string(c)
			}
			return l.text[c], lang, true
		}
	}
	return "", "", true
}
