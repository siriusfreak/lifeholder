package dunning

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/platform/region/de"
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

// Two weeks from service on Wednesday 23 December 2026 end on Wednesday 6 January 2027, Heilige
// Drei Könige in Bavaria: there the Widerspruch is due on the 7th (the German law's own test of
// the court deadline is packs/de/regimes/dunning's).
func TestCourtDeadlineFollowsTheRegion(t *testing.T) {
	by := regionOf(t, "DE-BY")
	mb := Letter{ID: uuid.New(), Stage: StageCourtOrder, LetterDate: dp("2026-12-21"), ReceivedOn: dp("2026-12-23"),
		ReceivedManual: true, Principal: decp("300"), Status: StatusOpen}
	if ev := Evaluate(CheckInput{Law: deLaw, Letter: mb, Today: day("2026-12-28")}); date(*ev.Deadline) != "2027-01-06" {
		t.Errorf("default rules: %s", date(*ev.Deadline))
	}
	if ev := Evaluate(CheckInput{Law: deLaw, Letter: mb, Today: day("2026-12-28"), Rules: by.Rules}); date(*ev.Deadline) != "2027-01-07" {
		t.Errorf("Bavarian rules: %s", date(*ev.Deadline))
	}
}

// Deps.Regions reaches the service, which asks it in the caller's scope.
func TestRegionsOfTheHousehold(t *testing.T) {
	by := regionOf(t, "DE-BY")
	f := newFixture(t, time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC))
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	m, err := New(Deps{DB: f.db, Publisher: events.NewOutbox(catalog, f.jobs, f.clock), Jobs: f.jobs, Logger: discard,
		Regions: by})
	if err != nil || m.svc.regions != by {
		t.Fatalf("New: %v, regions %v", err, m.svc.regions)
	}
	f.svc.regions = by
	a := f.hh.A
	v, err := f.svc.Create(context.Background(), a, Input{Stage: StageCourtOrder, Creditor: "Shop Beispiel",
		Collector: "Amtsgericht Coburg", LetterDate: dp("2026-12-21"), ReceivedOn: dp("2026-12-23"), Principal: decp("300"),
		Total: decp("300")})
	if err != nil {
		t.Fatal(err)
	}
	if v.Eval.Deadline == nil || date(*v.Eval.Deadline) != "2027-01-07" {
		t.Errorf("deadline %v, want the Bavarian 2027-01-07", v.Eval.Deadline)
	}
	if !by.askedFor(a) {
		t.Errorf("regions not asked in the caller's scope: %+v", by.asked)
	}
}
