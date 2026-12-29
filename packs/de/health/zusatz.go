package health

import (
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	payde "github.com/siriusfreak/lifeholder/internal/payroll/port/de"
)

// ZusatzMonth is the Zusatzbeitrag one month's payslip implies.
type ZusatzMonth struct {
	Period    time.Time // first day of the month
	Employer  string
	PayslipID uuid.UUID
	KV        decimal.Decimal
	// Base is the KV contribution base the rate fits (capped at the Beitragsbemessungsgrenze; Capped).
	Base   decimal.Decimal
	Capped bool
	// EmployeeRate is the employee's share in % (7.3 + Zusatz/2); Zusatz is the insurer's rate in %.
	EmployeeRate decimal.Decimal
	Zusatz       decimal.Decimal
}

var (
	hundred  = decimal.NewFromInt(100)
	two      = decimal.NewFromInt(2)
	twelve   = decimal.NewFromInt(12)
	maxZus   = decimal.NewFromInt(6)
	fitCents = decimal.RequireFromString("0.01")
	bavShare = decimal.RequireFromString("0.04")
)

// Employee shares of the pension (9.3 %, since 2018) and unemployment insurance (1.3 %, since 2023)
// contributions: fixed by law, so they give the social insurance base the month was charged on.
var (
	rvRate   = decimal.RequireFromString("9.3")
	avRate   = decimal.RequireFromString("1.3")
	halfCent = decimal.RequireFromString("0.005")
)

// deriveMonth finds the Zusatzbeitrag of one payslip month. The KV-Brutto is not on the payslip, and
// below the Beitragsbemessungsgrenze guessing it from the gross figures is unreliable: the insurers'
// rate grid is fine enough that a wrong base lands on some grid rate about one time in four (tax- and
// contribution-free Zuschläge, Jobticket or Kita-Zuschuss inside the Gesamt-Brutto). So the base is
// read from the RV contribution (or the AV one) — their rates are fixed and the base is the same
// SV-Brutto, capped at the KV Beitragsbemessungsgrenze. Without RV and AV the month counts only when
// every gross figure lies above the Beitragsbemessungsgrenze, so the base can only be the cap. The
// month is skipped when the contribution does not fit (private insurance, prorated Einmalbezüge).
// The German amounts come through payroll/port/de (ADR 0007 §2), the gross figures are generic.
func deriveMonth(c payport.KVContribution) (ZusatzMonth, bool) {
	kv := payde.KV(c)
	if !kv.IsPositive() {
		return ZusatzMonth{}, false
	}
	p, _ := paramsFor(c.Period.Year())
	bbg := p.KVBBGMonth
	lo, hi, ok := svBase(c)
	if !ok {
		return ZusatzMonth{}, false
	}
	lo, hi = decimal.Min(lo, bbg), decimal.Min(hi, bbg)
	base := lo.Add(hi).Div(two).Round(2)
	z, rate, ok := fit(kv, base, hi.Sub(lo).Div(two))
	if !ok {
		return ZusatzMonth{}, false
	}
	// At the found rate the KV contribution pins the base closer than the RV range does.
	if b := kv.Mul(hundred).Div(rate).Round(2); !lo.Equal(hi) && !b.LessThan(lo.Sub(fitCents)) && !b.GreaterThan(hi.Add(fitCents)) {
		base = b
	}
	return ZusatzMonth{Period: c.Period, Employer: c.Employer, PayslipID: c.PayslipID, KV: kv, Base: base,
		Capped: base.Equal(bbg), EmployeeRate: rate, Zusatz: z}, true
}

