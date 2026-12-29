package tax

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// purchaseSpec describes a stored purchase for the DB tests (what a refresh would have written).
type purchaseSpec struct {
	vis      scope.Visibility
	merchant string
	paid     time.Time
	acquired *time.Time
	channel  string
	status   PurchaseStatus
	flags    []string
	members  []PurchaseMember
	lines    []lineSpec
}

type lineSpec struct {
	desc     string
	amount   string // "" = needs_fx
	refunded string
	cat      LineCategory
	sub      string
	conf     string
}

func seedPurchase(t testing.TB, d *dbtest.DB, s scope.Scope, sp purchaseSpec) Purchase {
	t.Helper()
	ctx := context.Background()
	norm := normMerchant(sp.merchant)
	total := dec("0")
	for _, l := range sp.lines {
		if l.amount != "" {
			total = total.Add(dec(l.amount))
		}
	}
	p := Purchase{Visibility: sp.vis, Year: sp.paid.Year(), Merchant: sp.merchant, MerchantNorm: norm, PaidOn: sp.paid,
		AcquiredOn: sp.acquired, AmountOrig: total, Currency: "EUR", AmountEUR: ptr(total), Status: PurchasePaid,
		PaymentChannel: "bank", LineSource: "receipt", Fingerprint: uuid.NewString(), Flags: sp.flags}
	if sp.channel != "" {
		p.PaymentChannel = sp.channel
	}
	if sp.status != "" {
		p.Status = sp.status
	}
	bankOnly := len(sp.members) > 0
	for _, m := range sp.members {
		bankOnly = bankOnly && m.SubjectKind == memberTransaction
	}
	if bankOnly {
		p.LineSource = "transaction"
	}
	var out Purchase
	if err := d.InScope(ctx, s, func(tx pgx.Tx) error {
		id, err := purStore.InsertPurchase(ctx, tx, s, p)
		if err != nil {
			return err
		}
		ms := make([]PurchaseMember, len(sp.members))
		for i, m := range sp.members {
			m.Visibility = sp.vis
			ms[i] = m
		}
		if err := purStore.ReplacePurchaseMembers(ctx, tx, s, id, ms); err != nil {
			return err
		}
		for i, l := range sp.lines {
			line := PurchaseLine{Visibility: sp.vis, PurchaseID: id, LineNo: i, Description: l.desc,
				TextHash: lineTextHash(norm, l.desc)}
			if l.amount != "" {
				line.AmountOrig, line.AmountEUR = ptr(dec(l.amount)), ptr(dec(l.amount))
			}
			if l.refunded != "" {
				line.RefundedEUR = dec(l.refunded)
			}
			lid, err := purStore.UpsertPurchaseLine(ctx, tx, s, line)
			if err != nil {
				return err
			}
			c := "0.9"
			if l.conf != "" {
				c = l.conf
			}
			if _, err := purStore.SetLineClass(ctx, tx, lid, LineClass{Category: l.cat, Subcategory: l.sub, Confidence: conf(c),
				Classifier: "llm:test", Version: classVersion}); err != nil {
				return err
			}
		}
		ps, err := purStore.ListPurchases(ctx, tx, PurchaseQuery{IDs: []uuid.UUID{id}, WithDetail: true})
		if err != nil {
			return err
		}
		out = ps[0]
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestPurchaseLineDecisions(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	f.src.wages = []WageSummary{employee(a.UserID, "60000", scope.Household), employee(b.UserID, "30000", scope.Household)}
	receipt, booking := uuid.New(), uuid.New()
	// A's private receipt (MacBook, delivered in the next year) and a chair to depreciate linearly.
	mac := seedPurchase(t, f.db, a, purchaseSpec{vis: scope.Private, merchant: "Apple", paid: day(2025, 12, 29),
		acquired: ptr(day(2026, 1, 3)),
		members: []PurchaseMember{{SubjectKind: memberExtraction, SubjectID: receipt, Role: roleReceipt},
			{SubjectKind: memberTransaction, SubjectID: booking, Role: rolePayment}},
		lines: []lineSpec{{desc: "MacBook Air 13", amount: "2499", cat: LineArbeitsmittel, sub: "computer"}}})
	chair := seedPurchase(t, f.db, a, purchaseSpec{vis: scope.Household, merchant: "IKEA", paid: day(2025, 9, 15),
		members: []PurchaseMember{{SubjectKind: memberTransaction, SubjectID: uuid.New(), Role: rolePayment}},
		lines:   []lineSpec{{desc: "Bürostuhl Markus", amount: "1190", cat: LineArbeitsmittel, sub: "furniture"}}})

	// The overview shows the MacBook in 2026 (delivery year), the chair in 2025.
	ov25, err := f.svc.PurchasesOverview(ctx, a, 2025, PurchaseFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(ov25.Lines) != 1 || ov25.Lines[0].Line.ID != chair.Lines[0].ID || ov25.Lines[0].Calc.Method != DeprLinear {
		t.Fatalf("2025 lines %+v", ov25.Lines)
	}
	ov26, err := f.svc.PurchasesOverview(ctx, a, 2026, PurchaseFilter{})
	if err != nil || len(ov26.Lines) != 1 || !ov26.Lines[0].Calc.Has(LineFlagYearBoundary) {
		t.Fatalf("2026 lines %+v %v", ov26.Lines, err)
	}
	// B sees neither A's private purchase nor anything of it.
	ovB, err := f.svc.PurchasesOverview(ctx, b, 2026, PurchaseFilter{})
	if err != nil || len(ovB.Lines) != 0 {
		t.Fatalf("B 2026 %+v %v", ovB.Lines, err)
	}
	if _, err := f.svc.UpdatePurchaseLine(ctx, b, mac.Lines[0].ID, LinePatch{Decision: ptr(DecisionAccepted)}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("B on A's private line: %v", err)
	}

	// Accept at 50 %: 1,249.50 in 2026 (1-year rule), confirmed, private.
	v, err := f.svc.UpdatePurchaseLine(ctx, a, mac.Lines[0].ID, LinePatch{Decision: ptr(DecisionAccepted), WorkShare: ptr(dec("0.5"))})
	if err != nil {
		t.Fatal(err)
	}
	if v.Item == nil || v.Item.Status != ItemConfirmed || !v.Item.Amount.Equal(dec("1249.50")) || v.Item.Visibility != scope.Private ||
		v.Item.Kz != "320" || v.Item.DedupeKey != "transaction:"+booking.String()+"#0" {
		t.Fatalf("item %+v", v.Item)
	}
	items26, _ := f.svc.Items(ctx, a, 2026)
	if len(items26) != 1 || len(items26[0].Evidence) != 2 {
		t.Fatalf("2026 items %+v", items26)
	}
	// Into the joint return: B sees the item, its receipt chip hidden (no id).
	if _, err := f.svc.UpdatePurchaseLine(ctx, b, mac.Lines[0].ID, LinePatch{ShareToHousehold: ptr(true)}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("B shares A's line: %v", err)
	}
	if _, err := f.svc.UpdatePurchaseLine(ctx, a, mac.Lines[0].ID, LinePatch{ShareToHousehold: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	itemsB, err := f.svc.Items(ctx, b, 2026)
	if err != nil || len(itemsB) != 1 || itemsB[0].Visibility != scope.Household {
		t.Fatalf("B items %+v %v", itemsB, err)
	}

	// The chair: furniture's default 100 % needs the «≥ 90 % for work» confirmation, which an
	// accept carries as an explicit share; a bare accept is refused.
	if _, err = f.svc.UpdatePurchaseLine(ctx, a, chair.Lines[0].ID, LinePatch{Decision: ptr(DecisionAccepted)}); !errors.Is(err, ErrLineConfirmWorkUse) {
		t.Fatalf("unconfirmed chair accept: %v", err)
	}
	// The same from the Items view: confirming R013's suggested item is accepting the line, so it
	// is refused too, and neither the item nor the line changes.
	if _, err := f.svc.Evaluate(ctx, a, 2025, "user"); err != nil {
		t.Fatal(err)
	}
	sugg25, err := f.svc.Items(ctx, a, 2025)
	if err != nil {
		t.Fatal(err)
	}
	var suggested *Item
	for i := range sugg25 {
		if l := sugg25[i].PurchaseLineID; l != nil && *l == chair.Lines[0].ID {
			suggested = &sugg25[i]
		}
	}
	if suggested == nil || suggested.Status != ItemSuggested {
		t.Fatalf("chair suggestion %+v in %+v", suggested, sugg25)
	}
	if _, err := f.svc.UpdateItem(ctx, a, suggested.ID, ItemPatch{Status: ptr(ItemConfirmed)}); !errors.Is(err, ErrLineConfirmWorkUse) {
		t.Fatalf("unconfirmed chair item confirm: %v", err)
	}
	if after, err := f.svc.Items(ctx, a, 2025); err != nil || !slices.ContainsFunc(after, func(it Item) bool {
		return it.ID == suggested.ID && it.Status == ItemSuggested
	}) {
		t.Fatalf("chair item after the refused confirm %+v %v", after, err)
	}
	if lv, err := f.svc.PurchaseLine(ctx, a, chair.Lines[0].ID); err != nil || lv.Line.Decision != DecisionPending {
		t.Fatalf("chair line after the refused confirm %+v %v", lv.Line.Decision, err)
	}
	// Confirmed: linear, asset row, 30.51 in 2025; next year's AfA arrives with the evaluation.
	if v, err = f.svc.UpdatePurchaseLine(ctx, a, chair.Lines[0].ID, LinePatch{Decision: ptr(DecisionAccepted),
		WorkShare: ptr(dec("1"))}); err != nil {
		t.Fatal(err)
	}
	if !v.Item.Amount.Equal(dec("30.51")) {
		t.Fatalf("chair year one %s", v.Item.Amount)
	}
	if _, err := f.svc.Evaluate(ctx, a, 2026, "user"); err != nil {
		t.Fatal(err)
	}
	items26, _ = f.svc.Items(ctx, a, 2026)
	var afa *Item
	for i := range items26 {
		if items26[i].AssetID != nil {
			afa = &items26[i]
		}
	}
	if afa == nil || afa.Status != ItemConfirmed || !afa.Amount.Equal(dec("91.54")) || afa.Origin != "rule:R015" {
		t.Fatalf("2026 AfA %+v", afa)
	}
	// Rejecting the chair drops its asset and its later items.
	if _, err := f.svc.UpdatePurchaseLine(ctx, a, chair.Lines[0].ID, LinePatch{Decision: ptr(DecisionRejected)}); err != nil {
		t.Fatal(err)
	}
	items26, _ = f.svc.Items(ctx, a, 2026)
	for _, it := range items26 {
		if it.AssetID != nil {
			t.Fatalf("asset item survived the reject: %+v", it)
		}
	}
	items25, _ := f.svc.Items(ctx, a, 2025)
	if len(items25) != 1 || items25[0].Status != ItemRejected {
		t.Fatalf("2025 items %+v", items25)
	}
	// Bad input.
	if _, err := f.svc.UpdatePurchaseLine(ctx, a, chair.Lines[0].ID, LinePatch{WorkShare: ptr(dec("1.5"))}); !errors.Is(err, ErrInvalid) {
		t.Errorf("share 1.5: %v", err)
	}
}

func TestPurchaseDuplicatePayment(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	booking := uuid.New()
	// B's household bank-only purchase and A's household receipt purchase of the same booking.
	bp := seedPurchase(t, f.db, b, purchaseSpec{vis: scope.Household, merchant: "Thalia", paid: day(2025, 5, 2),
		members: []PurchaseMember{{SubjectKind: memberTransaction, SubjectID: booking, Role: rolePayment}},
		lines:   []lineSpec{{desc: "Thalia", amount: "45", cat: LineArbeitsmittel, sub: "literature"}}})
	ap := seedPurchase(t, f.db, a, purchaseSpec{vis: scope.Household, merchant: "Thalia", paid: day(2025, 5, 2),
		members: []PurchaseMember{{SubjectKind: memberExtraction, SubjectID: uuid.New(), Role: roleReceipt},
			{SubjectKind: memberTransaction, SubjectID: booking, Role: rolePayment}},
		lines: []lineSpec{{desc: "Clean Code", amount: "45", cat: LineArbeitsmittel, sub: "literature"}}})
	if _, err := f.svc.UpdatePurchaseLine(ctx, b, bp.Lines[0].ID, LinePatch{Decision: ptr(DecisionAccepted)}); err != nil {
		t.Fatal(err)
	}
	_, err := f.svc.UpdatePurchaseLine(ctx, a, ap.Lines[0].ID, LinePatch{Decision: ptr(DecisionAccepted)})
	var dup *DuplicateError
	if !errors.As(err, &dup) || dup.ItemID == uuid.Nil {
		t.Fatalf("second accept: %v", err)
	}
	// In A's scope B's bank-only purchase is covered by A's own: it is not listed.
	ov, err := f.svc.PurchasesOverview(ctx, a, 2025, PurchaseFilter{})
	if err != nil || len(ov.Lines) != 1 || ov.Lines[0].Purchase.ID != ap.ID {
		t.Fatalf("A overview %+v %v", ov.Lines, err)
	}
}

func TestPurchaseBulkAndPrefs(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.hh.A
	var lines []uuid.UUID
	for m := time.March; m <= time.May; m++ {
		p := seedPurchase(t, f.db, a, purchaseSpec{vis: scope.Private, merchant: "Hetzner", paid: day(2025, m, 14),
			members: []PurchaseMember{{SubjectKind: memberTransaction, SubjectID: uuid.New(), Role: rolePayment}},
			lines:   []lineSpec{{desc: "Cloud Server", amount: "7.00", cat: LineArbeitsmittel, sub: "software_cloud"}}})
		lines = append(lines, p.Lines[0].ID)
	}
	unsure := seedPurchase(t, f.db, a, purchaseSpec{vis: scope.Private, merchant: "Hetzner", paid: day(2025, 6, 14),
		lines: []lineSpec{{desc: "Domain", amount: "12", cat: LineArbeitsmittel, sub: "software_cloud", conf: "0.3"}}})
	res, err := f.svc.BulkPurchases(ctx, a, 2025, BulkInput{MerchantNorm: "hetzner", Action: "accept", Remember: true,
		AutoAcceptFuture: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Changed != 3 || len(res.Skipped) != 1 || res.Skipped[0] != unsure.Lines[0].ID {
		t.Fatalf("bulk %+v", res)
	}
	items, _ := f.svc.Items(ctx, a, 2025)
	for _, it := range items {
		if it.Visibility != scope.Private || it.Status != ItemConfirmed {
			t.Errorf("bulk item %+v", it)
		}
	}
	if len(items) != 3 {
		t.Fatalf("items %d", len(items))
	}
	prefs, err := f.svc.PurchasePrefs(ctx, a)
	if err != nil || len(prefs) != 1 || !prefs[0].AutoAccept || prefs[0].Category != LineArbeitsmittel {
		t.Fatalf("prefs %+v %v", prefs, err)
	}
	// Spouse sees no pref.
	if pb, _ := f.svc.PurchasePrefs(ctx, f.hh.B); len(pb) != 0 {
		t.Errorf("B prefs %+v", pb)
	}
	if err := f.svc.DeletePurchasePref(ctx, a, prefs[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.DeletePurchasePref(ctx, a, prefs[0].ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("second delete %v", err)
	}
	// The Items view decision follows onto the line.
	if _, err := f.svc.UpdateItem(ctx, a, items[0].ID, ItemPatch{Status: ptr(ItemRejected)}); err != nil {
		t.Fatal(err)
	}
	v, err := f.svc.PurchaseLine(ctx, a, *items[0].PurchaseLineID)
	if err != nil || v.Line.Decision != DecisionRejected {
		t.Fatalf("line after item reject %+v %v", v.Line.Decision, err)
	}
	if _, err := f.svc.BulkPurchases(ctx, a, 2025, BulkInput{MerchantNorm: "Hetzner!", Action: "accept"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad merchant %v", err)
	}
	_ = lines
}

func TestPurchaseNeedsFXAmount(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	p := seedPurchase(t, f.db, a, purchaseSpec{vis: scope.Household, merchant: "Udemy", paid: day(2025, 4, 1),
		lines: []lineSpec{{desc: "Go course", cat: LineFortbildung, sub: "course"}}})
	if _, err := f.svc.UpdatePurchaseLine(ctx, a, p.Lines[0].ID, LinePatch{Decision: ptr(DecisionAccepted)}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("accept without EUR: %v", err)
	}
	if _, err := f.svc.UpdatePurchaseLine(ctx, b, p.Lines[0].ID, LinePatch{AmountEUR: ptr(dec("13.80"))}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("B sets A's amount: %v", err)
	}
	v, err := f.svc.UpdatePurchaseLine(ctx, a, p.Lines[0].ID, LinePatch{AmountEUR: ptr(dec("13.80")), Decision: ptr(DecisionAccepted)})
	if err != nil || v.Calc.Has(LineFlagNeedsFX) || v.Item == nil || !v.Item.Amount.Equal(dec("13.80")) {
		t.Fatalf("%+v %v", v.Item, err)
	}
	// The refresh keeps the entered amount.
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		l := v.Line
		l.AmountEUR, l.AmountOrig = nil, ptr(dec("14.99"))
		_, err := purStore.UpsertPurchaseLine(ctx, tx, a, l)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if v, err = f.svc.PurchaseLine(ctx, a, p.Lines[0].ID); err != nil || v.Line.AmountEUR == nil || !v.Line.AmountEUR.Equal(dec("13.80")) {
		t.Fatalf("after refresh %+v %v", v.Line.AmountEUR, err)
	}
	// Reclassify: the owner only, undecided only.
	if _, err := f.svc.ReclassifyLine(ctx, a, p.Lines[0].ID); !errors.Is(err, ErrInvalid) {
		t.Errorf("reclassify decided: %v", err)
	}
}

// An item of the bank-transaction rules that came before the register (R013/R032/R040: origin
// key "transaction:<uuid>", no dedupe key) holds the booking: accepting a register line paid by
// it answers 409 in any family, so the euros are not deducted twice.
func TestPurchaseLegacyItemHoldsPayment(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.hh.A
	for _, c := range []struct {
		origin string
		cat    Category
	}{{"rule:R013", CatArbeitsmittel}, {"rule:R032", CatSpende}} {
		booking := uuid.New()
		p := seedPurchase(t, f.db, a, purchaseSpec{vis: scope.Private, merchant: "MediaMarkt", paid: day(2025, 4, 2),
			members: []PurchaseMember{{SubjectKind: memberTransaction, SubjectID: booking, Role: rolePayment}},
			lines:   []lineSpec{{desc: "Dell Monitor", amount: "300", cat: LineArbeitsmittel, sub: "peripheral"}}})
		var legacy uuid.UUID
		if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
			y, _, err := ensureYear(ctx, tx, a, 2025)
			if err != nil {
				return err
			}
			legacy, _, err = insertItem(ctx, tx, newItemRow{scope: a, visibility: scope.Private, yearID: y.ID,
				person: &a.UserID, category: c.cat, desc: "MediaMarkt", amount: dec("300"), share: dec("1"),
				status: ItemConfirmed, origin: c.origin, originKey: "transaction:" + booking.String()})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		_, err := f.svc.UpdatePurchaseLine(ctx, a, p.Lines[0].ID, LinePatch{Decision: ptr(DecisionAccepted),
			WorkShare: ptr(dec("1"))})
		var dup *DuplicateError
		if !errors.As(err, &dup) || dup.ItemID != legacy {
			t.Fatalf("%s: accept over a legacy item: %v", c.origin, err)
		}
		items, _ := f.svc.Items(ctx, a, 2025)
		for _, it := range items {
			if it.PurchaseLineID != nil && *it.PurchaseLineID == p.Lines[0].ID {
				t.Errorf("%s: a second item %+v", c.origin, it)
			}
		}
	}
}
