package agent

import (
	"errors"
	"testing"
	"time"
)

func TestRule(t *testing.T) {
	berlin, _ := time.LoadLocation("Europe/Berlin")
	at := func(s string) time.Time {
		v, err := time.ParseInLocation("2006-01-02 15:04", s, berlin)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, c := range []struct{ rule, from, want string }{
		{"FREQ=DAILY;BYHOUR=7;BYMINUTE=0", "2026-11-28 06:59", "2026-11-28 07:00"},
		{"RRULE:FREQ=DAILY;BYHOUR=7", "2026-11-28 07:00", "2026-11-29 07:00"},
		{"FREQ=WEEKLY;BYDAY=MO;BYHOUR=8", "2026-11-28 09:00", "2026-11-30 08:00"},
		{"FREQ=WEEKLY;BYDAY=SU,MO;BYHOUR=10", "2026-11-30 11:00", "2026-12-06 10:00"},
		{"FREQ=MONTHLY;BYMONTHDAY=1;BYHOUR=6", "2026-11-28 09:00", "2026-12-01 06:00"},
		{"FREQ=MONTHLY;BYMONTHDAY=-1;BYHOUR=20", "2027-02-01 09:00", "2027-02-28 20:00"},
		// Summer time begins on 2027-03-28 at 02:00: a 02:30 run moves on by the gap.
		{"FREQ=DAILY;BYHOUR=2;BYMINUTE=30", "2027-03-28 00:00", "2027-03-28 03:30"},
	} {
		r, err := ParseRule(c.rule)
		if err != nil {
			t.Fatalf("%s: %v", c.rule, err)
		}
		if got := r.Next(at(c.from), berlin); !got.Equal(at(c.want)) {
			t.Errorf("%s after %s = %s, want %s", c.rule, c.from, got.In(berlin), c.want)
		}
	}
	r, _ := ParseRule("rrule:freq=weekly;byday=mo,su;byhour=8")
	if r.String() != "FREQ=WEEKLY;BYDAY=SU,MO;BYHOUR=8;BYMINUTE=0" && r.String() != "FREQ=WEEKLY;BYDAY=MO,SU;BYHOUR=8;BYMINUTE=0" {
		t.Errorf("canonical = %s", r)
	}
	for _, bad := range []string{"", "FREQ=HOURLY;BYHOUR=1", "FREQ=DAILY", "FREQ=WEEKLY;BYHOUR=7", "FREQ=DAILY;BYHOUR=7;COUNT=3",
		"FREQ=MONTHLY;BYMONTHDAY=31;BYHOUR=7", "FREQ=DAILY;BYDAY=MO;BYHOUR=7",
		// Repeated parts and signed numbers (strconv.Atoi took "+5" and "-0").
		"FREQ=DAILY;FREQ=WEEKLY;BYHOUR=7", "FREQ=DAILY;BYHOUR=7;BYHOUR=8", "FREQ=DAILY;BYHOUR=7;BYMINUTE=+5",
		"FREQ=DAILY;BYHOUR=7;BYMINUTE=-0", "FREQ=DAILY;BYHOUR=+7", "FREQ=MONTHLY;BYMONTHDAY=+1;BYHOUR=7",
		"FREQ=DAILY;BYHOUR=7,8"} {
		if _, err := ParseRule(bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("%q accepted: %v", bad, err)
		}
	}
}
