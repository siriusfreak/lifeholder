package forecast

import (
	"testing"

	"github.com/google/uuid"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	subport "github.com/siriusfreak/lifeholder/internal/subscriptions/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// A USD subscription charged to the EUR account counts at the latest ECB fixing (estimated, the
// native amount kept); a USD account is projected in dollars and enters the euro total at the
// fixing (§9.53).
func TestForecastConvertsForeignAmounts(t *testing.T) {
	usdAcc := uuid.New()
	fx := fxport.NewTable(map[string][]fxport.Quote{"USD": {{Day: d("2026-11-19"), PerEUR: dec("1.25")}}})
	accs := append(accounts(), finport.AccountBalance{ID: usdAcc, OwnerID: owner, Name: "Wise USD", Kind: kindChecking,
		Currency: "USD", Balance: decp("500.00"), BalanceAt: dp("2026-11-20")})
	cloud := subport.PlannedSubscription{ID: uuid.New(), OwnerID: owner, Name: "Cloud", Cadence: "monthly",
		Amount: dec("12.50"), Currency: "USD", AccountID: &own, NextCharge: dp("2026-12-01"), Visibility: scope.Private}
	hosting := subport.PlannedSubscription{ID: uuid.New(), OwnerID: owner, Name: "Hosting", Cadence: "monthly",
		Amount: dec("25.00"), Currency: "USD", AccountID: &usdAcc, NextCharge: dp("2026-12-02"), Visibility: scope.Private}
	in := Inputs{Viewer: owner, Today: today, Horizon: 30, Accounts: accs, FX: fx,
		Subscriptions: []subport.PlannedSubscription{cloud, hosting}}
	f := Compute(in)
	subs := itemsOf(f, KindSubscription)
	if len(subs) != 2 {
		t.Fatalf("items %+v", subs)
	}
	for _, it := range subs {
		if it.Currency != "USD" || !it.Estimated {
			t.Errorf("item %+v", it)
		}
	}
	if !subs[0].Amount.Equal(dec("-10")) || !subs[0].Native.Equal(dec("-12.50")) {
		t.Fatalf("cloud %+v", subs[0])
	}
	var usdF AccountForecast
	for _, a := range f.Accounts {
		if a.ID == usdAcc {
			usdF = a
		}
	}
	// The USD account loses 25 USD on 2 December, in dollars.
	if !usdF.End.Equal(dec("475")) {
		t.Fatalf("usd account end %s", usdF.End)
	}
	// Total at the end: 3000 + 100 − 10 + 0 (Klarna) + 475 / 1.25 = 3470.
	if end := f.Total[len(f.Total)-1].Balance; !end.Equal(dec("3470")) {
		t.Fatalf("total end %s", end)
	}

	// Without rates the USD payments and the USD account stay out of the euro figures.
	in.FX = fxport.Table{}
	in.Subscriptions = []subport.PlannedSubscription{cloud, hosting}
	f = Compute(in)
	if len(itemsOf(f, KindSubscription)) != 0 {
		t.Fatal("converted without rates")
	}
	if end := f.Total[len(f.Total)-1].Balance; !end.Equal(dec("3100")) {
		t.Fatalf("total end without rates %s", end)
	}
}
