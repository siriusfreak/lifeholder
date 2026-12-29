package region

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	port "github.com/siriusfreak/lifeholder/sdk/region"
)

// The parity test of ADR 0005 §3: the DE-BE region equals the calendar every installation had
// before regions. Its reference is recorded vectors (testdata/parity), what tasks/port/frist and
// calendar.BerlinHolidays computed, recorded from frozen copies of their code before both were
// deleted (R-5; the copies and the test that the vectors are their output are parity_legacy_test.go
// in the history):
//
//   - holidays.tsv: every Berlin public holiday from 1990 to 2100 with the name the old calendar
//     showed; a working day is a weekday that is none of them;
//   - appeals.tsv: for every issue day from 2020 to 2035, the Bekanntgabe and the last day of an
//     Einspruch or Widerspruch;
//   - months.tsv: month addition from the 1st, the 15th and the 28th to the last day of every month
//     of four years.
//
// The vectors never change: a difference is a change for every household in Berlin.

// knownAdditions are Berlin holidays the legacy calendar lacked. Each must fall on a weekend, so
// that no working day and no deadline changes.
var knownAdditions = map[time.Time]string{
	time.Date(2028, time.June, 17, 0, 0, 0, 0, time.UTC): "75. Jahrestag des Aufstandes vom 17. Juni 1953",
}

// readVectors returns the rows of testdata/parity/name: tab-separated, fields wide, without the
// comment lines (#).
func readVectors(t *testing.T, name string, fields int) [][]string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "parity", name))
	if err != nil {
		t.Fatal(err)
	}
	var rows [][]string
	for i, line := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
		if strings.HasPrefix(line, "#") {
			continue
		}
		row := strings.Split(line, "\t")
		if len(row) != fields {
			t.Fatalf("%s:%d: %d fields, want %d", name, i+1, len(row), fields)
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		t.Fatalf("%s: no vectors", name)
	}
	return rows
}

func vectorDay(t *testing.T, name, s string) time.Time {
	t.Helper()
	d, err := time.Parse(time.DateOnly, s)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return d
}

// legacyHolidays are the recorded holidays by day.
func legacyHolidays(t *testing.T) map[time.Time]string {
	t.Helper()
	out := map[time.Time]string{}
	for _, row := range readVectors(t, "holidays.tsv", 2) {
		d := vectorDay(t, "holidays.tsv", row[0])
		if _, dup := out[d]; dup || row[1] == "" {
			t.Fatalf("holidays.tsv: %s listed twice or without a name", row[0])
		}
		out[d] = row[1]
	}
	for year := 1990; year <= 2100; year++ {
		n := 0
		for d := range out {
			if d.Year() == year {
				n++
			}
		}
		if n < 8 { // nine before Frauentag (2019), one fewer when Christi Himmelfahrt is 1 May
			t.Fatalf("holidays.tsv: %d has %d holidays; Berlin has at least eight every year", year, n)
		}
	}
	return out
}

func TestParityDays(t *testing.T) {
	cal := Berlin().Calendar
	old := legacyHolidays(t)
	isWorkday := func(d time.Time) bool {
		_, holiday := old[d]
		wd := d.Weekday()
		return wd != time.Saturday && wd != time.Sunday && !holiday
	}
	nextWorkday := func(d time.Time) time.Time {
		for !isWorkday(d) {
			d = d.AddDate(0, 0, 1)
		}
		return d
	}
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[time.Time]bool{}
	for d := time.Date(1990, 1, 1, 0, 0, 0, 0, time.UTC); d.Year() <= 2100; d = d.AddDate(0, 0, 1) {
		// The day of an instant is taken in its own zone, as frist.Day did: 23:30 in Berlin is
		// still that day there.
		late := time.Date(d.Year(), d.Month(), d.Day(), 23, 30, 0, 0, berlin)
		_, want := old[d]
		for _, p := range []port.Purpose{port.ForWork, port.ForDeadline} {
			if got := cal.IsHoliday(d, p); got != want {
				if name, ok := knownAdditions[d]; ok && got {
					seen[d] = true
					if wd := d.Weekday(); wd != time.Saturday && wd != time.Sunday {
						t.Errorf("%s (%s) is a known addition on a working day", d.Format(time.DateOnly), name)
					}
				} else {
					t.Errorf("IsHoliday(%s, %s) = %v, recorded %v", d.Format(time.DateOnly), p, got, want)
				}
			}
			if got, want := cal.IsWorkday(d, p), isWorkday(d); got != want {
				t.Errorf("IsWorkday(%s, %s) = %v, recorded %v", d.Format(time.DateOnly), p, got, want)
			}
			want := nextWorkday(d)
			if got := cal.NextWorkday(d, p); !got.Equal(want) {
				t.Errorf("NextWorkday(%s, %s) = %s, recorded %s", d.Format(time.DateOnly), p, got.Format(time.DateOnly), want.Format(time.DateOnly))
			}
			if got := cal.NextWorkday(late, p); !got.Equal(want) {
				t.Errorf("NextWorkday(%v, %s) = %s, recorded %s", late, p, got.Format(time.DateOnly), want.Format(time.DateOnly))
			}
		}
	}
	for d, name := range knownAdditions {
		if !seen[d] {
			t.Errorf("known addition %s (%s) is not in the DE-BE calendar, or the recorded one has it", d.Format(time.DateOnly), name)
		}
	}
}

