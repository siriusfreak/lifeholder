package tax

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Worked examples of §33 Abs. 3 EStG computed stepwise (BFH VI R 75/14).
func TestZumutbareBelastung(t *testing.T) {
	mp, _ := MedicalParamsFor(2025)
	// The BFH case and the lohnsteuer-kompakt example use the rates for one or two children
	// (2/3/4 %): the same stepwise rule with another column.
	kids := mp
	kids.RatesGrund = [3]Param{rate("0.02", srcEStG33Abs3), rate("0.03", srcEStG33Abs3), rate("0.04", srcEStG33Abs3)}
	cases := []struct {
		name      string
		mp        MedicalParams
		gde       string
		splitting bool
		want      string
	}{
		// BFH 19.01.2017 VI R 75/14, tenor: GdE 51,835 € → 306.80 + 1,073.70 + 28.20 = 1,408.70 € (1,409 €).
		{"BFH VI R 75/14", kids, "51835", false, "1408.70"},
		// lohnsteuer-kompakt: GdE 60,000 € → 306.80 + 1,073.70 + 354.80 = 1,735.30 €.
		{"lohnsteuer-kompakt 60,000", kids, "60000", false, "1735.30"},
		// Couple without children, joint (4/5/6 %): 613.60 + 1,789.50 + 532.20.
		{"couple joint 60,000", mp, "60000", true, "2935.30"},
		// The household's typical joint GdE: 613.60 + 1,789.50 + 46,410 × 6 % (2,784.60).
		{"couple joint 97,540", mp, "97540", true, "5187.70"},
		// Separate (Grundtarif, 5/6/7 %): 767.00 + 33,430 × 6 % (2,005.80).
		{"separate 48,770", mp, "48770", false, "2772.80"},
		{"first band only", mp, "10000", true, "400.00"},
		{"band 1 end", mp, "15340", true, "613.60"},
		{"band 2 end", mp, "51130", true, "2403.10"},
		{"one euro into band 3", mp, "51131", true, "2403.16"},
		{"zero", mp, "0", true, "0"},
		{"loss", mp, "-500", false, "0"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ZumutbareBelastung(c.mp, dec(c.gde), c.splitting); !got.Equal(dec(c.want)) {
				t.Fatalf("got %s, want %s", got, c.want)
			}
		})
	}
}

func TestMedicalParamsVerified(t *testing.T) {
	for _, y := range []int{2025, 2026} {
		mp, ok := MedicalParamsFor(y)
		if !ok {
			t.Fatalf("%d: no medical parameters", y)
		}
		for _, np := range mp.List() {
			if !np.Source.Verified || np.Source.URL == "" {
				t.Errorf("%d %s: unverified or without source", y, np.Key)
			}
		}
		if !mp.Band1End.Value.Equal(dec("15340")) || !mp.Band2End.Value.Equal(dec("51130")) ||
			!mp.RatesSplit[0].Value.Equal(dec("0.04")) || !mp.RatesGrund[2].Value.Equal(dec("0.07")) ||
			!mp.BonusFree.Value.Equal(dec("150")) {
			t.Errorf("%d: values %+v", y, mp)
		}
	}
}

// §33b Abs. 6 EStG: 600 / 1,100 / 1,800 € by Pflegegrad, Merkzeichen H like PG 4/5, shared by
// the number of carers, nothing for PG 1.
func TestPflegePauschbetrag(t *testing.T) {
	cases := []struct {
		e    CareEntry
		want string
	}{
		{CareEntry{Pflegegrad: 1}, "0"},
		{CareEntry{Pflegegrad: 2}, "600"},
		{CareEntry{Pflegegrad: 3}, "1100"},
		{CareEntry{Pflegegrad: 4}, "1800"},
		{CareEntry{Pflegegrad: 5}, "1800"},
		{CareEntry{Pflegegrad: 2, Helpless: true}, "1800"},
		{CareEntry{Pflegegrad: 3, Carers: 2}, "550"},
		{CareEntry{Pflegegrad: 4, Carers: 3}, "600"},
	}
	for _, y := range []int{2025, 2026} {
		for _, c := range cases {
			if got := c.e.PflegePauschbetrag(y); !got.Equal(dec(c.want)) {
				t.Errorf("%d PG %d H %v carers %d: %s, want %s", y, c.e.Pflegegrad, c.e.Helpless, c.e.Carers, got, c.want)
			}
		}
	}
	if got := (CareEntry{Pflegegrad: 3}).PflegePauschbetrag(2019); !got.IsZero() {
		t.Errorf("no parameters: %s", got)
	}
}

