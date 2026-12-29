package utilities

import (
	"slices"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes/utilitylaw"
)

func TestLaw(t *testing.T) {
	var l Law
	for raw, want := range map[string]bool{"5123 4567 890": true, "51234567890": true, "5123456789": false, "DE0001234567890": false} {
		if _, ok := l.MeterPointID(raw); ok != want {
			t.Errorf("MeterPointID(%q) = %v, want %v", raw, ok, want)
		}
	}
	if !slices.Equal(l.SupplyTypes(), []string{"basic_supply", "substitute_supply"}) {
		t.Errorf("supply types %v", l.SupplyTypes())
	}
	if p, ok := utilitylaw.ParamOn(l, utilitylaw.FinalBillWeeks, time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)); !ok || p.Value != 6 {
		t.Errorf("final bill %+v", p)
	}
	if _, ok := utilitylaw.ParamOn(l, utilitylaw.AfterMinTermNoticeMonths, time.Date(2022, 2, 28, 0, 0, 0, 0, time.UTC)); ok {
		t.Error("§309 Nr. 9 BGB before 2022-03")
	}
}
