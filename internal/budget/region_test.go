package budget

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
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

// A pay day moves back off the household's own days off: 6 January 2027 (a Wednesday) is Heilige
// Drei Könige in Bavaria, not in Berlin; 31 October 2025 (a Friday) is Reformationstag in
// Brandenburg, so a salary on the 30th is paid on the month's last working day there.
func TestPaydayFollowsTheCalendar(t *testing.T) {
	r := Rule{Mode: ModePayday, AnchorDay: 6}
	if p := r.PeriodAt(at("2027-01-10")); !p.Start.Equal(at("2027-01-06")) {
		t.Errorf("default: period from %s", p.Start.Format(time.DateOnly))
	}
	r.Calendar = regionOf(t, "DE-BY").Calendar
	if p := r.PeriodAt(at("2027-01-10")); !p.Start.Equal(at("2027-01-05")) || !p.End.Equal(at("2027-02-05")) {
		t.Errorf("Bavaria: %s..%s", p.Start.Format(time.DateOnly), p.End.Format(time.DateOnly))
	}

	person := uuid.New()
	var ms []payport.SalaryMatch
	for _, day := range []string{"2025-08-29", "2025-09-30", "2025-10-30"} {
		d := at(day)
		ms = append(ms, payport.SalaryMatch{PayslipID: uuid.New(), PersonID: person, Status: payport.SalaryMatched,
			TransactionID: uuid.New(), BookingDate: &d})
	}
	if got, ok := LearnPayday(deBE.Calendar, ms, person); !ok || got != 30 {
		t.Errorf("Berlin: %d %v, want the median day 30", got, ok)
	}
	if got, ok := LearnPayday(regionOf(t, "DE-BB").Calendar, ms, person); !ok || got != 31 {
		t.Errorf("Brandenburg: %d %v, want 31 (month's end)", got, ok)
	}
}

// Deps.Regions reaches the service, which asks it in the caller's scope.
func TestRegionsOfTheHousehold(t *testing.T) {
	by := regionOf(t, "DE-BY")
	m, err := New(Deps{DB: nopDB{}, Publisher: nopPublisher{}, Jobs: &recordingInserter{}, Logger: discard, Regions: by})
	if err != nil || m.svc.regions != by {
		t.Fatalf("New: %v, regions %v", err, m.svc.regions)
	}

	f := newFixture(t, at("2027-01-10"))
	f.svc.regions = by
	a := f.hh.A
	if _, err := f.svc.SaveSettings(bg, a, SettingsInput{Mode: ModePayday, AnchorDay: 6}); err != nil {
		t.Fatal(err)
	}
	if o := f.overview(t, a); !o.Period.Start.Equal(at("2027-01-05")) {
		t.Errorf("period from %s, want the Bavarian 2027-01-05", o.Period.Start.Format(time.DateOnly))
	}
	if !by.askedFor(a) {
		t.Errorf("regions not asked in the caller's scope: %+v", by.asked)
	}
}
