package tax

import "github.com/shopspring/decimal"

// Per-year parameters of the häusliches Arbeitszimmer (ARCHITECTURE.md §9.74), kept apart from
// params.go like params_unterhalt.go: versioned Go data per year, each value with its source and a
// verified flag. Checked on 2026-11-22 against:
//
//   - §4 Abs. 5 Satz 1 Nr. 6b EStG as amended by the JStG 2022 (gesetze-im-internet.de): S. 1 no
//     deduction for the room and its Ausstattung, S. 2 unless it is the Mittelpunkt der gesamten
//     betrieblichen und beruflichen Betätigung, S. 3 instead of the costs a Jahrespauschale of
//     1,260 €, S. 4 one twelfth less for every full month without the requirements. §9 Abs. 5
//     Satz 1 EStG applies it to Werbungskosten. From VZ 2023 (§52 Abs. 6 S. 12 EStG).
//   - §4 Abs. 5 Satz 1 Nr. 6c EStG: 6 € per day worked mainly at home without visiting the first
//     workplace, at most 1,260 € a year (= 210 days); S. 3 not «soweit ein Abzug nach Nummer 6b
//     vorgenommen wird».
//   - BMF-Schreiben 15.08.2023 IV C 6 - S 2145/19/10006 :027 (DOK 2023/0007603): Rn. 1 Wahlrecht
//     actual costs or Jahrespauschale only uniformly for the whole year, the Pauschale is per
//     person, no Tagespauschale for the same period; Rn. 3 separate room, (almost) exclusively for
//     work, private use < 10 %; Rn. 4 no «Arbeitsecke»; Rn. 7 Ausstattung (Tapeten, Teppiche,
//     Vorhänge, Lampen) and the area share of rent, water and energy, cleaning, building
//     insurance; Rn. 8 renovation of the room in full, of the whole building pro rata, never of
//     private rooms (kitchen, bath, hall); Rn. 9 share = room m² / living area including the room;
//     Rn. 11 Arbeitsmittel, phone and internet are not Arbeitszimmer costs; Rn. 12–16 Mittelpunkt
//     by the qualitative Schwerpunkt, Rn. 14 the same work at home and outside: Mittelpunkt when
//     more than half of the working time is at home; Rn. 19 several users: each person's own
//     conditions and the costs they bore (rent of a jointly rented flat from a joint account by the
//     person who owes it); Rn. 20 the Pauschale per person; Rn. 21 a change within the year: costs
//     and the Pauschale only for the Mittelpunkt months, the Tagespauschale for the others;
//     Rn. 27–28 Tagespauschale; Rn. 39 no Tagespauschale for months with Arbeitszimmer costs.
//   - Anlage N 2025 (Vordruck 2025AnlN033NET): Zeile 57 Kz 325 «Häusliches Arbeitszimmer, das den
//     Mittelpunkt … bildet – tatsächliche Aufwendungen oder Jahrespauschale» (only when no
//     Tagespauschale is entered for the same period), Zeilen 58/59 Kz 335/336 Tagespauschale days.
//     The 2026 form is not published yet; its Kennzahl is assumed unchanged and unverified.
//
// The employer's workplace being available no longer matters for the Arbeitszimmer from 2023
// (the old «kein anderer Arbeitsplatz» case with its 1,250 € cap is gone); only the Mittelpunkt does.

// AZParams are the year's Arbeitszimmer values.
type AZParams struct {
	Year int
	// Jahrespauschale replaces the actual costs (§4 Abs. 5 S. 1 Nr. 6b S. 3), minus a twelfth per month.
	Jahrespauschale Param
	// TagesPerDay, TagesMaxDays and TagesMax are the Tagespauschale (Nr. 6c S. 1).
	TagesPerDay  Param
	TagesMaxDays Param
	TagesMax     Param
	// PrivateUseMax is the private use that is still harmless (BMF Rn. 3: < 10 %).
	PrivateUseMax Param
	// Kz is the Anlage N Kennzahl of the deduction (Zeile 57 in 2025), KzVerified whether checked.
	Kz         string
	KzVerified bool
	Form       Source
	BMF        Source
}

var (
	srcEStG4Nr6b  = Source{"§4 Abs. 5 Satz 1 Nr. 6b EStG (JStG 2022), §9 Abs. 5 Satz 1 EStG", "https://www.gesetze-im-internet.de/estg/__4.html", true}
	srcEStG4Nr6c  = Source{"§4 Abs. 5 Satz 1 Nr. 6c EStG (Tagespauschale, JStG 2022)", "https://www.gesetze-im-internet.de/estg/__4.html", true}
	srcBMFAZ2023  = Source{"BMF 15.08.2023 IV C 6 - S 2145/19/10006 :027 (häusliches Arbeitszimmer und Tagespauschale)", "https://www.deubner-steuern.de/fileadmin/media/Steuern/downloads/files/arbeitszimmer_bmf_2023.pdf", true}
	srcAnlageN25Z = Source{"Anlage N 2025, Zeile 57 (Kz 325) und Zeilen 58–59 (Kz 335, 336)", "https://www.buhl.de/steuer/wp-content/uploads/sites/31/2026/02/Anlage_N_2025.pdf", true}
	srcAnlageN26Z = Source{"Anlage N 2026: Kennzahl 325 wie 2025 angenommen (Vordruck noch nicht geprüft)", "https://www.buhl.de/steuer/wp-content/uploads/sites/31/2026/02/Anlage_N_2025.pdf", false}
)

func azParams(year int, form Source, kzVerified bool) AZParams {
	return AZParams{Year: year,
		Jahrespauschale: eur("1260", srcEStG4Nr6b),
		TagesPerDay:     Param{dec("6"), "EUR/day", srcEStG4Nr6c},
		TagesMaxDays:    Param{dec("210"), "days", srcEStG4Nr6c},
		TagesMax:        eur("1260", srcEStG4Nr6c),
		PrivateUseMax:   Param{dec("0.10"), "rate", srcBMFAZ2023},
		Kz:              "325", KzVerified: kzVerified, Form: form, BMF: srcBMFAZ2023}
}

// The 2023–2026 values are the same (JStG 2022, unchanged since); a new year is a new entry.
var azParamsByYear = map[int]AZParams{
	2023: azParams(2023, Source{"Anlage N 2023 (Kennzahl nicht geprüft)", srcAnlageN25Z.URL, false}, false),
	2024: azParams(2024, Source{"Anlage N 2024 (Kennzahl nicht geprüft)", srcAnlageN25Z.URL, false}, false),
	2025: azParams(2025, srcAnlageN25Z, true),
	2026: azParams(2026, srcAnlageN26Z, false),
}

// AZParamsFor returns the Arbeitszimmer parameters of year.
func AZParamsFor(year int) (AZParams, bool) {
	p, ok := azParamsByYear[year]
	return p, ok
}

// MonthlyPauschale is one twelfth of the Jahrespauschale.
func (p AZParams) MonthlyPauschale() decimal.Decimal {
	return p.Jahrespauschale.Value.Div(decimal.NewFromInt(12)).Round(2)
}

// List returns the parameters for the year parameters view.
func (p AZParams) List() []NamedParam {
	return []NamedParam{
		{"arbeitszimmer_jahrespauschale", p.Jahrespauschale},
		{"tagespauschale_per_day", p.TagesPerDay},
		{"tagespauschale_max_days", p.TagesMaxDays},
		{"tagespauschale_max", p.TagesMax},
		{"arbeitszimmer_private_use_max", p.PrivateUseMax},
	}
}
