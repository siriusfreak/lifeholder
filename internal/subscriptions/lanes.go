package subscriptions

import (
	"math"
	"slices"
	"sort"
)

// Same-merchant multi-series. One payee can carry several subscriptions at once: creators on
// Patreon, apps on the App Store or Google Play, channels on Amazon, games on Steam, anything paid
// through PayPal. The bank names only the platform («Patreon* Membership»), so the charges of one
// payee are split into lanes, runs that each look like one subscription:
//
//   - amount bands (bands: 12 %), and inside a band charged side by side, prices (±2 %: VAT and FX
//     jitter stay one price);
//   - phases: the day of the month a run is charged on (the 1st and the 15th are two creators);
//   - order: two runs of one price and one phase (two creators at 5 € on the 1st) are told apart
//     by the order of the charges inside the period.
//
// A lane that does not fit a cadence on its own is no subscription: its charges go back to the
// lane they sit beside (as double charges, see Anomalies) or are dropped. Lanes charged side by side
// (sideBySide) are separate subscriptions; a lane that ends where another starts at another amount
// is a price change of one subscription (chains), which feeds its price history and price alert. A
// pause of a month or two is a skipped period of the same lane (Cadence.maxSkip).

const (
	jitterTol    = 0.02 // amounts within 2 % of each other are one price
	phaseGapDays = 6    // days of the month further apart than this are two phases (the monthly tolerance)
	laneGapDays  = 20   // two charges of one phase closer than this are two subscriptions, not two periods
)

// lanes splits a payee's charges (date order) into runs that can each be one subscription, in
// order of their first charge.
func lanes(pts []Point) [][]Point {
	var out [][]Point
	for _, b := range bands(pts) {
		out = append(out, splitBand(b)...)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i][0].Date.Before(out[j][0].Date) })
	return out
}

// splitBand splits an amount band that is charged more than once per period (two subscriptions at
// about one price) into lanes. A band that fits a cadence with at most one stray double charge
// stays whole; so does one that fits only by skipping every other period (sparse) unless it falls
// on two days of the month that each carry a subscription of their own: a bill every two months
// or every two weeks stays one, two creators on the 1st and the 15th are two.
func splitBand(b []Point) [][]Point {
	f, ok := fitCadence(b)
	whole := ok && len(f.dups) < 2
	if whole && (!f.sparse() || len(phases(b)) < 2) {
		return [][]Point{b}
	}
	var ls [][]Point
	for _, p := range jitterBands(b) {
		for _, ph := range phases(p) {
			ls = append(ls, byOrder(ph)...)
		}
	}
	out := settle(b, ls)
	if whole && len(out) < 2 {
		return [][]Point{b}
	}
	return out
}

// jitterBands groups charges by price: sorted by amount, each within 2 % of the previous one. Each
// group is in date order.
func jitterBands(pts []Point) [][]Point {
	byAmount := slices.Clone(pts)
	sort.SliceStable(byAmount, func(i, j int) bool { return byAmount[i].Amount.LessThan(byAmount[j].Amount) })
	var out [][]Point
	for i, p := range byAmount {
		if i == 0 || relDiff(byAmount[i-1].Amount, p.Amount) > jitterTol {
			out = append(out, nil)
		}
		out[len(out)-1] = append(out[len(out)-1], p)
	}
	for _, g := range out {
		sortByDate(g)
	}
	return out
}

// phases groups charges by the day of the month they fall on: days of the month (on a circle, the
// 31st next to the 1st) more than phaseGapDays apart start another phase.
func phases(pts []Point) [][]Point {
	var days []int
	for _, p := range pts {
		if d := p.Date.Day(); !slices.Contains(days, d) {
			days = append(days, d)
		}
	}
	slices.Sort(days)
	// Cut the circle at its widest gap, then wherever a gap is wider than a phase.
	start, widest := 0, -1
	for i := range days {
		gap := days[i] - days[(i+len(days)-1)%len(days)]
		if gap <= 0 {
			gap += 31
		}
		if gap > widest {
			start, widest = i, gap
		}
	}
	if widest <= phaseGapDays {
		return [][]Point{pts}
	}
	phaseOf := map[int]int{}
	n := 0
	for k := range days {
		i := (start + k) % len(days)
		if k > 0 {
			gap := days[i] - days[(i+len(days)-1)%len(days)]
			if gap <= 0 {
				gap += 31
			}
			if gap > phaseGapDays {
				n++
			}
		}
		phaseOf[days[i]] = n
	}
	out := make([][]Point, n+1)
	for _, p := range pts {
		out[phaseOf[p.Date.Day()]] = append(out[phaseOf[p.Date.Day()]], p)
	}
	return out
}

