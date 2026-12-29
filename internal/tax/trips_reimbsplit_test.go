package tax

import (
	"testing"
)

// The split of an employer's tax-free reimbursement into Kz 420 (travel, hotel) and Kz 490 (meals):
// the entered figures as given; a total equal to the Verpflegungspauschalen as meals; any other
// total travel first, flagged as assumed (R101 credits_assumed).
func TestReimbursementSplit(t *testing.T) {
	p, x := tp(t, 2025)
	// Three days in Germany: 14 + 28 + 14 = 56 € Verpflegungspauschalen; 150 € train, 200 € hotel.
	trip := func(mod ...func(*Trip)) Trip {
		return mkTrip(day(2025, 5, 5), day(2025, 5, 7), append([]func(*Trip){func(t *Trip) {
			t.Destination = "Musterstadt"
			t.Costs = []TripCost{cost(CostTransport, "150"), cost(CostLodging, "200")}
		}}, mod...)...)
	}
	credit := func(amount string) func(*Trip) {
		return func(t *Trip) {
			t.Costs = append(t.Costs, cost(CostReimbursement, amount, func(k *TripCost) { k.On = day(2025, 5, 30) }))
		}
	}
	tests := []struct {
		name               string
		trip               Trip
		split              ReimbSplit
		reimbTravel, meals string
		net                string
	}{
		{"no reimbursement", trip(), ReimbSplitNone, "0", "0", "406"},
		{"total equals the Pauschalen: meals", trip(credit("56")), ReimbSplitMeals, "0", "56", "350"},
		{"within a cent", trip(credit("56.01")), ReimbSplitMeals, "0", "56", "350"},
		{"two cents off: assumed travel first", trip(credit("56.02")), ReimbSplitAssumed, "56.02", "0", "349.98"},
		{"larger total: assumed travel first", trip(credit("380")), ReimbSplitAssumed, "350", "30", "26"},
		{"entered split used as given", trip(credit("380"), func(t *Trip) {
			t.ReimbursementKnown = true
			t.ReimbursedTravel, t.ReimbursedMeals = dec("324"), dec("56")
		}), ReimbSplitGiven, "324", "56", "26"},
		// Two breakfasts provided (2 × 5.60 €): the employer paid the Pauschalen before the Kürzung,
		// 56 €; 44.80 € count against Kz 490 and the rest never shifts to travel.
		{"Pauschalen before the Kürzung", trip(credit("56"), func(t *Trip) { t.Breakfasts = 2 }), ReimbSplitMeals, "0", "44.80", "350"},
		{"Pauschalen after the Kürzung", trip(credit("44.80"), func(t *Trip) { t.Breakfasts = 2 }), ReimbSplitMeals, "0", "44.80", "350"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := ComputeTrip(p, x, tc.trip, nil)
			if c.ReimbSplit != tc.split || !c.ReimbTravel.Equal(dec(tc.reimbTravel)) || !c.ReimbMeals.Equal(dec(tc.meals)) ||
				!c.Net.Equal(dec(tc.net)) {
				t.Errorf("split %q travel %s meals %s net %s, want %q %s %s %s", c.ReimbSplit, c.ReimbTravel, c.ReimbMeals, c.Net,
					tc.split, tc.reimbTravel, tc.meals, tc.net)
			}
		})
	}

	r101 := func(trips ...Trip) Draft {
		t.Helper()
		ds := Evaluate(NewRuleContext(tripsSnapshot(2025, TripFacts{Trips: trips, Claims: []WorkClaim{{Kind: ClaimTrips,
			Status: ClaimSuggested}}})))
		d, ok := findDraft(ds, "R101")
		if !ok {
			t.Fatalf("no R101 in %+v", ds)
		}
		return d
	}
	if d := r101(trip(credit("56"))); d.Variant != "credits" || d.Params["assumed"] != "0" || d.Params["amount_eur"] != "56.00" {
		t.Errorf("Pauschalen total: R101 = %+v", d)
	}
	other := mkTrip(day(2025, 9, 1), day(2025, 9, 2), func(t *Trip) {
		t.Destination = "Beispielburg"
		t.Costs = []TripCost{cost(CostTransport, "90"), cost(CostReimbursement, "100", func(k *TripCost) { k.On = day(2025, 9, 20) })}
	})
	if d := r101(trip(credit("56")), other); d.Variant != "credits_assumed" || d.Params["assumed"] != "1" || d.Params["trips"] != "2" {
		t.Errorf("one assumed split: R101 = %+v", d)
	}
	given := trip(credit("380"), func(t *Trip) {
		t.ReimbursementKnown = true
		t.ReimbursedTravel, t.ReimbursedMeals = dec("324"), dec("56")
	})
	ds := Evaluate(NewRuleContext(tripsSnapshot(2025, TripFacts{Trips: []Trip{given}, Claims: []WorkClaim{{Kind: ClaimTrips,
		Status: ClaimSuggested}}})))
	if d, ok := findDraft(ds, "R101"); ok {
		t.Errorf("entered split: R101 = %+v", d)
	}
}
