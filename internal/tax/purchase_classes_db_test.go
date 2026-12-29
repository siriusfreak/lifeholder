package tax

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The purchase classes through the stored register: the subcategory with digits is accepted, the
// rules suggest the capped amounts, and accepting a line confirms the same amount (the monthly
// telecom cap is shared across contracts; the line accepted first keeps its part).
func TestPurchaseClassesAcceptFlow(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.hh.A
	f.src.wages = []WageSummary{employee(a.UserID, "60000", scope.Household)}
	pay := func() []PurchaseMember {
		return []PurchaseMember{{SubjectKind: memberTransaction, SubjectID: uuid.New(), Role: rolePayment}}
	}
	dsl := seedPurchase(t, f.db, a, purchaseSpec{vis: scope.Private, merchant: "Vodafone GmbH", paid: day(2025, 3, 5),
		members: pay(), lines: []lineSpec{{desc: "Kabel Internet", amount: "60", cat: LineWKOther, sub: subTelecom}}})
	mobile := seedPurchase(t, f.db, a, purchaseSpec{vis: scope.Private, merchant: "Telekom Deutschland GmbH", paid: day(2025, 3, 20),
		members: pay(), lines: []lineSpec{{desc: "MagentaMobil", amount: "60", cat: LineWKOther, sub: subTelecom}}})
	wiso := seedPurchase(t, f.db, a, purchaseSpec{vis: scope.Private, merchant: "Buhl Data Service GmbH", paid: day(2025, 2, 1),
		members: pay(), lines: []lineSpec{{desc: "WISO Steuer 2025", amount: "39.99", cat: LineWKOther, sub: subSteuerberatung}}})
	lohi := seedPurchase(t, f.db, a, purchaseSpec{vis: scope.Private, merchant: "Lohnsteuerhilfeverein Muster e.V.", paid: day(2025, 5, 1),
		members: pay(), lines: []lineSpec{{desc: "Jahresbeitrag", amount: "90", cat: LineWKOther, sub: subSteuerberatung}}})
	if dsl.Lines[0].Class.Subcategory != subTelecom {
		t.Fatalf("stored subcategory %q", dsl.Lines[0].Class.Subcategory)
	}

	if _, err := f.svc.Evaluate(ctx, a, 2025, "user"); err != nil {
		t.Fatal(err)
	}
	items, err := f.svc.Items(ctx, a, 2025)
	if err != nil {
		t.Fatal(err)
	}
	byLine := map[uuid.UUID]Item{}
	for _, it := range items {
		if it.PurchaseLineID != nil {
			byLine[*it.PurchaseLineID] = it
		}
	}
	for id, want := range map[uuid.UUID]string{dsl.Lines[0].ID: "12", mobile.Lines[0].ID: "8", wiso.Lines[0].ID: "20.00",
		lohi.Lines[0].ID: "45"} {
		it, ok := byLine[id]
		if !ok || it.Status != ItemSuggested || !it.Amount.Equal(dec(want)) || it.Category != CatWKOther {
			t.Errorf("suggested item of %s: %+v, want %s", id, it, want)
		}
	}
	fs, _, err := f.svc.Findings(ctx, a, 2025, true)
	if err != nil {
		t.Fatal(err)
	}
	variants := map[string]bool{}
	for _, x := range fs {
		if x.RuleID == "R013" {
			variants[x.Variant] = true
		}
	}
	if !variants["telekommunikation"] || !variants["steuerberatung_split"] {
		t.Errorf("R013 variants %v", variants)
	}

	// Accept the later bill first: it keeps 12 € of March's cap, the earlier one gets the rest.
	v, err := f.svc.UpdatePurchaseLine(ctx, a, mobile.Lines[0].ID, LinePatch{Decision: ptr(DecisionAccepted)})
	if err != nil {
		t.Fatal(err)
	}
	if v.Item == nil || !v.Item.Amount.Equal(dec("12")) || v.Item.Status != ItemConfirmed || v.Item.Kz != "380" {
		t.Fatalf("mobile item %+v", v.Item)
	}
	f.clock.Advance(time.Minute)
	v, err = f.svc.UpdatePurchaseLine(ctx, a, dsl.Lines[0].ID, LinePatch{Decision: ptr(DecisionAccepted)})
	if err != nil {
		t.Fatal(err)
	}
	if v.Item == nil || !v.Item.Amount.Equal(dec("8")) {
		t.Fatalf("dsl item %+v", v.Item)
	}
	// Tax advice accepted: the year's total keeps both at 50 %.
	v, err = f.svc.UpdatePurchaseLine(ctx, a, wiso.Lines[0].ID, LinePatch{Decision: ptr(DecisionAccepted)})
	if err != nil {
		t.Fatal(err)
	}
	if v.Item == nil || !v.Item.Amount.Equal(dec("20.00")) {
		t.Fatalf("wiso item %+v", v.Item)
	}
	// Confirmed items flow into the Werbungskosten total.
	if _, err := f.svc.Evaluate(ctx, a, 2025, "user"); err != nil {
		t.Fatal(err)
	}
	items, _ = f.svc.Items(ctx, a, 2025)
	sum := decimal.Zero
	for _, it := range items {
		if it.Status == ItemConfirmed && it.Category == CatWKOther {
			sum = sum.Add(it.Amount)
		}
	}
	if !sum.Equal(dec("40")) {
		t.Errorf("confirmed wk.other %s, want 40", sum)
	}

	// A merchant preference may carry the class (the API and the table accept the digits).
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO tax_purchase_prefs (owner_id, household_id, merchant_norm, action, category, subcategory)
			VALUES (lh_user_id(), lh_household_id(), 'vodafone-gmbh', 'classify', 'wk.other', $1)`, subTelecom)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}
