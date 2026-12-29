package clock

import (
	"time"

	"github.com/siriusfreak/lifeholder/sdk/apperr"
)

// Layouts of the API's calendar values: lifeholder.common.v1 iso_date and iso_month.
const (
	DateLayout  = "2006-01-02"
	MonthLayout = "2006-01"
)

// Rule ids of the date errors, the same as the proto rules' (rules.proto), so the web app shows
// one message whether the rule or the converter caught it.
const (
	RuleISODate  = "lifeholder.iso_date"
	RuleISOMonth = "lifeholder.iso_month"
	RuleRequired = "required"
)

// ParseDate reads an API day YYYY-MM-DD as midnight UTC, the form Day returns and a DATE column
// scans to. It rejects what the proto rule lets through by shape only: days that do not exist
// (2026-02-30). An empty string is a required-field error; use ParseOptionalDate for optional
// fields. Errors are apperr.FieldError without a path; add it with apperr.Under.
func ParseDate(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, apperr.Field("", RuleRequired, "a date is required")
	}
	// time.Parse checks the day against the month (and leap years) and needs two digits each.
	t, err := time.Parse(DateLayout, s)
	if err != nil || len(s) != len(DateLayout) {
		return time.Time{}, apperr.Field("", RuleISODate, "must be a date YYYY-MM-DD")
	}
	return t, nil
}

// ParseOptionalDate is ParseDate for an optional field: "" is nil.
func ParseOptionalDate(s string) (*time.Time, error) {
	if s == "" {
		return nil, nil
	}
	t, err := ParseDate(s)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// FormatDate writes the day of d for the API. d is a day value (Day, a DATE column), so its own
// calendar date is written, whatever its location; for an instant, take Day(t, loc) first.
func FormatDate(d time.Time) string { return d.Format(DateLayout) }

// FormatOptionalDate is FormatDate for an optional value: nil is "".
func FormatOptionalDate(d *time.Time) string {
	if d == nil {
		return ""
	}
	return FormatDate(*d)
}

// ParseMonth reads an API month YYYY-MM as midnight UTC of its first day.
func ParseMonth(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, apperr.Field("", RuleRequired, "a month is required")
	}
	t, err := time.Parse(MonthLayout, s)
	if err != nil || len(s) != len(MonthLayout) {
		return time.Time{}, apperr.Field("", RuleISOMonth, "must be a month YYYY-MM")
	}
	return t, nil
}

// FormatMonth writes the month of d (a day value) for the API.
func FormatMonth(d time.Time) string { return d.Format(MonthLayout) }

// ParseDateRange reads the bounds of a lifeholder.common.v1.DateRange: an empty bound is nil, and
// from may not be after to. Errors carry the bound's field ("from", "to").
func ParseDateRange(from, to string) (*time.Time, *time.Time, error) {
	f, err := ParseOptionalDate(from)
	if err != nil {
		return nil, nil, apperr.Under("from", err)
	}
	u, err := ParseOptionalDate(to)
	if err != nil {
		return nil, nil, apperr.Under("to", err)
	}
	if f != nil && u != nil && f.After(*u) {
		return nil, nil, apperr.Field("", "lifeholder.date_range.order", "from must not be after to")
	}
	return f, u, nil
}