// medItem is a confirmed Krankheitskosten item.
func medItem(owner uuid.UUID, person *uuid.UUID, amount string, vis scope.Visibility) Item {
	return Item{ID: uuid.New(), OwnerID: owner, PersonUserID: person, Category: CatKrankheit, Description: "Zahnarzt",
		Amount: dec(amount), DeductibleShare: dec("1"), Status: ItemConfirmed, Visibility: vis, Origin: "manual",
		Adjustment: dec(amount).IsNegative(), CreatedAt: today}
}

// medSnap is the household of two employees with 50,000 € each in 2025: joint GdE 97,540 €
// (50,000 − 1,230 lump sum, twice), zumutbare Belastung 5,187.70 € under the Splitting.
func medSnap(items ...Item) Snapshot {
	s := withWages(snapshot(2025), employee(ownerID, "50000", scope.Household), employee(spouseID, "50000", scope.Household))
	s.Viewer = ownerID
	s.Items = items
	return s
}

func TestAGBInCompute(t *testing.T) {
	s := medSnap(medItem(ownerID, uid(ownerID), "8000", scope.Private), medItem(ownerID, uid(ownerID), "-500", scope.Private))
	base := Compute(s.Params, medSnap().Input())
	res := Compute(s.Params, s.Input())
	j := res.Joint.AGB
	if !j.GdE.Equal(dec("97540")) || !j.Costs.Equal(dec("7500")) || !j.Zumutbar.Equal(dec("5187.70")) ||
		!j.Krankheit.Equal(dec("2312.30")) || !j.Total.Equal(dec("2312.30")) || !j.Gap.IsZero() {
		t.Fatalf("joint agB %+v", j)
	}
	if diff := base.Joint.ZvE.Sub(res.Joint.ZvE); diff.LessThan(dec("2312")) || diff.GreaterThan(dec("2313")) {
		t.Errorf("joint ZvE lowered by %s, want 2,312.30 (floored)", diff)
	}
	// Separate: the owner's costs against their own GdE at the Grundtarif rates (5/6/7 %):
	// 7,500 − 2,772.80 = 4,727.20; the spouse has none.
	sep := res.Separate.AGB
	if !sep.Zumutbar.Equal(dec("2772.80")) || !sep.Krankheit.Equal(dec("4727.20")) || !sep.GdE.Equal(dec("48770")) {
		t.Fatalf("separate agB %+v", sep)
	}
	if !res.Separate.PerPerson[1].ZvE.Equal(base.Separate.PerPerson[1].ZvE) {
		t.Error("the spouse's separate ZvE changed")
	}
	// Below the threshold nothing is deducted and the gap is shown.
	low := Compute(s.Params, medSnap(medItem(ownerID, uid(ownerID), "1000", scope.Private)).Input())
	if !low.Joint.AGB.Total.IsZero() || !low.Joint.AGB.Gap.Equal(dec("4187.70")) || !low.Joint.ZvE.Equal(base.Joint.ZvE) {
		t.Errorf("below: %+v", low.Joint.AGB)
	}
	// The Pflege-Pauschbetrag counts in full, without the threshold.
	pf := Item{ID: uuid.New(), OwnerID: ownerID, PersonUserID: uid(ownerID), Category: CatPflege, Amount: dec("1100"),
		DeductibleShare: dec("1"), Status: ItemConfirmed, Visibility: scope.Private, Description: "PG 3"}
	pres := Compute(s.Params, medSnap(pf).Input())
	if !pres.Joint.AGB.Total.Equal(dec("1100")) || !pres.Separate.AGB.Pflege.Equal(dec("1100")) {
		t.Errorf("pflege: %+v / %+v", pres.Joint.AGB, pres.Separate.AGB)
	}
}

