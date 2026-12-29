package pension

import (
	"time"

	"github.com/shopspring/decimal"
)

// Statutory figures (checked 2026-11-21). Add a row every July (Rentenwert) and every autumn
// (Sozialversicherungs-Rechengrößenverordnung).

// rentenwertRow is the aktueller Rentenwert (§68 SGB VI) from a 1 July on: one Entgeltpunkt's monthly
// pension in EUR. Uniform since 1 July 2023 (Ost and West equal).
type rentenwertRow struct {
	From   time.Time
	Value  decimal.Decimal
	Source string
}

var rentenwerte = []rentenwertRow{
	{From: day(2022, 7, 1), Value: d("36.02"), Source: "RWBestV 2022 (West)"},
	{From: day(2023, 7, 1), Value: d("37.60"), Source: "RWBestV 2023"},
	{From: day(2024, 7, 1), Value: d("39.32"), Source: "RWBestV 2024"},
	{From: day(2025, 7, 1), Value: d("40.79"), Source: "RWBestV 2025"},
	// +4.24 % (Rentenwertbestimmungsverordnung 2026, BR-Drs. 243/26, Bundesrat 12.06.2026).
	{From: day(2026, 7, 1), Value: d("42.52"), Source: "RWBestV 2026 (BR-Drs. 243/26)"},
}

// rentenwertOn returns the Rentenwert valid on a day (before the table: its first row).
func rentenwertOn(t time.Time) rentenwertRow {
	out := rentenwerte[0]
	for _, r := range rentenwerte {
		if !t.Before(r.From) {
			out = r
		}
	}
	return out
}

// YearParams are a calendar year's figures for the Entgeltpunkte estimate.
type YearParams struct {
	Year int
	// Durchschnittsentgelt (Anlage 1 SGB VI; provisional for the current and next year, §69 Abs. 2).
	AverageWage decimal.Decimal
	Provisional bool
	// RVBBGYear is the yearly Beitragsbemessungsgrenze of the allgemeine Rentenversicherung.
	RVBBGYear decimal.Decimal
	Source    string
}

var yearParams = []YearParams{
	{Year: 2024, AverageWage: d("47085"), RVBBGYear: d("90600"), Source: "SVBezGrV 2026 §3 Abs. 1; SVBezGrV 2024 §4"},
	{Year: 2025, AverageWage: d("49147"), RVBBGYear: d("96600"), Source: "SVBezGrV 2027 §3 Abs. 1 (Entwurf); SVBezGrV 2025 §4"},
	{Year: 2026, AverageWage: d("51944"), Provisional: true, RVBBGYear: d("101400"), Source: "SVBezGrV 2026 §3 Abs. 2, §4 Abs. 1"},
	// Cabinet draft (BR-Drs. 576/26 of 07.10.2026), Bundesrat consent pending.
	{Year: 2027, AverageWage: d("53452"), Provisional: true, RVBBGYear: d("106200"), Source: "SVBezGrV 2027 (BR-Drs. 576/26)"},
}

// paramsFor returns the year's figures; outside the table the nearest row (known false).
func paramsFor(year int) (YearParams, bool) {
	for _, r := range yearParams {
		if r.Year == year {
			return r, true
		}
	}
	if year < yearParams[0].Year {
		return yearParams[0], false
	}
	return yearParams[len(yearParams)-1], false
}

// employeeRVRate is the employee half of the Beitragssatz 18.6 % (§158 SGB VI; unchanged 2018–2026).
var employeeRVRate = d("0.093")

// Assumptions of the projection (stated on the page).
var (
	// pensionerDeductions: KVdR 7.3 % + half the average Zusatzbeitrag 2.9 % (§§247, 249a SGB V)
	// plus the full Pflegeversicherung 3.6 % + 0.6 % childless surcharge (§55 SGB XI); no income tax.
	pensionerDeductions = d("0.1295")
	// productRealReturn is the yearly return after inflation assumed for a product's capital.
	productRealReturn = d("0.01")
	// productPayoutRate is the yearly share of the capital paid out as a pension (annuity factor).
	productPayoutRate = d("0.035")
)

// waitingMonths is the allgemeine Wartezeit (§50 Abs. 1 SGB VI): five years.
const waitingMonths = 60

// regularAge returns the Regelaltersgrenze for a birth date (§35 S. 2 SGB VI: 67; §235 Abs. 2
// SGB VI for those born before 1964) in years and months.
func regularAge(birth time.Time) (years, months int) {
	y := birth.Year()
	switch {
	case y < 1947:
		return 65, 0
	case y <= 1958:
		return 65 + (y-1946)/12, (y - 1946) % 12
	case y <= 1963:
		m := 12 + (y-1958)*2
		return 65 + m/12, m % 12
	}
	return 67, 0
}

// regularStart is the first day of the Regelaltersrente: the month after the month in which the age
// is reached (§99 Abs. 1 SGB VI); a Lebensjahr is completed the day before the birthday (§187 Abs. 2,
// §188 Abs. 2 BGB).
func regularStart(birth time.Time) time.Time {
	y, m := regularAge(birth)
	reached := time.Date(birth.Year()+y, birth.Month()+time.Month(m), birth.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -1)
	return time.Date(reached.Year(), reached.Month()+1, 1, 0, 0, 0, 0, time.UTC)
}

// ageOn is the completed years on a day.
func ageOn(birth, t time.Time) int {
	a := t.Year() - birth.Year()
	if t.Before(birth.AddDate(a, 0, -1)) {
		a--
	}
	return a
}

func d(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func day(y int, m time.Month, dd int) time.Time { return time.Date(y, m, dd, 0, 0, 0, 0, time.UTC) }
