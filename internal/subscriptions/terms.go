package subscriptions

import (
	"time"

	"github.com/siriusfreak/lifeholder/internal/platform/regimes/contractlaw"
)

// Deadline is when a contract can be cancelled.
type Deadline struct {
	// CancelBy is the last day the cancellation must reach the company.
	CancelBy time.Time
	// TermEnd is the day the contract ends when cancelled by CancelBy.
	TermEnd time.Time
	// AnyTime: the contract can be cancelled any day (no fixed term binds any more); CancelBy is
	// then today, or the month's end for a notice «zum Monatsende».
	AnyTime bool
}

// ComputeDeadline applies a contract's terms as of today, under law (the household's consumer-
// contract law; nil: the terms as stated). The periods (§§ 186 ff. BGB, which other civil codes
// share):
//
//   - the initial term ends the day before the anniversary of the start (start 15.01.2025 +
//     24 months = 14.01.2027); if that day does not exist, the month's last day;
//     with no minimum term but a renewal period, the first period is the initial term;
//   - a notice of n months before an end date E must arrive by the same day n months earlier, or by
//     the month's last day when E is a month's last day (31.12. − 3 months = 30.09.);
//   - the law may cap the notice and the renewal and let the contract run on indefinitely after its
//     first term (contractlaw.Rules; the German caps of §309 Nr. 9 BGB and §56 Abs. 3 TKG are
//     packs/de/regimes/contracts); without one a contract renews by RenewalMonths with the stated
//     notice, and RenewalMonths 0 means indefinite: any time with the notice.
//
// ok is false when the terms give no notice period and no term (nothing to compute).
func ComputeDeadline(t Terms, today time.Time, law contractlaw.Law) (Deadline, bool) {
	today = day(today)
	if !t.Set() {
		return Deadline{}, false
	}
	value, unit := t.NoticeValue, t.NoticeUnit
	if value <= 0 || !unit.Valid() {
		value, unit = 0, NoticeDays
	}
	rules := contractlaw.Stated(contractlaw.Notice{Value: value, Unit: string(unit)}, t.RenewalMonths)
	if law != nil {
		rules = law.Rules(contractlaw.Contract{Start: t.Start, Consumer: t.Consumer, Telecom: t.Telecom}, rules)
	}
	value, unit = rules.Notice.Value, NoticeUnit(rules.Notice.Unit)
	renewal := rules.RenewalMonths
	// The end of the initial (or stated current) term.
	var end *time.Time
	if t.End != nil {
		e := day(*t.End)
		end = &e
	} else if t.Start != nil && t.MinTermMonths > 0 {
		e := termEnd(day(*t.Start), t.MinTermMonths)
		end = &e
	} else if t.Start != nil && renewal > 0 {
		// No initial term stated, but the contract renews by periods (an insurance year, «verlängert
		// sich um 12 Monate»): the first period runs from the start.
		e := termEnd(day(*t.Start), renewal)
		end = &e
	}
	if end != nil {
		if by := noticeBefore(*end, value, unit); !today.After(by) {
			return Deadline{CancelBy: by, TermEnd: *end}, true
		}
		// The term has passed (or its notice): what happens next.
		if !rules.Indefinite && renewal > 0 {
			e := *end
			for range 1200 {
				e = renewEnd(e, renewal)
				if by := noticeBefore(e, value, unit); !today.After(by) {
					return Deadline{CancelBy: by, TermEnd: e}, true
				}
			}
			return Deadline{}, false
		}
	}
	// Indefinite: cancellable any time with the notice that applies then.
	value, unit = rules.AfterNotice.Value, NoticeUnit(rules.AfterNotice.Unit)
	by := today
	if t.NoticeMonthEnd {
		by = monthEnd(today)
	}
	termEnd := noticeAfter(by, value, unit, t.NoticeMonthEnd)
	// A notice given now never ends the contract before its stated (initial) term: the indefinite
	// renewal only applies after it.
	if end != nil && termEnd.Before(*end) {
		termEnd = *end
	}
	return Deadline{CancelBy: by, TermEnd: termEnd, AnyTime: true}, true
}

func day(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC) }

func monthEnd(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), daysIn(t.Year(), t.Month()), 0, 0, 0, 0, time.UTC)
}

func isMonthEnd(t time.Time) bool { return t.Day() == daysIn(t.Year(), t.Month()) }

// termEnd is the last day of a term of n months starting on start (§188 Abs. 2, 3 BGB).
func termEnd(start time.Time, months int) time.Time {
	target := time.Date(start.Year(), start.Month()+time.Month(months), 1, 0, 0, 0, 0, time.UTC)
	if start.Day() > daysIn(target.Year(), target.Month()) {
		return monthEnd(target)
	}
	return time.Date(target.Year(), target.Month(), start.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -1)
}

// renewEnd is the end of the next renewal period after a term ending on end.
func renewEnd(end time.Time, months int) time.Time { return termEnd(end.AddDate(0, 0, 1), months) }

// shiftMonths moves a date by n months; a month's last day stays a month's last day.
func shiftMonths(t time.Time, n int) time.Time {
	target := time.Date(t.Year(), t.Month()+time.Month(n), 1, 0, 0, 0, 0, time.UTC)
	if isMonthEnd(t) {
		return monthEnd(target)
	}
	return withDay(target, t.Day())
}

// noticeBefore is the last day a notice of value/unit can arrive to end the contract on end.
func noticeBefore(end time.Time, value int, unit NoticeUnit) time.Time {
	var by time.Time
	switch unit {
	case NoticeMonths:
		by = shiftMonths(end, -value)
	case NoticeWeeks:
		by = end.AddDate(0, 0, -7*value)
	default:
		by = end.AddDate(0, 0, -value)
	}
	return by
}

// noticeAfter is the end a notice arriving on by takes effect at.
func noticeAfter(by time.Time, value int, unit NoticeUnit, toMonthEnd bool) time.Time {
	var end time.Time
	switch unit {
	case NoticeMonths:
		end = shiftMonths(by, value)
	case NoticeWeeks:
		end = by.AddDate(0, 0, 7*value)
	default:
		end = by.AddDate(0, 0, value)
	}
	if toMonthEnd {
		end = monthEnd(end)
	}
	return end
}
