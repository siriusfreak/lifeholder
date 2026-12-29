package calendar

import (
	"testing"
	"time"
)

// The classifier's holidays are the days off of the installation default region: DE-BE
// (region_test.go), so Berlin's, as the module's own list had them.
func TestHolidays(t *testing.T) {
	tests := []struct {
		date time.Time
		want string
	}{
		{Date(2026, time.April, 3), "Karfreitag"},
		{Date(2026, time.April, 6), "Ostermontag"},
		{Date(2026, time.May, 14), "Christi Himmelfahrt"},
		{Date(2026, time.May, 25), "Pfingstmontag"},
		{Date(2026, time.March, 8), "Internationaler Frauentag"},
		{Date(2025, time.April, 18), "Karfreitag"},
		{Date(2025, time.May, 8), "80. Jahrestag der Befreiung"},
		{Date(2025, time.October, 3), "Tag der Deutschen Einheit"},
		{Date(2024, time.March, 29), "Karfreitag"},
	}
	for _, tc := range tests {
		if got := daysOff(defaultCalendar(), tc.date.Year())[tc.date]; got != tc.want {
			t.Errorf("%s = %q, want %q", tc.date.Format(time.DateOnly), got, tc.want)
		}
	}
	if n := len(daysOff(defaultCalendar(), 2026)); n != 10 {
		t.Errorf("2026 has %d holidays, want 10", n)
	}
	if _, ok := daysOff(defaultCalendar(), 2026)[Date(2026, time.May, 8)]; ok {
		t.Error("8 May is a holiday only in 2020 and 2025")
	}
	if got := daysOff(defaultCalendar(), 2008)[Date(2008, time.May, 1)]; got != "Christi Himmelfahrt" {
		t.Errorf("1 May 2008 = %q: two holidays on one day keep the later one's name", got)
	}
}

func TestKeywordKind(t *testing.T) {
	tests := []struct {
		title string
		want  Kind
	}{
		{"Homeoffice", KindHomeOffice},
		{"Home Office", KindHomeOffice},
		{"HO", KindHomeOffice},
		{"WFH Friday", KindHomeOffice},
		{"Büro", KindOffice},
		{"Office day", KindOffice},
		{"HO morning, office afternoon", KindOffice},
		{"Urlaub Mallorca", KindVacation},
		{"OOO", KindVacation},
		{"Out of office", KindVacation},
		{"Отпуск", KindVacation},
		{"krank", KindSick},
		{"AU", KindSick},
		{"Dienstreise München", KindBusinessTrip},
		{"Командировка", KindBusinessTrip},
		{"Holland trip", ""},
		{"Hochzeit", ""},
		{"", ""},
	}
	for _, tc := range tests {
		if got := keywordKind(tc.title); got != tc.want {
			t.Errorf("%q = %q, want %q", tc.title, got, tc.want)
		}
	}
}

func TestClassify(t *testing.T) {
	tue := Date(2026, time.November, 17)
	thu := Date(2026, time.November, 19)
	fri := Date(2026, time.November, 20)
	sat := Date(2026, time.November, 21)
	holiday := Date(2026, time.October, 3) // a Saturday in 2026, so use Christmas below too
	christmas := Date(2026, time.December, 25)
	allDay := func(summary string, from time.Time, days int) Event {
		return Event{Summary: summary, AllDay: true, StartDate: from, EndDate: from.AddDate(0, 0, days), EventType: "default"}
	}
	timed := func(summary string, day time.Time) Event {
		at := day.Add(9 * time.Hour)
		end := at.Add(8 * time.Hour)
		return Event{Summary: summary, StartDate: day, EndDate: day.AddDate(0, 0, 1), StartAt: &at, EndAt: &end, EventType: "default"}
	}
	sick := KindSick
	tests := []struct {
		name     string
		date     time.Time
		evs      []Event
		override *Kind
		want     Kind
		source   Source
	}{
		{"default office weekday", tue, nil, nil, KindOffice, SourceDefault},
		{"default home weekday", fri, nil, nil, KindHomeOffice, SourceDefault},
		{"weekend", sat, []Event{allDay("Büro", sat, 1)}, nil, KindWeekend, SourceRule},
		{"public holiday on a weekday", christmas, nil, nil, KindHoliday, SourceRule},
		{"public holiday on a weekend stays weekend", holiday, nil, nil, KindWeekend, SourceRule},
		{"all-day home office on an office day", tue, []Event{allDay("Homeoffice", tue, 1)}, nil, KindHomeOffice, SourceCalendar},
		{"all-day office on a home day", fri, []Event{allDay("Büro", fri, 1)}, nil, KindOffice, SourceCalendar},
		{"timed events say nothing", fri, []Event{timed("Office hours with team", fri)}, nil, KindHomeOffice, SourceDefault},
		{"multi-day vacation covers the day", thu, []Event{allDay("Urlaub", tue, 5)}, nil, KindVacation, SourceCalendar},
		{"vacation ended the day before (exclusive end)", thu, []Event{allDay("Urlaub", tue, 2)}, nil, KindOffice, SourceDefault},
		{"sick beats office", tue, []Event{allDay("Büro", tue, 1), allDay("krank", tue, 1)}, nil, KindSick, SourceCalendar},
		{"office beats home office", fri, []Event{allDay("HO", fri, 1), allDay("Büro", fri, 1)}, nil, KindOffice, SourceCalendar},
		{"working location home", tue, []Event{{EventType: "workingLocation", WorkingLocation: "homeOffice", StartDate: tue, EndDate: tue.AddDate(0, 0, 1)}}, nil, KindHomeOffice, SourceCalendar},
		{"working location office", fri, []Event{{EventType: "workingLocation", WorkingLocation: "officeLocation", StartDate: fri, EndDate: fri.AddDate(0, 0, 1)}}, nil, KindOffice, SourceCalendar},
		{"out of office event", tue, []Event{{EventType: "outOfOffice", Summary: "Abwesend", StartDate: tue, EndDate: tue.AddDate(0, 0, 1)}}, nil, KindVacation, SourceCalendar},
		{"out of office saying sick", tue, []Event{{EventType: "outOfOffice", Summary: "krank", StartDate: tue, EndDate: tue.AddDate(0, 0, 1)}}, nil, KindSick, SourceCalendar},
		{"business trip", thu, []Event{allDay("Dienstreise Hamburg", thu, 2)}, nil, KindBusinessTrip, SourceCalendar},
		{"cancelled event ignored", tue, []Event{{Status: "cancelled", Summary: "Urlaub", AllDay: true, StartDate: tue, EndDate: tue.AddDate(0, 0, 1)}}, nil, KindOffice, SourceDefault},
		{"correction wins over everything", christmas, []Event{allDay("Urlaub", christmas, 1)}, &sick, KindSick, SourceUser},
	}
	c := NewClassifier([]time.Weekday{time.Tuesday, time.Thursday})
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := c.Classify(tc.date, tc.evs, tc.override)
			if got.Kind != tc.want || got.Source != tc.source || !got.Date.Equal(tc.date) {
				t.Fatalf("got %+v, want %s/%s", got, tc.want, tc.source)
			}
		})
	}
	if d := c.Classify(christmas, nil, nil); d.Reason != "1. Weihnachtstag" {
		t.Errorf("holiday reason = %q", d.Reason)
	}
}
