package forecast

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	"github.com/siriusfreak/lifeholder/internal/platform/region/de"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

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

// region/de registers the German regions, so region.Default() is DE-BE: the installation default
// the other tests of this package were written for (their Deps.Regions stay nil).
func TestRegionDefaultIsBerlin(t *testing.T) {
	if d := region.Default(); d.Code != de.DefaultRegion {
		t.Fatalf("installation default %s; the tests assume %s", d.Code, de.DefaultRegion)
	}
}

// A salary paid on the month's last working day comes on Monday 30 October 2028 in Brandenburg,
// where Tuesday the 31st is Reformationstag, and on the 31st in Berlin.
func TestSalaryDaysFollowTheCalendar(t *testing.T) {
	aug := booking("20000000-0000-0000-0000-000000000011", joint, "2028-08-31", "4200.00", "ACME GMBH LOHN", true)
	sep := booking("20000000-0000-0000-0000-000000000012", joint, "2028-09-29", "4200.00", "ACME GMBH LOHN", true)
	in := Inputs{Viewer: owner, Today: d("2028-10-16"), Accounts: accounts(), Bookings: []finport.Booking{aug, sep},
		Salary: []payport.SalaryMatch{
			salaryMatch("2028-08-01", "2028-08-31", "4200.00", aug.ID, scope.Household),
			salaryMatch("2028-09-01", "2028-09-29", "4200.00", sep.ID, scope.Household),
		}}
	eq(t, "Berlin", dates(itemsOf(Compute(in), KindSalary)), []string{"2028-10-31", "2028-11-30", "2028-12-29"})
	in.Calendar = regionOf(t, "DE-BB").Calendar
	eq(t, "Brandenburg", dates(itemsOf(Compute(in), KindSalary)), []string{"2028-10-30", "2028-11-30", "2028-12-29"})
}

type fakePrepayments struct{ years []int }

func (f fakePrepayments) PrepaymentNotices(_ context.Context, sc scope.Scope) ([]PrepaymentNotice, error) {
	return []PrepaymentNotice{{DocumentID: uuid.New(), OwnerID: sc.UserID, Visibility: scope.Household, Years: f.years}}, nil
}

// The prepayment of 10 June 2030 falls on Pfingstmontag: due on the 11th in Germany, on the 10th in
// a region without that holiday. Deps.Regions reaches the service, which asks it in the caller's
// scope.
func TestPrepaymentDaysOfTheHousehold(t *testing.T) {
	neutral := regionOf(t, region.NeutralCode)
	db := dbtest.New(t)
	hh := db.SeedHousehold(t)
	src := Sources{Finance: &fakeFinance{}, Bookings: &fakeFinance{}, Prepayments: fakePrepayments{years: []int{2030}}}
	m, err := New(Deps{DB: db, Sources: src, Clock: clock.NewFake(time.Date(2030, 5, 20, 9, 0, 0, 0, time.UTC)),
		Logger: discard, Regions: neutral})
	if err != nil {
		t.Fatal(err)
	}
	prepayments := func() []string {
		t.Helper()
		f, err := m.Service().Forecast(context.Background(), hh.A, ListAll, 90)
		if err != nil {
			t.Fatal(err)
		}
		return dates(itemsOf(f, KindTaxPrepay))
	}
	eq(t, "neutral", prepayments(), []string{"2030-06-10"})
	if !neutral.askedFor(hh.A) {
		t.Errorf("regions not asked in the caller's scope: %+v", neutral.asked)
	}
	m.svc.regions = nil
	eq(t, "installation default", prepayments(), []string{"2030-06-11"})
}
