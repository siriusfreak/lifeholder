package budget

import (
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
)

// A budget envelope counts a 50 USD card payment at the ECB rate of its booking day (§9.53); a
// split one part by part, the parts adding up to the converted total; without a rate it counts
// nowhere, as before.
func TestSpendsConvertForeignBookings(t *testing.T) {
	me, card := uuid.New(), uuid.New()
	fx := fxport.NewTable(map[string][]fxport.Quote{"USD": {
		{Day: at("2026-11-02"), PerEUR: dec("1.0000")},
		{Day: at("2026-11-06"), PerEUR: dec("1.2500")}, // Friday
	}})
	usd := out(me, card, false, "2026-11-08", "-50", "dining") // Sunday: Friday's rate
	usd.Currency = "USD"
	split := out(me, card, false, "2026-11-03", "-10", "")
	split.Currency = "USD"
	split.Parts = []finport.OutflowPart{{CategoryKey: "groceries", Amount: dec("-3.33")}, {CategoryKey: "household", Amount: dec("-6.67")}}
	chf := out(me, card, false, "2026-11-03", "-20", "dining")
	chf.Currency = "CHF"
	rows := spends([]finport.Outflow{usd, split, chf}, nil, fx)
	got := map[string]decimal.Decimal{}
	for _, r := range rows {
		got[r.Category] = got[r.Category].Add(r.Amount)
	}
	if len(got) != 3 || !got["dining"].Equal(dec("40")) || !got["groceries"].Equal(dec("3.33")) || !got["household"].Equal(dec("6.67")) {
		t.Fatalf("spends %v", got)
	}
	if rows := spends([]finport.Outflow{usd}, nil, fxport.Table{}); len(rows) != 0 {
		t.Fatalf("converted without rates: %v", rows)
	}
}
