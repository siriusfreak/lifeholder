package tax

// Parameters of the Nebenkosten track (roadmap #4, T12/T13; ARCHITECTURE.md §9.34), kept apart from
// params.go like params_extra.go. The §35a rate and caps themselves stay in params.go (Rate35a,
// Cap35a*: 20 %, 4 000 € / 1 200 € / 510 € for VZ 2025 and VZ 2026, checked against
// https://www.gesetze-im-internet.de/estg/__35a.html on 2026-11-21; a cut of the Handwerker bonus to
// 15 % / 900 € is only planned from VZ 2027, BR-Drs. 507/26, and not in force for 2025/2026).
//
// Checked sources (2026-11-21):
//   - §556 Abs. 3 BGB: «Die Abrechnung ist dem Mieter spätestens bis zum Ablauf des zwölften Monats
//     nach Ende des Abrechnungszeitraums mitzuteilen. Nach Ablauf dieser Frist ist die Geltendmachung
//     einer Nachforderung durch den Vermieter ausgeschlossen, es sei denn, der Vermieter hat die
//     verspätete Geltendmachung nicht zu vertreten. […] Einwendungen gegen die Abrechnung hat der
//     Mieter dem Vermieter spätestens bis zum Ablauf des zwölften Monats nach Zugang der Abrechnung
//     mitzuteilen.» Unchanged for 2025/2026.
//   - BMF 09.11.2016 (BStBl I S. 1213, IV C 8 - S 2296-b/07/10003 :008), EStH Anhang 17a:
//     Rn. 27 (tenants: their share of the landlord's non-cash payments, shown in the Jahresabrechnung
//     or a Bescheinigung, Anlage 2), Rn. 40 (labour share from the invoice / statement; «Eine
//     Schätzung des Anteils der Arbeitskosten durch den Steuerpflichtigen ist nicht zulässig»),
//     Rn. 47/48 (recurring services by the Vorauszahlungen in their year, one-off work in the year of
//     the Jahresabrechnung, or everything in the year of the Jahresabrechnung, one choice per
//     taxpayer and year), Rn. 50 (Barzahlungen are never accepted, BFH VI R 14/08), Anlage 1 (which
//     Betriebskosten are haushaltsnah, which Handwerker, which neither).
//   - BFH 20.04.2023, VI R 24/20: a tenant may claim §35a for services the landlord ordered; the
//     Wohnnebenkostenabrechnung (or a Bescheinigung after the BMF model) is sufficient proof.

// NebenkostenParams are the year's values of the Nebenkosten track.
type NebenkostenParams struct {
	Year int
	// AbrechnungsfristMonths: months after the end of the Abrechnungszeitraum within which the
	// statement must reach the tenant (§556 Abs. 3 Satz 2 BGB).
	AbrechnungsfristMonths Param
	// EinwendungsfristMonths: months after receipt within which the tenant must object (§556 Abs. 3
	// Satz 5 BGB).
	EinwendungsfristMonths Param
	// TaskLeadDays: how long before the objection deadline the to-do is due (a reminder, not law).
	TaskLeadDays Param
}

var (
	srcBGB556Abs3 = Source{"§556 Abs. 3 BGB (Abrechnungs- und Einwendungsfrist)", "https://www.gesetze-im-internet.de/bgb/__556.html", true}
	srcBMF35a2016 = Source{"BMF 09.11.2016, BStBl I S. 1213 (§35a; Rn. 27, 40, 47, 48, 50, Anlage 1 und 2)",
		"https://esth.bundesfinanzministerium.de/esth/2016/C-Anhaenge/Anhang-17a/anhang-17a.html", true}
	srcBFHVIR2420 = Source{"BFH 20.04.2023, VI R 24/20 (Mieter, Nebenkostenabrechnung als Nachweis)",
		"https://www.bundesfinanzhof.de/de/entscheidung/entscheidungen-online/detail/STRE202310138/", true}
	// BMF 01.09.2021 (IV C 8 - S 2296-b/21/10002 :001) amends Anlage 1 of the 2016 letter after BFH
	// 13.05.2020, VI R 4/18: Straßenreinigung and Winterdienst on the public Gehweg are favoured, on
	// the Fahrbahn not. The letter itself was not reachable on bundesfinanzministerium.de; checked via
	// iww (linked) and the PwC note on VI R 4/18 on 2026-11-21.
	srcBMF35a2021 = Source{"BMF 01.09.2021, IV C 8 - S 2296-b/21/10002 :001 (Anlage 1: Gehweg begünstigt, Fahrbahn nicht; BFH VI R 4/18)",
		"https://www.iww.de/ssp/alle-steuerzahler/haushaltsnahe-dienstleistungen-bmf-aendert-anwendungsschreiben-zu-35a-estg-f140232", true}
	srcNKReminder = Source{"lifeholder: Erinnerung vor Fristende (keine Rechtsnorm)", "", false}
)

var nebenkostenParamsByYear = map[int]NebenkostenParams{
	2025: {
		Year:                   2025,
		AbrechnungsfristMonths: Param{dec("12"), "months", srcBGB556Abs3},
		EinwendungsfristMonths: Param{dec("12"), "months", srcBGB556Abs3},
		TaskLeadDays:           Param{dec("30"), "days", srcNKReminder},
	},
	2026: {
		Year:                   2026,
		AbrechnungsfristMonths: Param{dec("12"), "months", srcBGB556Abs3},
		EinwendungsfristMonths: Param{dec("12"), "months", srcBGB556Abs3},
		TaskLeadDays:           Param{dec("30"), "days", srcNKReminder},
	},
}

// NebenkostenParamsFor returns the parameters of year; a year outside the table gets the nearest
// known year's values (the §556 periods have not changed since 2001), with ok false.
func NebenkostenParamsFor(year int) (NebenkostenParams, bool) {
	if p, ok := nebenkostenParamsByYear[year]; ok {
		return p, true
	}
	best := 0
	for y := range nebenkostenParamsByYear {
		if best == 0 || abs(y-year) < abs(best-year) {
			best = y
		}
	}
	p := nebenkostenParamsByYear[best]
	p.Year = year
	return p, false
}

// List returns the parameters in display order.
func (p NebenkostenParams) List() []NamedParam {
	return []NamedParam{
		{"nk_abrechnungsfrist_months", p.AbrechnungsfristMonths},
		{"nk_einwendungsfrist_months", p.EinwendungsfristMonths},
		{"nk_task_lead_days", p.TaskLeadDays},
	}
}