// svBase is the range the month's SV-Brutto lies in: from the RV contribution (or the AV one) when
// printed, else the Beitragsbemessungsgrenze when every gross figure is above it; ok false otherwise.
func svBase(c payport.KVContribution) (lo, hi decimal.Decimal, ok bool) {
	for _, sh := range []struct {
		amount, rate decimal.Decimal
		since        int
	}{{payde.RV(c), rvRate, 2018}, {payde.AV(c), avRate, 2023}} {
		if sh.amount.IsPositive() && c.Period.Year() >= sh.since {
			lo = sh.amount.Sub(halfCent).Mul(hundred).Div(sh.rate)
			hi = sh.amount.Add(halfCent).Mul(hundred).Div(sh.rate)
			return lo, hi, true
		}
	}
	p, _ := paramsFor(c.Period.Year())
	bbg := p.KVBBGMonth
	bav := payde.BAV(c)
	bavFree := decimal.Min(bav, p.RVBBGMonth.Mul(bavShare))
	low := decimal.Min(c.Gross.Sub(bavFree), c.Gross.Sub(bav))
	if c.TaxableGross.IsPositive() {
		low = decimal.Min(low, c.TaxableGross)
	}
	if c.OneOff.IsPositive() {
		low = decimal.Min(low, c.Gross.Sub(c.OneOff).Sub(bavFree))
	}
	if low.LessThan(bbg) {
		return decimal.Zero, decimal.Zero, false
	}
	return bbg, bbg, true
}

// fit returns the Zusatzbeitrag (%, hundredths) and the employee rate (%) when kv is base × rate,
// the base being known to ± slack.
func fit(kv, base, slack decimal.Decimal) (zusatz, rate decimal.Decimal, ok bool) {
	if !base.IsPositive() {
		return decimal.Zero, decimal.Zero, false
	}
	r := kv.Div(base).Mul(hundred)
	z := r.Mul(two).Sub(generalRate).Round(2)
	if z.IsNegative() || z.GreaterThan(maxZus) {
		return decimal.Zero, decimal.Zero, false
	}
	rate = generalRate.Add(z).Div(two)
	tol := fitCents.Add(slack.Mul(rate).Div(hundred))
	if base.Mul(rate).Div(hundred).Sub(kv).Abs().GreaterThan(tol) {
		return decimal.Zero, decimal.Zero, false
	}
	return z, rate, true
}

// ZusatzStatus is the person's Zusatzbeitrag as the payslips show it.
type ZusatzStatus struct {
	// Months are the months a rate was found for, oldest first.
	Months []ZusatzMonth
	// Skipped counts payslip months with a KV contribution no base fits.
	Skipped int
	// Current is the latest month; nil without any.
	Current *ZusatzMonth
	// Since is the first month of the current rate's run; Previous the rate before it (nil: none seen).
	Since    time.Time
	Previous *decimal.Decimal
	// Average is the current month's year's average Zusatzbeitrag (AverageKnown false: a later year,
	// taken from the latest known one).
	AverageYear  int
	Average      decimal.Decimal
	AverageKnown bool
	// AboveAverage: the current rate exceeds the average; Rose: it went up against Previous.
	AboveAverage bool
	Rose         bool
	// PerYearVsAverage and PerYearChange are the employee's share of the difference over a year at the
	// current base, in € (positive = pays more).
	PerYearVsAverage decimal.Decimal
	PerYearChange    decimal.Decimal
	// SpecialRightUntil is the last day to use the Sonderkündigungsrecht after a rise (end of the month
	// the higher rate first applies); MembershipEnds the end of the second following month.
	SpecialRightUntil *time.Time
	MembershipEnds    *time.Time
}

