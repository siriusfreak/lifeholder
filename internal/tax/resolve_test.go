package tax

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/taxextras"
	"github.com/siriusfreak/lifeholder/internal/taxinsurance"
	"github.com/siriusfreak/lifeholder/internal/taxpurchases"
	"github.com/siriusfreak/lifeholder/internal/taxtrips"
	"github.com/siriusfreak/lifeholder/internal/taxunterhalt"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The records of «Расходы» resolve to their section of the tax pages (RecordKind TAX_*, ?open=), as
// citations and plan diffs show them; a spouse's private record does not resolve for the other.
func TestExpenseRecordsResolve(t *testing.T) {
	f := newContractFixture(t)
	f.seed()
	ctx := context.Background()
	a, b := f.a, f.b
	medical := seedPurchase(t, f.db, b, purchaseSpec{vis: scope.Private, merchant: "Apotheke Muster", paid: day(2025, 2, 11),
		lines: []lineSpec{{desc: "Rezept", amount: "86.40", cat: LineKrankheit, sub: "medical"}}}).Lines[0].ID
	var annaNK, borisNK uuid.UUID
	for _, s := range []scope.Scope{a, b} {
		sts, err := f.svc.ListNebenkosten(ctx, s)
		if err != nil {
			t.Fatal(err)
		}
		for _, st := range sts {
			switch {
			case st.OwnerID != s.UserID:
			case s == a:
				annaNK = st.ID
			default:
				borisNK = st.ID
			}
		}
	}
	reg, err := refs.NewRegistry(taxtrips.Resolver{}, taxpurchases.Resolver{}, taxinsurance.Resolver{},
		taxunterhalt.Resolver{}, taxextras.Resolver{})
	if err != nil {
		t.Fatal(err)
	}
	resolve := func(s scope.Scope, keys ...refs.Key) map[string]refs.Ref {
		t.Helper()
		out := map[string]refs.Ref{}
		if err := f.db.InScope(ctx, s, func(tx pgx.Tx) error {
			rs, err := reg.Resolve(ctx, tx, keys)
			for _, r := range rs {
				out[r.Key().String()] = r
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	trips, err := f.svc.TripsOverview(ctx, a, 2025)
	if err != nil || len(trips.Trips) == 0 {
		t.Fatalf("trips = %v", err)
	}
	uh, err := f.svc.UnterhaltOverview(ctx, a, 2025)
	if err != nil {
		t.Fatal(err)
	}
	keys := []refs.Key{
		{Kind: taxtrips.SubjectTrip, ID: trips.Trips[0].ID},
		{Kind: taxunterhalt.SubjectRecipient, ID: uh.Recipients[0].ID},
		{Kind: taxextras.SubjectStatement, ID: annaNK},
		{Kind: taxextras.SubjectStatement, ID: borisNK},
		{Kind: taxpurchases.SubjectLine, ID: medical},
	}
	anna := resolve(a, keys...)
	trip := anna[keys[0].String()]
	if !strings.HasPrefix(trip.URL, "/papers/tax/2025/expenses/trips?open=tax_trip:") || trip.Title == "" {
		t.Fatalf("trip ref = %+v", trip)
	}
	if r := anna[keys[1].String()]; r.URL != "/papers/tax?open=tax_unterhalt_recipient:"+uh.Recipients[0].ID.String() {
		t.Fatalf("recipient ref = %+v", r)
	}
	if r := anna[keys[2].String()]; r.Visibility != scope.Household || !strings.Contains(r.URL, "/expenses/nebenkosten?open=") {
		t.Fatalf("statement ref = %+v", r)
	}
	// Boris's private statement and bill are not Anna's to see.
	if _, ok := anna[keys[3].String()]; ok {
		t.Fatal("Anna resolves Boris's private statement")
	}
	if _, ok := anna[keys[4].String()]; ok {
		t.Fatal("Anna resolves Boris's private bill")
	}
	boris := resolve(b, keys...)
	for _, k := range keys[:2] {
		if _, ok := boris[k.String()]; ok {
			t.Fatalf("Boris resolves Anna's private %s", k.Kind)
		}
	}
	if r := boris[keys[4].String()]; !strings.HasPrefix(r.URL, "/papers/tax/2025/expenses/purchases?open=tax_purchase_line:") {
		t.Fatalf("Boris's bill ref = %+v", r)
	}
}
