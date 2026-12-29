package calendar

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

func TestClassifyRules(t *testing.T) {
	tue := Date(2026, time.November, 17)
	fri := Date(2026, time.November, 20)
	sat := Date(2026, time.November, 21)
	allDay := func(summary string, from time.Time, days int) Event {
		return Event{Summary: summary, AllDay: true, StartDate: from, EndDate: from.AddDate(0, 0, days), EventType: "default"}
	}
	timed := func(summary, location string, day time.Time, hour, hours int) Event {
		at := day.Add(time.Duration(hour) * time.Hour)
		end := at.Add(time.Duration(hours) * time.Hour)
		return Event{Summary: summary, Location: location, StartDate: day, EndDate: day.AddDate(0, 0, 1), StartAt: &at,
			EndAt: &end, EventType: "default"}
	}
	tests := []struct {
		name     string
		date     time.Time
		evs      []Event
		noOther  bool
		want     Kind
		home     bool
		conflict string
	}{
		{"meeting at the office address on a home day", fri,
			[]Event{timed("Team sync", "Musterfirma GmbH, Friedrichstraße 123, 10117 Berlin", fri, 9, 1)}, false, KindOffice, false, ""},
		{"address spelled Str.", fri, []Event{timed("Workshop", "Friedrichstr. 123", fri, 9, 2)}, false, KindOffice, false, ""},
		{"another house number is not the office", fri, []Event{timed("Arzt", "Friedrichstraße 12", fri, 9, 1)}, false, KindHomeOffice, true, ""},
		{"office plus home office marker: office, no Tagespauschale", fri,
			[]Event{allDay("Homeoffice", fri, 1), timed("Workshop", "Friedrichstraße 123", fri, 14, 2)}, false, KindOffice, false, ConflictOfficeHome},
		{"office plus home office without another workplace: both", fri,
			[]Event{allDay("Homeoffice", fri, 1), timed("Workshop", "Friedrichstraße 123", fri, 14, 2)}, true, KindOffice, true, ConflictOfficeHome},
		{"short client visit on a home-office day stays home office", tue,
			[]Event{allDay("HO", tue, 1), timed("Kundentermin Siemens", "Siemensdamm 50", tue, 10, 2)}, false, KindHomeOffice, true, ConflictTripHome},
		{"long appointment away makes it a trip", tue,
			[]Event{allDay("HO", tue, 1), timed("Kundentermin Leipzig", "", tue, 7, 9)}, false, KindBusinessTrip, false, ConflictTripHome},
		{"all-day trip with home office marker: trip", tue,
			[]Event{allDay("HO", tue, 1), allDay("Dienstreise München", tue, 1)}, false, KindBusinessTrip, false, ConflictTripHome},
		{"all-day trip without another workplace keeps the Tagespauschale", tue,
			[]Event{allDay("HO", tue, 1), allDay("Dienstreise München", tue, 1)}, true, KindBusinessTrip, true, ConflictTripHome},
		// Review: a timed appointment adds time away and does not mark the day by itself.
		{"short client visit on a default office day stays office", tue, []Event{timed("Kundenbesuch", "", tue, 9, 3)}, false, KindOffice, false, ""},
		{"one-hour appointment on a default home day stays home office", fri,
			[]Event{timed("Kundentermin (Teams)", "", fri, 10, 1)}, false, KindHomeOffice, true, ""},
		{"half a day away on a default office day is a trip", tue, []Event{timed("Kundenbesuch Potsdam", "", tue, 9, 5)}, false, KindBusinessTrip, false, ""},
		{"half a day away on a default home day is a trip", fri, []Event{timed("Kundentermin", "", fri, 9, 5)}, false, KindBusinessTrip, false, ""},
		{"office marker plus a long appointment stays office", tue,
			[]Event{timed("Planung", "Friedrichstraße 123", tue, 8, 1), timed("Kundentermin", "", tue, 10, 6)}, false, KindOffice, false, ""},
		{"home office, office visit and a short appointment: office, no Tagespauschale", fri,
			[]Event{allDay("HO", fri, 1), timed("Workshop", "Friedrichstraße 123", fri, 9, 2), timed("Kundentermin", "", fri, 14, 1)},
			false, KindOffice, false, ConflictOfficeHome},
		{"timed office keyword says nothing", fri, []Event{timed("Office hours", "", fri, 9, 1)}, false, KindHomeOffice, true, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := NewClassifier([]time.Weekday{time.Tuesday})
			c.OfficeAddress, c.NoOtherWorkplace = "Friedrichstraße 123, 10117 Berlin", tc.noOther
			got := c.Classify(tc.date, tc.evs, nil)
			if got.Kind != tc.want || got.HomeOffice != tc.home || got.Conflict != tc.conflict {
				t.Fatalf("got %+v, want %s home=%v conflict=%q", got, tc.want, tc.home, tc.conflict)
			}
		})
	}
	c := NewClassifier(nil)

	// Only more than 8 hours away counts for Verpflegungsmehraufwand; a one-day appointment does
	// not go on overnight.
	if d := c.Classify(fri, []Event{timed("Kundentermin", "", fri, 9, 5)}, nil); d.Away {
		t.Errorf("5 hours away = %+v", d)
	}
	if d := c.Classify(fri, []Event{timed("Kundentermin Leipzig", "", fri, 7, 9)}, nil); !d.Away || d.Continues {
		t.Errorf("9 hours away = %+v", d)
	}
	// A timed trip over the weekend covers it (review: it was split at the weekend).
	fri8 := fri.Add(8 * time.Hour)
	mon18 := fri.AddDate(0, 0, 3).Add(18 * time.Hour)
	multi := Event{Summary: "Dienstreise Wien", StartDate: fri, EndDate: fri.AddDate(0, 0, 4), StartAt: &fri8, EndAt: &mon18, EventType: "default"}
	for i := range 4 {
		d := c.Classify(fri.AddDate(0, 0, i), []Event{multi}, nil)
		if !d.Away || d.Continues != (i < 3) {
			t.Errorf("timed trip day %d = %+v", i, d)
		}
	}
	// The person's own trip record is a trip day (review: it was left out of the trips).
	tripKind := KindBusinessTrip
	if d := c.Classify(fri, nil, &tripKind); !d.Away || !d.Continues || d.HomeOffice {
		t.Errorf("recorded trip = %+v", d)
	}

	trip := allDay("Dienstreise Hamburg", fri, 3)
	if d := c.Classify(sat, []Event{trip}, nil); d.Kind != KindWeekend || !d.Away {
		t.Errorf("weekend inside a trip = %+v", d)
	}
	if d := c.Classify(sat, nil, nil); d.Away {
		t.Errorf("plain weekend away")
	}
	home := KindHomeOffice
	if d := c.Classify(fri, nil, &home); !d.HomeOffice || d.Source != SourceUser {
		t.Errorf("correction to home office = %+v", d)
	}
	if normalizeAddress("Karl-Marx-Straße 5") != "karl marx str 5" {
		t.Errorf("normalize = %q", normalizeAddress("Karl-Marx-Straße 5"))
	}
	c.OfficeAddress = "B"
	if c.atOffice("B 96") {
		t.Errorf("a too short address must not match")
	}
	// Review: an address without a street and house number matched every event in the city.
	c.OfficeAddress = "Berlin"
	if c.atOffice("Restaurant X, Torstr. 1, Berlin") {
		t.Errorf("a city alone must not match")
	}
	c.OfficeAddress = "10117 Berlin, Friedrichstr. 123"
	if !c.atOffice("Friedrichstraße 123, Berlin") || c.atOffice("Torstraße 1, 10117 Berlin") {
		t.Errorf("postcode first: street part not used")
	}
	for addr, want := range map[string]bool{"": true, "Berlin": false, "10117 Berlin": false,
		"Musterfirma GmbH, Friedrichstraße 123, 10117 Berlin": true, "Friedrichstr. 123": true} {
		if ValidOfficeAddress(addr) != want {
			t.Errorf("ValidOfficeAddress(%q) != %v", addr, want)
		}
	}
}

