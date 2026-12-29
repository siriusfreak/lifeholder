package invest

import (
	"time"

	"github.com/shopspring/decimal"

	fxport "github.com/siriusfreak/lifeholder/sdk/ports/fx"
)

// PayslipVest is a payslip's equity vest as a share plan's vest matcher sees it: the days its vest
// may lie on (around the payslip month), the value taxed as wage in EUR and the payslip's
// sell-to-cover credit (nil: none); Purchase marks an ESPP purchase, which no RSU vest is.
type PayslipVest struct {
	From, To    time.Time
	Value       decimal.Decimal
	SoldToCover *decimal.Decimal
	Purchase    bool
}

// VestFit is how well an allocations vest fits the payslip vest at Index: the relative deviations
// of its value and (with a sell-to-cover on the payslip and a tax in the file) of its tax, and
// the score that ranks the candidates.
type VestFit struct {
	Index           int
	ValueOff, Score decimal.Decimal
	TaxOff          *decimal.Decimal
}

// VestMatcher is a share plan's matching of an allocations vest with the owner's payslip vests
// (the equateplus plugin's): the candidates best first, the index of the one it settles on (-1:
// none fits, or ambiguous when two fit about equally well). day (optional) is the vest's day when
// known; rates are the ECB rates of the plan's currency around the payslip months.
type VestMatcher func(a EquatePlusAllocations, vests []PayslipVest, rates fxport.Table, day *time.Time) (ranked []VestFit, best int, ambiguous bool)