// The owner's private items behind a shared total count once in the owner's view; the spouse sees
// and counts only the total.
func TestMedicalSharedTotalCountsOnce(t *testing.T) {
	total := medItem(ownerID, uid(ownerID), "7500", scope.Household)
	total.Origin, total.OriginKey = originMedicalTotal, medicalTotalKey(ownerID, ownerID)
	own := []Item{medItem(ownerID, uid(ownerID), "8000", scope.Private), medItem(ownerID, uid(ownerID), "-500", scope.Private), total}
	s := medSnap(own...)
	if in := s.Input(); !in.Persons[0].Krankheit.Equal(dec("7500")) {
		t.Errorf("owner counts %s", in.Persons[0].Krankheit)
	}
	if !s.Shared() {
		t.Error("superseded private items must not make the owner's findings private")
	}
	if sums := s.medicalPrivateSums(); !sums[ownerID].Equal(dec("7500")) {
		t.Errorf("private sum %s", sums[ownerID])
	}
	sp := medSnap(total)
	sp.Viewer = spouseID
	if in := sp.Input(); !in.Persons[0].Krankheit.Equal(dec("7500")) {
		t.Errorf("spouse counts %s", in.Persons[0].Krankheit)
	}
}

func medLine(owner uuid.UUID, paid time.Time, amount string) Purchase {
	return regPurchase(owner, scope.Private, "Apotheke am Markt", paid, lineSpec{desc: "Rezept", amount: amount, cat: LineKrankheit, sub: "medical"})
}

