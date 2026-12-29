// Package utilitylaw is the energy-supply regime of the utilities register (ADR 0004 §5,
// utilities.Law): the dated statutory periods of a supply (the final bill and its refund, the
// notice of a basic supply, the longest substitute supply, how early a price change must be
// notified, the reclaim period of a direct debit, the limitation of claims), the supply kinds the
// country's law knows besides a normal contract, and the validation of a meter-point id. The
// German law (EnWG, StromGVV/GasGVV, the 11-digit MaLo) is packs/de/regimes/utilities.
//
// Without a law the register still keeps meters, readings, contracts, prices, letters and
// switches, and plans a switch's steps; it sets no statutory deadline (no final-bill, refund,
// price-notice, basic- or substitute-supply or direct-debit step), accepts only normal contracts
// for new writes, and stores a meter-point id as given (letters and digits, at most 40).
package utilitylaw

import "time"

// Param is one dated parameter with its source.
type Param struct {
	Name     string
	Value    int
	Unit     string // day | week | month | year
	Citation string
	Since    time.Time
}

// The parameters a supply's steps read.
const (
	FinalBillWeeks           = "FinalBillWeeks"           // the final bill after the end of supply
	RefundDays               = "RefundDays"               // a refund from it
	BasicNoticeDays          = "BasicNoticeDays"          // the notice of the basic supply
	SubstituteMaxMonths      = "SubstituteMaxMonths"      // the longest substitute supply
	PriceNoticeSpecialMonths = "PriceNoticeSpecialMonths" // how early a special contract's price change is notified
	PriceNoticeBasicWeeks    = "PriceNoticeBasicWeeks"    // the same in the basic supply
	AfterMinTermNoticeMonths = "AfterMinTermNoticeMonths" // the notice once the minimum term has passed
	SepaRefundWeeks          = "SepaRefundWeeks"          // reclaiming a direct debit from the bank
	ComplaintAnswerWeeks     = "ComplaintAnswerWeeks"     // the supplier's answer to a complaint
	ClaimYears               = "ClaimYears"               // the limitation of claims, from the end of their year
)

// The supply kinds every country has; a law adds its own (SupplyTypes).
const SupplyNormal = "normal"

// Law is a country's energy-supply law.
type Law interface {
	// Params are the dated parameters, newest last per name.
	Params() []Param
	// SupplyTypes are the supply kinds besides SupplyNormal a contract may be written with (DE:
	// basic_supply, the Grundversorgung, and substitute_supply, the Ersatzversorgung).
	SupplyTypes() []string
	// MeterPointID normalises a meter-point id as people type it; false when it is not one.
	MeterPointID(raw string) (string, bool)
}

// ParamOn returns law's parameter name in force on day; false when there is none (or no law).
func ParamOn(law Law, name string, day time.Time) (Param, bool) {
	var out Param
	ok := false
	if law == nil {
		return out, false
	}
	for _, p := range law.Params() {
		if p.Name == name && !p.Since.After(day) {
			out, ok = p, true
		}
	}
	return out, ok
}