// zusatzStatus derives the status from the KV contributions (any order, several years).
func zusatzStatus(cs []payport.KVContribution) ZusatzStatus {
	var st ZusatzStatus
	byMonth := map[time.Time]ZusatzMonth{}
	for _, c := range cs {
		m, ok := deriveMonth(c)
		if !ok {
			st.Skipped++
			continue
		}
		byMonth[m.Period] = m
	}
	for _, m := range byMonth {
		st.Months = append(st.Months, m)
	}
	sortMonths(st.Months)
	if len(st.Months) == 0 {
		return st
	}
	cur := st.Months[len(st.Months)-1]
	st.Current = &cur
	st.Since = cur.Period
	for i := len(st.Months) - 2; i >= 0; i-- {
		if !st.Months[i].Zusatz.Equal(cur.Zusatz) {
			prev := st.Months[i].Zusatz
			st.Previous = &prev
			break
		}
		st.Since = st.Months[i].Period
	}
	p, known := paramsFor(cur.Period.Year())
	st.AverageYear, st.Average, st.AverageKnown = p.Year, p.AverageZusatz, known
	if !known {
		st.AverageYear = cur.Period.Year()
	}
	st.AboveAverage = cur.Zusatz.GreaterThan(p.AverageZusatz)
	st.PerYearVsAverage = perYear(cur.Zusatz.Sub(p.AverageZusatz), cur.Base)
	if st.Previous != nil {
		st.PerYearChange = perYear(cur.Zusatz.Sub(*st.Previous), cur.Base)
		if cur.Zusatz.GreaterThan(*st.Previous) {
			st.Rose = true
			until := monthEnd(st.Since)
			ends := monthEnd(st.Since.AddDate(0, 2, 0))
			st.SpecialRightUntil, st.MembershipEnds = &until, &ends
		}
	}
	return st
}

// perYear is the employee's half of a rate difference (percentage points) over twelve months.
func perYear(diffPct, base decimal.Decimal) decimal.Decimal {
	return diffPct.Div(two).Div(hundred).Mul(base).Mul(twelve).Round(0)
}

func sortMonths(ms []ZusatzMonth) {
	for i := 1; i < len(ms); i++ {
		for j := i; j > 0 && ms[j].Period.Before(ms[j-1].Period); j-- {
			ms[j], ms[j-1] = ms[j-1], ms[j]
		}
	}
}

// monthEnd is the last day of t's month (a date).
func monthEnd(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month()+1, 0, 0, 0, 0, 0, time.UTC)
}

// zusatzStale: a payslip older than this says nothing about today's rate; no to-do is opened for it
// (the backfill over old payslips stays quiet).
const zusatzStale = 100 * 24 * time.Hour

