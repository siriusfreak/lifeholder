package permits

import (
	"testing"
	"time"
)

func ev(ref, summary, location string, start time.Time, days int) CalendarEvent {
	return CalendarEvent{Ref: ref, Summary: summary, Location: location, Start: start, End: start.AddDate(0, 0, days)}
}

func TestProposeTrips(t *testing.T) {
	evs := []CalendarEvent{
		// Out and back by plane; the way to the airport is not a journey.
		ev("1", "Travel to BER Airport – Terminal 1-2", "Musterstraße 1", d(2024, 4, 18), 1),
		ev("2", "Flight to Bologna (XX 4321)", "Berlin BER", d(2024, 4, 18), 1),
		ev("3", "Flight to Berlin (XX 4322)", "Bologna BLQ", d(2024, 4, 23), 1),
		// Via a transit airport: Vienna → Palma is a leg abroad.
		ev("4", "Berlin -> Vienna", "Berlin Brandenburg Airport", d(2024, 7, 4), 1),
		ev("5", "Vienna -> Palma de Mallorca", "Vienna Airport", d(2024, 7, 4), 1),
		ev("6", "Vienna -> Berlin", "Vienna Airport", d(2024, 7, 9), 1),
		// A domestic train is no trip.
		ev("7", "ICE 1000 Leipzig Hbf → Berlin Hbf", "Leipzig Hbf", d(2025, 8, 14), 1),
		// A bus back from a station abroad named «Hauptbahnhof».
		ev("8", "Train to Praha hlavní nádraží", "Berlin Hbf", d(2024, 5, 23), 1),
		ev("9", "Bus to Haltestelle Berlin ZOB", "Haltestelle Prag Hauptbahnhof (Praha)", d(2024, 5, 26), 1),
		// A hotel abroad without flights; a hotel in Germany is none.
		ev("10", "Stay at Hotel Beispiel", "Hotel Beispiel, Kopenhagen", d(2024, 2, 27), 4),
		ev("11", "Stay at Hotel Muster Köln", "Hotel Muster, Köln", d(2026, 3, 5), 3),
		// Out with no way back, then out again: the first stays open.
		ev("12", "Flight to Athens International (XX 2001)", "Berlin-Brandenburg BER", d(2025, 9, 11), 1),
		ev("13", "Flight to Heraklion (XX 2002)", "Athens International ATH", d(2025, 9, 11), 1),
		ev("14", "Flug Berlin nach Porto (XX3301)", "Berlin Brandenburg", d(2025, 10, 2), 1),
		ev("15", "Flug Porto nach Berlin (XX3302)", "Porto", d(2025, 10, 9), 1),
		ev("16", "Flight XXA1101 to Copenhagen", "Berlin Brandenburg (BER) Terminal 1", d(2025, 12, 29), 1),
		ev("17", "Flight XXA1102 - Copenhagen to Berlin Brandenburg", "Copenhagen Airport (CPH)", d(2026, 1, 4), 1),
	}
	got := de.ProposeTrips(evs)
	type want struct {
		left, back time.Time
		open       bool
		dest       string
	}
	wants := []want{
		{d(2024, 2, 27), d(2024, 3, 2), false, "Hotel Beispiel, Kopenhagen"},
		{d(2024, 4, 18), d(2024, 4, 23), false, "Bologna"},
		{d(2024, 5, 23), d(2024, 5, 26), false, "Praha hlavní nádraží"},
		{d(2024, 7, 4), d(2024, 7, 9), false, "Vienna"},
		{d(2025, 9, 11), time.Time{}, true, "Athens International"},
		{d(2025, 10, 2), d(2025, 10, 9), false, "Porto"},
		{d(2025, 12, 29), d(2026, 1, 4), false, "Copenhagen"},
	}
	if len(got) != len(wants) {
		t.Fatalf("got %d trips: %+v", len(got), got)
	}
	for i, w := range wants {
		g := got[i]
		if !g.LeftOn.Equal(w.left) || g.Destination != w.dest || (g.ReturnedOn == nil) != w.open ||
			(!w.open && !g.ReturnedOn.Equal(w.back)) || len(g.Ref) != 64 {
			t.Errorf("trip %d: %+v, want %+v", i, g, w)
		}
	}
	// The same events give the same refs (proposals are stable across runs).
	again := de.ProposeTrips(evs)
	for i := range got {
		if got[i].Ref != again[i].Ref {
			t.Fatal("unstable ref")
		}
	}
}

func TestTripDays(t *testing.T) {
	r := d(2026, 1, 3)
	tr := Trip{LeftOn: d(2026, 1, 1), ReturnedOn: &r}
	if tr.Days(d(2026, 5, 1)) != 3 {
		t.Error("days of a finished trip")
	}
	open := Trip{LeftOn: d(2026, 1, 1)}
	if open.Days(d(2026, 1, 10)) != 10 {
		t.Error("days of an open trip")
	}
}
