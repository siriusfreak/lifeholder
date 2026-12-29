package utilities

import (
	"time"

	"github.com/shopspring/decimal"
)

// settleGraceDays is how long after the supply end an Abschlag still belongs to the contract (a debit on
// the 1st for the last month, bank days).
const settleGraceDays = 45

// Estimate is the expected final balance of a contract's supply window: the Abschläge paid minus the cost of
// the consumption under the price steps. It is shown («≈ +X € (оценка)»), never proposed as a receivable.
type Estimate struct {
	From, To time.Time // the supply window, To inclusive
	Units    decimal.Decimal
	Paid     decimal.Decimal
	Cost     decimal.Decimal
	// Balance > 0: a refund is expected; Low/High the range from the readings' uncertainty.
	Balance      decimal.Decimal
	Low, High    decimal.Decimal
	Interpolated bool
	Open         bool // the supply has not ended: the window runs to today
}

// Reasons an estimate is missing.
const (
	NoEstWindow   = "window"   // no supply start
	NoEstReadings = "readings" // the readings do not cover the window's ends
	NoEstTariff   = "tariff"   // a stretch has no Arbeitspreis
	NoEstPaid     = "paid"     // no Abschläge found in the window
)

func hasReadingOn(xs []Reading, d time.Time) bool {
	for _, r := range xs {
		if dayOf(r.ReadOn).Equal(dayOf(d)) {
			return true
		}
	}
	return false
}

// EstimateSettlement is the estimate of c's window [supply_from, supply_to] (to today while it runs): paid
// Abschläge of the months in [supply_from, supply_to + 45 days] − Σ over the price steps (consumption in the
// step × Arbeitspreis + days × Grundpreis per month × 12 / 365). The consumption is the meter's, interpolated
// at the step boundaries; an interpolated end widens the range by the 15 % gap threshold.
func EstimateSettlement(c Contract, prices []Price, readings []Reading, paid []MonthPaid, today time.Time) (*Estimate, string) {
	today = dayOf(today)
	if c.SupplyFrom == nil {
		return nil, NoEstWindow
	}
	e := &Estimate{From: dayOf(*c.SupplyFrom)}
	if c.SupplyTo != nil && !dayOf(*c.SupplyTo).After(today) {
		e.To = dayOf(*c.SupplyTo)
	} else {
		e.To, e.Open = today, true
	}
	if e.To.Before(e.From) {
		return nil, NoEstWindow
	}
	end := e.To.AddDate(0, 0, 1)
	xs := usableReadings(readings)
	e.Interpolated = !hasReadingOn(xs, e.From) || !hasReadingOn(xs, end) && !hasReadingOn(xs, e.To)
	hundred := decimal.NewFromInt(100)
	conv := decimal.NewFromInt(1)
	if c.Kind == KindGas && c.Unit == UnitM3 {
		conv = defaultConversion
		if c.Conversion != nil && c.Conversion.IsPositive() {
			conv = *c.Conversion
		}
	}
	energy := decimal.Zero
	for _, sg := range priceSegments(c, prices, e.From, end) {
		if sg.UnitCt == nil {
			return nil, NoEstTariff
		}
		u := ConsumptionBetween(xs, sg.From, sg.To)
		if u == nil {
			return nil, NoEstReadings
		}
		e.Units = e.Units.Add(*u)
		energy = energy.Add(u.Mul(conv).Mul(*sg.UnitCt).Div(hundred))
		if sg.BaseYear != nil {
			d := sg.To.Sub(sg.From).Hours() / 24
			e.Cost = e.Cost.Add(sg.BaseYear.Mul(decimal.NewFromFloat(d / 365)))
		}
	}
	e.Cost = e.Cost.Add(energy).Round(2)
	months := 0
	last := monthOf(e.To.AddDate(0, 0, settleGraceDays))
	for _, m := range paid {
		mo := monthOf(m.Month)
		if mo.Before(monthOf(e.From)) || mo.After(last) {
			continue
		}
		e.Paid = e.Paid.Add(m.Amount)
		months++
	}
	if months == 0 {
		return nil, NoEstPaid
	}
	e.Balance = e.Paid.Sub(e.Cost).Round(2)
	spread := decimal.Zero
	if e.Interpolated {
		spread = energy.Mul(gapThreshold).Div(hundred).Round(2)
	}
	e.Low, e.High = e.Balance.Sub(spread), e.Balance.Add(spread)
	return e, ""
}

// deviates reports a stated final balance off the estimate by more than 25 % and more than 30 € (finding
// final_bill_deviates).
func (e Estimate) deviates(stated decimal.Decimal) bool {
	diff := stated.Sub(e.Balance).Abs()
	base := e.Balance.Abs()
	return diff.GreaterThan(decimal.NewFromInt(30)) && (base.IsZero() || diff.GreaterThan(base.Mul(decimal.RequireFromString("0.25"))))
}