func timedEvent(id, summary, location, start, end string) map[string]any {
	return map[string]any{"id": id, "status": "confirmed", "summary": summary, "location": location, "eventType": "default",
		"start": map[string]any{"dateTime": start}, "end": map[string]any{"dateTime": end}}
}

func TestWorkdayLogFilled(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.SaveSettings(ctx, f.hh.A, SettingsInput{Enabled: true, OfficeDays: tueThu,
		CommuteKm: decimal.RequireFromString("15"), OfficeAddress: "  Friedrichstraße 123,   Berlin "}); err != nil {
		t.Fatal(err)
	}
	if st, err := f.svc.Settings(ctx, f.hh.A); err != nil || st.OfficeAddress != "Friedrichstraße 123, Berlin" || st.NoOtherWorkplace {
		t.Fatalf("settings = %+v %v", st, err)
	}
	f.cal.add(allDayEvent("ho", "HO", "2026-11-17", "2026-11-18"))
	f.cal.add(timedEvent("ws", "Workshop", "Friedrichstr. 123", "2026-11-17T14:00:00+01:00", "2026-11-17T16:00:00+01:00"))
	f.cal.add(timedEvent("meet", "Planung", "Friedrichstraße 123", "2026-11-13T10:00:00+01:00", "2026-11-13T11:00:00+01:00"))
	f.cal.add(allDayEvent("trip", "Dienstreise Hamburg", "2026-11-05", "2026-11-10")) // Thu–Mon
	// Long appointments on three consecutive days, home every night: three one-day trips.
	for i, d := range []string{"2026-10-12", "2026-10-13", "2026-10-14"} {
		f.cal.add(timedEvent(fmt.Sprintf("kd%d", i), "Kundentermin Leipzig", "", d+"T07:00:00+02:00", d+"T17:00:00+02:00"))
	}
	if _, err := f.svc.Sync(ctx, f.hh.A); err != nil {
		t.Fatal(err)
	}
	log, err := f.svc.Log(ctx, f.hh.A, Date(2024, 1, 1), Date(2027, 1, 1))
	if err != nil {
		t.Fatal(err)
	}
	byDay := map[time.Time]LogEntry{}
	for _, e := range log {
		byDay[e.Day] = e
	}
	// Two full years back and this year up to today, weekdays only.
	if _, ok := byDay[Date(2024, 1, 2)]; !ok {
		t.Errorf("log does not start in 2024: first = %+v", log[0])
	}
	if _, ok := byDay[Date(2026, 11, 21)]; ok {
		t.Errorf("weekend or future day in the log")
	}
	if e := byDay[Date(2026, 11, 20)]; e.Kind != KindHomeOffice || e.Source != SourceDefault || !e.HomeOffice {
		t.Errorf("today = %+v", e)
	}
	if e := byDay[Date(2026, 11, 17)]; e.Kind != KindOffice || e.Conflict != ConflictOfficeHome || e.HomeOffice {
		t.Errorf("conflict day = %+v", e)
	}
	if e := byDay[Date(2026, 11, 13)]; e.Kind != KindOffice || e.Source != SourceCalendar {
		t.Errorf("office address day = %+v", e)
	}
	if e := byDay[Date(2026, 1, 1)]; e.Kind != KindHoliday || e.Source != SourceRule {
		t.Errorf("holiday = %+v", e)
	}

	// A correction replaces the derived row; resetting it brings the calendar back.
	if _, err := f.svc.SetDay(ctx, f.hh.A, Date(2026, 11, 17), ptr(KindHomeOffice)); err != nil {
		t.Fatal(err)
	}
	// A sync with changes rewrites the log but keeps the correction.
	f.cal.add(allDayEvent("vac", "Urlaub", "2026-11-18", "2026-11-19"))
	if _, err := f.svc.Sync(ctx, f.hh.A); err != nil {
		t.Fatal(err)
	}
	log, _ = f.svc.Log(ctx, f.hh.A, Date(2026, 11, 17), Date(2026, 11, 19))
	if len(log) != 2 || log[0].Source != SourceUser || !log[0].HomeOffice || log[1].Kind != KindVacation {
		t.Errorf("after correction and sync = %+v", log)
	}
	if _, err := f.svc.SetDay(ctx, f.hh.A, Date(2026, 11, 17), nil); err != nil {
		t.Fatal(err)
	}
	log, _ = f.svc.Log(ctx, f.hh.A, Date(2026, 11, 17), Date(2026, 11, 18))
	if len(log) != 1 || log[0].Source != SourceCalendar || log[0].Conflict != ConflictOfficeHome {
		t.Errorf("after reset = %+v", log)
	}

	stats, _, err := f.svc.Workdays(ctx, f.hh.A, 2026)
	if err != nil {
		t.Fatal(err)
	}
	if stats.ConflictDays != 1 || len(stats.Trips) != 4 || stats.Trips[3].Days() != 5 ||
		!stats.Trips[3].From.Equal(Date(2026, 11, 5)) || stats.BusinessTripDays != 6 {
		t.Errorf("stats = conflicts %d trips %+v trip days %d", stats.ConflictDays, stats.Trips, stats.BusinessTripDays)
	}
	for _, tr := range stats.Trips[:3] {
		if tr.Days() != 1 {
			t.Errorf("appointment trip = %+v", tr)
		}
	}
	// Recorded trips on consecutive days are one trip.
	for _, d := range []time.Time{Date(2026, 10, 20), Date(2026, 10, 21)} {
		if _, err := f.svc.SetDay(ctx, f.hh.A, d, ptr(KindBusinessTrip)); err != nil {
			t.Fatal(err)
		}
	}
	stats, _, _ = f.svc.Workdays(ctx, f.hh.A, 2026)
	if len(stats.Trips) != 5 || stats.Trips[3].Days() != 2 || !stats.Trips[3].From.Equal(Date(2026, 10, 20)) {
		t.Errorf("recorded trips = %+v", stats.Trips)
	}
	for _, d := range []time.Time{Date(2026, 10, 20), Date(2026, 10, 21)} {
		if _, err := f.svc.SetDay(ctx, f.hh.A, d, nil); err != nil {
			t.Fatal(err)
		}
	}
	stats, _, _ = f.svc.Workdays(ctx, f.hh.A, 2026)
	home := stats.HomeOfficeDays

	// Without another workplace the office day with home office also earns the Tagespauschale.
	if _, err := f.svc.SaveSettings(ctx, f.hh.A, SettingsInput{Enabled: true, OfficeDays: tueThu,
		CommuteKm: decimal.RequireFromString("15"), OfficeAddress: "Friedrichstraße 123", NoOtherWorkplace: true}); err != nil {
		t.Fatal(err)
	}
	stats, _, _ = f.svc.Workdays(ctx, f.hh.A, 2026)
	if stats.HomeOfficeDays != home+1 || !stats.NoOtherWorkplace {
		t.Errorf("home days %d → %d", home, stats.HomeOfficeDays)
	}
	log, _ = f.svc.Log(ctx, f.hh.A, Date(2026, 11, 17), Date(2026, 11, 18))
	if len(log) != 1 || !log[0].HomeOffice {
		t.Errorf("log after settings = %+v", log)
	}

	// The spouse's log stays empty and private.
	if l, err := f.svc.Log(ctx, f.hh.B, Date(2024, 1, 1), Date(2027, 1, 1)); err != nil || len(l) != 0 {
		t.Errorf("spouse log = %d %v", len(l), err)
	}
	long := make([]byte, MaxOfficeAddress+1)
	for i := range long {
		long[i] = 'a'
	}
	if _, err := f.svc.SaveSettings(ctx, f.hh.A, SettingsInput{OfficeAddress: string(long)}); err == nil {
		t.Errorf("long address accepted")
	}
	if _, err := f.svc.SaveSettings(ctx, f.hh.A, SettingsInput{OfficeAddress: "Berlin"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("address without street = %v", err)
	}
}
