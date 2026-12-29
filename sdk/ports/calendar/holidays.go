package calendar

import (
	"time"
)

// Berlin is the household's time zone; days are Berlin days. It is the zone of the DE-BE region,
// the calendar of every installation from before regions, and the default of HOUSEHOLD_TZ; the
// module moves to the household's own zone with ADR 0005 §3 R-4b.
var Berlin = mustLoad("Europe/Berlin")

func mustLoad(name string) *time.Location {
	loc, err := time.LoadLocation(name)
	if err != nil {
		panic(err) // tzdata is in the image (Dockerfile) and in the Go distribution for tests
	}
	return loc
}

// Date is a civil day (midnight UTC stands for the date, independent of zones).
func Date(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

// DayOf is the Berlin date of an instant.
func DayOf(t time.Time) time.Time {
	b := t.In(Berlin)
	return Date(b.Year(), b.Month(), b.Day())
}