func TestR090MedicalCosts(t *testing.T) {
	may := time.Date(2025, 5, 2, 0, 0, 0, 0, time.UTC)
	runRuleCases(t, ruleMedicalCosts, []ruleCase{
		{"nothing medical", func() Snapshot { return medSnap() }, nil, nil},
		{"below the threshold with the gap", func() Snapshot {
			return medSnap(medItem(ownerID, uid(ownerID), "1000", scope.Private))
		}, []string{"below"}, func(t *testing.T, ds []Draft) {
			d := ds[0]
			if !d.Private || d.Effect != nil || d.Params["gap_eur"] != "4187.70" || d.Params["zumutbar_eur"] != "5187.70" ||
				d.Params["rates"] != "4/5/6" || d.Form != FormAGB {
				t.Errorf("%+v", d)
			}
		}},
		{"above, joint: deductible and the saving", func() Snapshot {
			s := medSnap(medItem(ownerID, uid(ownerID), "7500", scope.Private))
			s.Year.Assessment = ChoiceJoint
			return s
		}, []string{"above"}, func(t *testing.T, ds []Draft) {
			// 2,312.30 € off the joint ZvE at the couple's marginal rate of about 31.5 %: 728 €.
			if ds[0].Params["deductible_eur"] != "2312.30" || ds[0].Effect == nil || !ds[0].Effect.Equal(dec("728")) {
				t.Errorf("%+v effect %v", ds[0].Params, ds[0].Effect)
			}
		}},
		{"above, auto: equal incomes, separate wins — the payer's own lower threshold (5/6/7 % of 48,770 €)", func() Snapshot {
			return medSnap(medItem(ownerID, uid(ownerID), "7500", scope.Private))
		}, []string{"above"}, func(t *testing.T, ds []Draft) {
			if ds[0].Params["deductible_eur"] != "4727.20" || ds[0].Params["rates"] != "5/6/7" ||
				ds[0].Params["zumutbar_eur"] != "2772.80" {
				t.Errorf("%+v", ds[0].Params)
			}
		}},
		{"pending register lines are suggested privately; the spouse's line is not ours", func() Snapshot {
			s := medSnap(medItem(ownerID, uid(ownerID), "1000", scope.Private))
			shared := medLine(ownerID, may, "300")
			shared.Visibility, shared.Lines[0].Visibility = scope.Household, scope.Household
			s.Facts.Purchases = []Purchase{shared, medLine(spouseID, may, "999")}
			return s
		}, []string{"below"}, func(t *testing.T, ds []Draft) {
			d := ds[0]
			if len(d.Suggest) != 1 || !d.Suggest[0].Private || d.Suggest[0].Category != CatKrankheit ||
				!d.Suggest[0].Amount.Equal(dec("300")) || d.Params["pending_eur"] != "300.00" || d.Params["gap_eur"] != "3887.70" {
				t.Errorf("%+v / %+v", d.Params, d.Suggest)
			}
		}},
		{"pending lines would cross the threshold", func() Snapshot {
			s := medSnap(medItem(ownerID, uid(ownerID), "2000", scope.Private))
			s.Year.Assessment = ChoiceJoint
			s.Facts.Purchases = []Purchase{medLine(ownerID, may, "4000")}
			return s
		}, []string{"above_if_accepted"}, func(t *testing.T, ds []Draft) {
			if ds[0].Effect == nil || !ds[0].Effect.IsPositive() {
				t.Errorf("effect %v", ds[0].Effect)
			}
		}},
		{"bunching advice in the running year", func() Snapshot {
			s := medSnap(medItem(ownerID, uid(ownerID), "2000", scope.Private))
			p, _ := ParamsFor(2026)
			s.Params, s.Year.Year = p, 2026
			prev := medLine(ownerID, time.Date(2025, 9, 1, 0, 0, 0, 0, time.UTC), "4000")
			prev.Lines[0].Decision = DecisionAccepted
			s.Facts.Purchases = []Purchase{prev, medLine(ownerID, time.Date(2025, 10, 1, 0, 0, 0, 0, time.UTC), "3000")}
			return s
		}, []string{"below", "bunch"}, func(t *testing.T, ds []Draft) {
			b := ds[1]
			if b.Params["prev_eur"] != "4000.00" || b.Params["prev_year"] != "2025" || b.Effect == nil || !b.Effect.IsPositive() || !b.Private {
				t.Errorf("%+v effect %v", b.Params, b.Effect)
			}
		}},
		// Review: last year above its threshold already deducted its excess; bunching gains at most
		// what this year loses under the threshold (2,000 €), not last year's 9,000 € on top.
		{"bunching after a year above the threshold gains only this year's costs", func() Snapshot {
			s := medSnap(medItem(ownerID, uid(ownerID), "2000", scope.Private))
			p, _ := ParamsFor(2026)
			s.Params, s.Year.Year = p, 2026
			prev := medLine(ownerID, time.Date(2025, 9, 1, 0, 0, 0, 0, time.UTC), "9000")
			prev.Lines[0].Decision = DecisionAccepted
			s.Facts.Purchases = []Purchase{prev}
			return s
		}, []string{"below", "bunch"}, func(t *testing.T, ds []Draft) {
			// 2,000 € off the ZvE at a marginal rate below 45 %: under 900 € (the old figure took
			// 2,000 + 9,000 − Z ≈ 5,800 € off, about 1,800 €).
			if e := ds[1].Effect; e == nil || !e.IsPositive() || e.GreaterThan(dec("900")) {
				t.Errorf("effect %v", e)
			}
		}},
		{"no bunching advice from last year's pending lines", func() Snapshot {
			s := medSnap(medItem(ownerID, uid(ownerID), "2000", scope.Private))
			p, _ := ParamsFor(2026)
			s.Params, s.Year.Year = p, 2026
			s.Facts.Purchases = []Purchase{medLine(ownerID, time.Date(2025, 9, 1, 0, 0, 0, 0, time.UTC), "4000")}
			return s
		}, []string{"below"}, nil},
		{"no bunching advice for a past year", func() Snapshot {
			s := medSnap(medItem(ownerID, uid(ownerID), "2000", scope.Private))
			s.Facts.Purchases = []Purchase{medLine(ownerID, time.Date(2024, 9, 1, 0, 0, 0, 0, time.UTC), "4000")}
			return s
		}, []string{"below"}, nil},
	})
}

func credit(owner uuid.UUID, name, purpose, amount string, on time.Time) Outflow {
	return Outflow{ID: uuid.New(), OwnerID: owner, BookingDate: on, Amount: dec(amount), Currency: "EUR", Name: name, Purpose: purpose}
}

