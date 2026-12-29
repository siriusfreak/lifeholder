package subscriptions

import (
	"slices"
	"time"

	"github.com/shopspring/decimal"
)

// Anomaly is something unusual in a subscription's charges.
type Anomaly struct {
	Kind string // EvPriceChanged | EvChargeMissing | EvChargedTwice
	On   time.Time
	// Seen is when the anomaly became known, if later than On: the charge that confirmed a rise.
	Seen time.Time
	Old  *decimal.Decimal
	New  *decimal.Decimal
}

// AnomalyInput is a subscription's charge history.
type AnomalyInput struct {
	Points   []Point // oldest first
	Cadence  Cadence
	Variable bool // amounts vary by nature (utilities, phone bills): no price alarms
	// Next is the expected next charge (zero = unknown).
	Next time.Time
}

// Anomalies finds, as of today:
//   - price_changed: a charge above the last held price by more than 1 % and at least 5 cents (not
//     for variable bills); one anomaly per step up. For weekly and monthly plans the next charge
//     must repeat it (Seen = that charge): a level change, not a charge in a foreign currency that
//     moves by cents every month. A quarterly or longer plan is reported at the first new price,
//     since waiting for the next charge would mean months;
//   - charged_twice: a second charge of a similar amount inside one period;
//   - charge_missing: the expected charge is overdue by more than the cadence's grace.
func Anomalies(in AnomalyInput, today time.Time) []Anomaly {
	var out []Anomaly
	half := in.Cadence.days() / 2
	var regular []Point
	for i := range in.Points {
		p := in.Points[i]
		if n := len(regular); n > 0 && p.Date.Sub(regular[n-1].Date).Hours()/24 < half {
			if relDiff(regular[n-1].Amount, p.Amount) <= 0.1 {
				out = append(out, Anomaly{Kind: EvChargedTwice, On: p.Date, Old: ptr(regular[n-1].Amount), New: ptr(p.Amount)})
			}
			continue // a second charge is not a price
		}
		regular = append(regular, p)
	}
	if !in.Variable && len(regular) > 1 {
		confirm := in.Cadence.days() < 80
		level := regular[0].Amount
		for i := 1; i < len(regular); i++ {
			p := regular[i]
			var seen time.Time
			if confirm {
				if i+1 >= len(regular) || !samePrice(regular[i+1].Amount, p.Amount) {
					continue // not held (yet): noise, or a rise the next charge confirms
				}
				seen = regular[i+1].Date
			}
			step := p.Amount.Sub(level)
			if step.GreaterThanOrEqual(decimal.NewFromFloat(0.05)) && step.GreaterThan(level.Div(decimal.NewFromInt(100))) {
				out = append(out, Anomaly{Kind: EvPriceChanged, On: p.Date, Seen: seen, Old: ptr(level), New: ptr(p.Amount)})
			}
			level = p.Amount
		}
		slices.SortStableFunc(out, func(a, b Anomaly) int { return a.On.Compare(b.On) })
	}
	if !in.Next.IsZero() && day(today).After(in.Next.AddDate(0, 0, in.Cadence.Grace())) {
		out = append(out, Anomaly{Kind: EvChargeMissing, On: in.Next})
	}
	return out
}

// samePrice: two charges at one price (to the cent, or 0.2 % for rounding of a larger amount).
func samePrice(a, b decimal.Decimal) bool {
	tol := decimal.Max(decimal.New(1, -2), b.Abs().Mul(decimal.NewFromFloat(0.002)))
	return a.Sub(b).Abs().LessThanOrEqual(tol)
}

func ptr[T any](v T) *T { return &v }
