package reports

import (
	"testing"

	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	subport "github.com/siriusfreak/lifeholder/internal/subscriptions/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Non-EUR bookings count at the ECB rate of their booking day (§9.53), and the review's total is
// the sum of its rows; a currency without a rate stays out.
func TestReviewConvertsForeignBookings(t *testing.T) {
	fx := fxport.NewTable(map[string][]fxport.Quote{"USD": {
		{Day: day("2026-10-09"), PerEUR: d("1.25")}, // Friday
		{Day: day("2026-10-30"), PerEUR: d("1.10")},
	}})
	usd := bk(userA, false, "2026-10-11", "-50", "dining") // Sunday: Friday's rate
	usd.Currency = "USD"
	usd2 := bk(userA, false, "2026-10-20", "-33.33", "dining")
	usd2.Currency = "USD"
	chf := bk(userA, false, "2026-10-12", "-20", "dining")
	chf.Currency = "CHF"
	sub := subport.ReviewSubscription{OwnerID: userA, Visibility: scope.Private, Name: "Cloud", Status: "active",
		Cadence: "monthly", Amount: d("11"), Currency: "USD"}
	r := Compute(Input{Period: MonthPeriod(2026, 10), Scope: ListAll, Viewer: userA, Today: day("2026-11-21"), FX: fx,
		Bookings: []finport.Outflow{bk(userA, false, "2026-10-05", "-10", "dining"), usd, usd2, chf,
			bk(userA, false, "2026-10-01", "1000", "income.salary")}, Subs: []subport.ReviewSubscription{sub}})
	sum := decimal.Zero
	for _, l := range r.Spending {
		sum = sum.Add(l.Amount)
	}
	// 10 + 40 (50 USD / 1.25) + 26.66 (33.33 USD / 1.25) = 76.66.
	if !r.Totals.Spending.Equal(d("76.66")) || !sum.Equal(r.Totals.Spending) {
		t.Fatalf("spending %s, rows %s: %+v", r.Totals.Spending, sum, r.Spending)
	}
	// The subscription at October's last fixing: 11 USD / 1.10 = 10 EUR a month.
	if !r.Subs.Monthly.Equal(d("10")) || r.Subs.Active != 1 {
		t.Fatalf("subs %+v", r.Subs)
	}
}