func TestR091MedicalRefunds(t *testing.T) {
	on := time.Date(2025, 6, 3, 0, 0, 0, 0, time.UTC)
	refund := credit(ownerID, "Techniker Krankenkasse", "Erstattung Arztrechnung 12345", "120", on)
	base := func() Snapshot {
		s := medSnap(medItem(ownerID, uid(ownerID), "6000", scope.Private))
		s.Facts.Medical = MedicalFacts{CreditsLoaded: true, Credits: []Outflow{refund,
			credit(ownerID, "AOK Nordost", "Krankengeld 01.05.-31.05.", "1500", on),
			credit(ownerID, "AOK Nordost", "Bonus Programm 2024 Erstattung", "100", on),
			credit(ownerID, "Debeka Krankenversicherung", "Beitragsrückerstattung 2024", "800", on),
			credit(ownerID, "Amazon", "Erstattung Bestellung", "30", on),
			credit(spouseID, "Barmer", "Kostenerstattung Rezept", "40", on),
			credit(ownerID, "Barmer", "Erstattung Rezept", "40", time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC))}}
		return s
	}
	runRuleCases(t, ruleMedicalRefunds, []ruleCase{
		{"only the insurer's reimbursement of the year", base, []string{""}, func(t *testing.T, ds []Draft) {
			d := ds[0]
			if len(d.Suggest) != 1 || !d.Suggest[0].Amount.Equal(dec("-120")) || !d.Suggest[0].Adjustment ||
				!d.Suggest[0].Private || d.Suggest[0].OriginKey != refundKey(refund.ID) || d.Params["amount_eur"] != "120.00" ||
				d.Effect == nil || !d.Effect.IsPositive() {
				t.Errorf("%+v %+v", d.Params, d.Suggest)
			}
		}},
		{"decided reimbursement", func() Snapshot {
			s := base()
			s.Items = append(s.Items, Item{Origin: "rule:R091", OriginKey: refundKey(refund.ID), Status: ItemConfirmed,
				Category: CatKrankheit, Amount: dec("-120")})
			return s
		}, nil, nil},
		{"no Krankheitskosten: nothing to net", func() Snapshot {
			s := base()
			s.Items = nil
			return s
		}, nil, nil},
		{"credits not loaded", func() Snapshot {
			s := base()
			s.Facts.Medical.CreditsLoaded = false
			return s
		}, nil, nil},
	})
}

func TestR092MedicalShare(t *testing.T) {
	total := func(amount string) Item {
		it := medItem(ownerID, uid(ownerID), amount, scope.Household)
		it.Origin, it.OriginKey = originMedicalTotal, medicalTotalKey(ownerID, ownerID)
		return it
	}
	runRuleCases(t, ruleMedicalShareCheck, []ruleCase{
		{"private costs not in the joint return", func() Snapshot {
			return medSnap(medItem(ownerID, uid(ownerID), "800", scope.Private))
		}, []string{"not_shared"}, func(t *testing.T, ds []Draft) {
			if ds[0].Params["amount_eur"] != "800.00" || !ds[0].Private {
				t.Errorf("%+v", ds[0])
			}
		}},
		{"shared and current", func() Snapshot {
			return medSnap(medItem(ownerID, uid(ownerID), "800", scope.Private), total("800"))
		}, nil, nil},
		{"shared total out of date", func() Snapshot {
			return medSnap(medItem(ownerID, uid(ownerID), "800", scope.Private), medItem(ownerID, uid(ownerID), "100", scope.Private), total("800"))
		}, []string{"stale"}, func(t *testing.T, ds []Draft) {
			if ds[0].Params["shared_eur"] != "800.00" || ds[0].Params["amount_eur"] != "900.00" {
				t.Errorf("%+v", ds[0].Params)
			}
		}},
		{"the spouse's household items are no business of ours", func() Snapshot {
			return medSnap(medItem(spouseID, uid(spouseID), "800", scope.Household))
		}, nil, nil},
	})
}

func TestR093MedicalCare(t *testing.T) {
	doc := TaxDocument{ID: uuid.New(), UserID: ownerID, Title: "Bescheid Pflegegrad 3 Pflegekasse", Visibility: scope.Private}
	runRuleCases(t, ruleMedicalCareCheck, []ruleCase{
		{"a Pflegegrad decision without an entry", func() Snapshot {
			s := medSnap()
			s.Facts.Documents = []TaxDocument{doc, {ID: uuid.New(), UserID: spouseID, Title: "Pflegegrad Mutter"}}
			return s
		}, []string{"candidate"}, func(t *testing.T, ds []Draft) {
			if ds[0].Params["pg3_eur"] != "1100.00" || !ds[0].Private {
				t.Errorf("%+v", ds[0].Params)
			}
		}},
		{"confirmed PG 3 and a PG 1", func() Snapshot {
			s := medSnap(Item{ID: uuid.New(), OwnerID: ownerID, PersonUserID: uid(ownerID), Category: CatPflege, Amount: dec("1100"),
				DeductibleShare: dec("1"), Status: ItemConfirmed, Visibility: scope.Private, Description: "PG 3"})
			s.Facts.Documents = []TaxDocument{doc}
			s.Facts.Medical.Care = []CareEntry{{ID: uuid.New(), OwnerID: ownerID, Year: 2025, CaredName: "Mama", Pflegegrad: 3,
				Carers: 1, DocumentID: &doc.ID}, {ID: uuid.New(), OwnerID: ownerID, Year: 2025, CaredName: "Papa", Pflegegrad: 1, Carers: 1}}
			return s
		}, []string{"confirmed", "pg1"}, func(t *testing.T, ds []Draft) {
			if ds[0].Params["amount_eur"] != "1100.00" || ds[0].Effect == nil || !ds[0].Effect.IsPositive() {
				t.Errorf("%+v effect %v", ds[0].Params, ds[0].Effect)
			}
		}},
	})
}

