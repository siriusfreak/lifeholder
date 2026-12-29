package shipments

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/internal/platform/region/de"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// region/de registers the German regions, so region.Default() is DE-BE: the installation default
// the other tests of this package were written for (their Deps.Regions stay nil).
var deBE = de.Berlin()

// fixedRegions is a Deps.Regions that answers one region for every household and records who
// asked.
type fixedRegions struct {
	region.Region
	mu    sync.Mutex
	asked []scope.Scope
}

func regionOf(t *testing.T, code string) *fixedRegions {
	t.Helper()
	r, ok := region.Lookup(code)
	if !ok {
		t.Fatalf("no region %s", code)
	}
	return &fixedRegions{Region: r}
}

func (f *fixedRegions) For(_ context.Context, sc scope.Scope) (region.Calendar, region.DeadlineRules) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, sc)
	return f.Calendar, f.Rules
}

func (f *fixedRegions) askedFor(sc scope.Scope) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Contains(f.asked, sc)
}

func TestRegionDefaultIsBerlin(t *testing.T) {
	if d := region.Default(); d.Code != de.DefaultRegion {
		t.Fatalf("installation default %s; the tests assume %s", d.Code, de.DefaultRegion)
	}
}

// Fourteen days after a delivery on Wednesday 23 December 2026 end on Wednesday 6 January 2027,
// Heilige Drei Könige in Bavaria: the Widerruf period ends on the 7th there. Two years after a
// delivery on 1 November 2025 end on Monday 1 November 2027, Allerheiligen there.
func TestWarrantyFollowsTheRegion(t *testing.T) {
	by := regionOf(t, "DE-BY")
	if w := WarrantyFrom(deBE.Rules, deSale, day("2026-12-23"), 0); w.WithdrawalUntil != day("2027-01-06") {
		t.Errorf("Berlin: %+v", w)
	}
	if w := WarrantyFrom(by.Rules, deSale, day("2026-12-23"), 0); w.WithdrawalUntil != day("2027-01-07") {
		t.Errorf("Bavaria: %+v", w)
	}
	if w := WarrantyFrom(deBE.Rules, deSale, day("2025-11-01"), 0); w.WarrantyUntil != day("2027-11-01") {
		t.Errorf("Berlin warranty: %+v", w)
	}
	if w := WarrantyFrom(by.Rules, deSale, day("2025-11-01"), 0); w.WarrantyUntil != day("2027-11-02") ||
		w.PresumptionUntil != day("2026-11-01") {
		t.Errorf("Bavaria warranty: %+v", w)
	}
}

// Deps.Regions reaches the service, which asks it in the caller's scope.
func TestRegionsOfTheHousehold(t *testing.T) {
	by := regionOf(t, "DE-BY")
	m, err := NewModule(Config{}, Deps{DB: nopDB{}, Jobs: &recordingInserter{}, Logger: discard, Regions: by})
	if err != nil || m.svc.regions != by {
		t.Fatalf("NewModule: %v, regions %v", err, m.svc.regions)
	}

	f := newPurchaseFixture(t)
	f.svc.regions = by
	A := f.hh.A
	f.mail.orders[A.UserID] = []mailport.MailOrder{{ExtractionID: uuid.New(), EmailID: uuid.New(), Merchant: "Zalando",
		OrderRef: "10203040599", Total: dec("89.00"), Currency: "EUR", OrderedOn: day("2026-12-23"),
		Items: []mailport.PayableItem{{Desc: "Sneaker Nike Air", Amount: dec("89.00")}}}}
	f.clock.Set(day("2026-12-28").Add(9 * time.Hour))
	f.sync(t, A)
	ps, err := f.svc.ListPurchases(context.Background(), A, PurchasesActive)
	if err != nil || len(ps) != 1 || ps[0].Warranty == nil {
		t.Fatalf("purchases: %+v %v", ps, err)
	}
	if got := ps[0].Warranty.WithdrawalUntil; got != day("2027-01-07") {
		t.Errorf("withdrawal until %s, want the Bavarian 2027-01-07", got.Format(time.DateOnly))
	}
	if !by.askedFor(A) {
		t.Errorf("regions not asked in the caller's scope: %+v", by.asked)
	}
}
