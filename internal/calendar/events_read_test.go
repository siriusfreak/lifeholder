package calendar

import (
	"context"
	"testing"
)

func TestEventsRead(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.SaveSettings(ctx, f.hh.A, SettingsInput{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	f.cal.add(allDayEvent("zahn", "Zahnarzt", "2026-11-10", "2026-11-11"))
	f.cal.add(allDayEvent("vac", "Urlaub", "2026-11-02", "2026-11-04"))
	if _, err := f.svc.Sync(ctx, f.hh.A); err != nil {
		t.Fatal(err)
	}
	evs, err := f.svc.Events(ctx, f.hh.A, Date(2026, 11, 3), Date(2026, 11, 20))
	if err != nil || len(evs) != 2 || evs[0].ID != "vac" || evs[1].Summary != "Zahnarzt" || !evs[1].StartDate.Equal(Date(2026, 11, 10)) {
		t.Fatalf("events %+v %v", evs, err)
	}
	if evs, _ := f.svc.Events(ctx, f.hh.B, Date(2026, 11, 1), Date(2026, 12, 1)); len(evs) != 0 {
		t.Error("spouse reads the calendar")
	}
	if _, err := f.svc.Events(ctx, f.hh.A, Date(2026, 11, 3), Date(2026, 11, 3)); err == nil {
		t.Error("empty range accepted")
	}
}
