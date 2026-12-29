package tax

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The Werbungskosten and the Vorsorge Basis are computed once: the sheet, tax_summary and the
// rules' effects count the same euros as the calculation (Snapshot.Input).

// Two confirmed items of one payment (a receipt keyed before the bank match and the bank-only item)
// count once in the calculation; the sheet's Kz 320 and tax_summary's werbungskosten[] count them once too.
func TestSheetSkipsDuplicateItems(t *testing.T) {
	booking, receipt := uuid.New(), uuid.New()
	s := withWages(snapshot(2025), employee(ownerID, "60000", scope.Household))
	s.Persons[1].Employed = false
	s.Viewer = ownerID
	mine := regPurchase(ownerID, scope.Private, "Amazon", time.Date(2025, 3, 2, 0, 0, 0, 0, time.UTC),
		lineSpec{desc: "Monitor", amount: "349", cat: LineArbeitsmittel})
	mine.Members = []PurchaseMember{{SubjectKind: memberExtraction, SubjectID: receipt, Role: roleReceipt},
		{SubjectKind: memberTransaction, SubjectID: booking, Role: rolePayment}}
	s.Facts.Purchases = []Purchase{mine}
	early := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	bankItem := Item{ID: uuid.New(), OwnerID: ownerID, PersonUserID: uid(ownerID), Visibility: scope.Household,
		Category: CatArbeitsmittel, Description: "Monitor (Bank)", Amount: dec("349"), DeductibleShare: dec("1"),
		Status: ItemConfirmed, DedupeKey: "transaction:" + booking.String() + "#0", CreatedAt: early}
	lineItem := Item{ID: uuid.New(), OwnerID: ownerID, PersonUserID: uid(ownerID), Visibility: scope.Private,
		Category: CatArbeitsmittel, Description: "Monitor", Amount: dec("349"), DeductibleShare: dec("1"),
		Status: ItemConfirmed, PurchaseLineID: uid(mine.Lines[0].ID), DedupeKey: "extraction:" + receipt.String() + "#0",
		CreatedAt: early.Add(time.Hour)}
	s.Items = []Item{bankItem, lineItem}
	c := NewRuleContext(s)
	if _, dup := c.dups[lineItem.ID]; !dup {
		t.Fatalf("fixture: the line item is not a duplicate: %v", c.dups)
	}
	if !c.Input.Persons[0].WorkExpenses.Equal(dec("349")) {
		t.Fatalf("calculation counts %s", c.Input.Persons[0].WorkExpenses)
	}
	sh := BuildSheet(c, nil)
	if l := line(t, sh, FormN, uid(ownerID), "arbeitsmittel"); l.Value != "349.00" || len(l.Sources) != 1 {
		t.Errorf("Kz 320 %+v", l)
	}
	if wk := toolWK(c, sh); len(wk) != 1 || wk[0].Arbeitsmittel != "349.00" {
		t.Errorf("summary %+v", wk)
	}
}

// azSnapshot: 2025, the owner with 230 home-office days, 100 of them in Arbeitszimmer months
// whose actual costs are 1,500 € (above the lump sum on their own); 20 km to the office on 10 days.
func azSnapshot() Snapshot {
	s := withWages(snapshot(2025), employee(ownerID, "60000", scope.Household))
	s.Persons[1].Employed = false
	s.Facts.Workdays = []WorkdaySummary{{UserID: ownerID, OfficeDays: 10, HomeofficeDays: 230, CommuteKm: dec("20"),
		Visibility: scope.Household}}
	s.Facts.AZ = &AZEvaluation{Year: 2025, UserID: ownerID, Ready: true, InMonthsDays: 100, AllHomeDays: 230,
		Chosen: AZVariant{Key: AZVariantActual, Allowed: true, Arbeitszimmer: dec("1500")}}
	return s
}

// R012's and R016's gain of itemising is the whole of what WKActual holds above the lump sum,
// the Arbeitszimmer included; the Tagespauschale cap note speaks of the days that earn it.
func TestItemisingGainIncludesArbeitszimmer(t *testing.T) {
	c := NewRuleContext(azSnapshot())
	r := c.Result.Persons[0]
	// 10 × 20 × 0.30 = 60; 130 days × 6 = 780; Arbeitszimmer 1,500.
	if !r.Arbeitszimmer.Equal(dec("1500")) || r.HomeofficeDays != 130 || !r.WKActual.Equal(dec("2340")) || r.LumpSum {
		t.Fatalf("person %+v", r)
	}
	lump := c.Input.Clone()
	lump.Persons[0].OfficeDays, lump.Persons[0].HomeofficeDays = 0, 0
	lump.Persons[0].Arbeitszimmer, lump.Persons[0].ArbeitszimmerDays = decimal.Zero, 0
	want := c.total(lump).Sub(c.total(c.Input)).Round(0)
	if !want.IsPositive() {
		t.Fatalf("fixture: itemising gains %s", want)
	}
	ds := ruleLumpSum(c)
	if len(ds) != 1 || ds[0].Variant != "itemised" || ds[0].Effect == nil || !ds[0].Effect.Equal(want) {
		t.Fatalf("R012 %+v, want effect %s", ds, want)
	}
	if v := c.Pauschbetrag(); len(v) == 0 || v[0].Beats != "yes" || !v[0].Gain.Equal(want) {
		t.Errorf("R016 view %+v, want gain %s", v, want)
	}
	for _, d := range ruleHomeoffice(c) {
		if d.Variant == "capped" {
			t.Errorf("R011 capped with %d counted days: %+v", r.HomeofficeDays, d)
		}
	}
}

