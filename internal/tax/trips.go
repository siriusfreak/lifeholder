package tax

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	tripsport "github.com/siriusfreak/lifeholder/internal/taxtrips/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The trips register (roadmap T10/G13 Reisekosten, T08 Bewerbungskosten, T09 Umzugskosten;
// ARCHITECTURE.md §9.38). Trips, their costs, application mails and moves are the owner's own,
// private rows; this file holds the model and the pure calculation, trips_detect.go the matching,
// trips_service.go the refresh and the owner's decisions, rules_trips.go the findings R100–R104.
//
// Law (checked 2026-11-21 for VZ 2025 and 2026):
//   - Verpflegungsmehraufwand §9 Abs. 4a EStG: 14 € for a day away more than 8 hours without an
//     overnight stay and for the day of arrival and of departure of a trip with one, 28 € per day
//     away 24 hours (Satz 3); abroad the BMF country rates (Satz 5; BMF 02.12.2024 for 2025,
//     05.12.2025 for 2026; a country not listed takes Luxembourg's rates); only the first three
//     months at the same place (Satz 6), restarted by an interruption of at least four weeks
//     (Satz 7), counted only while the place is visited on at least three days a week (Rz. 55 BMF
//     25.11.2020); cut per meal the employer provides by 20 % (breakfast) / 40 % (lunch, dinner) of
//     the 24-hour rate, per day and at most down to 0 € (Satz 8, Rz. 73–79).
//   - Fahrtkosten §9 Abs. 1 Satz 3 Nr. 4a EStG: the actual tickets, or 0.30 € per km with the own
//     car (§5 Abs. 2 BRKG).
//   - Übernachtungskosten §9 Abs. 1 Satz 3 Nr. 5a EStG: only actual costs (Rz. 117); a bill with
//     breakfast in one price is cut by 20 % of the 24-hour rate per breakfast (Rz. 118).
//   - Tax-free employer reimbursements (§3 Nr. 16 EStG) reduce the Werbungskosten: Anlage N Kz 420
//     (travel) and Kz 490 (meals).
//   - Anlage N 2025 lines 65–77: Fahrt- (66), Übernachtungs- (67) and Reisenebenkosten (68), sum Kz
//     410, reimbursed Kz 420; days Kz 470 (> 8 h), 471 (arrival/departure), 472 (24 h), Kürzung Kz
//     473, abroad Kz 474, reimbursed Kz 490. Bewerbungs- and Umzugskosten are "Sonstiges" in the
//     weitere Werbungskosten (line 62, sum Kz 380).

// The register's records are taxtrips's (taxtrips/port): the core reads and writes them through
// port.Store and keeps the calculation below.
type (
	TripKind          = tripsport.TripKind
	TripStatus        = tripsport.TripStatus
	CostKind          = tripsport.CostKind
	CostStatus        = tripsport.CostStatus
	Trip              = tripsport.Trip
	TripCost          = tripsport.TripCost
	ClaimKind         = tripsport.ClaimKind
	ClaimStatus       = tripsport.ClaimStatus
	WorkClaim         = tripsport.WorkClaim
	Application       = tripsport.Application
	TripFacts         = tripsport.TripFacts
	ApplicationSignal = tripsport.ApplicationSignal
)

const (
	TripBusiness          = tripsport.TripBusiness
	TripInterview         = tripsport.TripInterview
	TripSuggested         = tripsport.TripSuggested
	TripAccepted          = tripsport.TripAccepted
	TripExcluded          = tripsport.TripExcluded
	TripFromCalendar      = tripsport.TripFromCalendar
	TripManual            = tripsport.TripManual
	CostTransport         = tripsport.CostTransport
	CostLodging           = tripsport.CostLodging
	CostOther             = tripsport.CostOther
	CostReimbursement     = tripsport.CostReimbursement
	CostRemoval           = tripsport.CostRemoval
	CostSuggested         = tripsport.CostSuggested
	CostLinked            = tripsport.CostLinked
	CostExcluded          = tripsport.CostExcluded
	CostSourceMail        = tripsport.CostSourceMail
	CostSourceDocument    = tripsport.CostSourceDocument
	CostSourceTransaction = tripsport.CostSourceTransaction
	CostSourceManual      = tripsport.CostSourceManual
	CostSourceEmail       = tripsport.CostSourceEmail
	ClaimTrips            = tripsport.ClaimTrips
	ClaimApplication      = tripsport.ClaimApplication
	ClaimMove             = tripsport.ClaimMove
	ClaimSuggested        = tripsport.ClaimSuggested
	ClaimAccepted         = tripsport.ClaimAccepted
	ClaimDismissed        = tripsport.ClaimDismissed
	ApplicationSent       = tripsport.ApplicationSent
	ApplicationInterview  = tripsport.ApplicationInterview
)

