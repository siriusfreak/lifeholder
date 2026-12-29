package utilities

import (
	"testing"

	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
)

// Regression: a short provider name matches whole words only, so the spouse's unrelated private debits
// never become «Abschlag paid».
func TestMatchBookingWholeWords(t *testing.T) {
	cs := []Contract{{Provider: "EWE"}, {Provider: "Eon"}, {Provider: "EnBW"}}
	for name, want := range map[string]int{
		"Gewerbeamt Berlin":           -1,
		"Leon Bäckerei":               -1,
		"Geonet Services":             -1,
		"EWE VERTRIEB GmbH":           0,
		"E.ON / Eon Energie Deutschl": 1,
		"ENBW Energie":                2,
	} {
		hits := matchBooking(finport.Booking{Name: name}, cs)
		switch {
		case want < 0 && len(hits) != 0:
			t.Errorf("%q matched %v", name, hits)
		case want >= 0 && (len(hits) != 1 || hits[0] != want):
			t.Errorf("%q: %v, want [%d]", name, hits, want)
		}
	}
	if hits := matchBooking(finport.Booking{Name: "Ab"}, []Contract{{Provider: "Ab"}}); len(hits) != 0 {
		t.Errorf("two-letter name matched %v", hits)
	}
}

// Without an Abschlag a debit far above the usual ones (a Nachzahlung) is not summed.
func TestAbschlagCapWithoutAbschlag(t *testing.T) {
	d := func(v int64) decimal.Decimal { return decimal.NewFromInt(v) }
	lim := abschlagCap(Contract{}, []decimal.Decimal{d(80), d(85), d(90), d(900)})
	if lim == nil || !d(900).GreaterThan(*lim) || d(90).GreaterThan(*lim) {
		t.Errorf("cap %v", lim)
	}
	if abschlagCap(Contract{}, []decimal.Decimal{d(80), d(900)}) != nil {
		t.Error("cap from two debits")
	}
	if lim := abschlagCap(Contract{Abschlag: dec("50")}, nil); lim == nil || !lim.Equal(d(150)) {
		t.Errorf("cap from the Abschlag %v", lim)
	}
}