// A voluntary GKV policy of a person whose KV is on the LStB (a Firmenzahler: Nr. 25/26 hold the
// whole contribution, Nr. 24a–c the subsidy) adds no Basis item from a certificate or a typed
// amount: that is the same contribution a second time. Debits the person paid the Kasse are his own.
func TestGKVVoluntaryOnLStBNotTwice(t *testing.T) {
	in := Insurance{Type: InsGKVVoluntary, OwnerID: ownerID}
	cert := dec("9800")
	y := &InsuranceYear{Year: 2025, CertifiedEUR: &cert, AmountSource: "certificate", AmountEUR: cert}
	got := calcInsurance(in, y, testEnv())
	if len(got.Parts) != 0 || got.Pool != PoolPayroll || got.Explain != ExplainPayroll {
		t.Fatalf("KV on the LStB, certificate: %+v", got)
	}
	y.RefundEUR = dec("120") // a bonus of the Kasse still reduces the Basis
	if got = calcInsurance(in, y, testEnv()); len(got.Parts) != 1 || got.Parts[0].Category != CatKVRefund {
		t.Fatalf("refund: %+v", got.Parts)
	}
	if got = calcInsurance(in, insYear("2400"), testEnv()); len(got.Parts) != 1 || got.Parts[0].Category != CatGKVBasisSelf {
		t.Fatalf("own debits: %+v", got.Parts)
	}
	env := testEnv()
	env.lstbKV = map[uuid.UUID]bool{} // a self-payer: nothing on the LStB
	y.RefundEUR = decimal.Zero
	if got = calcInsurance(in, y, env); len(got.Parts) != 1 || !got.Parts[0].Amount.Equal(cert) {
		t.Fatalf("self-payer: %+v", got.Parts)
	}

	// End to end: a Firmenzahler's Basis is his Nr. 25/26 less the subsidy, with or without the policy.
	w := employee(ownerID, "90000", scope.Household)
	w.KVEmployee, w.PVEmployee, w.KVSubsidy, w.PVSubsidy = dec("10000"), dec("2000"), dec("5000"), dec("1000")
	s := withWages(snapshot(2025), w)
	base := NewRuleContext(s)
	s.Facts.Insurances = []InsuranceView{{Insurance: Insurance{ID: uuid.New(), Type: InsGKVVoluntary, OwnerID: ownerID,
		Name: "Kasse freiwillig", Visibility: scope.Household}, Year: &InsuranceYear{Year: 2025, CertifiedEUR: &cert,
		AmountSource: "certificate", AmountEUR: cert}}}
	c := NewRuleContext(s)
	for _, d := range ruleInsurances(c) {
		for _, it := range d.Suggest {
			if it.Category == CatGKVBasisSelf {
				t.Errorf("R036 suggests the LStB's KV again: %+v", it)
			}
		}
	}
	if b, a := base.Result.Persons[0].VorsBasis, c.Result.Persons[0].VorsBasis; !a.Equal(b) {
		t.Errorf("Basis %s with the policy, %s without", a, b)
	}
}

// A Rechtsschutz subscription marked for Werbungskosten whose category is not insurance but which a
// policy of the register is linked to counts once: the policy's work share (R036), not R014's 100 %.
func TestR014SkipsSubscriptionOfAPolicy(t *testing.T) {
	sub := uuid.New()
	s := withWages(snapshot(2025), employee(ownerID, "60000", scope.Household))
	s.Facts.Subscriptions = []SubscriptionTax{{ID: sub, UserID: ownerID, Name: "Rechtsschutz Beispiel", Kind: "werbungskosten",
		Category: "other", Share: dec("1"), Paid: dec("360"), Deductible: dec("360"), Charges: 12, Visibility: scope.Household}}
	if ds := ruleSubscriptions(NewRuleContext(s)); len(ds) != 1 {
		t.Fatalf("fixture: R014 %+v", ds)
	}
	s.Facts.Insurances = []InsuranceView{{Insurance: Insurance{ID: uuid.New(), Type: InsRechtsschutz, OwnerID: ownerID,
		Name: "Rechtsschutz Beispiel", SubscriptionID: &sub, RechtsschutzWorkShare: ptr(dec("0.4")), Visibility: scope.Household},
		Year: insYear("360")}}
	c := NewRuleContext(s)
	if ds := ruleSubscriptions(c); len(ds) != 0 {
		t.Errorf("R014 counts the policy's subscription again: %+v", ds)
	}
	wk := decimal.Zero
	for _, d := range ruleInsurances(c) {
		for _, it := range d.Suggest {
			if it.Category == CatWKOther {
				wk = wk.Add(it.Amount)
			}
		}
	}
	if !wk.Equal(dec("144")) {
		t.Errorf("R036 work share %s, want 144", wk)
	}
}