// --- the calculation of one trip ---

// DayRate says which allowance a day earns.
type DayRate string

const (
	DayOver8h DayRate = "over8h" // one-day trip, more than 8 hours away (Kz 470)
	DayArrDep DayRate = "arrdep" // day of arrival or departure (Kz 471)
	DayFull   DayRate = "full"   // 24 hours away (Kz 472)
)

// TripDay is one day of a trip in the calculation.
type TripDay struct {
	Date      time.Time
	Rate      DayRate
	Allowance decimal.Decimal // before the Kürzung; zero on a day past the three-month limit
	Cut       decimal.Decimal // Kürzung for provided meals (at most Allowance)
	Limited   bool            // past the three-month limit at the same place
	// Overlap: another trip has this day (one allowance per day; BMF 05.12.2025 p. 2: with several
	// trips on one day only the highest allowance counts).
	Overlap bool
	// OtherYear: the day belongs to another Veranlagungszeitraum (a trip across the year end; the
	// allowance counts in the year of the day, §11 Abs. 2 EStG, at that year's rates).
	OtherYear bool
}

// TripCalc is the calculation of one trip for one year (p.Year): only the trip's days in that year
// and only the costs and credits paid in it (§11 Abs. 2 EStG: Werbungskosten count in the year they
// are paid) are counted.
type TripCalc struct {
	Days    []TripDay
	Foreign bool
	// Rate is the place's rate (the domestic 14/28 € or the BMF country rate).
	Rate ForeignRate
	// Meal allowance before and after the Kürzung, and the day counts of lines 470–472.
	Meals      decimal.Decimal
	MealCut    decimal.Decimal
	DaysOver8h int
	DaysArrDep int
	DaysFull   int
	Limited    int // days past the three-month limit
	Overlap    int // days another trip has
	// Travel costs: transport (tickets + car), the car part, lodging after the breakfast cut, the
	// breakfast cut itself, Reisenebenkosten.
	Fahrt        decimal.Decimal
	Car          decimal.Decimal
	Lodging      decimal.Decimal
	BreakfastCut decimal.Decimal
	Other        decimal.Decimal
	// Credits are the linked reimbursement credits; ReimbTravel / ReimbMeals what counts as
	// reimbursed (the owner's figures when known, else the credits split by ReimbSplit), each capped
	// at the costs it reimburses (§3 Nr. 16 is tax-free only up to them).
	Credits     decimal.Decimal
	ReimbTravel decimal.Decimal
	ReimbMeals  decimal.Decimal
	ReimbSplit  ReimbSplit
	// Net is what the trip adds to the Werbungskosten.
	Net decimal.Decimal
}

// ReimbSplit says where a trip's Kz 420 / Kz 490 split of the employer's reimbursement comes from.
type ReimbSplit string

const (
	ReimbSplitNone    ReimbSplit = ""        // nothing reimbursed and nothing entered
	ReimbSplitGiven   ReimbSplit = "given"   // the owner's figures (reimbursement_known): used as given
	ReimbSplitMeals   ReimbSplit = "meals"   // only a total, equal to the trip's Verpflegungspauschalen: meals first
	ReimbSplitAssumed ReimbSplit = "assumed" // only a total: travel and hotel first (Kz 420), the rest meals — assumed
)

// splitTolerance is how far a reimbursed total may be from the Verpflegungspauschalen and still be
// read as their reimbursement (rounding in the employer's Reisekostenabrechnung).
var splitTolerance = decimal.RequireFromString("0.01")

