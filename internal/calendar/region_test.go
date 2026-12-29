package calendar

import (
	"context"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/internal/platform/region/de"
	"github.com/siriusfreak/lifeholder/sdk/region"
)

// region/de registers the German regions, so region.Default() is DE-BE: the installation default
// whose days off the classifier and plan_workdays skip, and the calendar the other tests of this
// package were written for.
var deBE = de.Berlin()

func TestRegionDefaultIsBerlin(t *testing.T) {
	if d := region.Default(); d.Code != de.DefaultRegion {
		t.Fatalf("installation default %s; the tests assume %s", d.Code, de.DefaultRegion)
	}
	if got, want := Berlin.String(), deBE.Calendar.Location().String(); got != want {
		t.Errorf("calendar.Berlin = %s, the zone of DE-BE is %s", got, want)
	}
}

// deadlineOnly is a calendar with one holiday that extends deadlines but is no day off (the Dutch
// gelijkstelling days, ADR 0005 §4).
type deadlineOnly struct {
	region.Calendar
	day time.Time
}

func (c deadlineOnly) Holidays(year int) []region.Holiday {
	if year != c.day.Year() {
		return nil
	}
	return []region.Holiday{{Date: c.day, Key: "gelijkstelling", Name: "Gelijkstelling", Work: false, Deadline: true}}
}

// The classifier's holidays are its region calendar's days off (region.ForWork): the installation
// default without a calendar, the household's when it has one.
func TestClassifierRegion(t *testing.T) {
	by, ok := region.Lookup("DE-BY")
	if !ok {
		t.Fatal("no DE-BY")
	}
	epiphany := Date(2026, time.January, 6)    // a Tuesday: Heilige Drei Könige in Bavaria, not in Berlin
	christmas := Date(2026, time.December, 25) // a Friday
	assumption := Date(2028, time.August, 15)  // a Tuesday: Mariä Himmelfahrt, only in some Bavarian municipalities
	friday := Date(2026, time.January, 2)
	tests := []struct {
		name   string
		cal    region.Calendar
		date   time.Time
		want   Kind
		reason string
	}{
		{"default: Berlin's Christmas", nil, christmas, KindHoliday, "1. Weihnachtstag"},
		{"default: no Epiphany in Berlin", nil, epiphany, KindHomeOffice, ""},
		{"Bavaria: Epiphany", by.Calendar, epiphany, KindHoliday, "Heilige Drei Könige"},
		{"Bavaria: a holiday of some municipalities is a working day", by.Calendar, assumption, KindHomeOffice, ""},
		{"neutral: weekends only", region.Neutral().Calendar, christmas, KindHomeOffice, ""},
		{"neutral: a Saturday", region.Neutral().Calendar, christmas.AddDate(0, 0, 1), KindWeekend, ""},
		{"a deadline-only holiday is a working day", deadlineOnly{region.Neutral().Calendar, friday}, friday, KindHomeOffice, ""},
	}
	for _, tc := range tests {
		c := NewClassifier(nil)
		c.Calendar = tc.cal
		if d := c.Classify(tc.date, nil, nil); d.Kind != tc.want || d.Reason != tc.reason {
			t.Errorf("%s: %s = %s %q, want %s %q", tc.name, tc.date.Format(time.DateOnly), d.Kind, d.Reason, tc.want, tc.reason)
		}
	}
	// A zero Classifier works too, on the installation default.
	var zero Classifier
	if d := zero.Classify(christmas, nil, nil); d.Kind != KindHoliday {
		t.Errorf("zero classifier: Christmas = %s", d.Kind)
	}
}

// plan_workdays leaves out the weekends and days off of the region calendar unless asked to
// include them (leave counts working days).
func TestPlanWorkdaysSkipsDaysOff(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	// Thursday 24 – Monday 28 December 2026: Christmas Friday, a weekend that is also the second
	// Christmas day.
	r := PlanWorkdayRange{From: "2026-12-24", To: "2026-12-28", Kind: "vacation"}
	p, summary, err := f.svc.planWorkdays(ctx, f.hh.A, PlanWorkdaysInput{Ranges: []PlanWorkdayRange{r}})
	if err != nil {
		t.Fatal(err)
	}
	days := p.(WorkdaysSetParams).Days
	if len(days) != 2 || days[0].Day != "2026-12-24" || days[1].Day != "2026-12-28" ||
		summary != "Workdays: vacation 2 days (24.12.2026–28.12.2026)" {
		t.Errorf("plan = %+v %q", days, summary)
	}
	r.IncludeWeekends = true
	if p, _, err = f.svc.planWorkdays(ctx, f.hh.A, PlanWorkdaysInput{Ranges: []PlanWorkdayRange{r}}); err != nil {
		t.Fatal(err)
	}
	if days := p.(WorkdaysSetParams).Days; len(days) != 5 {
		t.Errorf("with weekends: %+v", days)
	}
}
