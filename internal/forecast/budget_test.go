package forecast

import (
	"testing"

	"github.com/google/uuid"

	budgetport "github.com/siriusfreak/lifeholder/internal/budget/port"
	subport "github.com/siriusfreak/lifeholder/internal/subscriptions/port"
)

// The budget's planned spend moves balances like any item, is never dropped as a repeat of a
// subscription (nor drops one), and a pot contribution moves money between own accounts.
func TestBudgetPlannedSpend(t *testing.T) {
	savings := uuid.New()
	accs := append(accounts(), accounts()[1])
	accs[len(accs)-1].ID, accs[len(accs)-1].Name, accs[len(accs)-1].Kind = savings, "Tagesgeld", kindSavings
	j := joint
	in := Inputs{Viewer: owner, Today: today, Horizon: 30, Accounts: accs,
		Subscriptions: []subport.PlannedSubscription{{ID: uuid.New(), OwnerID: owner, Name: "Netflix", Amount: dec("50"),
			Currency: "EUR", Cadence: "monthly", NextCharge: dp("2026-11-25"), AccountID: &j, Visibility: "household"}},
		Planned: []budgetport.PlannedSpend{
			{Date: d("2026-11-24"), AccountID: &j, Amount: dec("-50"), Kind: budgetport.KindEnvelope, Label: "Lebensmittel",
				SourceKind: "budget_envelope", SourceID: uuid.New(), OwnerID: owner, Shared: true},
			{Date: d("2026-12-01"), Amount: dec("-100"), Kind: budgetport.KindPot, Label: "Urlaub", OwnerID: owner},
			{Date: d("2026-12-01"), AccountID: &savings, Amount: dec("100"), Kind: budgetport.KindPot, Label: "Urlaub", OwnerID: owner},
		}}
	f := Compute(in)
	kinds := map[string]int{}
	for _, it := range f.Items {
		kinds[it.Kind]++
		if it.Kind == KindBudget && !it.Estimated {
			t.Errorf("budget item not estimated: %+v", it)
		}
	}
	if kinds[KindBudget] != 1 || kinds[KindPot] != 2 || kinds[KindSubscription] != 1 {
		t.Fatalf("items %v", kinds)
	}
	for _, a := range f.Accounts {
		switch a.ID {
		case joint:
			if !a.End.Equal(dec("2800.00")) { // envelope 50, Netflix 50, the pot contribution 100 from the main account
				t.Errorf("joint end %s", a.End)
			}
		case savings:
			if !a.End.Equal(dec("200.00")) {
				t.Errorf("savings end %s", a.End)
			}
		}
	}
	// The household view keeps the shared envelope and drops the private pot.
	in.Scope = ListHousehold
	for _, it := range Compute(in).Items {
		if it.Kind == KindPot {
			t.Errorf("household view shows %+v", it)
		}
	}
}