// matchesPauschalen reports a reimbursed total that equals (within a cent) the trip's
// Verpflegungspauschalen, before or after the Kürzung for provided meals.
func matchesPauschalen(total, meals, mealsNet decimal.Decimal) bool {
	if !total.IsPositive() {
		return false
	}
	for _, m := range []decimal.Decimal{mealsNet, meals} {
		if m.IsPositive() && total.Sub(m).Abs().LessThanOrEqual(splitTolerance) {
			return true
		}
	}
	return false
}

// TravelCosts is Fahrt + Lodging + Other (Kz 410).
func (c TripCalc) TravelCosts() decimal.Decimal { return c.Fahrt.Add(c.Lodging).Add(c.Other) }

// MealsNet is the allowance after the Kürzung.
func (c TripCalc) MealsNet() decimal.Decimal { return c.Meals.Sub(c.MealCut) }

// tripRate returns the 24-hour and the partial rate of the trip's place.
func tripRate(year int, x ExtraParams, t Trip) (ForeignRate, bool) {
	if t.Foreign() {
		r, ok := ForeignRateFor(year, t.RateKey)
		return r, ok
	}
	return ForeignRate{Key: "", Full: x.VerpflegungFull, Partial: x.VerpflegungPartial}, true
}

// ComputeTrip calculates one trip for the year p.Year; limited are the days past the three-month
// limit (threeMonthLimits).
func ComputeTrip(p TripParams, x ExtraParams, t Trip, limited map[time.Time]bool) TripCalc {
	return computeTrip(p, x, t, limited, nil)
}

// dayRateOf is the kind of the i-th of n days of a trip (§9 Abs. 4a Satz 3 EStG).
func dayRateOf(i, n int) DayRate {
	switch {
	case n == 1:
		return DayOver8h
	case i == 0 || i == n-1:
		return DayArrDep
	}
	return DayFull
}

// computeTrip is ComputeTrip with the days another trip has (overlap).
func computeTrip(p TripParams, x ExtraParams, t Trip, limited, overlap map[time.Time]bool) TripCalc {
	rate, ok := tripRate(p.Year, x, t)
	if !ok {
		rate = ForeignRate{Full: x.VerpflegungFull, Partial: x.VerpflegungPartial}
	}
	c := TripCalc{Foreign: t.Foreign(), Rate: rate}
	n := t.Days()
	for i := range n {
		d := TripDay{Date: t.StartOn.AddDate(0, 0, i), Rate: dayRateOf(i, n)}
		switch {
		case d.Date.Year() != p.Year:
			d.OtherYear = true
		case limited[d.Date]:
			d.Limited = true
			c.Limited++
		case overlap[d.Date]:
			d.Overlap = true
			c.Overlap++
		default:
			d.Allowance = rate.Partial.Value
			if d.Rate == DayFull {
				d.Allowance = rate.Full.Value
			}
			switch d.Rate {
			case DayOver8h:
				c.DaysOver8h++
			case DayArrDep:
				c.DaysArrDep++
			case DayFull:
				c.DaysFull++
			}
		}
		c.Days = append(c.Days, d)
	}
	cutMeals(p, rate, c.Days, t.Breakfasts, t.Lunches, t.Dinners)
	for _, d := range c.Days {
		c.Meals = c.Meals.Add(d.Allowance)
		c.MealCut = c.MealCut.Add(d.Cut)
	}

	// The own car's kilometres and the owner's reimbursement figures belong to the trip's year.
	inYear := t.Year == p.Year
	if inYear {
		c.Car = t.CarKm.Mul(p.KmCar.Value).Round(2)
	}
	c.Fahrt = c.Car
	var lodging decimal.Decimal
	breakfastBill := t.HotelBreakfast
	for _, k := range t.Costs {
		if !k.Counts() || k.On.Year() != p.Year {
			continue // §11 Abs. 2 EStG: a cost counts in the year it was paid
		}
		switch k.Kind {
		case CostTransport:
			c.Fahrt = c.Fahrt.Add(k.Amount)
		case CostLodging:
			lodging = lodging.Add(k.Amount)
			breakfastBill = breakfastBill || k.Breakfast
		case CostOther:
			c.Other = c.Other.Add(k.Amount)
		case CostReimbursement:
			c.Credits = c.Credits.Add(k.Amount)
		}
	}
	// Rz. 118: a hotel bill with breakfast in one price is cut by 20 % of the place's 24-hour rate per
	// breakfast the owner paid with it. A morning whose breakfast the employer provided (Breakfasts)
	// is cut from the allowance instead (§9 Abs. 4a Satz 8 EStG), never from the bill as well.
	if nights := n - 1 - t.Breakfasts; breakfastBill && lodging.IsPositive() && nights > 0 {
		c.BreakfastCut = decimal.Min(lodging, p.MealCutBreakfast.Value.Mul(rate.Full.Value).Mul(decimal.NewFromInt(int64(nights))).Round(2))
	}
	c.Lodging = lodging.Sub(c.BreakfastCut)

	travel, meals := c.TravelCosts(), c.MealsNet()
	// The owner's split (plan_trip reimbursed_travel/meals) is used as given. With only a total (the
	// credits, an expense statement's amount), a total equal to the Verpflegungspauschalen is the
	// meal allowance the employer paid (Kz 490 first); otherwise travel and hotel first (Kz 420), an
	// assumption R101 says so.
	switch {
	case t.ReimbursementKnown:
		c.ReimbSplit = ReimbSplitGiven
		if inYear {
			c.ReimbTravel, c.ReimbMeals = t.ReimbursedTravel, t.ReimbursedMeals
		}
	case !c.Credits.IsPositive():
	case matchesPauschalen(c.Credits, c.Meals, meals):
		// All of it is meals; a part above the allowance after the Kürzung is no travel reimbursement
		// (it is capped off below, never shifted to Kz 420).
		c.ReimbSplit = ReimbSplitMeals
		c.ReimbMeals = c.Credits
	default:
		c.ReimbSplit = ReimbSplitAssumed
		c.ReimbTravel = decimal.Min(c.Credits, travel)
		c.ReimbMeals = c.Credits.Sub(c.ReimbTravel)
	}
	c.ReimbTravel = decimal.Min(c.ReimbTravel, travel)
	c.ReimbMeals = decimal.Min(c.ReimbMeals, meals)
	c.Net = travel.Sub(c.ReimbTravel).Add(meals).Sub(c.ReimbMeals)
	return c
}

