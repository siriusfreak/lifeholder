package calendar

import (
	"fmt"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// What both APIs read and show alike (ARCH-V2 §7.2: /api/calendar and lifeholder.calendar.v1
// serve the same use cases, so this lives here once).

// settingsInput reads saved settings as a person sends them: ISO weekdays (1 = Monday … 7 =
// Sunday) and a one-way distance that may use a decimal comma.
func settingsInput(enabled bool, officeDays []int, commuteKm, officeAddress string, noOtherWorkplace bool) (SettingsInput, error) {
	km, err := decimal.NewFromString(strings.Replace(strings.TrimSpace(commuteKm), ",", ".", 1))
	if err != nil {
		return SettingsInput{}, fmt.Errorf("%w: commute distance", ErrInvalid)
	}
	in := SettingsInput{Enabled: enabled, CommuteKm: km, OfficeAddress: officeAddress, NoOtherWorkplace: noOtherWorkplace}
	for _, d := range officeDays {
		if d < 1 || d > 7 {
			return SettingsInput{}, fmt.Errorf("%w: weekday", ErrInvalid)
		}
		in.OfficeDays = append(in.OfficeDays, time.Weekday(d%7))
	}
	return in, nil
}

// isoWeekdays writes office days as ISO weekdays (Sunday is 7).
func isoWeekdays(ds []time.Weekday) []int {
	out := make([]int, 0, len(ds))
	for _, d := range ds {
		n := int(d)
		if n == 0 {
			n = 7
		}
		out = append(out, n)
	}
	return out
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
