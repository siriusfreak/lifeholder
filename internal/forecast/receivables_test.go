package forecast

import (
	"testing"

	"github.com/google/uuid"

	recport "github.com/siriusfreak/lifeholder/internal/receivables/port"
)

// TestReceivableInflows: open receivables expected within the horizon are estimated inflows on the
// owner's main account; overdue, undated and unknown amounts are left out, and the household view
// keeps only shared ones.
func TestReceivableInflows(t *testing.T) {
	kaution := recport.Receivable{ID: uuid.New(), OwnerID: owner, Kind: recport.KindDeposit, Status: recport.StatusOpen,
		Title: "Kaution Musterstr.", Amount: decp("1500.00"), Outstanding: decp("1500.00"), Currency: "EUR",
		ExpectedBy: dp("2026-12-15"), Shared: true}
	loan := recport.Receivable{ID: uuid.New(), OwnerID: owner, Kind: recport.KindLoanToPerson, Status: recport.StatusOpen,
		Counterparty: "Anna", Amount: decp("300.00"), Outstanding: decp("100.00"), Currency: "EUR", ExpectedBy: dp("2026-12-01")}
	overdue := recport.Receivable{ID: uuid.New(), OwnerID: owner, Kind: recport.KindRailComp, Amount: decp("20"),
		Outstanding: decp("20"), Currency: "EUR", ExpectedBy: dp("2026-11-01")}
	unknown := recport.Receivable{ID: uuid.New(), OwnerID: owner, Kind: recport.KindFlightComp, Currency: "EUR",
		ExpectedBy: dp("2026-12-01")}
	undated := recport.Receivable{ID: uuid.New(), OwnerID: owner, Kind: recport.KindOther, Amount: decp("50"),
		Outstanding: decp("50"), Currency: "EUR"}
	in := Inputs{Viewer: owner, Today: today, Accounts: accounts(),
		Receivables: []recport.Receivable{kaution, loan, overdue, unknown, undated}}
	f := Compute(in)
	got := itemsOf(f, KindReceivable)
	eq(t, "dates", dates(got), []string{"2026-12-01", "2026-12-15"})
	if !got[0].Amount.Equal(dec("100")) || !got[0].Estimated || got[0].SourceKind != "receivable" || got[0].Label != "Anna" {
		t.Errorf("loan item %+v", got[0])
	}
	if !f.In.Equal(dec("1600")) {
		t.Errorf("in %s", f.In)
	}
	in.Scope = ListHousehold
	shared := itemsOf(Compute(in), KindReceivable)
	if len(shared) != 1 || shared[0].SourceID != kaution.ID {
		t.Errorf("household view %+v", shared)
	}
}