// cutMeals spreads the provided meals over the days and cuts each day's allowance (Rz. 73–79: per
// day, at most down to zero): a breakfast on the mornings after a night (the second day on), then
// the first day; lunches and dinners from the first day. At most one meal of a kind per day.
func cutMeals(p TripParams, rate ForeignRate, days []TripDay, breakfasts, lunches, dinners int) {
	n := len(days)
	if n == 0 {
		return
	}
	b := make([]int, n)
	order := make([]int, 0, n)
	for i := 1; i < n; i++ {
		order = append(order, i)
	}
	order = append(order, 0)
	for _, i := range order {
		if breakfasts <= 0 {
			break
		}
		b[i]++
		breakfasts--
	}
	main := make([]int, n)
	for i := range n {
		if lunches > 0 {
			main[i]++
			lunches--
		}
		if dinners > 0 {
			main[i]++
			dinners--
		}
	}
	for i := range days {
		cut := p.MealCutBreakfast.Value.Mul(rate.Full.Value).Mul(decimal.NewFromInt(int64(b[i]))).
			Add(p.MealCutMain.Value.Mul(rate.Full.Value).Mul(decimal.NewFromInt(int64(main[i])))).Round(2)
		days[i].Cut = decimal.Min(cut, days[i].Allowance)
	}
}

