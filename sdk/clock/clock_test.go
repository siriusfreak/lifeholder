package clock

import (
	"testing"
	"time"
)

func TestFake(t *testing.T) {
	start := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	var c Clock = NewFake(start)
	if !c.Now().Equal(start) {
		t.Fatalf("Now = %v", c.Now())
	}
	f := c.(*Fake)
	if got := f.Advance(90 * time.Second); !got.Equal(start.Add(90 * time.Second)) {
		t.Fatalf("Advance = %v", got)
	}
	f.Set(start)
	if !f.Now().Equal(start) {
		t.Fatalf("Set: %v", f.Now())
	}
}

func TestSystem(t *testing.T) {
	before := time.Now()
	got := System{}.Now()
	if got.Before(before) {
		t.Fatalf("System.Now %v before %v", got, before)
	}
}

func TestDay(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		at   time.Time
		loc  *time.Location
		want time.Time
	}{
		// 00:30 in Berlin (CET, UTC+1) is still the day before in UTC.
		{"winter 00:30 Berlin", time.Date(2026, 1, 15, 23, 30, 0, 0, time.UTC), berlin, time.Date(2026, 1, 16, 0, 0, 0, 0, time.UTC)},
		// 00:30 in Berlin (CEST, UTC+2) on the first of a month.
		{"summer 00:30 Berlin", time.Date(2026, 6, 30, 22, 30, 0, 0, time.UTC), berlin, time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)},
		{"new year 00:30 Berlin", time.Date(2025, 12, 31, 23, 30, 0, 0, time.UTC), berlin, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)},
		{"midday", time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC), berlin, time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)},
		{"nil is UTC", time.Date(2026, 1, 15, 23, 30, 0, 0, time.UTC), nil, time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC)},
		{"zone of t is ignored", time.Date(2026, 1, 16, 0, 30, 0, 0, berlin), time.UTC, time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC)},
	} {
		if got := Day(c.at, c.loc); got != c.want {
			t.Errorf("%s: Day = %v, want %v", c.name, got, c.want)
		}
	}
}
