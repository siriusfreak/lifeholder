package utilities

import (
	"slices"
	"time"

	"github.com/shopspring/decimal"
)

// Heating share per month in ‰ of a year (Gradtagzahlen, the usual VDI 3807 / DIN 4713 table): gas and
// district heating are spread over the year by it, electricity and water evenly.
var heatPromille = [12]float64{170, 150, 130, 80, 40, 13.3, 13.3, 13.3, 30, 80, 120, 160}

// gapThreshold is the share of the projected cost above which the expected balance gets a to-do.
var gapThreshold = decimal.NewFromInt(15)

// defaultConversion is used for a gas meter in m³ without a factor (Brennwert ≈ 11, Zustandszahl ≈ 0.95).
var defaultConversion = decimal.RequireFromString("10.5")

// maxSpanDays is how far back readings are used for the rate.
const maxSpanDays = 400

// minSpanDays is the shortest span a projection is made from.
const minSpanDays = 14

// Reasons a projection is missing.
const (
	NoProjReadings = "readings" // fewer than two readings 14 days apart
	NoProjTariff   = "tariff"   // no Arbeitspreis
)

// Projection is the expected balance of the current billing year.
type Projection struct {
	PeriodFrom, PeriodTo time.Time // the billing year [from, to)
	From, To             time.Time // the readings used
	Units                decimal.Decimal
	DailyUnits           decimal.Decimal
	AnnualUnits          decimal.Decimal // meter units per billing year
	AnnualBilled         decimal.Decimal // billed units (kWh for gas in m³)
	ConversionEstimated  bool
	Cost                 decimal.Decimal // projected cost of the billing year (Arbeitspreis + Grundpreis)
	PaidSoFar            decimal.Decimal // Abschläge found in bookings since the period began
	PaidMonths           int
	Planned              bool            // no bookings found: the Abschläge are the planned ones
	Abschlaege           decimal.Decimal // expected Abschläge of the billing year
	Balance              decimal.Decimal // Abschläge − cost: > 0 Guthaben, < 0 Nachzahlung
	GapPct               decimal.Decimal // |balance| / cost × 100
	SuggestedAbschlag    decimal.Decimal // cost / 12, rounded up to whole euros
}

// OverThreshold reports a gap worth a to-do.
func (p Projection) OverThreshold() bool { return p.GapPct.GreaterThan(gapThreshold) }

func dayOf(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

func monthOf(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC) }

// billingYear is the billing year that contains today: the period start's anniversaries (the calendar
// year without one).
func billingYear(start *time.Time, today time.Time) (from, to time.Time) {
	from = time.Date(today.Year(), 1, 1, 0, 0, 0, 0, time.UTC)
	if start != nil {
		s := dayOf(*start)
		from = time.Date(today.Year(), s.Month(), s.Day(), 0, 0, 0, 0, time.UTC)
		if from.After(today) {
			from = from.AddDate(-1, 0, 0)
		}
	}
	return from, from.AddDate(1, 0, 0)
}

// yearShare is the share of a year's consumption that falls into [from, to) for the kind.
func yearShare(kind string, from, to time.Time) float64 {
	heat := kind == KindGas || kind == KindHeat
	share := 0.0
	for d := dayOf(from); d.Before(to); d = d.AddDate(0, 0, 1) {
		if !heat {
			share += 1 / 365.25
			continue
		}
		days := time.Date(d.Year(), d.Month()+1, 0, 0, 0, 0, 0, time.UTC).Day()
		share += heatPromille[d.Month()-1] / 1000 / float64(days)
	}
	return share
}

// usableReadings are the readings after the last meter change (a value lower than the one before)
// within maxSpanDays of the newest, oldest first.
func usableReadings(rs []Reading) []Reading {
	xs := slices.Clone(rs)
	slices.SortFunc(xs, func(a, b Reading) int { return a.ReadOn.Compare(b.ReadOn) })
	start := 0
	for i := 1; i < len(xs); i++ {
		if xs[i].Value.LessThan(xs[i-1].Value) {
			start = i
		}
	}
	xs = xs[start:]
	if len(xs) == 0 {
		return nil
	}
	last := xs[len(xs)-1].ReadOn
	i := slices.IndexFunc(xs, func(r Reading) bool { return last.Sub(r.ReadOn).Hours()/24.0 <= maxSpanDays })
	return xs[i:]
}

