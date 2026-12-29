package tax

import (
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// Parameters of the trips track (roadmap T10/G13, T08, T09; ARCHITECTURE.md §9.38), kept apart
// from params.go like params_extra.go. The domestic meal allowances (14 € / 28 €) and the
// three-month limit are ExtraParams (params_extra.go); this file adds what the trips register needs
// on top. Every value carries its source and a verified flag; verified = checked against the
// primary source while building the feature (2026-11-21).

// TripParams are the year's values for business trips, applications and moves.
type TripParams struct {
	Year int
	// KmCar is the Kilometersatz for trips with the own car: the highest Wegstreckenentschädigung
	// of the BRKG (§9 Abs. 1 Satz 3 Nr. 4a Satz 2 EStG, §5 Abs. 2 BRKG: 30 Cent je km).
	KmCar Param
	// MealCutBreakfast / MealCutMain are the Kürzung of the meal allowance per meal the employer
	// provides, as a share of the 24-hour rate of the place (§9 Abs. 4a Satz 8 EStG: 20 % / 40 %);
	// the same shares cut a hotel bill that states breakfast only in one price (Rz. 118 BMF
	// 25.11.2020).
	MealCutBreakfast Param
	MealCutMain      Param
	// Interruption restarts the three-month limit (§9 Abs. 4a Satz 7 EStG: at least four weeks).
	Interruption Param
	// LongTermDays: the limit only runs while the person works at the place on at least three days
	// a week (Rz. 55 BMF 25.11.2020).
	LongTermDays Param
	// ApplicationFlat is the amount per online application the Finanzämter commonly accept without
	// receipts (FG Köln 7 K 932/03; administrative practice, no statute: unverified).
	ApplicationFlat Param
}

var (
	srcEStG9Abs1Nr4a = Source{"§9 Abs. 1 Satz 3 Nr. 4a Satz 2 EStG; §5 Abs. 2 BRKG (0,30 € je km)", "https://www.gesetze-im-internet.de/brkg_2005/__5.html", true}
	srcEStG9Abs4aS8  = Source{"§9 Abs. 4a Satz 8 EStG (Kürzung 20 % / 40 %)", "https://www.gesetze-im-internet.de/estg/__9.html", true}
	srcEStG9Abs4aS7  = Source{"§9 Abs. 4a Satz 7 EStG (Unterbrechung von mindestens vier Wochen)", "https://www.gesetze-im-internet.de/estg/__9.html", true}
	srcBMFReise2020  = Source{"BMF 25.11.2020, BStBl I S. 1228 (Reisekosten), Rz. 52–59, 73–79, 117–118", "https://www.lff.bayern.de/media/oswjc240/bmf_25112020-2.pdf", true}
	srcBewerbung     = Source{"FG Köln 7.7.2004, 7 K 932/03 (2,50 € je Bewerbung ohne Mappe; Verwaltungspraxis, kein Anspruch)", "https://www.lohnsteuer-kompakt.de/de/fag/2025/230/wie_viel_kann_ich_als_bewerbungskosten_absetzen", false}
	srcAusland2025   = Source{"BMF 02.12.2024, BStBl I 2024 S. 1549 (Auslandsreisekosten ab 1.1.2025)", "https://www.lfst.bayern.de/fileadmin/RESSOURCEN/INFORMATIONEN/Steuerinfos/Weitere_Themen/Auslandssachverhalte/Auslandsreisekosten-2025.pdf", true}
	srcAusland2026   = Source{"BMF 05.12.2025, IV C 5 - S 2353/00094/007/012 (Auslandsreisekosten ab 1.1.2026)", "https://www.ihk-muenchen.de/ihk/documents/Recht-Steuern/Steuerrecht/Einkommensteuer/2025-12-05-steuerliche-behandlung-reisekosten-2026.pdf", true}
	srcAnlageN2025   = Source{"Anlage N 2025, Zeilen 61–77 (Kz 380, 410, 420, 470–474, 490)", "https://www.steuertipps.de/downloads/article/aav_11786726806/1/Anlage_N_2025.pdf", true}
	srcUmzugBMF2023  = Source{"BMF 28.12.2023, BStBl I 2024 S. 84: sonstige Umzugsauslagen ab 1.3.2024 (§10 BUKG)", "https://www.haufe.de/id/beitrag/umzugskosten-33-pauschalen-fuer-umzugskosten-ohne-nachweis-HI13879816@HI522347.html", true}
	srcBUKG10        = Source{"§10 BUKG (15 % / 10 % des Endgrundgehalts A 13)", "https://www.gesetze-im-internet.de/bukg_1990/__10.html", true}
	srcR99LStR       = Source{"R 9.9 LStR, H 9.9 LStH (beruflich veranlasster Umzug)", "https://www.finanzamt.nrw.de/steuerinfos/privatpersonen/arbeitnehmende/werbungskosten/umzugskosten", true}
)

var tripParamsByYear = map[int]TripParams{
	2025: tripParamsCommon(2025),
	2026: tripParamsCommon(2026),
}

// tripParamsCommon: none of these values changed between 2025 and 2026 (the Steueränderungsgesetz
// 2025 raised the Entfernungspauschale, not the Reisekosten Kilometersatz or the meal allowances).
func tripParamsCommon(year int) TripParams {
	return TripParams{
		Year:             year,
		KmCar:            Param{dec("0.30"), "EUR/km", srcEStG9Abs1Nr4a},
		MealCutBreakfast: Param{dec("0.20"), "rate", srcEStG9Abs4aS8},
		MealCutMain:      Param{dec("0.40"), "rate", srcEStG9Abs4aS8},
		Interruption:     Param{dec("28"), "days", srcEStG9Abs4aS7},
		LongTermDays:     Param{dec("3"), "days", srcBMFReise2020},
		ApplicationFlat:  eur("2.50", srcBewerbung),
	}
}

// TripParamsFor returns the trips parameters of year.
func TripParamsFor(year int) (TripParams, bool) {
	p, ok := tripParamsByYear[year]
	return p, ok
}

// List returns the parameters for the "year parameters" view.
func (p TripParams) List() []NamedParam {
	return []NamedParam{
		{"reise_km_pkw", p.KmCar},
		{"reise_kuerzung_fruehstueck", p.MealCutBreakfast},
		{"reise_kuerzung_mittag_abend", p.MealCutMain},
		{"reise_unterbrechung_tage", p.Interruption},
		{"bewerbung_pauschal", p.ApplicationFlat},
	}
}

// MovePauschale is the Pauschale for sonstige Umzugsauslagen (§10 BUKG; R 9.9 Abs. 2 LStR) for a
// moving day: the amount for the person moving and for every other person of the household who moves
// along (spouse, children). The BUKG ties it to the Endgrundgehalt A 13 (15 % / 10 %); the
// Finanzverwaltung announces the amounts by BMF letter, and the last one (28.12.2023) set 964 € and
// 643 € from 1.3.2024. No later letter was found for 2025 or 2026 (checked 2026-11-21); a federal
// pay rise raises the statutory amount, so moves after 31.12.2025 are marked "to verify".
type MovePauschale struct {
	From   time.Time
	Mover  Param
	Others Param
}

var movePauschalen = []MovePauschale{
	{From: time.Date(2024, time.March, 1, 0, 0, 0, 0, time.UTC), Mover: eur("964", srcUmzugBMF2023), Others: eur("643", srcUmzugBMF2023)},
}

// MovePauschaleFor returns the Pauschale for a move loaded on day (the day before loading counts;
// the caller passes the moving day). ok is false before the first known period.
func MovePauschaleFor(day time.Time) (MovePauschale, bool) {
	var out MovePauschale
	ok := false
	for _, m := range movePauschalen {
		if !day.Before(m.From) {
			out, ok = m, true
		}
	}
	if ok && day.Year() >= 2026 {
		out.Mover.Source.Verified, out.Others.Source.Verified = false, false
	}
	return out, ok
}

// MoveAmount is the Pauschale for persons moving (the mover plus persons-1 others).
func (m MovePauschale) MoveAmount(persons int) Param {
	if persons < 1 {
		persons = 1
	}
	v := m.Mover.Value.Add(m.Others.Value.Mul(decimal.NewFromInt(int64(persons - 1))))
	return Param{Value: v, Unit: "EUR", Source: m.Mover.Source}
}

// foreignRate is one row of the BMF table.
type foreignRate struct {
	Key     string
	Full    int64 // 24 hours
	Partial int64 // more than 8 hours, day of arrival / departure
	Lodging int64 // Übernachtungspauschale (employer reimbursement only)
}

// ForeignRate is the meal allowance of a place abroad in a year.
type ForeignRate struct {
	Key      string
	Full     Param
	Partial  Param
	Lodging  Param
	Fallback bool // the place is not in the table: the Luxembourg rate applies (BMF letter)
}

// fallbackKey is the country whose rates apply to places the BMF table does not list.
const fallbackKey = "Luxemburg"

// ForeignRateFor returns the rate of key (a BMF country or "country | city") in year. A country
// with cities and no city named gets "im Übrigen"; a key the year's table does not list falls back
// to Luxembourg (BMF letters: "Für die in der Bekanntmachung nicht erfassten Länder ist der für
// Luxemburg geltende Pauschbetrag maßgebend"). ok is false for an unknown year.
func ForeignRateFor(year int, key string) (ForeignRate, bool) {
	rows, ok := foreignRatesByYear[year]
	if !ok {
		return ForeignRate{}, false
	}
	src := srcAusland2026
	if year == 2025 {
		src = srcAusland2025
	}
	mk := func(r foreignRate, fb bool) ForeignRate {
		return ForeignRate{Key: r.Key, Fallback: fb,
			Full:    Param{decimal.NewFromInt(r.Full), "EUR/day", src},
			Partial: Param{decimal.NewFromInt(r.Partial), "EUR/day", src},
			Lodging: Param{decimal.NewFromInt(r.Lodging), "EUR/night", src}}
	}
	want := strings.TrimSpace(key)
	for _, r := range rows {
		if r.Key == want {
			return mk(r, false), true
		}
	}
	// A city the year does not list: the rest of its country, or the country as a whole (Rumänien
	// had Bukarest in 2025 and one rate in 2026).
	country, _, _ := strings.Cut(want, " | ")
	for _, r := range rows {
		if r.Key == country+" | im Übrigen" || r.Key == country {
			return mk(r, false), true
		}
	}
	for _, r := range rows {
		if r.Key == fallbackKey {
			return mk(r, true), true
		}
	}
	return ForeignRate{}, false
}

// ForeignRateKeys lists the table's keys of year in table order.
func ForeignRateKeys(year int) []ForeignRate {
	rows := foreignRatesByYear[year]
	out := make([]ForeignRate, 0, len(rows))
	for _, r := range rows {
		fr, _ := ForeignRateFor(year, r.Key)
		out = append(out, fr)
	}
	return out
}