// TestParityBerlinHolidays: the days off of DE-BE, named as calendar.BerlinHolidays named them
// (two on one date keep the later one, as its map literal did: 1 May 2008 was also Christi
// Himmelfahrt).
func TestParityBerlinHolidays(t *testing.T) {
	cal := Berlin().Calendar
	want := legacyHolidays(t)
	for d, name := range knownAdditions {
		want[d] = name
	}
	got := map[time.Time]string{}
	for year := 1990; year <= 2100; year++ {
		for _, h := range cal.Holidays(year) {
			if h.Work {
				got[h.Date] = h.Name
			}
		}
	}
	if len(got) != len(want) {
		t.Errorf("%d holidays from 1990 to 2100, recorded %d", len(got), len(want))
	}
	for d, name := range want {
		if got[d] != name {
			t.Errorf("%s: %q, recorded %q", d.Format(time.DateOnly), got[d], name)
		}
	}
}

// TestParityIssueDays: for every issue day from 2020 to 2035, Served by post and Appeal of both
// kinds equal the recorded Bekanntgabe and Rechtsbehelfsfrist.
func TestParityIssueDays(t *testing.T) {
	rules := Berlin().Rules
	next := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, row := range readVectors(t, "appeals.tsv", 3) {
		d := vectorDay(t, "appeals.tsv", row[0])
		if !d.Equal(next) {
			t.Fatalf("appeals.tsv: %s follows %s; every issue day is recorded", row[0], next.AddDate(0, 0, -1).Format(time.DateOnly))
		}
		next = d.AddDate(0, 0, 1)
		wantB, wantF := vectorDay(t, "appeals.tsv", row[1]), vectorDay(t, "appeals.tsv", row[2])
		if got := rules.Served(d, port.ChannelPost); !got.Equal(wantB) {
			t.Errorf("Served(%s) = %s, recorded %s", row[0], got.Format(time.DateOnly), row[1])
		}
		for _, kind := range []port.AppealKind{Einspruch, Widerspruch} {
			got, ok := rules.Appeal(kind, d, port.ChannelPost)
			if !ok || !got.Served.Equal(wantB) || !got.Due.Equal(wantF) {
				t.Errorf("Appeal(%s, %s) = %s/%s %v, recorded %s/%s", kind, row[0],
					got.Served.Format(time.DateOnly), got.Due.Format(time.DateOnly), ok, row[1], row[2])
			}
		}
	}
	if want := time.Date(2036, 1, 1, 0, 0, 0, 0, time.UTC); !next.Equal(want) {
		t.Errorf("appeals.tsv ends on %s, want 2035-12-31", next.AddDate(0, 0, -1).Format(time.DateOnly))
	}
}

// TestParityMonths: AddMonths equals the recorded month addition.
func TestParityMonths(t *testing.T) {
	rules := Berlin().Rules
	rows := readVectors(t, "months.tsv", 11)
	var ns []int
	for _, s := range rows[0][1:] {
		n, err := strconv.Atoi(s)
		if err != nil {
			t.Fatalf("months.tsv: header %q: %v", s, err)
		}
		ns = append(ns, n)
	}
	for _, row := range rows[1:] {
		d := vectorDay(t, "months.tsv", row[0])
		for i, n := range ns {
			if got := rules.AddMonths(d, n); !got.Equal(vectorDay(t, "months.tsv", row[i+1])) {
				t.Errorf("AddMonths(%s, %d) = %s, recorded %s", row[0], n, got.Format(time.DateOnly), row[i+1])
			}
		}
	}
	if len(rows) < 200 {
		t.Errorf("months.tsv has %d days", len(rows)-1)
	}
}
