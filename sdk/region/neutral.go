package region

import "time"

// NeutralCode is the code of the neutral region.
const NeutralCode = "NEUTRAL"

// Neutral returns the country-neutral region (ADR 0005 §2): Saturdays and Sundays are the only
// non-working days, a term ending on one rolls to the Monday, a decision counts as served on its
// date, and there are no appeal kinds. Its time zone is UTC unless the household has its own.
func Neutral() Region {
	return Region{Code: NeutralCode, Name: "Neutral", Calendar: neutralCalendar{}, Rules: neutralRules{}}
}

type neutralCalendar struct{}

func (neutralCalendar) Code() string                      { return NeutralCode }
func (neutralCalendar) Location() *time.Location          { return time.UTC }
func (neutralCalendar) Holidays(int) []Holiday            { return nil }
func (neutralCalendar) IsHoliday(time.Time, Purpose) bool { return false }
func (neutralCalendar) IsWorkday(d time.Time, _ Purpose) bool {
	return !isWeekend(Day(d))
}

func (neutralCalendar) NextWorkday(d time.Time, _ Purpose) time.Time {
	d = Day(d)
	for isWeekend(d) {
		d = d.AddDate(0, 0, 1)
	}
	return d
}

type neutralRules struct{}

func (neutralRules) AddMonths(d time.Time, n int) time.Time { return AddMonthsClamped(d, n) }

func (neutralRules) Roll(_, end time.Time, _ Term) time.Time {
	return neutralCalendar{}.NextWorkday(end, ForDeadline)
}

func (neutralRules) Served(issued time.Time, _ Channel) time.Time { return Day(issued) }

func (neutralRules) Appeal(AppealKind, time.Time, Channel) (Deadline, bool) { return Deadline{}, false }

func (neutralRules) AppealKinds() []AppealKindSpec { return nil }
