package clock

import (
	"errors"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/sdk/apperr"
)

func rule(t *testing.T, err error) string {
	t.Helper()
	var fe *apperr.FieldError
	if !errors.As(err, &fe) {
		t.Fatalf("not a field error: %v", err)
	}
	if fe.Field != "" {
		return fe.Field + ":" + fe.RuleID
	}
	return fe.RuleID
}

func TestParseDate(t *testing.T) {
	for s, want := range map[string]time.Time{
		"2026-01-31": time.Date(2026, 1, 31, 0, 0, 0, 0, time.UTC),
		"2024-02-29": time.Date(2024, 2, 29, 0, 0, 0, 0, time.UTC),
	} {
		got, err := ParseDate(s)
		if err != nil || !got.Equal(want) || got.Location() != time.UTC {
			t.Errorf("ParseDate(%s) = %v, %v", s, got, err)
		}
		if FormatDate(got) != s {
			t.Errorf("FormatDate(ParseDate(%s)) = %s", s, FormatDate(got))
		}
	}
	for _, s := range []string{"2026-02-30", "2025-02-29", "2026-04-31", "2026-1-31", "2026-13-01", "26-01-01",
		"2026-01-01T00:00:00Z", " 2026-01-01", "2026-01-01 "} {
		if _, err := ParseDate(s); err == nil || rule(t, err) != RuleISODate {
			t.Errorf("ParseDate(%q) = %v, want %s", s, err, RuleISODate)
		}
	}
	if _, err := ParseDate(""); rule(t, err) != RuleRequired {
		t.Errorf("ParseDate(\"\") = %v", err)
	}
	if d, err := ParseOptionalDate(""); d != nil || err != nil {
		t.Errorf("ParseOptionalDate(\"\") = %v, %v", d, err)
	}
	if d, err := ParseOptionalDate("2026-03-01"); err != nil || FormatOptionalDate(d) != "2026-03-01" {
		t.Errorf("ParseOptionalDate = %v, %v", d, err)
	}
	if FormatOptionalDate(nil) != "" {
		t.Error("FormatOptionalDate(nil) is not empty")
	}
}

// A day from Day in the household's zone formats as that zone's date, not the UTC one.
func TestFormatDateOfDay(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip(err)
	}
	instant := time.Date(2026, 11, 27, 23, 30, 0, 0, time.UTC) // 00:30 on the 28th in Berlin
	if got := FormatDate(Day(instant, berlin)); got != "2026-11-28" {
		t.Errorf("FormatDate(Day) = %s", got)
	}
}

func TestParseMonth(t *testing.T) {
	m, err := ParseMonth("2026-11")
	if err != nil || !m.Equal(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)) || FormatMonth(m) != "2026-11" {
		t.Errorf("ParseMonth = %v, %v", m, err)
	}
	for _, s := range []string{"2026-13", "2026-1", "2026-11-01", "202611"} {
		if _, err := ParseMonth(s); err == nil || rule(t, err) != RuleISOMonth {
			t.Errorf("ParseMonth(%q) = %v", s, err)
		}
	}
	if _, err := ParseMonth(""); rule(t, err) != RuleRequired {
		t.Errorf("ParseMonth(\"\") = %v", err)
	}
}

func TestParseDateRange(t *testing.T) {
	f, u, err := ParseDateRange("2026-01-01", "2026-01-31")
	if err != nil || FormatDate(*f) != "2026-01-01" || FormatDate(*u) != "2026-01-31" {
		t.Errorf("ParseDateRange = %v, %v, %v", f, u, err)
	}
	if f, u, err := ParseDateRange("", ""); f != nil || u != nil || err != nil {
		t.Errorf("open range = %v, %v, %v", f, u, err)
	}
	if _, _, err := ParseDateRange("2026-02-01", "2026-01-31"); rule(t, err) != "lifeholder.date_range.order" {
		t.Errorf("reversed range = %v", err)
	}
	if _, _, err := ParseDateRange("2026-02-30", ""); rule(t, err) != "from:"+RuleISODate {
		t.Errorf("bad from = %v", err)
	}
	if _, _, err := ParseDateRange("", "x"); rule(t, err) != "to:"+RuleISODate {
		t.Errorf("bad to = %v", err)
	}
}
