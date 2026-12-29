package budget

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/google/uuid"

	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	"github.com/siriusfreak/lifeholder/sdk/region"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Period modes (budget_settings.period_mode).
const (
	ModeMonth  = "month"  // calendar month
	ModeDay    = "day"    // from a fixed day of the month
	ModePayday = "payday" // from the learnt pay day, moved back off weekends and days off
)

// Rule cuts time into budget periods.
type Rule struct {
	Mode string
	// AnchorDay is the first day of a period (1..31; clamped to the month's length).
	AnchorDay int
	// Calendar is the household's calendar (ADR 0005), whose days off move a pay day back; nil:
	// the installation default (region.Default).
	Calendar region.Calendar
}

// calendar is r's calendar, the installation default when it has none.
func (r Rule) calendar() region.Calendar {
	if r.Calendar == nil {
		return region.Default().Calendar
	}
	return r.Calendar
}

// calendar is the calendar of the caller's household (Deps.Regions; nil: the installation
// default). Paydays and period edges are working-day questions (region.ForWork).
func (s *Service) calendar(ctx context.Context, sc scope.Scope) region.Calendar {
	cal, _ := region.Resolve(ctx, s.regions, sc)
	return cal
}

// Period is one budget period: [Start, End) in calendar days.
type Period struct {
	Start, End time.Time
}

// Contains reports whether the day lies in the period.
func (p Period) Contains(d time.Time) bool { return !d.Before(p.Start) && d.Before(p.End) }

// Days is the period's length in days.
func (p Period) Days() int { return int(p.End.Sub(p.Start).Hours()/24 + 0.5) }

// startIn is the period start that falls in (or, after moving off a weekend, just before) the month.
func (r Rule) startIn(y int, m time.Month) time.Time {
	first := time.Date(y, m, 1, 0, 0, 0, 0, time.UTC)
	if r.Mode == ModeMonth || r.AnchorDay <= 1 && r.Mode != ModePayday {
		return first
	}
	last := first.AddDate(0, 1, -1).Day()
	d := time.Date(y, m, min(max(r.AnchorDay, 1), last), 0, 0, 0, 0, time.UTC)
	if r.Mode == ModePayday {
		// Salaries are paid before a weekend or day off, so the period starts then.
		cal := r.calendar()
		for !cal.IsWorkday(d, region.ForWork) {
			d = d.AddDate(0, 0, -1)
		}
	}
	return d
}

// PeriodAt is the period containing the day.
func (r Rule) PeriodAt(day time.Time) Period {
	day = civil(day)
	// A start moved off a weekend can fall into the previous month, so look at the neighbours too.
	starts := make([]time.Time, 0, 4)
	for i := -1; i <= 2; i++ {
		m := time.Date(day.Year(), day.Month()+time.Month(i), 1, 0, 0, 0, 0, time.UTC)
		starts = append(starts, r.startIn(m.Year(), m.Month()))
	}
	for i := len(starts) - 2; i >= 0; i-- {
		if !day.Before(starts[i]) {
			return Period{Start: starts[i], End: starts[i+1]}
		}
	}
	return Period{Start: starts[0], End: starts[1]}
}

// Next is the period after p.
func (r Rule) Next(p Period) Period { return r.PeriodAt(p.End) }

// Prev is the period before p.
func (r Rule) Prev(p Period) Period { return r.PeriodAt(p.Start.AddDate(0, 0, -1)) }

// paydayHistory is how many recent salary credits decide the pay day.
const paydayHistory = 3

// LearnPayday derives the anchor day from the person's recent regular salary credits (payroll's
// matches): 31 when every credit came on its month's last working day in cal (a «month's end»
// payer), else the median day of the month. ok is false without a usable credit.
func LearnPayday(cal region.Calendar, matches []payport.SalaryMatch, person uuid.UUID) (int, bool) {
	var days []time.Time
	for _, m := range matches {
		if m.PersonID != person || m.PayslipID == uuid.Nil || m.Bonus || m.BookingDate == nil || m.TransactionID == uuid.Nil {
			continue
		}
		switch m.Status {
		case payport.SalaryMatched, payport.SalaryDiffers, payport.SalaryDismissed:
		default:
			continue
		}
		days = append(days, civil(*m.BookingDate))
	}
	if len(days) == 0 {
		return 0, false
	}
	slices.SortFunc(days, func(a, b time.Time) int { return a.Compare(b) })
	days = days[max(0, len(days)-paydayHistory):]
	monthEnd := true
	ds := make([]int, len(days))
	for i, d := range days {
		ds[i] = d.Day()
		if !d.Equal(lastWorkday(cal, d)) {
			monthEnd = false
		}
	}
	if monthEnd {
		return 31, true
	}
	slices.SortFunc(ds, cmp.Compare[int])
	return ds[len(ds)/2], true
}

// lastWorkday is the last working day of d's month in cal.
func lastWorkday(cal region.Calendar, d time.Time) time.Time {
	e := time.Date(d.Year(), d.Month()+1, 0, 0, 0, 0, 0, time.UTC)
	for !cal.IsWorkday(e, region.ForWork) {
		e = e.AddDate(0, 0, -1)
	}
	return e
}

func civil(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}