func TestR094MedicalBonus(t *testing.T) {
	paid := time.Date(2025, 4, 10, 0, 0, 0, 0, time.UTC)
	tx := uuid.New()
	snap := func(amounts ...string) func() Snapshot {
		return func() Snapshot {
			s := medSnap()
			s.Facts.Medical.BonusLoaded = true
			for _, a := range amounts {
				s.Facts.Medical.Bonus = append(s.Facts.Medical.Bonus, BonusPayout{ProgrammeYear: 2024, Amount: dec(a), PaidOn: paid,
					TransactionIDs: []uuid.UUID{tx}})
			}
			return s
		}
	}
	runRuleCases(t, ruleMedicalBonusCheck, []ruleCase{
		{"no payouts", snap(), nil, nil},
		{"120 € is no Beitragserstattung", snap("120"), []string{"within"}, func(t *testing.T, ds []Draft) {
			if ds[0].Effect != nil || len(ds[0].Suggest) != 0 {
				t.Errorf("%+v", ds[0])
			}
		}},
		{"two payouts of one programme year above 150 €", snap("120", "80"), []string{"excess"}, func(t *testing.T, ds []Draft) {
			it := ds[0].Suggest[0]
			if it.Category != CatKVRefund || !it.Amount.Equal(dec("50")) || !it.Private || ds[0].Effect == nil || !ds[0].Effect.IsPositive() {
				t.Errorf("%+v effect %v", it, ds[0].Effect)
			}
		}},
	})
}

func TestMedicalSheet(t *testing.T) {
	pf := Item{ID: uuid.New(), OwnerID: ownerID, PersonUserID: uid(ownerID), Category: CatPflege, Amount: dec("600"),
		DeductibleShare: dec("1"), Status: ItemConfirmed, Visibility: scope.Private, Description: "PG 2"}
	s := medSnap(medItem(ownerID, uid(ownerID), "8000", scope.Private), medItem(ownerID, uid(ownerID), "-500", scope.Private), pf)
	s.Year.Assessment = ChoiceJoint
	sh := BuildSheet(NewRuleContext(s), nil)
	want := map[string]string{"krankheitskosten": "8000.00", "krankheit_erstattung": "500.00",
		"zumutbare_belastung": "5187.70", "pflege_pauschbetrag": "600.00"}
	for _, l := range sh.Lines {
		if l.Form != FormAGB {
			continue
		}
		if w, ok := want[l.Field]; ok {
			if l.Value != w {
				t.Errorf("%s = %s, want %s", l.Field, l.Value, w)
			}
			delete(want, l.Field)
		}
	}
	if len(want) != 0 {
		t.Errorf("missing lines %v", want)
	}
	if CatKrankheit.Form() != FormAGB || CategoryLabel(CatPflege) != "Pflege-Pauschbetrag" || !CatKrankheit.Valid() {
		t.Error("category wiring")
	}
}

func TestMedicalOverviewPending(t *testing.T) {
	s := medSnap(medItem(ownerID, uid(ownerID), "1000", scope.Private))
	s.Facts.Purchases = []Purchase{medLine(ownerID, time.Date(2025, 5, 2, 0, 0, 0, 0, time.UTC), "300"),
		medLine(spouseID, time.Date(2025, 5, 2, 0, 0, 0, 0, time.UTC), "999")}
	ov := BuildMedicalOverview(NewRuleContext(s))
	if len(ov.Lines) != 1 || !ov.Pending.Equal(dec("300")) || !ov.Joint || !ov.AGB.Gap.Equal(dec("4187.70")) ||
		!ov.Persons[0].Private.Equal(dec("1000")) || ov.Persons[0].Shared != nil {
		t.Fatalf("%+v", ov)
	}
	if !ov.Saving.Equal(decimal.Zero) {
		t.Errorf("saving below the threshold: %s", ov.Saving)
	}
}

