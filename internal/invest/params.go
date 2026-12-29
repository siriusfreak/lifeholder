package invest

import (
	"github.com/shopspring/decimal"
)

// YearParams are the per-year figures the investment maths needs. Tax maths is table-driven
// (ARCHITECTURE.md §1); each value carries its source and whether it was checked against it.
type YearParams struct {
	Year int
	// Basiszins for the Vorabpauschale of this calendar year (§18 (4) InvStG, BMF letter each
	// January). The Vorabpauschale for year Y uses Y's Basiszins and accrues on 2 January of Y+1.
	Basiszins         decimal.Decimal
	BasiszinsSource   string
	BasiszinsVerified bool
	// SparerPauschbetrag per person (§20 (9) EStG); doubled for jointly assessed spouses.
	SparerPauschbetrag decimal.Decimal
}

// ForeignTaxCreditCap is the creditable share of a gross foreign dividend when the double tax
// treaty limits source tax to 15 % (the common case: US, CH after refund, NL, FR, ...). Withholding
// above it is refundable from the source country, not creditable in Germany (§32d (5) EStG).
var ForeignTaxCreditCap = decimal.RequireFromString("0.15")

// vpFactor is the 70 % of the Basiszins in the Basisertrag (§18 (1) InvStG).
var vpFactor = decimal.RequireFromString("0.7")

var yearParams = map[int]YearParams{
	2023: {Year: 2023, Basiszins: decimal.RequireFromString("0.0255"), BasiszinsVerified: true,
		BasiszinsSource: "BMF-Schreiben vom 4.1.2023", SparerPauschbetrag: decimal.NewFromInt(1000)},
	2024: {Year: 2024, Basiszins: decimal.RequireFromString("0.0229"), BasiszinsVerified: true,
		BasiszinsSource: "BMF-Schreiben vom 5.1.2024", SparerPauschbetrag: decimal.NewFromInt(1000)},
	2025: {Year: 2025, Basiszins: decimal.RequireFromString("0.0253"), BasiszinsVerified: true,
		BasiszinsSource: "BMF-Schreiben vom 10.1.2025", SparerPauschbetrag: decimal.NewFromInt(1000)},
	// 3.20 %, checked in the roadmap review (Haufe, §18 (4) InvStG Basiszins): the Vorabpauschale
	// for 2026 accrues on 4 January 2027 (the first working day).
	2026: {Year: 2026, Basiszins: decimal.RequireFromString("0.0320"), BasiszinsVerified: true,
		BasiszinsSource: "BMF-Schreiben Januar 2026", SparerPauschbetrag: decimal.NewFromInt(1000)},
}

// ParamsFor returns the parameters of year; ok is false for a year without them (the
// Vorabpauschale is then not computed and reported as missing).
func ParamsFor(year int) (YearParams, bool) {
	p, ok := yearParams[year]
	return p, ok
}
