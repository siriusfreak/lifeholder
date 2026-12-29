package tax

import (
	"maps"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// withWorkdays gives the owner office and home-office days at km distance (private, from the
// calendar).
func withWorkdays(s Snapshot, office, home int, km string) Snapshot {
	s.Facts.Workdays = append(s.Facts.Workdays, WorkdaySummary{UserID: ownerID, OfficeDays: office, HomeofficeDays: home,
		CommuteKm: dec(km), Visibility: scope.Private})
	return s
}

func unionItem(status ItemStatus, desc, amount string) Item {
	return Item{ID: uuid.New(), Category: CatGewerkschaft, Description: desc, Amount: dec(amount), DeductibleShare: dec("1"),
		Status: status, PersonUserID: uid(ownerID), Visibility: scope.Household,
		Evidence: []EvidenceLink{{ID: uuid.New(), Kind: "transaction"}}}
}

func TestEmployerCommuteReducesEntfernung(t *testing.T) {
	p := mustParams(t, 2026)
	base := PersonInput{Gross: dec("50000"), OfficeDays: 100, CommuteKm: dec("10")} // 100 × 10 × 0.38 = 380
	if r := personBase(p, base); !r.Entfernung.Equal(dec("380")) {
		t.Fatalf("entfernung = %s", r.Entfernung)
	}
	in := base
	in.TaxFreeCommute, in.FlatTaxedCommute = dec("100"), dec("200") // lines 17 + 18
	if r := personBase(p, in); !r.Entfernung.Equal(dec("80")) {
		t.Errorf("after lines 17/18 = %s", r.Entfernung)
	}
	in.FlatTaxedCommute = dec("500")
	if r := personBase(p, in); !r.Entfernung.IsZero() {
		t.Errorf("never negative: %s", r.Entfernung)
	}
}

// T05: union fees come on top of the lump sum from 2026, inside the Werbungskosten before.
func TestUnionFeesOnTopOfLumpSum(t *testing.T) {
	in := PersonInput{Gross: dec("50000"), UnionFees: dec("300")}
	if r := personBase(mustParams(t, 2026), in); !r.LumpSum || !r.WK.Equal(dec("1530")) {
		t.Errorf("2026 WK = %s lump %v", r.WK, r.LumpSum)
	}
	if r := personBase(mustParams(t, 2025), in); !r.LumpSum || !r.WK.Equal(dec("1230")) {
		t.Errorf("2025 WK = %s lump %v", r.WK, r.LumpSum)
	}
	// Itemised: on top as well.
	in.WorkExpenses = dec("2000")
	if r := personBase(mustParams(t, 2026), in); r.LumpSum || !r.WK.Equal(dec("2300")) {
		t.Errorf("2026 itemised WK = %s", r.WK)
	}
}

func TestR060PauschbetragGap(t *testing.T) {
	runRuleCases(t, rulePauschbetragGap, []ruleCase{
		{"gap after commute and home office", func() Snapshot {
			return withWorkdays(withWages(snapshot(2026), employee(ownerID, "50000", scope.Household)), 100, 50, "10")
		}, []string{"gap"}, func(t *testing.T, ds []Draft) {
			// 380 Entfernung + 300 home office = 680 of 1,230.
			p := ds[0].Params
			if p["actual_eur"] != "680.00" || p["left_eur"] != "550.00" || !ds[0].Private || ds[0].Effect != nil {
				t.Errorf("%+v", ds[0])
			}
		}},
		{"employer travel benefits widen the gap", func() Snapshot {
			w := employee(ownerID, "50000", scope.Household)
			w.TaxFreeCommute, w.FlatTaxedCommute = dec("120"), dec("60")
			return withWorkdays(withWages(snapshot(2026), w), 100, 50, "10")
		}, []string{"gap"}, func(t *testing.T, ds []Draft) {
			if p := ds[0].Params; p["left_eur"] != "730.00" || p["employer_eur"] != "180.00" || p["entfernung_eur"] != "200.00" {
				t.Errorf("%+v", p)
			}
		}},
		{"union fees named on top", func() Snapshot {
			s := withWages(snapshot(2026), employee(ownerID, "50000", scope.Household))
			s.Items = []Item{unionItem(ItemConfirmed, "ver.di", "240")}
			return s
		}, []string{"gap_union"}, func(t *testing.T, ds []Draft) {
			if p := ds[0].Params; p["union_eur"] != "240.00" || p["left_eur"] != "1230.00" {
				t.Errorf("%+v", p)
			}
		}},
		{"2025 union fees count inside", func() Snapshot {
			s := withWages(snapshot(2025), employee(ownerID, "50000", scope.Household))
			s.Items = []Item{unionItem(ItemConfirmed, "ver.di", "240")}
			return s
		}, []string{"gap"}, func(t *testing.T, ds []Draft) {
			if p := ds[0].Params; p["left_eur"] != "990.00" {
				t.Errorf("%+v", p)
			}
		}},
		{"itemised: nothing left", func() Snapshot {
			return withWorkdays(withWages(snapshot(2026), employee(ownerID, "50000", scope.Household)), 200, 0, "30")
		}, nil, nil},
		{"no wages", func() Snapshot { return withWorkdays(snapshot(2026), 100, 50, "10") }, nil, nil},
	})
}

func TestR061Conflicts(t *testing.T) {
	conflicts := func(noOther bool) func() Snapshot {
		return func() Snapshot {
			s := snapshot(2026)
			s.Facts.Workdays = []WorkdaySummary{{UserID: ownerID, ConflictDays: 3, NoOtherWorkplace: noOther, Visibility: scope.Private}}
			return s
		}
	}
	runRuleCases(t, ruleWorkdayConflicts, []ruleCase{
		{"conflicts", conflicts(false), []string{""}, func(t *testing.T, ds []Draft) {
			if ds[0].Params["days"] != "3" || !ds[0].Private {
				t.Errorf("%+v", ds[0])
			}
		}},
		{"no other workplace", conflicts(true), []string{"no_other"}, nil},
		{"none", func() Snapshot { return withWorkdays(snapshot(2026), 100, 50, "10") }, nil, nil},
	})
}

func TestR062Kontofuehrung(t *testing.T) {
	above := func() Snapshot {
		return withWorkdays(withWages(snapshot(2026), employee(ownerID, "60000", scope.Household)), 200, 0, "20") // 1,520
	}
	runRuleCases(t, ruleKontofuehrung, []ruleCase{
		{"above the lump sum: suggest 16 €", above, []string{""}, func(t *testing.T, ds []Draft) {
			d := ds[0]
			if len(d.Suggest) != 1 || !d.Suggest[0].Amount.Equal(dec("16")) || d.Suggest[0].Category != CatWKOther ||
				d.Suggest[0].OriginKey != KontofuehrungKey(ownerID) || d.Effect == nil {
				t.Errorf("%+v", d)
			}
		}},
		{"below the lump sum: nothing", func() Snapshot {
			return withWorkdays(withWages(snapshot(2026), employee(ownerID, "60000", scope.Household)), 100, 0, "10")
		}, nil, nil},
		{"already decided", func() Snapshot {
			s := above()
			s.Items = []Item{{OriginKey: KontofuehrungKey(ownerID), Status: ItemRejected}}
			return s
		}, nil, nil},
	})
	// A confirmed Kontoführungspauschale needs no evidence (R005).
	s := snapshot(2026)
	s.Items = []Item{{ID: uuid.New(), Category: CatWKOther, Description: "Kontoführungspauschale", Amount: dec("16"),
		DeductibleShare: dec("1"), Status: ItemConfirmed, PersonUserID: uid(ownerID), OriginKey: KontofuehrungKey(ownerID)}}
	if ds := run(ruleItemsWithoutEvidence, s); len(ds) != 0 {
		t.Errorf("R005 flags the flat amount: %+v", ds)
	}
}

// TestR017WithWorkdays checks R017 (rules_jobticket.go) against the calendar's office days.
func TestR017WithWorkdays(t *testing.T) {
	withLines := func(l17, l18 string) func() Snapshot {
		return func() Snapshot {
			w := employee(ownerID, "50000", scope.Household)
			w.TaxFreeCommute, w.FlatTaxedCommute = dec(l17), dec(l18)
			return withWorkdays(withWages(snapshot(2026), w), 100, 0, "10")
		}
	}
	runRuleCases(t, ruleEmployerCommute, []ruleCase{
		{"line 18 Jobticket", withLines("0", "150"), []string{""}, func(t *testing.T, ds []Draft) {
			if p := ds[0].Params; p["full_eur"] != "380.00" || p["left_eur"] != "230.00" || p["flat_eur"] != "150.00" {
				t.Errorf("%+v", p)
			}
		}},
		{"Deutschlandticket uses it up", withLines("696", "0"), []string{""}, func(t *testing.T, ds []Draft) {
			if p := ds[0].Params; p["left_eur"] != "0.00" {
				t.Errorf("%+v", p)
			}
		}},
		{"none", withLines("0", "0"), nil, nil},
		{"transit passes are the base", func() Snapshot {
			s := withLines("100", "0")()
			s.Facts.Commute = &CommuteFacts{UserID: ownerID, Charges: monthlyPasses(2026, 12, "63")}
			return s
		}, []string{""}, func(t *testing.T, ds []Draft) {
			if p := ds[0].Params; p["full_eur"] != "756.00" || p["left_eur"] != "656.00" {
				t.Errorf("%+v", p)
			}
		}},
	})
}

func TestR064UnionFees(t *testing.T) {
	if UnionName("VER.DI Mitgliedsbeitrag 11/2026") != "ver.di" || UnionName("IG Metall Vorstand") != "IG Metall" ||
		UnionName("GEW Berlin") != "GEW" || UnionName("Gewerbeamt") != "" || UnionName("Gewinnspiel") != "" {
		t.Error("union names")
	}
	snap := func(year int) func() Snapshot {
		return func() Snapshot {
			s := withWages(snapshot(year), employee(ownerID, "50000", scope.Household))
			fee := func(merchant string) Purchase {
				return regPurchase(ownerID, scope.Private, merchant, time.Date(year, 3, 1, 0, 0, 0, 0, time.UTC),
					lineSpec{desc: "Mitgliedsbeitrag", amount: "20", cat: LineGewerkschaft})
			}
			made := fee("ver.di")
			s.Facts.Purchases = []Purchase{fee("ver.di Bundesverwaltung"), fee("VER.DI"), made,
				fee("Gewerkschaft Erziehung und Wissenschaft")}
			s.Items = []Item{
				unionItem(ItemConfirmed, "IG Metall: Beitrag", "30"),
				unionItem(ItemRejected, "Sportverein", "99"),
				{PurchaseLineID: &made.Lines[0].ID, Status: ItemRejected},
			}
			return s
		}
	}
	runRuleCases(t, ruleUnionFees, []ruleCase{
		{"2026 on top, by union", snap(2026), []string{"on_top"}, func(t *testing.T, ds []Draft) {
			p := ds[0].Params
			if p["amount_eur"] != "90.00" || p["confirmed_eur"] != "30.00" || p["unions"] != "GEW ×1, IG Metall ×1, ver.di ×2" ||
				!ds[0].Private || ds[0].Effect != nil {
				t.Errorf("%+v private=%v", p, ds[0].Private)
			}
		}},
		{"2025 inside the Werbungskosten", snap(2025), []string{"in_wk"}, nil},
		{"none", func() Snapshot { return snapshot(2026) }, nil, nil},
	})
}

func TestR065Verpflegung(t *testing.T) {
	x, _ := ExtraParamsFor(2026)
	if mealAllowance(x, 1).String() != "14" || mealAllowance(x, 2).String() != "28" || mealAllowance(x, 4).String() != "84" {
		t.Error("meal allowance")
	}
	runRuleCases(t, ruleVerpflegung, []ruleCase{
		{"trips", func() Snapshot {
			s := withWages(snapshot(2026), employee(ownerID, "50000", scope.Household))
			d := time.Date(2026, 5, 4, 0, 0, 0, 0, time.UTC)
			s.Facts.Workdays = []WorkdaySummary{{UserID: ownerID, Visibility: scope.Private, BusinessTripDays: 4, Trips: []TripSpan{
				{From: d, To: d, Days: 1}, {From: d.AddDate(0, 1, 0), To: d.AddDate(0, 1, 2), Days: 3}}}}
			return s
		}, []string{""}, func(t *testing.T, ds []Draft) {
			if p := ds[0].Params; p["amount_eur"] != "70.00" || p["trips"] != "2" || p["days"] != "4" || !ds[0].Private {
				t.Errorf("%+v", p)
			}
		}},
		{"no trips", func() Snapshot { return withWorkdays(snapshot(2026), 10, 10, "5") }, nil, nil},
	})
}

func TestExtraParams(t *testing.T) {
	for _, y := range SupportedYears() {
		x, ok := ExtraParamsFor(y)
		if !ok {
			t.Fatalf("%d: no extra parameters", y)
		}
		for _, np := range x.List() {
			if np.Source.URL == "" || np.Source.Label == "" || !np.Value.IsPositive() {
				t.Errorf("%d %s: %+v", y, np.Key, np)
			}
		}
		p := mustParams(t, y)
		if !x.UnterhaltHoechstbetrag.Value.Equal(decimal.NewFromInt(p.Tariff.Grundfreibetrag)) {
			t.Errorf("%d: §33a cap %s ≠ Grundfreibetrag %d", y, x.UnterhaltHoechstbetrag.Value, p.Tariff.Grundfreibetrag)
		}
		if x.Kontofuehrung.Value.String() != "16" || x.PflegePG4_5.Value.String() != "1800" {
			t.Errorf("%d values", y)
		}
	}
}

// TestR016CountsThisRunsSuggestions: R016 sums the pending suggestions, and R062 drafts its
// Kontoführungspauschale in the same evaluation. The first run must already count it, so the stored
// finding does not change when the next run sees the 16 € as a suggested item.
func TestR016CountsThisRunsSuggestions(t *testing.T) {
	s := withWorkdays(withWages(snapshot(2026), employee(ownerID, "60000", scope.Household)), 200, 0, "20")
	r016 := func(ds []Draft) (Draft, bool) {
		for _, d := range ds {
			if d.RuleID == "R016" {
				return d, true
			}
		}
		return Draft{}, false
	}
	first, ok := r016(Evaluate(NewRuleContext(s)))
	if !ok || first.Params["suggested_eur"] != "16.00" {
		t.Fatalf("first run R016 %+v (found %v), want 16.00 suggested", first.Params, ok)
	}
	s.Items = []Item{{ID: uuid.New(), OwnerID: ownerID, Visibility: scope.Household, Category: CatWKOther,
		Description: "Kontoführungspauschale", Amount: dec("16"), DeductibleShare: dec("1"), Status: ItemSuggested,
		PersonUserID: uid(ownerID), OriginKey: KontofuehrungKey(ownerID), Origin: "rule:R062"}}
	second, ok := r016(Evaluate(NewRuleContext(s)))
	if !ok || !maps.Equal(first.Params, second.Params) || first.Variant != second.Variant || first.Private != second.Private {
		t.Errorf("second run R016 %+v %s, first %+v %s", second.Params, second.Variant, first.Params, first.Variant)
	}
}
