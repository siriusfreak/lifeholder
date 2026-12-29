package tax

// Parameters added by the workdays track (roadmap wave 1-D: T06, T10, T16 and the §33a
// Höchstbetrag), kept apart from params.go so the two can change independently. Same rules as
// params.go: versioned Go data per year, each value with its source and a verified flag.

// ExtraParams are the year's values for Werbungskosten flat amounts, travel meals, the care
// allowance and the maintenance cap.
type ExtraParams struct {
	Year int
	// Kontofuehrung is the Kontoführungspauschale the Finanzverwaltung accepts as Werbungskosten
	// without proof (administrative practice, not a statute).
	Kontofuehrung Param
	// VerpflegungPartial is per day of a business trip of more than 8 hours away, and per day of
	// arrival and departure of a trip with an overnight stay (§9 Abs. 4a Satz 3 Nr. 3 EStG).
	VerpflegungPartial Param
	// VerpflegungFull is per full day of 24 hours away (§9 Abs. 4a Satz 3 Nr. 1 EStG).
	VerpflegungFull Param
	// VerpflegungMonths: the meal allowances apply for the first three months at the same place.
	VerpflegungMonths Param
	// Pflege-Pauschbetrag for care at home without pay (§33b Abs. 6 EStG), by care grade.
	PflegePG2   Param
	PflegePG3   Param
	PflegePG4_5 Param
	// UnterhaltHoechstbetrag is the §33a Abs. 1 cap per supported person: the Grundfreibetrag of
	// the year (before the Ländergruppe reduction for persons abroad).
	UnterhaltHoechstbetrag Param
}

var (
	srcKontofuehrung = Source{"Kontoführungspauschale 16 € (Verwaltungspraxis, OFD-Verfügungen; ohne Nachweis)", "https://www.steuertipps.de/steuererklaerung-finanzamt/themen/kontofuehrungsgebuehren-absetzen", false}
	srcEStG9Abs4a    = Source{"§9 Abs. 4a EStG (Verpflegungsmehraufwendungen)", "https://www.gesetze-im-internet.de/estg/__9.html", true}
	srcEStG33b6      = Source{"§33b Abs. 6 EStG (Pflege-Pauschbetrag)", "https://www.gesetze-im-internet.de/estg/__33b.html", true}
	srcEStG33a       = Source{"§33a Abs. 1 EStG (Höchstbetrag = Grundfreibetrag §32a Abs. 1 Nr. 1)", "https://www.gesetze-im-internet.de/estg/__33a.html", true}
)

var extraParamsByYear = map[int]ExtraParams{
	2025: {
		Year:                   2025,
		Kontofuehrung:          eur("16", srcKontofuehrung),
		VerpflegungPartial:     Param{dec("14"), "EUR/day", srcEStG9Abs4a},
		VerpflegungFull:        Param{dec("28"), "EUR/day", srcEStG9Abs4a},
		VerpflegungMonths:      Param{dec("3"), "months", srcEStG9Abs4a},
		PflegePG2:              eur("600", srcEStG33b6),
		PflegePG3:              eur("1100", srcEStG33b6),
		PflegePG4_5:            eur("1800", srcEStG33b6),
		UnterhaltHoechstbetrag: eur("12096", srcEStG33a),
	},
	2026: {
		Year:                   2026,
		Kontofuehrung:          eur("16", srcKontofuehrung),
		VerpflegungPartial:     Param{dec("14"), "EUR/day", srcEStG9Abs4a},
		VerpflegungFull:        Param{dec("28"), "EUR/day", srcEStG9Abs4a},
		VerpflegungMonths:      Param{dec("3"), "months", srcEStG9Abs4a},
		PflegePG2:              eur("600", srcEStG33b6),
		PflegePG3:              eur("1100", srcEStG33b6),
		PflegePG4_5:            eur("1800", srcEStG33b6),
		UnterhaltHoechstbetrag: eur("12348", srcEStG33a),
	},
}

// ExtraParamsFor returns the extra parameters of year.
func ExtraParamsFor(year int) (ExtraParams, bool) {
	p, ok := extraParamsByYear[year]
	return p, ok
}

// List returns the extra parameters in display order (keys continue Params.List).
func (p ExtraParams) List() []NamedParam {
	return []NamedParam{
		{"kontofuehrung_pauschale", p.Kontofuehrung},
		{"verpflegung_8h", p.VerpflegungPartial},
		{"verpflegung_24h", p.VerpflegungFull},
		{"verpflegung_months", p.VerpflegungMonths},
		{"pflege_pauschbetrag_pg2", p.PflegePG2},
		{"pflege_pauschbetrag_pg3", p.PflegePG3},
		{"pflege_pauschbetrag_pg4_5", p.PflegePG4_5},
		{"unterhalt_hoechstbetrag", p.UnterhaltHoechstbetrag},
	}
}