// Project computes the expected balance of the billing year containing today from the readings, the
// tariff and the Abschläge paid (or planned); ok=false names the reason.
func Project(c Contract, readings []Reading, paid []MonthPaid, today time.Time) (Projection, string) {
	return ProjectSteps(c, nil, readings, paid, today)
}

// segment is a stretch [From, To) under one price.
type segment struct {
	From, To time.Time
	UnitCt   *decimal.Decimal
	BaseYear *decimal.Decimal
}

// priceSegments splits [from, to) by the contract's price steps; before the first step (or without any) the
// contract's own price applies.
func priceSegments(c Contract, prices []Price, from, to time.Time) []segment {
	xs := slices.Clone(prices)
	slices.SortFunc(xs, func(a, b Price) int { return a.ValidFrom.Compare(b.ValidFrom) })
	cur := segment{From: from, UnitCt: c.UnitPriceCt, BaseYear: c.BasePriceYear}
	if len(xs) > 0 && !dayOf(xs[0].ValidFrom).After(from) {
		cur.UnitCt, cur.BaseYear = nil, nil
	}
	apply := func(p Price) {
		if p.UnitPriceCt != nil {
			cur.UnitCt = p.UnitPriceCt
		}
		if p.BasePriceMonth != nil {
			y := p.BasePriceMonth.Mul(decimal.NewFromInt(12))
			cur.BaseYear = &y
		}
	}
	var out []segment
	for _, p := range xs {
		vf := dayOf(p.ValidFrom)
		if !vf.After(from) {
			apply(p)
			continue
		}
		if !vf.Before(to) {
			break
		}
		cur.To = vf
		out = append(out, cur)
		cur = segment{From: vf, UnitCt: cur.UnitCt, BaseYear: cur.BaseYear}
		apply(p)
	}
	cur.To = to
	return append(out, cur)
}

// PriceAt is the price in force on day: the latest step from day on, else the contract's own.
func PriceAt(c Contract, prices []Price, day time.Time) (unitCt, baseYear *decimal.Decimal, step *Price) {
	segs := priceSegments(c, prices, dayOf(day), dayOf(day).AddDate(0, 0, 1))
	for i := len(prices) - 1; i >= 0; i-- {
		if !dayOf(prices[i].ValidFrom).After(dayOf(day)) {
			p := prices[i]
			step = &p
			break
		}
	}
	return segs[0].UnitCt, segs[0].BaseYear, step
}

// NoProjEnded: the contract's supply does not reach into the billing year.
const NoProjEnded = "ended"

