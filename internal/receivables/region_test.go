package receivables

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes"
	"github.com/siriusfreak/lifeholder/internal/platform/regimes/rentlaw"
	"github.com/siriusfreak/lifeholder/internal/platform/region/de"
	"github.com/siriusfreak/lifeholder/internal/receivables/port"
	derent "github.com/siriusfreak/lifeholder/packs/de/regimes/rent"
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

// Three months after a trip on 6 October 2026 end on Wednesday 6 January 2027, Heilige Drei Könige
// in Bavaria: there the Fahrgastrechte claim may still be made on the 7th.
func TestClaimDeadlinesFollowTheRegion(t *testing.T) {
	trip := dayp("2026-10-06")
	if got := claimDeadline(legal{DeadlineRules: deBE.Rules, rent: derent.Law{}}, port.KindRailComp, trip, nil, nil); got == nil || got.Format(time.DateOnly) != "2027-01-06" {
		t.Errorf("Berlin: %v", got)
	}
	by := regionOf(t, "DE-BY")
	if got := claimDeadline(legal{DeadlineRules: by.Rules, rent: derent.Law{}}, port.KindRailComp, trip, nil, nil); got == nil || got.Format(time.DateOnly) != "2027-01-07" {
		t.Errorf("Bavaria: %v", got)
	}
}

// Deps.Regions reaches the service, which asks it in the caller's scope.
func TestRegionsOfTheHousehold(t *testing.T) {
	by := regionOf(t, "DE-BY")
	f := newFixture(t, time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC))
	m, err := New(Deps{DB: f.db, Publisher: f.svc.publisher, Jobs: f.jobs, Logger: discard, Regions: by,
		RentLaw: regimes.Fixed[rentlaw.Law](derent.Law{})})
	if err != nil || m.svc.regions != by {
		t.Fatalf("New: %v, regions %v", err, m.svc.regions)
	}
	f.svc.regions = by
	a := f.hh.A
	r, err := f.svc.Create(context.Background(), a, Input{Kind: port.KindRailComp, Title: "ICE 123", Counterparty: "DB",
		OriginOn: dayp("2026-10-06")})
	if err != nil {
		t.Fatal(err)
	}
	if r.ClaimDeadline == nil || r.ClaimDeadline.Format(time.DateOnly) != "2027-01-07" {
		t.Errorf("claim deadline %v, want the Bavarian 2027-01-07", r.ClaimDeadline)
	}
	if !by.askedFor(a) {
		t.Errorf("regions not asked in the caller's scope: %+v", by.asked)
	}
}
