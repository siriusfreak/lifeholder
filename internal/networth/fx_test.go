package networth

import (
	"testing"
	"time"

	"github.com/google/uuid"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
)

// A USD account appears in net worth at the ECB rate of each day (§9.53): the balance walked back
// through its bookings, converted on that day (a Saturday uses Friday's fixing); without a rate it
// stays out.
func TestUSDAccountAtTheDaysRate(t *testing.T) {
	a := uuid.New()
	usd := uuid.New()
	balAt := d("2026-11-21")
	accs := []finport.AccountBalance{
		{ID: usd, OwnerID: a, Name: "Wise USD", Kind: "checking", Currency: "USD", Balance: mp("1050.00"), BalanceAt: &balAt},
		{ID: uuid.New(), OwnerID: a, Name: "Giro", Kind: "checking", Currency: "EUR", Balance: mp("500.00"), BalanceAt: &balAt},
	}
	bk := []finport.Booking{{ID: uuid.New(), AccountID: usd, BookingDate: d("2026-11-05"), Amount: m("-110.00")}}
	fx := fxport.NewTable(map[string][]fxport.Quote{"USD": {
		{Day: d("2026-10-30"), PerEUR: m("1.1000")}, // Friday before the month end (Saturday)
		{Day: d("2026-11-20"), PerEUR: m("1.0500")},
	}})
	days := []time.Time{d("2026-10-31"), d("2026-11-21")}
	in := Inputs{Viewer: a, Members: []Member{{ID: a, Me: true}}, Days: days, Accounts: accs, Bookings: bk, FX: fx}
	res := Evaluate(in)
	if res.Excluded != 0 {
		t.Fatalf("excluded %d", res.Excluded)
	}
	// Today: 1050 USD / 1.05 = 1000 EUR; end of October: 1160 USD / 1.10 = 1054.55 EUR.
	eq(t, "cash today", res.Points[1].Mine.Cash, "1500")
	eq(t, "cash october", res.Points[0].Mine.Cash, "1554.55")
	var it Item
	for _, x := range res.Items {
		if x.Key.ID == usd {
			it = x
		}
	}
	if it.Currency != "USD" || !it.Native[0].Equal(m("1160")) || !it.Rates[1].Day.Equal(d("2026-11-20")) {
		t.Fatalf("item %+v", it)
	}
	// Exposure in the «mine» view: 1000 EUR of USD, 500 EUR.
	exp := exposure([]ItemView{
		{Item: it, Value: it.Values[1], MyValue: it.Values[1], Held: true, Class: ClassCash},
		{Item: Item{}, Value: m("500"), MyValue: m("500"), Held: true, Class: ClassCash},
		{Item: Item{}, Value: m("-100"), MyValue: m("-100"), Held: true, Class: ClassLiabilities},
	}, ViewMine)
	if len(exp) != 2 || exp[0].Currency != "USD" || !exp[0].Pct.Equal(m("66.7")) || exp[1].Currency != "EUR" {
		t.Fatalf("exposure %+v", exp)
	}

	// Without rates the USD account is left out, as before.
	in.FX = fxport.Table{}
	res = Evaluate(in)
	if res.Excluded != 1 {
		t.Fatalf("excluded %d without rates", res.Excluded)
	}
	eq(t, "cash without rates", res.Points[1].Mine.Cash, "500")
}

// Once the fx module loaded its rate history, every member's stored months are recomputed in
// full (a non-full run rewrites only the last two), so older months count the USD account too.
func TestRequestFullSnapshotsAfterRateHistory(t *testing.T) {
	f := newFixture(t, d("2026-11-21"))
	if err := f.mod.RequestFullSnapshots(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.jobs.mu.Lock()
	defer f.jobs.mu.Unlock()
	full := map[uuid.UUID]bool{}
	for _, a := range f.jobs.args {
		if s, ok := a.(SnapshotArgs); ok && s.Full {
			full[s.UserID] = true
		}
	}
	if !full[f.hh.A.UserID] || !full[f.hh.B.UserID] {
		t.Fatalf("full snapshots queued for %v", full)
	}
}
