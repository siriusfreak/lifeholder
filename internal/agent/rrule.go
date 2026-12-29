package agent

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Rule is the subset of RFC 5545 RRULE a schedule uses: FREQ=DAILY|WEEKLY|MONTHLY, BYDAY (weekly:
// MO..SU), BYMONTHDAY (monthly: 1..28 or -1 for the last day), BYHOUR (0..23), BYMINUTE (0..59), in
// a time zone. Everything else (COUNT, UNTIL, INTERVAL, several hours) is refused: a schedule runs
// at one time of day.
type Rule struct {
	Freq     string // DAILY, WEEKLY, MONTHLY
	Days     []time.Weekday
	MonthDay int
	Hour     int
	Minute   int
}

var weekdays = map[string]time.Weekday{"MO": time.Monday, "TU": time.Tuesday, "WE": time.Wednesday, "TH": time.Thursday,
	"FR": time.Friday, "SA": time.Saturday, "SU": time.Sunday}

// ParseRule reads an RRULE ("RRULE:" prefix optional).
func ParseRule(s string) (Rule, error) {
	s = strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(s)), "RRULE:")
	r := Rule{Hour: -1, Minute: 0}
	if s == "" {
		return Rule{}, fmt.Errorf("%w: rrule is empty", ErrInvalid)
	}
	seen := map[string]bool{}
	for _, part := range strings.Split(s, ";") {
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			return Rule{}, fmt.Errorf("%w: rrule part %q", ErrInvalid, part)
		}
		if seen[k] {
			return Rule{}, fmt.Errorf("%w: rrule has %s twice", ErrInvalid, k)
		}
		seen[k] = true
		switch k {
		case "FREQ":
			if v != "DAILY" && v != "WEEKLY" && v != "MONTHLY" {
				return Rule{}, fmt.Errorf("%w: FREQ is DAILY, WEEKLY or MONTHLY", ErrInvalid)
			}
			r.Freq = v
		case "BYDAY":
			for _, d := range strings.Split(v, ",") {
				wd, ok := weekdays[d]
				if !ok {
					return Rule{}, fmt.Errorf("%w: BYDAY %q", ErrInvalid, d)
				}
				if !slices.Contains(r.Days, wd) {
					r.Days = append(r.Days, wd)
				}
			}
		case "BYMONTHDAY":
			n, err := ruleInt(v, true)
			if err != nil || n == 0 || n < -1 || n > 28 {
				return Rule{}, fmt.Errorf("%w: BYMONTHDAY is 1..28 or -1", ErrInvalid)
			}
			r.MonthDay = n
		case "BYHOUR":
			n, err := ruleInt(v, false)
			if err != nil || n < 0 || n > 23 {
				return Rule{}, fmt.Errorf("%w: BYHOUR is 0..23", ErrInvalid)
			}
			r.Hour = n
		case "BYMINUTE":
			n, err := ruleInt(v, false)
			if err != nil || n < 0 || n > 59 {
				return Rule{}, fmt.Errorf("%w: BYMINUTE is 0..59", ErrInvalid)
			}
			r.Minute = n
		default:
			return Rule{}, fmt.Errorf("%w: rrule %s is not supported", ErrInvalid, k)
		}
	}
	switch {
	case r.Freq == "":
		return Rule{}, fmt.Errorf("%w: rrule needs FREQ", ErrInvalid)
	case r.Hour < 0:
		return Rule{}, fmt.Errorf("%w: rrule needs BYHOUR", ErrInvalid)
	case r.Freq == "WEEKLY" && len(r.Days) == 0:
		return Rule{}, fmt.Errorf("%w: a weekly rrule needs BYDAY", ErrInvalid)
	case r.Freq == "MONTHLY" && r.MonthDay == 0:
		return Rule{}, fmt.Errorf("%w: a monthly rrule needs BYMONTHDAY", ErrInvalid)
	case r.Freq != "WEEKLY" && len(r.Days) > 0, r.Freq != "MONTHLY" && r.MonthDay != 0:
		return Rule{}, fmt.Errorf("%w: BYDAY is for WEEKLY, BYMONTHDAY for MONTHLY", ErrInvalid)
	}
	slices.Sort(r.Days)
	return r, nil
}

// ruleInt reads one number of a rule part: digits only (a "+" or, unless negative is allowed, a
// "-" is refused; several values are refused by the caller's range check failing on the comma).
func ruleInt(v string, negative bool) (int, error) {
	digits := v
	if negative {
		digits = strings.TrimPrefix(v, "-")
	}
	if digits == "" || strings.Trim(digits, "0123456789") != "" {
		return 0, fmt.Errorf("not a number: %q", v)
	}
	return strconv.Atoi(v)
}

// String is the canonical RRULE.
func (r Rule) String() string {
	var b strings.Builder
	b.WriteString("FREQ=" + r.Freq)
	if len(r.Days) > 0 {
		names := make([]string, len(r.Days))
		for i, d := range r.Days {
			for k, v := range weekdays {
				if v == d {
					names[i] = k
				}
			}
		}
		b.WriteString(";BYDAY=" + strings.Join(names, ","))
	}
	if r.MonthDay != 0 {
		b.WriteString(";BYMONTHDAY=" + strconv.Itoa(r.MonthDay))
	}
	fmt.Fprintf(&b, ";BYHOUR=%d;BYMINUTE=%d", r.Hour, r.Minute)
	return b.String()
}

// Next is the first run strictly after t, in loc (a local time a DST change skips moves on by
// the gap, as time.Date does).
func (r Rule) Next(t time.Time, loc *time.Location) time.Time {
	local := t.In(loc)
	for i := 0; i < 400; i++ {
		day := time.Date(local.Year(), local.Month(), local.Day()+i, 0, 0, 0, 0, loc)
		if !r.matches(day) {
			continue
		}
		at := time.Date(day.Year(), day.Month(), day.Day(), r.Hour, r.Minute, 0, 0, loc)
		if at.After(t) {
			return at
		}
	}
	return t.Add(24 * time.Hour) // unreachable for a parsed rule
}

func (r Rule) matches(day time.Time) bool {
	switch r.Freq {
	case "WEEKLY":
		return slices.Contains(r.Days, day.Weekday())
	case "MONTHLY":
		if r.MonthDay == -1 {
			return day.AddDate(0, 0, 1).Day() == 1
		}
		return day.Day() == r.MonthDay
	}
	return true
}