// zusatzTask is the to-do the status asks for, or ok false. One per person, year and rate (the dedupe
// key), whichever reason came first: a rise, or a rate above the year's average.
func zusatzTask(st ZusatzStatus, today time.Time, locale string) (key, title, notes string, due *time.Time, ok bool) {
	cur := st.Current
	// A rise counts only while it is recent: one found months later (the backfill over a year of
	// payslips) is no news, and its Sonderkündigungsrecht is long gone.
	rose := st.Rose && cur != nil && today.Sub(st.Since) <= zusatzStale
	if cur == nil || today.Sub(cur.Period) > zusatzStale || !rose && !st.AboveAverage {
		return "", "", "", nil, false
	}
	key = fmt.Sprintf("health.zusatz:%d:%s", cur.Period.Year(), cur.Zusatz.StringFixed(2))
	ru := locale == "ru"
	var b strings.Builder
	line := func(s string) {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString(s)
	}
	avg := pct(st.Average, locale)
	if rose {
		if ru {
			title = fmt.Sprintf("Zusatzbeitrag вырос: %s → %s", pct(*st.Previous, locale), pct(cur.Zusatz, locale))
			line(fmt.Sprintf("По расчётному листку за %s: доля работника по KV %s (%s %% + половина Zusatzbeitrag). Ваша доля — примерно на %s в год больше.",
				monthLabel(st.Since, locale), pct(cur.EmployeeRate, locale), num1(decimal.RequireFromString("7.3"), locale), eur(st.PerYearChange, locale)))
		} else {
			title = fmt.Sprintf("Zusatzbeitrag went up: %s → %s", pct(*st.Previous, locale), pct(cur.Zusatz, locale))
			line(fmt.Sprintf("From the payslip for %s: your KV share is %s (7.3%% plus half the Zusatzbeitrag). Your share costs about %s more per year.",
				monthLabel(st.Since, locale), pct(cur.EmployeeRate, locale), eur(st.PerYearChange, locale)))
		}
	} else if ru {
		title = fmt.Sprintf("Zusatzbeitrag %s выше среднего (%s в %d)", pct(cur.Zusatz, locale), avg, st.AverageYear)
	} else {
		title = fmt.Sprintf("Zusatzbeitrag %s is above the average (%s in %d)", pct(cur.Zusatz, locale), avg, st.AverageYear)
	}
	if st.AboveAverage {
		if ru {
			line(fmt.Sprintf("Средний Zusatzbeitrag %d (BMG): %s. Относительно среднего ваша доля примерно на %s в год больше.", st.AverageYear, avg, eur(st.PerYearVsAverage, locale)))
		} else {
			line(fmt.Sprintf("The average Zusatzbeitrag for %d (BMG): %s. Against the average your share costs about %s more per year.", st.AverageYear, avg, eur(st.PerYearVsAverage, locale)))
		}
	} else if ru {
		line(fmt.Sprintf("Средний Zusatzbeitrag %d (BMG): %s — ваш не выше среднего.", st.AverageYear, avg))
	} else {
		line(fmt.Sprintf("The average Zusatzbeitrag for %d (BMG): %s — yours is not above it.", st.AverageYear, avg))
	}
	if rose {
		until, ends := *st.SpecialRightUntil, *st.MembershipEnds
		if !today.After(until) {
			due = &until
		}
		if today.After(until) {
			if ru {
				line(fmt.Sprintf("Sonderkündigungsrecht (§ 175 Abs. 4 SGB V) после этого повышения действовало до %s и уже истекло. Обычная смена кассы возможна после 12 месяцев членства, с уведомлением за 2 полных месяца до конца месяца.",
					dayLabel(until, locale)))
			} else {
				line(fmt.Sprintf("The Sonderkündigungsrecht (§ 175 (4) SGB V) for this rise ran until %s and has expired. A regular switch is possible after 12 months of membership, with two full months' notice to the end of a month.",
					dayLabel(until, locale)))
			}
		} else if ru {
			line(fmt.Sprintf("Sonderkündigungsrecht (§ 175 Abs. 4 SGB V): при повышении можно сменить кассу и без 12 месяцев членства — до %s (конец месяца, с которого действует новый взнос). Достаточно вступить в новую кассу и сослаться на Sonderkündigung, формальности она берёт на себя; членство закончится %s, до тех пор действует новый взнос.",
				dayLabel(until, locale), dayLabel(ends, locale)))
		} else {
			line(fmt.Sprintf("Sonderkündigungsrecht (§ 175 (4) SGB V): after a rise you may switch even before 12 months of membership — until %s (the end of the month the new rate first applies). Joining the new insurer and citing the Sonderkündigung is enough, it handles the rest; the membership ends on %s, the new rate applies until then.",
				dayLabel(until, locale), dayLabel(ends, locale)))
		}
	} else if ru {
		line("Обычная смена кассы возможна после 12 месяцев членства, с уведомлением за 2 полных месяца до конца месяца.")
	} else {
		line("A regular switch is possible after 12 months of membership, with two full months' notice to the end of a month.")
	}
	if ru {
		line("С 30.07.2026 кассы не обязаны лично сообщать о повышении Zusatzbeitrag. Это справка, а не рекомендация какой-либо кассы: сравните и услуги (бонусы, Zusatzleistungen), а не только ставку.")
	} else {
		line("Since 30 July 2026 insurers no longer have to tell members about a rise. This is information, not a recommendation of any insurer: compare services (bonuses, extra benefits), not only the rate.")
	}
	return key, title, b.String(), due, true
}