// ProjectSteps is Project over the contract's supply window within the billing year and across its price
// steps.
func ProjectSteps(c Contract, prices []Price, readings []Reading, paid []MonthPaid, today time.Time) (Projection, string) {
	today = dayOf(today)
	xs := usableReadings(readings)
	if len(xs) < 2 {
		return Projection{}, NoProjReadings
	}
	first, last := xs[0], xs[len(xs)-1]
	days := last.ReadOn.Sub(first.ReadOn).Hours() / 24
	if days < minSpanDays {
		return Projection{}, NoProjReadings
	}
	p := Projection{From: dayOf(first.ReadOn), To: dayOf(last.ReadOn)}
	p.PeriodFrom, p.PeriodTo = billingYear(c.PeriodStart, today)
	wFrom, wTo := p.PeriodFrom, p.PeriodTo
	if c.SupplyFrom != nil && dayOf(*c.SupplyFrom).After(wFrom) {
		wFrom = dayOf(*c.SupplyFrom)
	}
	if c.SupplyTo != nil && dayOf(*c.SupplyTo).AddDate(0, 0, 1).Before(wTo) {
		wTo = dayOf(*c.SupplyTo).AddDate(0, 0, 1)
	}
	if !wFrom.Before(wTo) {
		return Projection{}, NoProjEnded
	}
	fullYear := wFrom.Equal(p.PeriodFrom) && wTo.Equal(p.PeriodTo)
	segs := priceSegments(c, prices, wFrom, wTo)
	for _, sg := range segs {
		if sg.UnitCt == nil {
			return Projection{}, NoProjTariff
		}
	}
	p.PeriodFrom, p.PeriodTo = wFrom, wTo
	p.Units = last.Value.Sub(first.Value)
	p.DailyUnits = p.Units.Div(decimal.NewFromFloat(days)).Round(3)
	share := yearShare(c.Kind, p.From, p.To)
	p.AnnualUnits = p.Units.Div(decimal.NewFromFloat(share)).Round(1)
	p.AnnualBilled = p.AnnualUnits
	conv := decimal.NewFromInt(1)
	if c.Kind == KindGas && c.Unit == UnitM3 {
		conv = defaultConversion
		if c.Conversion != nil && c.Conversion.IsPositive() {
			conv = *c.Conversion
		} else {
			p.ConversionEstimated = true
		}
		p.AnnualBilled = p.AnnualUnits.Mul(conv).Round(1)
	}
	hundred := decimal.NewFromInt(100)
	if fullYear && len(segs) == 1 {
		p.Cost = p.AnnualBilled.Mul(*segs[0].UnitCt).Div(hundred)
		if segs[0].BaseYear != nil {
			p.Cost = p.Cost.Add(*segs[0].BaseYear)
		}
	} else {
		wShare := 1.0
		if !fullYear {
			wShare = yearShare(c.Kind, wFrom, wTo)
		}
		windowUnits := p.AnnualBilled.Mul(decimal.NewFromFloat(wShare))
		for _, sg := range segs {
			part := decimal.NewFromInt(1)
			if len(segs) > 1 {
				part = decimal.NewFromFloat(yearShare(c.Kind, sg.From, sg.To) / yearShare(c.Kind, wFrom, wTo))
			}
			p.Cost = p.Cost.Add(windowUnits.Mul(part).Mul(*sg.UnitCt).Div(hundred))
			if sg.BaseYear != nil {
				d := sg.To.Sub(sg.From).Hours() / 24
				p.Cost = p.Cost.Add(sg.BaseYear.Mul(decimal.NewFromFloat(d / 365)))
			}
		}
	}
	p.Cost = p.Cost.Round(2)

	abschlag := decimal.Zero
	if c.Abschlag != nil {
		abschlag = *c.Abschlag
	}
	inWindow := 12
	if !fullYear {
		inWindow = 0
		end := monthOf(wTo)
		if wTo.Day() > 1 {
			end = end.AddDate(0, 1, 0)
		}
		for m := monthOf(wFrom); m.Before(end); m = m.AddDate(0, 1, 0) {
			inWindow++
		}
	}
	months := map[time.Time]bool{}
	for _, m := range paid {
		mo := monthOf(m.Month)
		// Whole months from the period's first: a billing year starting mid-month still has twelve.
		if mo.Before(monthOf(p.PeriodFrom)) || !mo.Before(monthOf(p.PeriodTo)) || mo.After(today) {
			continue
		}
		p.PaidSoFar = p.PaidSoFar.Add(m.Amount)
		months[mo] = true
	}
	p.PaidMonths = len(months)
	if p.PaidMonths == 0 {
		p.Planned = true
		p.Abschlaege = abschlag.Mul(decimal.NewFromInt(int64(inWindow)))
	} else {
		remaining := max(inWindow-p.PaidMonths, 0)
		// Without a known Abschlag the months left are valued at what was paid on average so far.
		if c.Abschlag == nil || !c.Abschlag.IsPositive() {
			abschlag = p.PaidSoFar.Div(decimal.NewFromInt(int64(p.PaidMonths)))
		}
		p.Abschlaege = p.PaidSoFar.Add(abschlag.Mul(decimal.NewFromInt(int64(remaining))))
	}
	p.Balance = p.Abschlaege.Sub(p.Cost).Round(2)
	if p.Cost.IsPositive() {
		p.GapPct = p.Balance.Abs().Mul(decimal.NewFromInt(100)).Div(p.Cost).Round(1)
	}
	p.SuggestedAbschlag = p.Cost.Div(decimal.NewFromInt(int64(max(inWindow, 1)))).Ceil()
	return p, ""
}

