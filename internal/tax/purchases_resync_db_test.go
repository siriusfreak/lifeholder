package tax

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The refresh's resync of accepted items reads the register once (registerCalc), and still says
// what the accept path (lineCalcTx) says: two contracts in one month share the 20 € cap.
func TestResyncAcceptedTelecomItems(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.hh.A
	f.src.wages = []WageSummary{employee(a.UserID, "60000", scope.Household)}
	bill := func(merchant string, on time.Time) Purchase {
		return seedPurchase(t, f.db, a, purchaseSpec{vis: scope.Private, merchant: merchant, paid: on,
			members: []PurchaseMember{{SubjectKind: memberTransaction, SubjectID: uuid.New(), Role: rolePayment}},
			lines:   []lineSpec{{desc: "Internet", amount: "60", cat: LineWKOther, sub: subTelecom}}})
	}
	first, second := bill("Beispiel Kabel GmbH", day(2025, 3, 5)), bill("Beispiel Mobil GmbH", day(2025, 3, 20))
	accept := func(p Purchase) *Item {
		v, err := f.svc.UpdatePurchaseLine(ctx, a, p.Lines[0].ID, LinePatch{Decision: ptr(DecisionAccepted)})
		if err != nil {
			t.Fatal(err)
		}
		return v.Item
	}
	if it := accept(first); it == nil || !it.Amount.Equal(dec("12")) {
		t.Fatalf("first %+v", it)
	}
	if it := accept(second); it == nil || !it.Amount.Equal(dec("8")) {
		t.Fatalf("second %+v", it)
	}
	resync := func() int {
		var n int
		if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
			var err error
			n, err = f.svc.resyncAcceptedItems(ctx, tx, a, 2025)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := resync(); n != 0 {
		t.Fatalf("in step, resynced %d", n)
	}
	// The first bill was half refunded: 6 € for it, so the second gets 12 €.
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE tax_purchase_lines SET refunded_eur = 30 WHERE id = $1`, first.Lines[0].ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if n := resync(); n != 2 {
		t.Fatalf("resynced %d, want 2", n)
	}
	for id, want := range map[uuid.UUID]string{first.Lines[0].ID: "6", second.Lines[0].ID: "12"} {
		v, err := f.svc.PurchaseLine(ctx, a, id)
		if err != nil || v.Item == nil || !v.Item.Amount.Equal(dec(want)) {
			t.Fatalf("line %s item %+v %v, want %s", id, v.Item, err, want)
		}
		if !v.Calc.Deductible.Equal(dec(want)) {
			t.Fatalf("calc %s, want %s", v.Calc.Deductible, want)
		}
	}
	if n := resync(); n != 0 {
		t.Fatalf("again: resynced %d", n)
	}
}

// BenchmarkResyncAcceptedItems is the refresh step that grew quadratically: every accepted phone
// or tax advice line read the whole three-year register again. ns/op should grow about linearly
// with the number of accepted lines.
func BenchmarkResyncAcceptedItems(b *testing.B) {
	for _, n := range []int{24, 96} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			f := newFixture(b)
			ctx := context.Background()
			a := f.hh.A
			f.src.wages = []WageSummary{employee(a.UserID, "60000", scope.Household)}
			for i := range n {
				on := day(2025, time.Month(1+i%12), 1+i/12%28)
				p := seedPurchase(b, f.db, a, purchaseSpec{vis: scope.Private, merchant: fmt.Sprintf("Beispiel Netz %d", i%4),
					paid:    on,
					members: []PurchaseMember{{SubjectKind: memberTransaction, SubjectID: uuid.New(), Role: rolePayment}},
					lines:   []lineSpec{{desc: "Internet", amount: "40", cat: LineWKOther, sub: subTelecom}}})
				// Pending noise lines make the register bigger than the accepted set.
				seedPurchase(b, f.db, a, purchaseSpec{vis: scope.Private, merchant: "Beispiel Markt", paid: on,
					members: []PurchaseMember{{SubjectKind: memberTransaction, SubjectID: uuid.New(), Role: rolePayment}},
					lines:   []lineSpec{{desc: "Einkauf", amount: "20", cat: LineNone, sub: "none"}}})
				if _, err := f.svc.UpdatePurchaseLine(ctx, a, p.Lines[0].ID, LinePatch{Decision: ptr(DecisionAccepted)}); err != nil {
					b.Fatal(err)
				}
			}
			b.ResetTimer()
			for range b.N {
				if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
					_, err := f.svc.resyncAcceptedItems(ctx, tx, a, 2025)
					return err
				}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// A phone bill whose lines a former rule version left as «none» (the stale classes on the
// register before telekommunikation_20) is reclassified by the next refresh, its VAT difference
// line with it: 20 % of the gross bill counts.
func TestApplyRulesTelecomBillWithDifference(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.hh.A
	p := seedPurchase(t, f.db, a, purchaseSpec{vis: scope.Private, merchant: "Telekom Deutschland GmbH", paid: day(2025, 6, 20),
		members: []PurchaseMember{{SubjectKind: memberTransaction, SubjectID: uuid.New(), Role: rolePayment}},
		lines: []lineSpec{{desc: "Zuhause, Grundpreis 01.06.25 - 30.06.25", amount: "42.00", cat: LineNone, sub: "none"},
			{desc: differenceDescription, amount: "7.98", cat: LineNone, sub: "none"}}})
	d := purchaseDraft{Purchase: p}
	for i, l := range p.Lines {
		in := ruleInput{MerchantNorm: p.MerchantNorm, Desc: l.Description, LineNo: l.LineNo}
		if i == 1 {
			in.LineNo, l.LineNo = differenceLineNo, differenceLineNo
		}
		d.Lines = append(d.Lines, lineDraft{Line: l, Rule: in})
	}
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		// seedPurchase numbers lines 0..n-1; the difference line is 999.
		if _, err := tx.Exec(ctx, `UPDATE tax_purchase_lines SET line_no = 999 WHERE id = $1`, p.Lines[1].ID); err != nil {
			return err
		}
		var st RefreshStats
		if err := f.svc.applyRules(ctx, tx, p.ID, d, &st); err != nil {
			return err
		}
		if st.Reclassified != 2 {
			t.Errorf("reclassified %d", st.Reclassified)
		}
		lines, err := purStore.ListPurchaseLines(ctx, tx, []uuid.UUID{p.ID})
		if err != nil {
			return err
		}
		for _, l := range lines {
			if l.Class.Category != LineWKOther || l.Class.Subcategory != subTelecom {
				t.Errorf("line %d class %+v", l.LineNo, l.Class)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	ov, err := f.svc.PurchasesOverview(ctx, a, 2025, PurchaseFilter{})
	if err != nil {
		t.Fatal(err)
	}
	sum := dec("0")
	for _, v := range ov.Lines {
		sum = sum.Add(v.Calc.Deductible)
	}
	if !sum.Equal(dec("10.00")) {
		t.Fatalf("deductible %s, want 10.00 (20 %% of 42.00 and of 7.98)", sum)
	}
}