// Review: R091 must not take car, home, legal or retail refunds of multi-line insurers (or TK
// Maxx, DKV Mobility) for medical reimbursements; a health context is needed.
func TestIsMedicalReimbursement(t *testing.T) {
	on := time.Date(2025, 6, 3, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		name, purpose string
		want          bool
	}{
		{"Techniker Krankenkasse", "Erstattung Arztrechnung 12345", true},
		{"TK", "Kostenerstattung Rezept", true},
		{"Barmer", "Erstattung", true},
		{"DEBEKA Krankenversicherungsverein", "Leistungsabrechnung 4711", true},
		{"Signal Iduna", "Erstattung Zahnarztrechnung", true},
		{"Landesamt fuer Besoldung und Versorgung", "Beihilfe Bescheid 3/2025", true},
		{"TK Maxx", "Rueckerstattung Retoure", false},
		{"TK Maxx Berlin", "Erstattung", false},
		{"HUK-COBURG", "Schadenerstattung Kfz", false},
		{"HUK-COBURG", "Erstattung", false}, // no health context
		{"Signal Iduna", "Erstattung Hausrat", false},
		{"DEBEKA", "Erstattung Rechtsschutz", false},
		{"DKV Mobility Services", "Erstattung Maut", false},
		{"Allianz", "Erstattung Tierkrankenversicherung", false},
		{"AOK Nordost", "Krankengeld 01.05.-31.05.", false},
		{"Debeka Krankenversicherung", "Beitragsrückerstattung 2024", false},
		{"Amazon", "Erstattung Bestellung", false},
	}
	for _, c := range cases {
		if got := isMedicalReimbursement(credit(ownerID, c.name, c.purpose, "100", on)); got != c.want {
			t.Errorf("%s / %s: %v, want %v", c.name, c.purpose, got, c.want)
		}
	}
	// The insurance register leaves a PKV Leistungsabrechnung out: it is no Beitragsrückerstattung
	// (counted twice before: as a Kz 352 refund and as an R091 reimbursement).
	if insuranceOutflow(credit(ownerID, "DEBEKA Krankenversicherungsverein", "Leistungsabrechnung 4711", "300", on)) {
		t.Error("the insurance register reads a PKV reimbursement")
	}
	if !insuranceOutflow(credit(ownerID, "DEBEKA Krankenversicherungsverein", "Beitragsrückerstattung 2024", "300", on)) {
		t.Error("the insurance register lost a Beitragsrückerstattung")
	}
}

// Review: a reimbursement already netted elsewhere — a refund member of the purchase, a finance
// story's refund (StoryOf), a booking on an insurance policy — is not suggested a second time.
func TestR091SkipsNettedCredits(t *testing.T) {
	on := time.Date(2025, 6, 3, 0, 0, 0, 0, time.UTC)
	linked := credit(ownerID, "Barmer", "Erstattung Rezept", "40", on)
	story := credit(ownerID, "Barmer", "Erstattung Rezept 2", "50", on)
	story.StoryOf = uuid.New()
	policy := credit(ownerID, "Barmer", "Erstattung Rezept 3", "60", on)
	free := credit(ownerID, "Barmer", "Erstattung Rezept 4", "70", on)
	s := medSnap(medItem(ownerID, uid(ownerID), "6000", scope.Private))
	p := medLine(ownerID, on, "200")
	p.Members = append(p.Members, PurchaseMember{SubjectKind: memberTransaction, SubjectID: linked.ID, Role: roleRefund, OwnerID: ownerID})
	s.Facts.Purchases = []Purchase{p}
	s.Facts.Insurances = []InsuranceView{{Bookings: []InsuranceBooking{{SubjectKind: memberTransaction, SubjectID: policy.ID,
		AmountEUR: dec("-60")}}}}
	s.Facts.Medical = MedicalFacts{CreditsLoaded: true, Credits: []Outflow{linked, story, policy, free}}
	ds := ruleMedicalRefunds(NewRuleContext(s))
	if len(ds) != 1 || len(ds[0].Suggest) != 1 || ds[0].Suggest[0].OriginKey != refundKey(free.ID) {
		t.Fatalf("%+v", ds)
	}
}

