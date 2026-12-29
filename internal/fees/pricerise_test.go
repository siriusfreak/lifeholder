package fees

import (
	"testing"

	subport "github.com/siriusfreak/lifeholder/internal/subscriptions/port"
)

// TestPriceRiseCost: a rise costs its step on every later charge; a price that wobbles around one
// level (a service billed in a foreign currency, audit 2026-11) costs nothing; a step back down
// counts against an earlier rise.
func TestPriceRiseCost(t *testing.T) {
	end := day("2026-11-20")
	cost, rise, _ := priceRiseCost("monthly", []subport.PriceChange{{On: day("2026-07-15"), Old: dec("13.99"), New: dec("17.99")}}, end)
	if !cost.Equal(dec("20")) || !rise.Equal(dec("4")) { // Jul–Nov: 5 charges × 4.00
		t.Errorf("single rise: cost %s rise %s", cost, rise)
	}
	wobble := []subport.PriceChange{
		{On: day("2026-03-05"), Old: dec("10.00"), New: dec("10.25")},
		{On: day("2026-06-05"), Old: dec("9.95"), New: dec("10.20")},
		{On: day("2026-09-05"), Old: dec("9.90"), New: dec("10.00")},
	}
	if cost, rise, _ := priceRiseCost("monthly", wobble, end); rise.Sign() > 0 && cost.GreaterThan(dec("3")) {
		t.Errorf("wobble: cost %s rise %s", cost, rise)
	}
	if _, rise, _ := priceRiseCost("monthly", wobble, end); rise.Sign() > 0 {
		t.Errorf("wobble back at its level counts as a rise: %s", rise)
	}
}
