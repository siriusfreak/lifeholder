package health

import (
	"fmt"

	"github.com/shopspring/decimal"

	socialinsurance "github.com/siriusfreak/lifeholder/packs/de/data/social_insurance"
)

// YearParams are the statutory figures of one year the Zusatzbeitrag watch needs.
type YearParams struct {
	Year int
	// AverageZusatz is the durchschnittlicher Zusatzbeitragssatz the BMG announces (§242a SGB V), in %.
	AverageZusatz decimal.Decimal
	// KVBBGMonth is the monthly Beitragsbemessungsgrenze of the GKV.
	KVBBGMonth decimal.Decimal
	// RVBBGMonth is the monthly Beitragsbemessungsgrenze of the pension insurance: Entgeltumwandlung
	// is free of social insurance up to 4 % of it.
	RVBBGMonth decimal.Decimal
	// Source names where the figures come from.
	Source string
}

// generalRate is the allgemeiner Beitragssatz of the GKV (§241 SGB V), in %; employer and employee pay
// half each, and each half the Zusatzbeitrag.
var generalRate = decimal.RequireFromString("14.6")

// yearParams is the per-year parameter table. Add a row when the Sozialversicherungs-
// Rechengrößenverordnung is out; the average Zusatzbeitrag of each row comes from the German pack's
// social insurance catalogue (packs/de/data/social_insurance, ADR 0007 §3: add the year's average
// there when the BMG announces it, Bundesanzeiger, usually early November). A row's year must be in
// the catalogue.
var yearParams = withAverageZusatz([]YearParams{
	{Year: 2024, KVBBGMonth: d("5175.00"), RVBBGMonth: d("7550.00"),
		Source: "BAnz AT 02.11.2023; SV-RechGrV 2024"},
	{Year: 2025, KVBBGMonth: d("5512.50"), RVBBGMonth: d("8050.00"),
		Source: "BAnz AT 07.11.2024; SV-RechGrV 2025"},
	{Year: 2026, KVBBGMonth: d("5812.50"), RVBBGMonth: d("8450.00"),
		Source: "BAnz AT 10.11.2025; SV-RechGrV 2026"},
	// 2027: BMG press release of 30.10.2026 (average unchanged at 2.9 %); the Beitragsbemessungsgrenzen
	// follow the SV-RechGrV 2027 the cabinet adopted (Bundesrat consent pending in November 2026).
	{Year: 2027, KVBBGMonth: d("6375.00"), RVBBGMonth: d("8850.00"),
		Source: "BMG 30.10.2026; SV-RechGrV 2027 (Kabinett)"},
})

// withAverageZusatz fills each row's AverageZusatz (in %) from the catalogue (a fraction there).
func withAverageZusatz(rows []YearParams) []YearParams {
	for i := range rows {
		z, exact := socialinsurance.ZusatzAverage(rows[i].Year)
		if !exact {
			panic(fmt.Sprintf("health: the social insurance catalogue has no average Zusatzbeitrag for %d", rows[i].Year))
		}
		rows[i].AverageZusatz = z.Value.Mul(hundred).Round(2)
	}
	return rows
}

func d(s string) decimal.Decimal { return decimal.RequireFromString(s) }

// paramsFor returns the year's figures; a year past the table takes the latest row (Known false), a
// year before it the earliest.
func paramsFor(year int) (p YearParams, known bool) {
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
