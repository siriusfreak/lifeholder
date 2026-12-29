package tax

import (
	"time"

	"github.com/shopspring/decimal"
)

// Amount, GWG and AfA of an accepted Arbeitsmittel line (spec §3.3), pure.
//
// Running costs (courses, books bought as a service, SaaS) count in the year paid (§11 Abs. 2).
// Depreciable work equipment counts from the year of acquisition (delivery): GWG in full, computer
// hardware and software in full under the 1-year rule (BMF 22.02.2022), everything else linearly
// over its useful life from the month of acquisition (§7 Abs. 1 S. 4).

// Default useful lives in months (AfA-Tabelle AV), by subcategory.
var usefulLifeMonths = map[string]int{
	"furniture": 156,
	"phone":     60,
	"tools":     96,
	"other":     84,
}

const defaultUsefulLife = 84

// UsefulLife returns the default useful life of a subcategory in months.
func UsefulLife(sub string) int {
	if n, ok := usefulLifeMonths[sub]; ok {
		return n
	}
	return defaultUsefulLife
}

// defaultVAT is the VAT assumed when the document states none: books 7 %, else 19 %.
func defaultVAT(sub string) decimal.Decimal {
	if sub == "literature" {
		return decimal.RequireFromString("0.07")
	}
	return decimal.RequireFromString("0.19")
}

// DeprInput is one accepted line as the depreciation sees it.
type DeprInput struct {
	Category    LineCategory
	Subcategory string
	// AmountEUR is the line's gross EUR amount after refunds.
	AmountEUR decimal.Decimal
	Qty       *decimal.Decimal
	VATRate   *decimal.Decimal // nil: assume by subcategory
	// NoVAT: a foreign merchant without a VAT id (no German VAT in the price).
	NoVAT bool
	// Recurring: the merchant charges regularly (a SaaS plan, a cloud bill).
	Recurring bool
	// Override is the user's method ("" = derive); UsefulLife the user's life in months (nil = default).
	Override   string
	UsefulLife *int
	PaidOn     time.Time
	AcquiredOn time.Time
	WorkShare  decimal.Decimal
	DisposedOn *time.Time
}

// UnitNet is the net price of one unit: gross / max(qty, 1) / (1 + VAT).
func (in DeprInput) UnitNet() decimal.Decimal {
	qty := decimal.NewFromInt(1)
	if in.Qty != nil && in.Qty.GreaterThan(qty) {
		qty = *in.Qty
	}
	vat := defaultVAT(in.Subcategory)
	switch {
	case in.VATRate != nil:
		vat = *in.VATRate
	case in.NoVAT:
		vat = decimal.Zero
	}
	return in.AmountEUR.Div(qty).Div(decimal.NewFromInt(1).Add(vat)).Round(2)
}

// DepreciationMethod picks the method and the useful life in months (0 unless linear). gwgLimit
// is Params.ArbeitsmittelSofort (net).
func DepreciationMethod(in DeprInput, gwgLimit decimal.Decimal) (string, int) {
	life := UsefulLife(in.Subcategory)
	if in.UsefulLife != nil {
		life = *in.UsefulLife
	}
	switch in.Override {
	case DeprImmediate, DeprGWG, DeprOneYear:
		return in.Override, 0
	case DeprLinear:
		return DeprLinear, life
	}
	if in.Category != LineArbeitsmittel {
		return DeprImmediate, 0
	}
	switch in.Subcategory {
	case "software_cloud":
		if in.Recurring {
			return DeprImmediate, 0
		}
		return DeprOneYear, 0
	case "computer", "peripheral", "software_licence":
		return DeprOneYear, 0
	case "literature":
		// Specialist books are Arbeitsmittel like any other: GWG up to the limit.
	}
	if in.UnitNet().LessThanOrEqual(gwgLimit) {
		return DeprGWG, 0
	}
	return DeprLinear, life
}

// LineTaxYear is the tax year of a line: the payment year for running costs, the acquisition year
// for depreciable equipment (the first AfA year for linear).
func LineTaxYear(method string, paidOn, acquiredOn time.Time) int {
	if method == DeprImmediate || acquiredOn.IsZero() {
		return paidOn.Year()
	}
	return acquiredOn.Year()
}

// YearBoundary reports a line whose payment and acquisition fall in different years.
func YearBoundary(paidOn, acquiredOn time.Time) bool {
	return !acquiredOn.IsZero() && paidOn.Year() != acquiredOn.Year()
}

// DeductibleInYear is what the line deducts in year: the full amount × share in its tax year for
// immediate/GWG/1-year, the AfA instalment × share for linear.
func DeductibleInYear(in DeprInput, method string, life, year int) decimal.Decimal {
	if method == DeprLinear {
		return AfASchedule(in.AmountEUR, in.WorkShare, in.AcquiredOn, life, in.DisposedOn)[year]
	}
	if LineTaxYear(method, in.PaidOn, in.AcquiredOn) != year {
		return decimal.Zero
	}
	return in.AmountEUR.Mul(in.WorkShare).Round(2)
}

// AfASchedule spreads cost × share linearly over life months from the month of acquisition: the
// first year gets 13 − month(acquired) months, the last year the remainder, so the instalments sum
// to the base exactly. A disposal deducts the remaining book value in its year and ends the
// schedule.
func AfASchedule(cost, share decimal.Decimal, acquired time.Time, life int, disposed *time.Time) map[int]decimal.Decimal {
	out := map[int]decimal.Decimal{}
	if life <= 0 || cost.Sign() <= 0 || acquired.IsZero() {
		return out
	}
	base := cost.Mul(share).Round(2)
	monthly := base.Div(decimal.NewFromInt(int64(life)))
	remaining, booked := life, decimal.Zero
	for y, first := acquired.Year(), true; remaining > 0; y, first = y+1, false {
		if disposed != nil && disposed.Year() == y {
			out[y] = base.Sub(booked)
			return out
		}
		months := 12
		if first {
			months = 13 - int(acquired.Month())
		}
		if months >= remaining {
			out[y] = base.Sub(booked)
			return out
		}
		amt := monthly.Mul(decimal.NewFromInt(int64(months))).Round(2)
		out[y] = amt
		booked = booked.Add(amt)
		remaining -= months
	}
	return out
}

// DefaultWorkShare is the share pre-selected in the accept control and whether the user must
// confirm near-exclusive work use for it (spec §3.3): computer and phone 0.5 (BFH VI R 135/01, an
// estimate without records), literature and software 1, peripherals and furniture 1 only after
// confirming ≥ 90 % work use.
func DefaultWorkShare(sub string) (decimal.Decimal, bool) {
	switch sub {
	case "computer", "phone":
		return decimal.RequireFromString("0.5"), false
	case "peripheral", "furniture":
		return decimal.NewFromInt(1), true
	}
	return decimal.NewFromInt(1), false
}

// EffectiveWorkShare applies the 10 % rule: a private share of at most 10 % counts as full work use.
func EffectiveWorkShare(share decimal.Decimal) decimal.Decimal {
	if share.GreaterThanOrEqual(decimal.RequireFromString("0.9")) {
		return decimal.NewFromInt(1)
	}
	if share.IsNegative() {
		return decimal.Zero
	}
	return share
}