// Review: §26a Abs. 2 S. 1 EStG — the payer bears a Krankheitskosten line, not the patient on it;
// and a reimbursement booked to another person than the costs still nets (separate and shared).
func TestMedicalPayerAndNetting(t *testing.T) {
	p := medLine(ownerID, time.Date(2025, 5, 2, 0, 0, 0, 0, time.UTC), "8000")
	p.Lines[0].PersonUserID = uid(spouseID)
	if d := regLineDraft(RegLine{P: &p, L: p.Lines[0], C: calcLine(p, p.Lines[0], false, paramsNear(2025))}); d.Person == nil || *d.Person != ownerID {
		t.Errorf("line person %v, want the payer", d.Person)
	}
	// A hand-entered item on the spouse and the reimbursement on the owner: 5,000 € net.
	s := medSnap(medItem(ownerID, uid(spouseID), "8000", scope.Private), medItem(ownerID, uid(ownerID), "-3000", scope.Private))
	res := Compute(s.Params, s.Input())
	if !res.Joint.AGB.Costs.Equal(dec("5000")) || !res.Separate.AGB.Costs.Equal(dec("5000")) {
		t.Errorf("joint %s, separate %s, want 5,000 both", res.Joint.AGB.Costs, res.Separate.AGB.Costs)
	}
	// 5,000 − 2,772.80 (5/6/7 % of 48,770 €) = 2,227.20; not the 5,227.20 of the gross 8,000 €.
	if !res.Separate.AGB.Krankheit.Equal(dec("2227.20")) {
		t.Errorf("separate deduction %s", res.Separate.AGB.Krankheit)
	}
	sums := s.medicalPrivateSums()
	if !sums[ownerID].IsZero() || !sums[spouseID].Equal(dec("5000")) {
		t.Errorf("private sums %v", sums)
	}
}

// Review: a hand-entered reimbursement on another person than the costs is netted into the shared
// total; the owner's view must not take it off a second time (owner and spouse views agree).
func TestMedicalSharedTotalNettedReimbursement(t *testing.T) {
	costs := medItem(ownerID, uid(ownerID), "5000", scope.Private)
	refund := medItem(ownerID, uid(spouseID), "-1000", scope.Private)
	if sums := medSnap(costs, refund).medicalPrivateSums(); !sums[ownerID].Equal(dec("4000")) || !sums[spouseID].IsZero() {
		t.Fatalf("private sums %v", sums)
	}
	total := medItem(ownerID, uid(ownerID), "4000", scope.Household)
	total.Origin, total.OriginKey = originMedicalTotal, medicalTotalKey(ownerID, ownerID)
	s := medSnap(costs, refund, total)
	in := s.Input()
	if !in.Persons[0].Krankheit.Equal(dec("4000")) || !in.Persons[1].Krankheit.IsZero() {
		t.Errorf("owner view %s / %s, want 4000 / 0", in.Persons[0].Krankheit, in.Persons[1].Krankheit)
	}
	if !s.Shared() {
		t.Error("everything is in the shared total")
	}
	sp := medSnap(total)
	sp.Viewer = spouseID
	if a, b := Compute(s.Params, s.Input()), Compute(sp.Params, sp.Input()); !a.Joint.AGB.Costs.Equal(b.Joint.AGB.Costs) {
		t.Errorf("owner %s, spouse %s", a.Joint.AGB.Costs, b.Joint.AGB.Costs)
	}
	// A person without a total still counts in the owner's view (by the netted sum), privately.
	more := medItem(ownerID, uid(spouseID), "3000", scope.Private)
	total.Amount = dec("5000") // no carry now: the owner's sum is 5,000 €
	s = medSnap(costs, refund, more, total)
	in = s.Input()
	if !in.Persons[0].Krankheit.Equal(dec("5000")) || !in.Persons[1].Krankheit.Equal(dec("2000")) {
		t.Errorf("owner view %s / %s, want 5000 / 2000", in.Persons[0].Krankheit, in.Persons[1].Krankheit)
	}
	if s.Shared() {
		t.Error("an unshared private sum makes the view private")
	}
}