// threeMonthLimits returns, per trip, the days past the three-month limit at the same place
// (§9 Abs. 4a Satz 6, 7 EStG; Rz. 52–55 BMF 25.11.2020). Trips are grouped by destination (a trip
// without one is never limited); a gap of at least four weeks between two days there restarts the
// period (Satz 7). Within a run the period starts only in the first calendar week with at least three
// days at the place (Rz. 55: it does not begin while the place is visited on no more than two days a
// week), on that week's first day there; days from three months later on earn no allowance. context
// are trips of the year before (and other years' trips) that only carry the period over the year
// end: their days count, their limits are not returned. Excluded trips do not count.
func threeMonthLimits(p TripParams, trips []Trip, context ...Trip) map[uuid.UUID]map[time.Time]bool {
	type dayRef struct {
		d    time.Time
		trip uuid.UUID
	}
	byPlace := map[string][]dayRef{}
	seen := map[uuid.UUID]bool{}
	for _, t := range slices.Concat(trips, context) {
		place := normPlace(t.Destination)
		if place == "" || t.Status == TripExcluded || seen[t.ID] {
			continue
		}
		seen[t.ID] = true
		for i := range t.Days() {
			byPlace[place] = append(byPlace[place], dayRef{t.StartOn.AddDate(0, 0, i), t.ID})
		}
	}
	gap := int(p.Interruption.Value.IntPart())
	perWeek := int(p.LongTermDays.Value.IntPart())
	out := map[uuid.UUID]map[time.Time]bool{}
	for _, days := range byPlace {
		slices.SortStableFunc(days, func(a, b dayRef) int { return a.d.Compare(b.d) })
		// Split into runs at interruptions of at least four weeks (gap days without activity).
		var runs [][]dayRef
		var last time.Time
		for i, r := range days {
			if i > 0 && r.d.Equal(last) {
				// Two trips on one day: the day counts once, both trips get its limit.
				runs[len(runs)-1] = append(runs[len(runs)-1], r)
				continue
			}
			if i == 0 || int(r.d.Sub(last).Hours()/24)-1 >= gap {
				runs = append(runs, nil)
			}
			runs[len(runs)-1] = append(runs[len(runs)-1], r)
			last = r.d
		}
		for _, run := range runs {
			ds := make([]time.Time, len(run))
			for i, r := range run {
				ds[i] = r.d
			}
			start, ok := longTermStart(ds, perWeek)
			if !ok {
				continue
			}
			end := start.AddDate(0, 3, 0)
			for _, r := range run {
				if !r.d.Before(end) {
					if out[r.trip] == nil {
						out[r.trip] = map[time.Time]bool{}
					}
					out[r.trip][r.d] = true
				}
			}
		}
	}
	return out
}

// longTermStart is the first day of the first calendar week (Monday to Sunday) with at least perWeek
// distinct days at the place (days sorted, possibly repeated).
func longTermStart(days []time.Time, perWeek int) (time.Time, bool) {
	var week, first time.Time
	count := 0
	for i, d := range days {
		if i > 0 && d.Equal(days[i-1]) {
			continue
		}
		if monday := d.AddDate(0, 0, -((int(d.Weekday()) + 6) % 7)); !monday.Equal(week) {
			week, first, count = monday, d, 0
		}
		if count++; count >= perWeek {
			return first, true
		}
	}
	return time.Time{}, false
}

