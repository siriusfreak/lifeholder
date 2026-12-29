package region

import (
	"testing"
	"time"
)

func day(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestEaster(t *testing.T) {
	for year, want := range map[int]string{1990: "1990-04-15", 2000: "2000-04-23", 2008: "2008-03-23", 2011: "2011-04-24",
		2019: "2019-04-21", 2024: "2024-03-31", 2025: "2025-04-20", 2026: "2026-04-05", 2027: "2027-03-28", 2038: "2038-04-25"} {
		if got := Easter(year).Format(time.DateOnly); got != want {
			t.Errorf("Easter(%d) = %s, want %s", year, got, want)
		}
	}
	for year := 1900; year <= 2200; year++ {
		e := Easter(year)
		if e.Weekday() != time.Sunday || e.Before(time.Date(year, 3, 22, 0, 0, 0, 0, time.UTC)) || e.After(time.Date(year, 4, 25, 0, 0, 0, 0, time.UTC)) {
			t.Errorf("Easter(%d) = %s is no Sunday between 22 March and 25 April", year, e.Format(time.DateOnly))
		}
	}
}

func TestDay(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	// The day is taken in the instant's own zone: 00:30 in Berlin is the day before in UTC.
	if got := Day(time.Date(2026, 1, 16, 0, 30, 0, 0, berlin)); !got.Equal(day("2026-01-16")) || got.Location() != time.UTC {
		t.Errorf("Day = %v", got)
	}
}

func TestAddMonthsClamped(t *testing.T) {
	for _, c := range []struct {
		from string
		n    int
		want string
	}{{"2026-01-31", 1, "2026-02-28"}, {"2028-01-31", 1, "2028-02-29"}, {"2026-08-31", 3, "2026-11-30"},
		{"2026-12-15", 1, "2027-01-15"}, {"2026-03-31", -1, "2026-02-28"}, {"2026-05-15", 0, "2026-05-15"},
		{"2026-01-31", 25, "2028-02-29"}} {
		if got := AddMonthsClamped(day(c.from), c.n).Format(time.DateOnly); got != c.want {
			t.Errorf("AddMonthsClamped(%s, %d) = %s, want %s", c.from, c.n, got, c.want)
		}
	}
}

func TestAddDuration(t *testing.T) {
	for _, c := range []struct {
		from string
		l    Duration
		want string
	}{{"2026-01-31", Duration{Months: 1}, "2026-02-28"}, {"2026-01-31", Duration{Months: 1, Days: 1}, "2026-03-01"},
		{"2026-02-28", Duration{Weeks: 6}, "2026-04-11"}, {"2028-02-29", Duration{Years: 1}, "2029-02-28"},
		{"2026-11-19", Duration{}, "2026-11-19"}} {
		if got := AddDuration(day(c.from), c.l, AddMonthsClamped).Format(time.DateOnly); got != c.want {
			t.Errorf("AddDuration(%s, %+v) = %s, want %s", c.from, c.l, got, c.want)
		}
	}
}

func TestNames(t *testing.T) {
	if ForWork.String() != "work" || ForDeadline.String() != "deadline" || Purpose(9).String() != "unknown" {
		t.Error("Purpose.String")
	}
	for c, want := range map[Channel]string{ChannelPost: "post", ChannelRegistered: "registered",
		ChannelElectronic: "electronic", ChannelHanded: "handed", Channel(9): "unknown"} {
		if c.String() != want {
			t.Errorf("Channel(%d) = %s", c, c)
		}
	}
	h := Holiday{Work: false, Deadline: true}
	if h.Counts(ForWork) || !h.Counts(ForDeadline) {
		t.Error("Holiday.Counts")
	}
}

func TestNeutral(t *testing.T) {
	n := Neutral()
	if n.Code != NeutralCode || n.Calendar.Code() != NeutralCode || n.Country != "" || n.Calendar.Location() != time.UTC {
		t.Fatalf("Neutral() = %+v", n)
	}
	cal, rules := n.Calendar, n.Rules
	if cal.Holidays(2026) != nil || cal.IsHoliday(day("2026-12-25"), ForWork) {
		t.Error("the neutral calendar has holidays")
	}
	if !cal.IsWorkday(day("2026-12-25"), ForDeadline) || cal.IsWorkday(day("2026-12-26"), ForWork) {
		t.Error("the neutral calendar: Friday 25 December is a working day, Saturday is not")
	}
	if got := cal.NextWorkday(day("2026-12-26"), ForWork); !got.Equal(day("2026-12-28")) {
		t.Errorf("NextWorkday(Saturday) = %s", got.Format(time.DateOnly))
	}
	if got := rules.Roll(day("2026-11-01"), day("2026-11-28"), Term{}); !got.Equal(day("2026-11-30")) {
		t.Errorf("Roll(Saturday) = %s", got.Format(time.DateOnly))
	}
	if got := rules.Served(day("2026-11-19"), ChannelPost); !got.Equal(day("2026-11-19")) {
		t.Errorf("Served = %s, want the issue date", got.Format(time.DateOnly))
	}
	if got := rules.AddMonths(day("2026-01-31"), 1); !got.Equal(day("2026-02-28")) {
		t.Errorf("AddMonths = %s", got.Format(time.DateOnly))
	}
	if _, ok := rules.Appeal("de:einspruch", day("2026-11-19"), ChannelPost); ok || rules.AppealKinds() != nil {
		t.Error("the neutral region has appeal kinds")
	}
}
