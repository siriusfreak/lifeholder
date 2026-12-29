package subscriptions

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func pt(date, amount string) Point { return Point{ID: uuid.New(), Date: d(date), Amount: amt(amount)} }

func concat(parts ...[]Point) []Point {
	var out []Point
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

// shape is what a finding looks like in a table: amount, cadence, charges, next charge.
type shape struct {
	amount  string
	cadence Cadence
	points  int
	next    string
}

func shapes(fs []Finding) []shape {
	out := make([]shape, len(fs))
	for i, f := range fs {
		out[i] = shape{f.Amount.StringFixed(2), f.Cadence, len(f.Points), f.Next.Format(time.DateOnly)}
	}
	slices.SortFunc(out, func(a, b shape) int { return strings.Compare(a.amount+a.next, b.amount+b.next) })
	return out
}

// Several subscriptions of one platform: concurrent runs are separate subscriptions, a run that
// ends where another starts is one subscription whose price changed.
func TestDetectSameMerchantSeries(t *testing.T) {
	today := d("2026-11-20")
	// A Patreon shape: «Patreon* Membership» 4.50 on the 6th and 8.00 on the 9th, March to
	// November, one charge of the 8.00 creator with FX jitter, and a one-off tip: 19 charges, 4
	// amounts.
	patreon := concat(monthly("2026-03-06", 9, "4.50"), monthly("2026-03-09", 9, "8.00"), []Point{pt("2026-05-17", "3.00")})
	patreon[12].Amount = amt("8.17")
	// A creator who pauses a month (June) beside another one.
	paused := concat(monthly("2026-01-03", 11, "4.50"), monthly("2026-01-01", 11, "8.00"))
	paused = slices.Delete(paused, 5, 6)
	// FX jitter (a creator billed in USD) beside a creator 10 % dearer on another day.
	fx := monthly("2026-01-05", 11, "4.99")
	for i, a := range []string{"4.99", "5.04", "4.95", "5.01", "4.97", "5.06", "4.65", "4.99", "5.03", "4.96", "5.00"} {
		fx[i].Amount = amt(a)
	}
	// Two creators at one price: on other days, and on the same day.
	twoPhases := concat(monthly("2026-01-01", 11, "5.00"), monthly("2026-01-15", 11, "5.00"))
	sameDay := concat(monthly("2026-01-01", 11, "5.00"), monthly("2026-01-01", 11, "5.00"))
	// Apple: three apps through APPLE.COM/BILL, two of them at 2.99.
	apple := concat(monthly("2026-01-05", 11, "0.99"), monthly("2026-01-12", 11, "2.99"), monthly("2026-01-25", 11, "2.99"),
		monthly("2026-02-12", 10, "9.99"))
	for _, tc := range []struct {
		name string
		s    Series
		want []shape
	}{
		{"patreon: two concurrent monthly creators", Series{Key: "p|m:patreon", Points: patreon},
			[]shape{{"4.50", Monthly, 9, "2026-12-06"}, {"8.00", Monthly, 9, "2026-12-09"}}},
		{"patreon yearly from mail", Series{Key: "mail:patreon", Points: []Point{pt("2025-06-28", "52.80"), pt("2026-06-28", "52.80")}},
			[]shape{{"52.80", Yearly, 2, "2027-06-28"}}},
		{"annual and monthly at one merchant", Series{Key: "p|m:patreon",
			Points: concat(monthly("2026-03-03", 9, "4.50"), []Point{pt("2025-06-28", "52.80"), pt("2026-06-28", "52.80")})},
			[]shape{{"4.50", Monthly, 9, "2026-12-03"}, {"52.80", Yearly, 2, "2027-06-28"}}},
		{"price change: one run ends where the next starts", Series{Key: "p|m:patreon",
			Points: concat(monthly("2026-01-03", 6, "4.50"), monthly("2026-07-03", 5, "5.25"))},
			[]shape{{"5.25", Monthly, 11, "2026-12-03"}}},
		{"second creator: the new run starts while the old one goes on", Series{Key: "p|m:patreon",
			Points: concat(monthly("2026-01-03", 11, "4.50"), monthly("2026-07-03", 5, "5.25"))},
			[]shape{{"4.50", Monthly, 11, "2026-12-03"}, {"5.25", Monthly, 5, "2026-12-03"}}},
		{"price change continues the run of its day", Series{Key: "p|m:patreon",
			Points: concat(monthly("2026-01-03", 6, "4.50"), monthly("2026-07-03", 5, "4.90"), monthly("2026-01-15", 11, "4.69"))},
			[]shape{{"4.69", Monthly, 11, "2026-12-15"}, {"4.90", Monthly, 11, "2026-12-03"}}},
		{"pause month", Series{Key: "p|m:patreon", Points: paused},
			[]shape{{"4.50", Monthly, 10, "2026-12-03"}, {"8.00", Monthly, 11, "2026-12-01"}}},
		{"fx jitter stays one creator", Series{Key: "p|m:patreon", Points: concat(fx, monthly("2026-01-20", 11, "5.49"))},
			[]shape{{"5.00", Monthly, 11, "2026-12-05"}, {"5.49", Monthly, 11, "2026-12-20"}}},
		{"one price, two days", Series{Key: "p|m:patreon", Points: twoPhases},
			[]shape{{"5.00", Monthly, 11, "2026-12-01"}, {"5.00", Monthly, 11, "2026-12-15"}}},
		{"one price, one day", Series{Key: "p|m:patreon", Points: sameDay},
			[]shape{{"5.00", Monthly, 11, "2026-12-01"}, {"5.00", Monthly, 11, "2026-12-01"}}},
		{"apple: one series per app", Series{Key: "p|via:applecombill", Points: apple},
			[]shape{{"0.99", Monthly, 11, "2026-12-05"}, {"2.99", Monthly, 11, "2026-12-12"}, {"2.99", Monthly, 11, "2026-12-25"},
				{"9.99", Monthly, 10, "2026-12-12"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs := Detect(tc.s, today)
			if got := shapes(fs); !slices.Equal(got, tc.want) {
				t.Fatalf("got  %v\nwant %v", got, tc.want)
			}
			keys := map[string]bool{}
			for _, f := range fs {
				if keys[f.Key] || !strings.HasPrefix(f.Key, tc.s.Key) {
					t.Errorf("key %q (of %v)", f.Key, keys)
				}
				keys[f.Key] = true
			}
			// The same charges give the same keys on every run.
			again := Detect(tc.s, today)
			for i := range fs {
				if again[i].Key != fs[i].Key {
					t.Errorf("unstable key %q / %q", fs[i].Key, again[i].Key)
				}
			}
		})
	}

	// The price change of that shape is one subscription with its price history.
	fs := Detect(Series{Key: "p|m:patreon", Points: concat(monthly("2026-01-03", 6, "4.50"), monthly("2026-07-03", 5, "5.25"))}, today)
	an := Anomalies(AnomalyInput{Points: fs[0].Points, Cadence: Monthly, Next: fs[0].Next}, today)
	if len(an) != 1 || an[0].Kind != EvPriceChanged || an[0].New.StringFixed(2) != "5.25" {
		t.Fatalf("price change of one creator: %+v", an)
	}

	// Stray double charges of one subscription stay double charges of it (key unchanged).
	dups := concat(monthly("2026-01-10", 11, "9.99"), []Point{pt("2026-03-11", "9.99"), pt("2026-08-12", "9.99")})
	fs = Detect(Series{Key: "n:x", Points: dups}, today)
	if len(fs) != 1 || fs[0].Key != "n:x" || len(fs[0].Duplicates) != 2 {
		t.Fatalf("double charges: %+v", fs)
	}
	// A bill alternating between two amounts month by month is one subscription.
	alt := monthly("2026-01-05", 11, "40.00")
	for i := range alt {
		if i%2 == 1 {
			alt[i].Amount = amt("46.00")
		}
	}
	if fs := Detect(Series{Key: "n:phone", Points: alt}, today); len(fs) != 1 || len(fs[0].Points) != 11 {
		t.Fatalf("alternating bill: %v", shapes(fs))
	}
}

func TestPhases(t *testing.T) {
	pts := []Point{pt("2026-01-31", "1"), pt("2026-02-01", "1"), pt("2026-03-02", "1"), pt("2026-01-15", "1"), pt("2026-02-16", "1")}
	ph := phases(pts)
	if len(ph) != 2 || len(ph[0])+len(ph[1]) != 5 {
		t.Fatalf("phases %v", ph)
	}
	for _, p := range ph {
		days := map[int]bool{}
		for _, x := range p {
			days[x.Date.Day()] = true
		}
		if days[15] != days[16] || (days[15] && (days[1] || days[31])) {
			t.Fatalf("phase %v", days)
		}
	}
	if len(phases(monthly("2026-01-03", 5, "1", 0, 2, -1, 3, 0))) != 1 {
		t.Error("day jitter is one phase")
	}
}

// Review regressions: a bill every two months and a fortnightly one stay one subscription (a
// sparse fit is split only when it falls on two days of the month that each carry a subscription),
// and two creators within 2 % of each other on one day keep their own prices.
func TestDetectSparseAndNearPrices(t *testing.T) {
	today := d("2026-11-20")
	var bimonthly []Point
	for i := range 7 {
		bimonthly = append(bimonthly, Point{ID: uuid.New(), Date: addMonths(d("2025-11-10"), 2*i), Amount: amt("60.00")})
	}
	for _, strong := range []bool{true, false} {
		fs := Detect(Series{Key: "n:water", Strong: strong, Points: bimonthly}, today)
		if len(fs) != 1 || len(fs[0].Points) != 7 || fs[0].Key != "n:water" {
			t.Fatalf("bimonthly (strong %v): %v", strong, shapes(fs))
		}
	}
	var fortnightly []Point
	for i := range 26 {
		fortnightly = append(fortnightly, Point{ID: uuid.New(), Date: d("2025-12-01").AddDate(0, 0, 14*i), Amount: amt("40.00")})
	}
	if fs := Detect(Series{Key: "n:y", Points: fortnightly}, today); len(fs) != 1 || len(fs[0].Points) != 26 || fs[0].Key != "n:y" {
		t.Fatalf("fortnightly: %v", shapes(fs))
	}

	near := concat(monthly("2026-01-03", 11, "4.50"), monthly("2026-01-03", 11, "4.54"))
	for range 5 { // the charges of one day come in random (id) order
		for i := range near {
			near[i].ID = uuid.New()
		}
		fs := Detect(Series{Key: "p|m:patreon", Points: near}, today)
		if len(fs) != 2 {
			t.Fatalf("two creators 2 %% apart: %v", shapes(fs))
		}
		for _, f := range fs {
			for _, p := range f.Points {
				if !p.Amount.Equal(f.Amount) {
					t.Fatalf("%s mixes prices: %v", f.Key, f.Points)
				}
			}
			if want := "p|m:patreon@" + cents(f.Amount); f.Key != want {
				t.Errorf("key %q for %s, want %q", f.Key, f.Amount, want)
			}
		}
	}
}
