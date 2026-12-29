package forecast

import (
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	budgetport "github.com/siriusfreak/lifeholder/internal/budget/port"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
)

// Each item says what it moves the total by, so a scenario takes out exactly that: nothing for an
// item the total never had (the spouse's private account, an account without a balance).
func TestItemsCarryTheirEffectOnTheTotal(t *testing.T) {
	nobal := uuid.MustParse("10000000-0000-0000-0000-000000000005")
	accs := append(accounts(), finport.AccountBalance{ID: nobal, OwnerID: owner, Name: "Sparkasse", Kind: kindSavings,
		Currency: "EUR"})
	in := Inputs{Viewer: owner, Today: today, Horizon: 30, Accounts: accs,
		Planned: []budgetport.PlannedSpend{
			{Date: d("2026-11-24"), AccountID: &joint, Amount: dec("-50"), Kind: budgetport.KindEnvelope, Label: "Lebensmittel",
				OwnerID: owner, Shared: true},
			{Date: d("2026-11-25"), AccountID: &nobal, Amount: dec("-70"), Kind: budgetport.KindEnvelope, Label: "Kleidung",
				OwnerID: owner},
			{Date: d("2026-11-26"), AccountID: &theirs, Amount: dec("-90"), Kind: budgetport.KindEnvelope, Label: "Hobby",
				OwnerID: spouse},
			{Date: d("2026-11-27"), Amount: dec("-30"), Kind: budgetport.KindEnvelope, Label: "Bar", OwnerID: spouse},
		}}
	f := Compute(in)
	got := map[string]*decimal.Decimal{}
	for _, it := range f.Items {
		got[it.Label] = it.TotalEffect
	}
	for label, want := range map[string]string{"Lebensmittel": "-50", "Bar": "-30"} {
		if e := got[label]; e == nil || !e.Equal(dec(want)) {
			t.Errorf("%s: effect %v, want %s", label, e, want)
		}
	}
	for _, label := range []string{"Kleidung", "Hobby"} {
		if e, ok := got[label]; !ok || e != nil {
			t.Errorf("%s: listed %v, effect %v, want listed without one", label, ok, e)
		}
	}
	// The effects add up to the total's movement.
	sum := decimal.Zero
	for _, it := range f.Items {
		if it.TotalEffect != nil {
			sum = sum.Add(*it.TotalEffect)
		}
	}
	if move := f.Total[len(f.Total)-1].Balance.Sub(f.Total[0].Balance); !move.Equal(sum) {
		t.Errorf("total moves %s, effects sum %s", move, sum)
	}
}

// A shared envelope's spending without an account goes on the shared main account, never on its
// owner's private one as theirs alone; without a shared account it stays without one.
func TestSharedItemOnTheSharedAccount(t *testing.T) {
	in := Inputs{Viewer: owner, Today: today, Horizon: 30, Accounts: accounts(),
		Planned: []budgetport.PlannedSpend{{Date: d("2026-11-24"), Amount: dec("-50"), Kind: budgetport.KindEnvelope,
			Label: "Restaurants", OwnerID: owner, Shared: true}}}
	f := Compute(in)
	if len(f.Items) != 1 || f.Items[0].AccountID == nil || *f.Items[0].AccountID != joint || !f.Items[0].Shared {
		t.Fatalf("items %+v, want one shared item on the joint account", f.Items)
	}
	in.Accounts = []finport.AccountBalance{accounts()[1]}
	f = Compute(in)
	if len(f.Items) != 1 || f.Items[0].AccountID != nil || !f.Items[0].Shared {
		t.Fatalf("items %+v, want one shared item without an account", f.Items)
	}
}
