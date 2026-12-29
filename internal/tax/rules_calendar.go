package tax

import (
	"slices"
	"strconv"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// --- R134: calendar completeness ---
//
// A calendar with no office day and many home-office days, or more than 230 home-office days, most
// likely counts vacation and sick days as days worked at home: the Homeoffice-Tagespauschale (§4
// Abs. 5 S. 1 Nr. 6c EStG) is then overstated and the Finanzamt may question the whole count. The
// payslips' vacation counter («Url.Tg.gen.», days taken so far in the year) says how many vacation
// days the employer recorded; the calendar should show at least as many by that month. Without a
// counter, fewer marked vacation and sick days than the statutory minimum leave (§3 BUrlG: 24
// Werktage, 20 days in a five-day week), pro rata to the counted months, is the hint.

const (
	// calHomeHigh is the home-office count that, without any office day, asks for a check.
	calHomeHigh = 180
	// calHomeMax is the count beyond which a full-time year leaves no room for leave and illness.
	calHomeMax = 230
	// minLeaveDays is the statutory minimum leave in a five-day week (§3 Abs. 1 BUrlG).
	minLeaveDays = 20
)

// vacationGap compares a person's payslip vacation counters with the calendar's marked vacation
// days. Each employer's counter («Url.Tg.gen.») counts the days taken there in the year, so it is
// compared with the days marked in that employment's months up to the counter's month. Jobs held
// side by side share their days off (a vacation day is one calendar day, whichever employer
// records it): of overlapping employments the larger gap counts, never the sum. Employments one
// after the other each add their own gap. Taken and Marked are those of the employments with a gap,
// so Missing = Taken − Marked; Month is the latest counter's month (0 = no counter printed).
type vacationGap struct {
	Taken           decimal.Decimal
	Marked, Missing int
	Month           int
	Vis             []scope.Visibility
}

// employmentSpan is one employer's counter against the calendar.
type employmentSpan struct {
	from, to      int // the employment's months seen in the year (payslips, certificates)
	month         int // the counter's month
	taken         decimal.Decimal
	marked, short int
}

func (c *RuleContext) vacationGap(w WorkdaySummary, through int) vacationGap {
	var spans []employmentSpan
	g := vacationGap{Taken: decimal.Zero}
	for _, wg := range c.Facts.Wages {
		if wg.UserID != w.UserID || wg.VacationMonth < 1 || wg.VacationMonth > 12 {
			continue
		}
		g.Vis = append(g.Vis, wg.Visibility)
		g.Month = max(g.Month, wg.VacationMonth)
		from, to := wg.VacationMonth, wg.VacationMonth
		for _, m := range wg.SlipMonths {
			from, to = min(from, max(1, m.Month)), max(to, min(12, m.Month))
		}
		for _, sp := range wg.CertificateSpans {
			from, to = min(from, max(1, sp.From)), max(to, min(12, sp.To))
		}
		spans = append(spans, employmentSpan{from: from, to: to, month: min(wg.VacationMonth, through),
			taken: wg.VacationTaken})
	}
	g.Month = min(g.Month, through)
	slices.SortFunc(spans, func(a, b employmentSpan) int { return a.from - b.from })
	// Group overlapping employments; each group adds its largest gap. A group's days start at its
	// first month, the first group's at January (payslips before the first one read may be missing).
	for i := 0; i < len(spans); {
		start, end := spans[i].from, spans[i].to
		if i == 0 {
			start = 1
		}
		j := i + 1
		for ; j < len(spans) && spans[j].from <= end; j++ {
			end = max(end, spans[j].to)
		}
		best := -1
		for k := i; k < j; k++ {
			sp := &spans[k]
			for m := start; m <= sp.month; m++ {
				sp.marked += w.Months[m-1].Vacation
			}
			sp.short = int(sp.taken.Floor().IntPart()) - sp.marked
			if best < 0 || sp.short > spans[best].short {
				best = k
			}
		}
		if b := spans[best]; b.short > 0 {
			g.Taken = g.Taken.Add(b.taken)
			g.Marked += b.marked
			g.Missing += b.short
		}
		i = j
	}
	return g
}

// calendarSuspect reports whether a workday summary's day counts ask for the completeness check.
func calendarSuspect(w WorkdaySummary) bool {
	return (w.OfficeDays == 0 && w.HomeofficeDays >= calHomeHigh) || w.HomeofficeDays > calHomeMax
}

// calendarThrough is the last month the calendar counted in the year.
func (c *RuleContext) calendarThrough(w WorkdaySummary) int {
	if !w.Through.IsZero() && w.Through.Year() == c.Year.Year {
		return int(w.Through.Month())
	}
	return 12
}

// payslipGapShown reports whether R134 shows the payslip comparison for a person: then R011's
// generic «too many days» stays silent and the one message names the missing leave.
func (c *RuleContext) payslipGapShown(user uuid.UUID) bool {
	if i := c.personIndex(user); i < 0 || !c.Input.Persons[i].Gross.IsPositive() {
		return false
	}
	for _, w := range c.Facts.Workdays {
		if w.UserID != user || !calendarSuspect(w) {
			continue
		}
		if g := c.vacationGap(w, c.calendarThrough(w)); g.Month > 0 && g.Missing >= 1 && !c.leaveOnlyInAZMonths(w, g) {
			return true
		}
	}
	return false
}

// azMonths are the months whose home days the person's Arbeitszimmer (actual costs or the
// Jahrespauschale, §4 Abs. 5 S. 1 Nr. 6b EStG) takes instead of the Tagespauschale; ok is false
// when no Arbeitszimmer applies (every month earns the Tagespauschale).
func (c *RuleContext) azMonths(user uuid.UUID) ([12]bool, bool) {
	az := c.Facts.AZ
	if az == nil || az.UserID != user || !az.Applies() {
		return [12]bool{}, false
	}
	return az.Months, true
}

// leaveOnlyInAZMonths reports whether all of a gap's unmarked leave fell in months the
// Arbeitszimmer takes instead of the Tagespauschale: then R134.payslip has nothing to say (and
// R011 is not silenced for it).
func (c *RuleContext) leaveOnlyInAZMonths(w WorkdaySummary, g vacationGap) bool {
	azMonths, az := c.azMonths(w.UserID)
	return az && c.tagesMissing(w, g.Month, g.Missing, azMonths) == 0
}

// tagesMissing estimates how many of the missing vacation days fell in months earning the
// Homeoffice-Tagespauschale (§9.80). The payslips' counters split the year into intervals (January
// to the first counter's month, then from counter to counter, up to month); an interval's unmarked
// leave is its counter increase minus the vacation marked in its months, and only the share of it
// in Tagespauschale months counts: all of it when every month of the interval earns the
// Tagespauschale, none when the Arbeitszimmer takes them all, else pro rata to the home days.
// Without Arbeitszimmer months this is missing itself. Several employers' counters cannot be told
// apart month by month, so then the gap vacationGap found makes one interval.
func (c *RuleContext) tagesMissing(w WorkdaySummary, month, missing int, az [12]bool) int {
	type point struct {
		month int
		taken decimal.Decimal
	}
	var points []point
	employers := 0
	for _, ws := range c.Facts.Wages {
		if ws.UserID != w.UserID || ws.VacationMonth < 1 {
			continue
		}
		employers++
		if len(ws.VacationCounters) == 0 {
			points = []point{{ws.VacationMonth, ws.VacationTaken}}
			continue
		}
		points = points[:0]
		for m, t := range ws.VacationCounters {
			if m >= 1 && m <= month {
				points = append(points, point{m, t})
			}
		}
	}
	if employers != 1 || len(points) == 0 {
		// One interval up to month whose unmarked leave is the gap vacationGap found (jobs held side
		// by side share their days off, so it is not the counters' sum).
		marked := 0
		for _, m := range w.Months[:month] {
			marked += m.Vacation
		}
		points = []point{{month, decimal.NewFromInt(int64(marked + missing))}}
	}
	slices.SortFunc(points, func(a, b point) int { return a.month - b.month })
	est := decimal.Zero
	prevMonth, prevTaken := 0, decimal.Zero
	for _, p := range points {
		m := min(p.month, month)
		delta := p.taken.Sub(prevTaken)
		marked, home, tagesHome, months, tagesMonths := 0, 0, 0, 0, 0
		for k := prevMonth; k < m; k++ {
			marked += w.Months[k].Vacation
			home += w.Months[k].Home
			months++
			if !az[k] {
				tagesHome += w.Months[k].Home
				tagesMonths++
			}
		}
		prevMonth, prevTaken = m, p.taken
		miss := delta.Sub(decimal.NewFromInt(int64(marked)))
		if !miss.IsPositive() || months == 0 {
			continue
		}
		switch {
		case tagesMonths == months:
			est = est.Add(miss)
		case tagesMonths == 0:
		case home > 0:
			est = est.Add(miss.Mul(decimal.NewFromInt(int64(tagesHome))).Div(decimal.NewFromInt(int64(home))))
		default:
			est = est.Add(miss.Mul(decimal.NewFromInt(int64(tagesMonths))).Div(decimal.NewFromInt(int64(months))))
		}
	}
	return min(int(est.Floor().IntPart()), missing)
}

func ruleCalendarCompleteness(c *RuleContext) []Draft {
	var out []Draft
	for _, w := range c.Facts.Workdays {
		i := c.personIndex(w.UserID)
		if i < 0 || !c.Input.Persons[i].Gross.IsPositive() {
			continue
		}
		home := w.HomeofficeDays
		if !calendarSuspect(w) {
			continue
		}
		through := c.calendarThrough(w)
		params := map[string]string{"person": c.Persons[i].DisplayName, "home": strconv.Itoa(home),
			"office": strconv.Itoa(w.OfficeDays), "vacation": strconv.Itoa(w.VacationDays), "sick": strconv.Itoa(w.SickDays)}
		cites := []Citation{lawCite(srcHomeoffice), paramCite("Homeoffice-Pauschale", c.Params.HomeofficePerDay)}
		gap := c.vacationGap(w, through)
		priv := private(append(gap.Vis, w.Visibility)...)
		if gap.Month > 0 {
			missing := gap.Missing
			if missing < 1 {
				continue
			}
			params["taken"], params["month"] = gap.Taken.String(), monthOfYear(gap.Month, c.Year.Year)
			params["marked"], params["missing"] = strconv.Itoa(gap.Marked), strconv.Itoa(missing)
			// The overstatement is what the Tagespauschale loses when the missing days leave the count:
			// days in Arbeitszimmer months earn none (§9.80: only the leave of Tagespauschale months
			// counts) and the 210-day cap may absorb the difference.
			pi := c.Input.Persons[i]
			maxDays := int(c.Params.HomeofficeMaxDays.Value.IntPart())
			counted := func(home int) int { return min(max(0, home-pi.ArbeitszimmerDays), maxDays) }
			if c.leaveOnlyInAZMonths(w, gap) {
				continue // all of it in months the Arbeitszimmer replaces the Tagespauschale: no effect
			}
			azMonths, _ := c.azMonths(w.UserID)
			tagesMissing := c.tagesMissing(w, gap.Month, missing, azMonths)
			lost := counted(pi.HomeofficeDays) - counted(pi.HomeofficeDays-tagesMissing)
			params["risk_eur"] = money(c.Params.HomeofficePerDay.Value.Mul(decimal.NewFromInt(int64(lost))))
			variant := "payslip"
			if lost == 0 { // the cap absorbs the missing days: the count, not the amount, is wrong
				variant = "payslip_capped"
				cites = append(cites, paramCite("Homeoffice max. Tage", c.Params.HomeofficeMaxDays))
			}
			out = append(out, Draft{Key: w.UserID.String(), Variant: variant, Severity: SevWarn, Form: FormN,
				Person: uid(w.UserID), Private: priv, Params: params, Cites: cites})
			continue
		}
		if c.tooManyShown(i) {
			continue // R011.too_many says it without payslip evidence: one message, not two
		}
		expected := minLeaveDays * through / 12
		if w.VacationDays+w.SickDays >= expected {
			continue
		}
		params["expected"] = strconv.Itoa(expected)
		out = append(out, Draft{Key: w.UserID.String(), Variant: "few_marked", Severity: SevHint, Form: FormN,
			Person: uid(w.UserID), Private: priv, Params: params, Cites: cites})
	}
	return out
}