// MeterYear is a meter's consumption in one calendar year (Rolling: the last 365 days up to To).
type MeterYear struct {
	Year      int
	Rolling   bool
	From, To  time.Time // [From, To)
	Units     decimal.Decimal
	Estimated bool // extrapolated from readings inside the year (no readings bracket its ends)
}

// MeterYears is a meter's consumption per calendar year across all its contracts, plus the rolling 365 days up
// to today: interpolated between readings where they bracket the ends (ConsumptionBetween), else extrapolated
// from the readings inside the stretch by the Gradtagzahlen (gas, heat) or evenly (AnnualUnits).
func MeterYears(kind string, rs []Reading, today time.Time) []MeterYear {
	today = dayOf(today)
	xs := usableReadings(rs)
	if len(xs) < 2 {
		return nil
	}
	measure := func(from, to time.Time) (decimal.Decimal, bool, bool) {
		if v := ConsumptionBetween(xs, from, to); v != nil {
			return *v, false, true
		}
		// Extrapolate from the readings around the stretch (up to 200 days beyond each end).
		var in []Reading
		for _, r := range xs {
			if !r.ReadOn.Before(from.AddDate(0, 0, -200)) && r.ReadOn.Before(to.AddDate(0, 0, 200)) {
				in = append(in, r)
			}
		}
		if len(in) < 2 || in[len(in)-1].ReadOn.Sub(in[0].ReadOn).Hours()/24 < 60 {
			return decimal.Zero, false, false
		}
		units := in[len(in)-1].Value.Sub(in[0].Value)
		sh := yearShare(kind, in[0].ReadOn, in[len(in)-1].ReadOn)
		whole := yearShare(kind, from, to)
		if sh <= 0 {
			return decimal.Zero, false, false
		}
		return units.Mul(decimal.NewFromFloat(whole / sh)).Round(1), true, true
	}
	var out []MeterYear
	for y := xs[0].ReadOn.Year(); y < today.Year(); y++ {
		from := time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC)
		to := from.AddDate(1, 0, 0)
		if v, est, ok := measure(from, to); ok {
			out = append(out, MeterYear{Year: y, From: from, To: to, Units: v, Estimated: est})
		}
	}
	to := today.AddDate(0, 0, 1)
	from := to.AddDate(0, 0, -365)
	if last := xs[len(xs)-1].ReadOn; to.After(last.AddDate(0, 0, 1)) {
		to = dayOf(last).AddDate(0, 0, 1)
		from = to.AddDate(0, 0, -365)
	}
	if v, est, ok := measure(from, to); ok {
		out = append(out, MeterYear{Year: to.AddDate(0, 0, -1).Year(), Rolling: true, From: from, To: to, Units: v, Estimated: est})
	}
	return out
}

// ConsumptionBetween interpolates the meter between two days from readings that bracket each day within
// 45 days (nil when the readings do not cover it).
func ConsumptionBetween(rs []Reading, from, to time.Time) *decimal.Decimal {
	xs := usableReadings(rs)
	a, okA := valueAt(xs, from)
	b, okB := valueAt(xs, to)
	if !okA || !okB {
		return nil
	}
	v := b.Sub(a).Round(1)
	return &v
}

func valueAt(xs []Reading, d time.Time) (decimal.Decimal, bool) {
	d = dayOf(d)
	const near = 45 * 24 * time.Hour
	for i, r := range xs {
		if dayOf(r.ReadOn).Equal(d) {
			return r.Value, true
		}
		if r.ReadOn.After(d) {
			if i == 0 {
				return decimal.Zero, false
			}
			prev := xs[i-1]
			if d.Sub(prev.ReadOn) > near || r.ReadOn.Sub(d) > near {
				return decimal.Zero, false
			}
			span := r.ReadOn.Sub(prev.ReadOn).Hours()
			part := d.Sub(prev.ReadOn).Hours()
			return prev.Value.Add(r.Value.Sub(prev.Value).Mul(decimal.NewFromFloat(part / span))), true
		}
	}
	return decimal.Zero, false
}