// byOrder deals the charges of one price and phase into lanes: each charge joins the lane whose
// last charge is at least laneGapDays older and closest in amount (two creators at 4.50 and 4.54 on
// one day keep their own prices), else starts a lane (the second charge of a period is the second
// subscription's).
func byOrder(pts []Point) [][]Point {
	var out [][]Point
	for _, p := range pts {
		best := -1
		for i, l := range out {
			last := l[len(l)-1]
			if p.Date.Sub(last.Date).Hours()/24 < laneGapDays {
				continue
			}
			if best < 0 || relDiff(last.Amount, p.Amount) < relDiff(out[best][len(out[best])-1].Amount, p.Amount) {
				best = i
			}
		}
		if best < 0 {
			out = append(out, []Point{p})
			continue
		}
		out[best] = append(out[best], p)
	}
	return out
}

// settle keeps the lanes that fit a cadence on their own (three charges at least); the charges of the others go to the kept
// lane of the closest amount where it still fits (a double charge), else they are dropped. With no
// lane that fits, the band stays as it was.
func settle(band []Point, ls [][]Point) [][]Point {
	var keep [][]Point
	var strays []Point
	for _, l := range ls {
		// Three charges at least: two charges of a band that had to be split are a coincidence.
		if len(l) >= 3 {
			if f, ok := fitCadence(l); ok && len(f.dups) < 2 {
				keep = append(keep, l)
				continue
			}
		}
		strays = append(strays, l...)
	}
	if len(keep) == 0 {
		return [][]Point{band}
	}
	for _, p := range strays {
		order := make([]int, len(keep))
		for i := range order {
			order[i] = i
		}
		sort.SliceStable(order, func(i, j int) bool {
			return relDiff(keep[order[i]][0].Amount, p.Amount) < relDiff(keep[order[j]][0].Amount, p.Amount)
		})
		for _, i := range order {
			cand := append(slices.Clone(keep[i]), p)
			sortByDate(cand)
			if _, ok := fitCadence(cand); ok {
				keep[i] = cand
				break
			}
		}
	}
	return keep
}

func sortByDate(pts []Point) {
	sort.SliceStable(pts, func(i, j int) bool {
		if !pts[i].Date.Equal(pts[j].Date) {
			return pts[i].Date.Before(pts[j].Date)
		}
		return pts[i].ID.String() < pts[j].ID.String()
	})
}

// sideBySide reports whether two runs were charged in the same periods at least twice: two
// subscriptions, not one after the other (a price change) or in turns (one bill alternating
// between two amounts).
func sideBySide(a, b []Point) bool {
	f, ok := fitCadence(a)
	if !ok {
		if f, ok = fitCadence(b); !ok {
			return false
		}
	}
	half := f.cad.days() / 2
	n := 0
	for _, p := range a {
		for _, q := range b {
			if math.Abs(p.Date.Sub(q.Date).Hours()/24) < half {
				n++
				break
			}
		}
	}
	return n >= 2
}

// anySideBySide reports whether two of the runs are separate subscriptions charged side by side.
func anySideBySide(runs [][]Point) bool {
	for i := range runs {
		for j := i + 1; j < len(runs); j++ {
			if sideBySide(runs[i], runs[j]) {
				return true
			}
		}
	}
	return false
}

// phaseDist is how many days of the month apart two charges fall (on a circle).
func phaseDist(a, b Point) int {
	d := a.Date.Day() - b.Date.Day()
	if d < 0 {
		d = -d
	}
	return min(d, 31-d)
}