// normPlace normalises a destination for the three-month grouping.
func normPlace(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

// --- the year's totals ---

// TripTotals are one owner's Anlage N lines of the trips in a set (accepted, or every trip that is
// not excluded for an estimate).
type TripTotals struct {
	Trips        int
	Fahrt        decimal.Decimal // line 66
	Lodging      decimal.Decimal // line 67
	Other        decimal.Decimal // line 68
	ReimbTravel  decimal.Decimal // Kz 420
	DaysOver8h   int             // Kz 470
	DaysArrDep   int             // Kz 471
	DaysFull     int             // Kz 472
	MealsOver8h  decimal.Decimal // Kz 470 × 14 €
	MealsArrDep  decimal.Decimal // Kz 471 × 14 €
	MealsFull    decimal.Decimal // Kz 472 × 28 €
	MealCut      decimal.Decimal // Kz 473 (domestic trips)
	MealsForeign decimal.Decimal // Kz 474 (after the Kürzung)
	ReimbMeals   decimal.Decimal // Kz 490
	Limited      int             // days past the three-month limit
	Net          decimal.Decimal
}

// Travel is Kz 410.
func (t TripTotals) Travel() decimal.Decimal { return t.Fahrt.Add(t.Lodging).Add(t.Other) }

// TripCalcs computes every trip of the register for the year p.Year: the three-month limits over all
// trips that are not excluded (context: the year before's trips, which carry a running period over
// the year end), and one allowance per day (overlapDays).
func TripCalcs(p TripParams, x ExtraParams, trips []Trip, context ...Trip) map[uuid.UUID]TripCalc {
	limits := threeMonthLimits(p, trips, context...)
	first := make(map[uuid.UUID]TripCalc, len(trips))
	for _, t := range trips {
		first[t.ID] = ComputeTrip(p, x, t, limits[t.ID])
	}
	overlap := overlapDays(trips, first)
	out := make(map[uuid.UUID]TripCalc, len(trips))
	for _, t := range trips {
		if len(overlap[t.ID]) == 0 {
			out[t.ID] = first[t.ID]
			continue
		}
		out[t.ID] = computeTrip(p, x, t, limits[t.ID], overlap[t.ID])
	}
	return out
}

// overlapDays gives each day that several trips (not excluded) cover to one of them and returns, per
// trip, the days it does not keep. With two trips on one day only one allowance counts, the higher
// one (BMF 05.12.2025, p. 2). The keeper is an accepted trip before a
// suggested one (so the accepted sum never loses a day to a trip still to decide), a business trip
// before an interview trip, then the higher allowance, then the earlier trip.
func overlapDays(trips []Trip, calcs map[uuid.UUID]TripCalc) map[uuid.UUID]map[time.Time]bool {
	type claim struct {
		t     Trip
		allow decimal.Decimal
	}
	better := func(a, b claim) bool { // a keeps the day rather than b
		if (a.t.Status == TripAccepted) != (b.t.Status == TripAccepted) {
			return a.t.Status == TripAccepted
		}
		if (a.t.Kind == TripBusiness) != (b.t.Kind == TripBusiness) {
			return a.t.Kind == TripBusiness
		}
		if !a.allow.Equal(b.allow) {
			return a.allow.GreaterThan(b.allow)
		}
		if !a.t.StartOn.Equal(b.t.StartOn) {
			return a.t.StartOn.Before(b.t.StartOn)
		}
		return a.t.ID.String() < b.t.ID.String()
	}
	byDay := map[time.Time][]claim{}
	for _, t := range trips {
		if t.Status == TripExcluded {
			continue
		}
		for _, d := range calcs[t.ID].Days {
			if d.OtherYear {
				continue
			}
			byDay[d.Date] = append(byDay[d.Date], claim{t, d.Allowance})
		}
	}
	out := map[uuid.UUID]map[time.Time]bool{}
	for day, cs := range byDay {
		if len(cs) < 2 {
			continue
		}
		keep := cs[0]
		for _, c := range cs[1:] {
			if better(c, keep) {
				keep = c
			}
		}
		for _, c := range cs {
			if c.t.ID == keep.t.ID {
				continue
			}
			if out[c.t.ID] == nil {
				out[c.t.ID] = map[time.Time]bool{}
			}
			out[c.t.ID][day] = true
		}
	}
	return out
}

// SumTrips adds up the business trips that pass keep. Interview trips never reach the Reisekosten
// lines: they are Bewerbungskosten (InterviewTripsNet), kept with the applications so a shared
// return never shows a job search as travel.
func SumTrips(x ExtraParams, trips []Trip, calcs map[uuid.UUID]TripCalc, keep func(Trip) bool) TripTotals {
	var s TripTotals
	for _, t := range trips {
		if !keep(t) || t.Kind == TripInterview {
			continue
		}
		c := calcs[t.ID]
		s.Trips++
		s.Fahrt = s.Fahrt.Add(c.Fahrt)
		s.Lodging = s.Lodging.Add(c.Lodging)
		s.Other = s.Other.Add(c.Other)
		s.ReimbTravel = s.ReimbTravel.Add(c.ReimbTravel)
		s.ReimbMeals = s.ReimbMeals.Add(c.ReimbMeals)
		s.Limited += c.Limited
		s.Net = s.Net.Add(c.Net)
		if c.Foreign {
			s.MealsForeign = s.MealsForeign.Add(c.MealsNet())
			continue
		}
		s.DaysOver8h += c.DaysOver8h
		s.DaysArrDep += c.DaysArrDep
		s.DaysFull += c.DaysFull
		s.MealCut = s.MealCut.Add(c.MealCut)
	}
	s.MealsOver8h = x.VerpflegungPartial.Value.Mul(decimal.NewFromInt(int64(s.DaysOver8h)))
	s.MealsArrDep = x.VerpflegungPartial.Value.Mul(decimal.NewFromInt(int64(s.DaysArrDep)))
	s.MealsFull = x.VerpflegungFull.Value.Mul(decimal.NewFromInt(int64(s.DaysFull)))
	return s
}

// ApplicationAmount is the Bewerbungskosten of a claim: the applications counted (the owner's number
// or the detected mails) × the amount per application, plus costs typed by hand.
func ApplicationAmount(p TripParams, claim WorkClaim, apps []Application) (count int, rate, amount decimal.Decimal) {
	for _, a := range apps {
		if a.Kind == ApplicationSent && !a.Excluded {
			count++
		}
	}
	if claim.Count != nil {
		count = *claim.Count
	}
	rate = p.ApplicationFlat.Value
	if claim.Rate != nil {
		rate = *claim.Rate
	}
	return count, rate, rate.Mul(decimal.NewFromInt(int64(count))).Add(claim.Extra).Round(2)
}

// InterviewTripsNet is what the accepted interview trips add (computed like any trip: tickets,
// 0.30 €/km, meal allowances, minus what the prospective employer reimbursed); it goes with the
// Bewerbungskosten.
func InterviewTripsNet(calcs map[uuid.UUID]TripCalc, trips []Trip) decimal.Decimal {
	var sum decimal.Decimal
	for _, t := range trips {
		if t.Kind == TripInterview && t.Status == TripAccepted {
			sum = sum.Add(calcs[t.ID].Net)
		}
	}
	return sum
}

// MoveAmount is the Umzugskosten of a move claim: the Pauschale for the persons moving, the removal
// costs linked to it and costs typed by hand.
func MoveAmount(claim WorkClaim) (pauschale Param, removal, amount decimal.Decimal, ok bool) {
	if claim.MoveOn == nil {
		return Param{}, decimal.Zero, decimal.Zero, false
	}
	m, ok := MovePauschaleFor(*claim.MoveOn)
	if !ok {
		return Param{}, decimal.Zero, decimal.Zero, false
	}
	persons := 1
	if claim.Persons != nil {
		persons = *claim.Persons
	}
	pauschale = m.MoveAmount(persons)
	for _, k := range claim.Costs {
		if k.Counts() && k.Kind == CostRemoval {
			removal = removal.Add(k.Amount)
		}
	}
	return pauschale, removal, pauschale.Value.Add(removal).Add(claim.Extra), true
}

// --- the items an accepted claim puts into the return ---

// Origins of the trips items.
const (
	originTrips       = "rule:R100"
	originApplication = "rule:R103"
	originMove        = "rule:R104"
)

// tripItemParts are the trips items per owner: their key part, Kennzahl and German description.
var tripItemParts = []struct {
	part, kz, desc string
	negative       bool
}{
	{"fahrt", "410", "Reisekosten: Fahrtkosten", false},
	{"uebernachtung", "410", "Reisekosten: Übernachtungskosten", false},
	{"neben", "410", "Reisekosten: Reisenebenkosten", false},
	{"ag_reise", "420", "Reisekosten: vom Arbeitgeber steuerfrei ersetzt", true},
	{"vma8", "470", "Verpflegungsmehraufwand Inland > 8 Std.", false},
	{"vma_anab", "471", "Verpflegungsmehraufwand Inland An-/Abreisetage", false},
	{"vma24", "472", "Verpflegungsmehraufwand Inland 24 Std.", false},
	{"kuerzung", "473", "Kürzung wegen Mahlzeitengestellung", true},
	{"ausland", "474", "Verpflegungsmehraufwand Ausland", false},
	{"ag_vma", "490", "Verpflegung: vom Arbeitgeber steuerfrei ersetzt", true},
}

// tripKz are the Kennzahlen of the Reisekosten lines; items with them are not weitere Werbungskosten.
var tripKz = map[string]bool{"410": true, "420": true, "470": true, "471": true, "472": true, "473": true,
	"474": true, "490": true}

// isTripLine reports whether an item belongs on the Reisekosten lines of Anlage N.
func isTripLine(it Item) bool { return it.Category == CatWKOther && tripKz[it.Kz] }

// TripItemKey is the origin key of a trips item of an owner.
func TripItemKey(owner uuid.UUID, part string) string { return "trips:" + owner.String() + ":" + part }

// wantItem is an item the owner's accepted claims call for.
type wantItem struct {
	Origin     string
	Key        string
	Kz         string
	Desc       string
	Amount     decimal.Decimal
	Adjustment bool
	Visibility scope.Visibility
}

// claimVisibility is the items' visibility for a claim.
func claimVisibility(c WorkClaim) scope.Visibility {
	if c.Share {
		return scope.Household
	}
	return scope.Private
}

// wantedItems lists the items of the owner's accepted claims: the trips lines (only the accepted
// trips, only while the trips claim is accepted), the Bewerbungskosten and each accepted move.
// A shared Bewerbungskosten item says only "Weitere Werbungskosten": the spouse sees the amount,
// never that it was a job search.
func wantedItems(p TripParams, x ExtraParams, owner uuid.UUID, f TripFacts) []wantItem {
	var out []wantItem
	if c, ok := f.Claim(ClaimTrips, ""); ok && c.Status == ClaimAccepted {
		calcs := TripCalcs(p, x, f.Trips, f.Context...)
		s := SumTrips(x, f.Trips, calcs, func(t Trip) bool { return t.Status == TripAccepted })
		vals := map[string]decimal.Decimal{"fahrt": s.Fahrt, "uebernachtung": s.Lodging, "neben": s.Other,
			"ag_reise": s.ReimbTravel, "vma8": s.MealsOver8h, "vma_anab": s.MealsArrDep, "vma24": s.MealsFull,
			"kuerzung": s.MealCut, "ausland": s.MealsForeign, "ag_vma": s.ReimbMeals}
		days := map[string]int{"vma8": s.DaysOver8h, "vma_anab": s.DaysArrDep, "vma24": s.DaysFull}
		for _, part := range tripItemParts {
			v := vals[part.part]
			if v.IsZero() {
				continue
			}
			desc := part.desc
			if d, ok := days[part.part]; ok {
				desc = fmt.Sprintf("%s (%d Tage)", desc, d)
			}
			if part.negative {
				v = v.Neg()
			}
			out = append(out, wantItem{Origin: originTrips, Key: TripItemKey(owner, part.part), Kz: part.kz, Desc: desc,
				Amount: v, Adjustment: part.negative, Visibility: claimVisibility(c)})
		}
	}
	if c, ok := f.Claim(ClaimApplication, ""); ok && c.Status == ClaimAccepted {
		n, _, amount := ApplicationAmount(p, c, f.Applications)
		amount = amount.Add(InterviewTripsNet(TripCalcs(p, x, f.Trips, f.Context...), f.Trips))
		if amount.IsPositive() {
			desc, origin := fmt.Sprintf("Bewerbungskosten (%d Bewerbungen)", n), originApplication
			if c.Share {
				// The spouse sees the item's description and origin: neither may say "job search". The
				// shared item carries the register's general origin (R100, work-related costs).
				desc, origin = "Weitere Werbungskosten", originTrips
			}
			out = append(out, wantItem{Origin: origin, Key: "application:" + owner.String(), Kz: "380",
				Desc: desc, Amount: amount, Visibility: claimVisibility(c)})
		}
	}
	for _, c := range f.Claims {
		if c.Kind != ClaimMove || c.Status != ClaimAccepted {
			continue
		}
		if _, _, amount, ok := MoveAmount(c); ok && amount.IsPositive() {
			out = append(out, wantItem{Origin: originMove, Key: "move:" + owner.String() + ":" + c.Key, Kz: "380",
				Desc: "Umzugskosten (beruflich veranlasst, Umzug " + c.Key + ")", Amount: amount.Round(2),
				Visibility: claimVisibility(c)})
		}
	}
	return out
}

// isTripsRegisterItem reports whether an item is a sum of the owner's trips register (R005 asks no
// receipt for it): flat allowances, Kürzungen and reimbursements need none, and the receipts behind
// the travel, application and move sums are kept in the private register, never linked to an item
// the spouse may see (§9.38).
func isTripsRegisterItem(it Item) bool {
	if !slices.Contains(tripOrigins, it.Origin) {
		return false
	}
	return strings.HasPrefix(it.OriginKey, "trips:") || strings.HasPrefix(it.OriginKey, "application:") ||
		strings.HasPrefix(it.OriginKey, "move:")
}
