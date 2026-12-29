package calendar

import (
	"context"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/calendar/port"
)

// The tax trips register reads a trip's place from the event marking it (§9.38).
func TestTripDayLocation(t *testing.T) {
	c := NewClassifier([]time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday})
	mon := Date(2025, 3, 3)
	trip := Event{Summary: "Dienstreise", Location: "Motel One, 20095 Hamburg", AllDay: true, StartDate: mon,
		EndDate: mon.AddDate(0, 0, 3), EventType: "default"}
	if d := c.Classify(mon, []Event{trip}, nil); d.Kind != KindBusinessTrip || !d.Away || d.Location != trip.Location {
		t.Errorf("all-day trip = %+v", d)
	}
	from := time.Date(2025, 3, 10, 7, 0, 0, 0, time.UTC)
	to := from.Add(10 * time.Hour)
	appt := Event{Summary: "Kundentermin", Location: "Leipzig", StartDate: Date(2025, 3, 10), EndDate: Date(2025, 3, 11),
		StartAt: &from, EndAt: &to, EventType: "default"}
	if d := c.Classify(Date(2025, 3, 10), []Event{appt}, nil); !d.Away || d.Location != "Leipzig" {
		t.Errorf("long appointment = %+v", d)
	}
	short := to.Add(-6 * time.Hour)
	appt.EndAt = &short
	if d := c.Classify(Date(2025, 3, 10), []Event{appt}, nil); d.Away || d.Location != "" {
		t.Errorf("short appointment = %+v", d)
	}
}

// A trip over the year end is cut at 31.12 by Workdays(year); Continues tells the tax trips register
// that it goes on (an overnight stay on 31.12), so the register joins the parts.
func TestWorkdaysTripContinuesOverYearEnd(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.SaveSettings(ctx, f.hh.A, SettingsInput{Enabled: true, OfficeDays: tueThu,
		CommuteKm: decimal.RequireFromString("10")}); err != nil {
		t.Fatal(err)
	}
	f.cal.add(allDayEvent("trip", "Dienstreise Leipzig", "2025-12-30", "2026-01-03"))
	f.cal.add(allDayEvent("one", "Dienstreise Hamburg", "2025-12-04", "2025-12-05"))
	if _, err := f.svc.Sync(ctx, f.hh.A); err != nil {
		t.Fatal(err)
	}
	stats, _, err := f.svc.Workdays(ctx, f.hh.A, 2025)
	if err != nil {
		t.Fatal(err)
	}
	var last *port.Trip
	for i := range stats.Trips {
		if stats.Trips[i].From.Equal(Date(2025, 12, 30)) {
			last = &stats.Trips[i]
		} else if stats.Trips[i].Continues {
			t.Errorf("a trip inside the year continues: %+v", stats.Trips[i])
		}
	}
	if last == nil || !last.To.Equal(Date(2025, 12, 31)) || !last.Continues {
		t.Errorf("year-end trip = %+v", last)
	}
}
