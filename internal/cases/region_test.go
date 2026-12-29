package cases

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/internal/platform/region/de"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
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

// The Einspruch of a Bescheid dated Monday 27 September 2027 (Bekanntgabe Friday 1 October) ends
// on Monday 1 November, Allerheiligen in Bavaria, so there it ends on the 2nd. A region without an
// appeal against a tax notice gives the step no due day.
func TestStepDueDaysFollowTheRegion(t *testing.T) {
	issued := *dayp("2027-09-27")
	if got := einspruchEnd(deBE.Rules, issued); got == nil || got.Format(time.DateOnly) != "2027-11-01" {
		t.Errorf("Berlin: %v", got)
	}
	if got := einspruchEnd(regionOf(t, "DE-BY").Rules, issued); got == nil || got.Format(time.DateOnly) != "2027-11-02" {
		t.Errorf("Bavaria: %v", got)
	}
	if got := einspruchEnd(region.Neutral().Rules, issued); got != nil {
		t.Errorf("neutral: %v, want none", got)
	}
	st := steps(region.Neutral().Rules, KindTax, *dayp("2027-10-15"), &issued, "en")
	if len(st) != 1 || st[0].Due != nil {
		t.Errorf("neutral steps = %+v", st)
	}
}

// Deps.Regions reaches the service, which asks it in the caller's scope.
func TestRegionsOfTheHousehold(t *testing.T) {
	by := regionOf(t, "DE-BY")
	f := newFixture(t, nil, nil)
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	m, err := New(Deps{DB: f.db, Publisher: events.NewOutbox(catalog, nopInserter{}, clock.System{}), Logger: discard,
		Regions: by})
	if err != nil || m.svc.regions != by {
		t.Fatalf("New: %v, regions %v", err, m.svc.regions)
	}
	f.svc.regions = by
	ctx := context.Background()
	a := f.hh.A
	kind := KindTax
	c, err := f.svc.Create(ctx, a, Input{Title: strp("Steuer 2026"), Kind: &kind})
	if err != nil {
		t.Fatal(err)
	}
	doc := f.refs.put(ItemDocument, a.UserID, scope.Private, "Einkommensteuerbescheid 2026")
	if _, err := f.svc.AddItem(ctx, a, c.ID, ItemInput{Kind: ItemDocument, SubjectID: &doc, OccurredOn: dayp("2027-09-27")}); err != nil {
		t.Fatal(err)
	}
	st, err := f.svc.Steps(ctx, a, c.ID)
	if err != nil || len(st) != 1 || st[0].Due == nil || st[0].Due.Format(time.DateOnly) != "2027-11-02" {
		t.Errorf("steps = %+v %v, want the Bavarian 2027-11-02", st, err)
	}
	if !by.askedFor(a) {
		t.Errorf("regions not asked in the caller's scope: %+v", by.asked)
	}
}
