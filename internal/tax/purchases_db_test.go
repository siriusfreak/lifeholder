package tax

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func readRow(table string) dbtest.ReadFunc {
	return func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
		var n int
		err := tx.QueryRow(ctx, "SELECT count(*) FROM "+table+" WHERE id = $1", id).Scan(&n)
		return n == 1, err
	}
}

func textHash(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

func day(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

func testPurchase(v scope.Visibility) Purchase {
	return Purchase{Visibility: v, Year: 2025, Merchant: "Amazon", MerchantNorm: "amazon", PaidOn: day(2025, 3, 4),
		AmountOrig: dec("129.99"), Currency: "EUR", AmountEUR: ptr(dec("129.99")), Status: PurchasePaid,
		PaymentChannel: "card", LineSource: "order", Fingerprint: "fp1"}
}

func newPurchaseRow(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
	return purStore.InsertPurchase(ctx, tx, s, testPurchase(v))
}

func newLineRow(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
	p, err := newPurchaseRow(ctx, tx, s, v)
	if err != nil {
		return uuid.Nil, err
	}
	return purStore.UpsertPurchaseLine(ctx, tx, s, PurchaseLine{Visibility: v, PurchaseID: p, LineNo: 0, Description: "Monitor",
		AmountOrig: ptr(dec("129.99")), AmountEUR: ptr(dec("129.99")), TextHash: textHash("amazon|monitor")})
}

func TestPurchaseRegisterIsolation(t *testing.T) {
	d := dbtest.New(t)
	tests := []struct {
		table  string
		insert dbtest.InsertFunc
		opts   []dbtest.IsolationOption
	}{
		{"tax_purchases", newPurchaseRow, nil},
		{"tax_purchase_members", func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			p, err := newPurchaseRow(ctx, tx, s, v)
			if err != nil {
				return uuid.Nil, err
			}
			var id uuid.UUID
			err = tx.QueryRow(ctx, `INSERT INTO tax_purchase_members (owner_id, household_id, visibility, purchase_id,
				subject_kind, subject_id, role) VALUES ($1, $2, $3, $4, 'mail_extraction', gen_random_uuid(), 'receipt') RETURNING id`,
				s.UserID, s.HouseholdID, string(v), p).Scan(&id)
			return id, err
		}, nil},
		{"tax_purchase_lines", newLineRow, nil},
		{"tax_purchase_prefs", func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			var id uuid.UUID
			err := tx.QueryRow(ctx, `INSERT INTO tax_purchase_prefs (owner_id, household_id, visibility, merchant_norm, action)
				VALUES ($1, $2, $3, 'm' || substr(md5(random()::text), 1, 8), 'ignore') RETURNING id`,
				s.UserID, s.HouseholdID, string(v)).Scan(&id)
			return id, err
		}, []dbtest.IsolationOption{dbtest.PrivateOnly()}},
		{"tax_assets", func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			return purStore.UpsertAsset(ctx, tx, s, Asset{Visibility: v, PersonUserID: s.UserID, Description: "Laptop",
				AcquiredOn: day(2025, 5, 2), CostEUR: dec("1500"), WorkShare: dec("1"), UsefulLifeMonths: 36})
		}, nil},
	}
	for _, tc := range tests {
		t.Run(tc.table, func(t *testing.T) {
			dbtest.AssertIsolation(t, d, tc.insert, readRow(tc.table), tc.opts...)
		})
	}
}

// T-RLS-1/T-RLS-4 (store part): a private purchase is invisible to the spouse; shared, she
// decides on its lines but cannot rewrite what the refresh derived; unshared, it is gone again.
func TestPurchaseStore(t *testing.T) {
	d := dbtest.New(t)
	h := seedCouple(t, d)
	ctx := context.Background()
	in := func(s scope.Scope, fn func(tx pgx.Tx) error) error { return d.InScope(ctx, s, fn) }
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	receipt, payment := uuid.New(), uuid.New()
	var pid, lineID uuid.UUID
	must(in(h.A, func(tx pgx.Tx) error {
		if err := purStore.LockOwnerPurchases(ctx, tx, h.A.UserID); err != nil {
			return err
		}
		var err error
		if pid, err = purStore.InsertPurchase(ctx, tx, h.A, testPurchase(scope.Private)); err != nil {
			return err
		}
		if err := purStore.ReplacePurchaseMembers(ctx, tx, h.A, pid, []PurchaseMember{
			{SubjectKind: "mail_extraction", SubjectID: receipt, Role: "receipt", Visibility: scope.Private},
			{SubjectKind: "transaction", SubjectID: payment, Role: "payment", Visibility: scope.Private},
		}); err != nil {
			return err
		}
		lineID, err = purStore.UpsertPurchaseLine(ctx, tx, h.A, PurchaseLine{Visibility: scope.Private, PurchaseID: pid, LineNo: 1,
			Description: "Dell U2723QE", Qty: ptr(dec("1")), AmountOrig: ptr(dec("129.99")), AmountEUR: ptr(dec("129.99")),
			TextHash: textHash("amazon|dell u2723qe")})
		if err != nil {
			return err
		}
		_, err = purStore.UpsertPurchaseLine(ctx, tx, h.A, PurchaseLine{Visibility: scope.Private, PurchaseID: pid, LineNo: 2,
			Description: "Kabel", TextHash: textHash("amazon|kabel")})
		return err
	}))

	list := func(s scope.Scope) []Purchase {
		t.Helper()
		var out []Purchase
		must(in(s, func(tx pgx.Tx) error {
			var err error
			out, err = purStore.ListPurchases(ctx, tx, PurchaseQuery{Year: 2025, WithDetail: true})
			return err
		}))
		return out
	}
	ps := list(h.A)
	if len(ps) != 1 || len(ps[0].Members) != 2 || len(ps[0].Lines) != 2 || ps[0].AmountEUR == nil {
		t.Fatalf("A's purchases %+v", ps)
	}
	if got := list(h.B); len(got) != 0 {
		t.Fatalf("B sees A's private purchase: %+v", got)
	}
	verdict := LineVerdict{Decision: DecisionAccepted, WorkShare: ptr(dec("1")), Depreciation: DeprImmediate}
	if err := in(h.B, func(tx pgx.Tx) error { return purStore.SetLineVerdict(ctx, tx, lineID, h.B.UserID, today, verdict) }); !errors.Is(err, ErrNotFound) {
		t.Errorf("B decided on A's private line: %v", err)
	}
	must(in(h.B, func(tx pgx.Tx) error {
		got, err := purStore.PurchasesBySubject(ctx, tx, []EvidenceKey{{Kind: "mail_extraction", ID: receipt}})
		if len(got) != 0 {
			t.Errorf("B finds A's receipt in the register: %v", got)
		}
		return err
	}))

	// Shared: B sees the purchase, members and lines and decides; the derived columns stay A's.
	must(in(h.A, func(tx pgx.Tx) error { return purStore.SetPurchaseVisibility(ctx, tx, pid, scope.Household) }))
	ps = list(h.B)
	if len(ps) != 1 || len(ps[0].Members) != 2 || len(ps[0].Lines) != 2 {
		t.Fatalf("B's view of the shared purchase %+v", ps)
	}
	must(in(h.B, func(tx pgx.Tx) error { return purStore.SetLineVerdict(ctx, tx, lineID, h.B.UserID, today, verdict) }))
	must(in(h.A, func(tx pgx.Tx) error {
		l, err := purStore.GetPurchaseLine(ctx, tx, lineID, false)
		if l.Decision != DecisionAccepted || l.DecidedBy == nil || *l.DecidedBy != h.B.UserID || l.Depreciation != DeprImmediate {
			t.Errorf("B's verdict not stored: %+v", l)
		}
		return err
	}))
	if err := in(h.B, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE tax_purchase_lines SET amount_eur = 1 WHERE id = $1`, lineID)
		return err
	}); err == nil {
		t.Error("B changed the amount of A's line")
	}
	if err := in(h.B, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE tax_purchase_lines SET visibility = 'private' WHERE id = $1`, lineID)
		return err
	}); err == nil {
		t.Error("B changed the visibility of A's line")
	}
	if err := in(h.B, func(tx pgx.Tx) error {
		p := ps[0]
		p.Merchant = "x"
		return purStore.UpdatePurchase(ctx, tx, p)
	}); !errors.Is(err, ErrNotFound) {
		t.Errorf("B rewrote A's purchase: %v", err)
	}

	// Unshared again (derived hook): gone for B, the decision stays.
	must(in(h.A, func(tx pgx.Tx) error { return purStore.SetPurchaseVisibility(ctx, tx, pid, scope.Private) }))
	if got := list(h.B); len(got) != 0 {
		t.Fatalf("B still sees the unshared purchase: %+v", got)
	}
	must(in(h.B, func(tx pgx.Tx) error {
		var n int
		err := tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM tax_purchase_members) + (SELECT count(*) FROM tax_purchase_lines)`).Scan(&n)
		if n != 0 {
			t.Errorf("B sees %d members/lines of the unshared purchase", n)
		}
		return err
	}))

	// Refresh: members move, lines shrink, a changed text resets the machine classification only.
	must(in(h.A, func(tx pgx.Tx) error {
		got, err := purStore.PurchasesBySubject(ctx, tx, []EvidenceKey{{Kind: "mail_extraction", ID: receipt}, {Kind: "document", ID: uuid.New()}})
		if err != nil {
			return err
		}
		if len(got) != 1 || got[EvidenceKey{Kind: "mail_extraction", ID: receipt}] != pid {
			t.Errorf("purchasesBySubject %v", got)
		}
		other, err := purStore.InsertPurchase(ctx, tx, h.A, testPurchase(scope.Private))
		if err != nil {
			return err
		}
		if err := purStore.ReplacePurchaseMembers(ctx, tx, h.A, other, []PurchaseMember{
			{SubjectKind: "transaction", SubjectID: payment, Role: "payment", Visibility: scope.Private},
		}); err != nil {
			return err
		}
		ms, err := purStore.ListPurchaseMembers(ctx, tx, []uuid.UUID{pid, other})
		if err != nil {
			return err
		}
		byPurchase := map[uuid.UUID]int{}
		for _, m := range ms {
			byPurchase[m.PurchaseID]++
		}
		if byPurchase[pid] != 1 || byPurchase[other] != 1 {
			t.Errorf("members after move %+v", ms)
		}
		if err := purStore.ReplacePurchaseMembers(ctx, tx, h.A, pid, nil); err != nil {
			return err
		}
		if ms, _ := purStore.ListPurchaseMembers(ctx, tx, []uuid.UUID{pid}); len(ms) != 0 {
			t.Errorf("members not cleared %+v", ms)
		}

		lines, err := purStore.ListPurchaseLines(ctx, tx, []uuid.UUID{pid})
		if err != nil {
			return err
		}
		kabel := lines[1]
		if ok, err := purStore.SetLineClass(ctx, tx, kabel.ID, LineClass{Category: LineArbeitsmittel, Subcategory: "cable",
			Confidence: ptr(dec("0.9")), Classifier: "llm:claude-haiku-5-5", Version: 1}); err != nil || !ok {
			return fmt.Errorf("classify: %v %v", ok, err)
		}
		if _, err := purStore.SetLineClass(ctx, tx, kabel.ID, LineClass{Category: "bogus"}); !errors.Is(err, ErrInvalid) {
			t.Errorf("bogus category accepted: %v", err)
		}
		reuse, err := purStore.LinesByTextHash(ctx, tx, []string{kabel.TextHash})
		if err != nil {
			return err
		}
		if c := reuse[kabel.TextHash]; c.Category != LineArbeitsmittel || c.Subcategory != "cable" {
			t.Errorf("reuse %+v", reuse)
		}
		// The text changes: the undecided line waits for the classifier again; the decided one keeps its class.
		if _, err := purStore.UpsertPurchaseLine(ctx, tx, h.A, PurchaseLine{Visibility: scope.Private, PurchaseID: pid, LineNo: 2,
			Description: "USB-C Kabel", TextHash: textHash("amazon|usb-c kabel")}); err != nil {
			return err
		}
		if _, err := purStore.SetLineClass(ctx, tx, lineID, LineClass{Category: LineArbeitsmittel, Classifier: "user", Version: 1}); err != nil {
			return err
		}
		if ok, err := purStore.SetLineClass(ctx, tx, lineID, LineClass{Category: LineNone, Classifier: "rule:food", Version: 2}); err != nil || ok {
			t.Errorf("a rule overwrote the user's class: %v %v", ok, err)
		}
		waiting, err := purStore.UnclassifiedLines(ctx, tx, 1, 10, nil)
		if err != nil {
			return err
		}
		if len(waiting) != 1 || waiting[0].LineNo != 2 || waiting[0].Description != "USB-C Kabel" {
			t.Errorf("unclassified %+v", waiting)
		}
		if err := purStore.DeletePurchaseLinesFrom(ctx, tx, pid, []int{1}); err != nil {
			return err
		}
		lines, err = purStore.ListPurchaseLines(ctx, tx, []uuid.UUID{pid})
		if len(lines) != 1 || lines[0].ID != lineID || lines[0].Class.Category != LineArbeitsmittel {
			t.Errorf("lines after shrink %+v", lines)
		}
		if err := purStore.SetPurchaseFX(ctx, tx, pid, dec("120.00"), "user"); err != nil {
			return err
		}
		p, err := purStore.GetPurchase(ctx, tx, pid, true)
		if p.AmountEUR == nil || !p.AmountEUR.Equal(dec("120")) || p.FXSource != "user" {
			t.Errorf("fx %+v", p)
		}
		return err
	}))
}

// T-RLS-8 (pref part): merchant preferences are private only; assets follow their line.
func TestPurchasePrefsAndAssets(t *testing.T) {
	d := dbtest.New(t)
	h := seedCouple(t, d)
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var lineID, assetID uuid.UUID
	must(d.InScope(ctx, h.A, func(tx pgx.Tx) error {
		if _, err := purStore.UpsertPurchasePref(ctx, tx, h.A, PurchasePref{MerchantNorm: "hetzner", Action: "classify",
			Category: LineWKOther, WorkShare: ptr(dec("1")), AutoAccept: true}); err != nil {
			return err
		}
		if _, err := purStore.UpsertPurchasePref(ctx, tx, h.A, PurchasePref{MerchantNorm: "rewe", Action: "ignore"}); err != nil {
			return err
		}
		if _, err := purStore.UpsertPurchasePref(ctx, tx, h.A, PurchasePref{MerchantNorm: "rewe", Action: "never"}); !errors.Is(err, ErrInvalid) {
			t.Errorf("unknown action accepted: %v", err)
		}
		var err error
		if lineID, err = newLineRow(ctx, tx, h.A, scope.Household); err != nil {
			return err
		}
		a := Asset{Visibility: scope.Household, LineID: &lineID, PersonUserID: h.A.UserID, Description: "Laptop",
			AcquiredOn: day(2024, 12, 28), CostEUR: dec("1800"), WorkShare: dec("0.9"), UsefulLifeMonths: 36}
		if assetID, err = purStore.UpsertAsset(ctx, tx, h.A, a); err != nil {
			return err
		}
		a.CostEUR = dec("1700")
		again, err := purStore.UpsertAsset(ctx, tx, h.A, a)
		if err != nil {
			return err
		}
		if again != assetID {
			t.Errorf("second asset for one line: %v %v", assetID, again)
		}
		return nil
	}))
	must(d.InScope(ctx, h.A, func(tx pgx.Tx) error {
		prefs, err := purStore.ListPurchasePrefs(ctx, tx)
		if len(prefs) != 2 || prefs["hetzner"].Category != LineWKOther || !prefs["hetzner"].AutoAccept {
			t.Errorf("A's prefs %+v", prefs)
		}
		return err
	}))
	must(d.InScope(ctx, h.B, func(tx pgx.Tx) error {
		prefs, err := purStore.ListPurchasePrefs(ctx, tx)
		if len(prefs) != 0 {
			t.Errorf("B sees A's prefs %+v", prefs)
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM tax_purchase_prefs`).Scan(&n); err != nil || n != 0 {
			t.Errorf("B reads %d prefs (%v)", n, err)
		}
		// A household asset is co-edited.
		a, err := purStore.GetAsset(ctx, tx, assetID)
		if err != nil {
			return err
		}
		if !a.CostEUR.Equal(dec("1700")) {
			t.Errorf("asset cost %v", a.CostEUR)
		}
		a.DisposedOn = ptr(day(2026, 6, 1))
		_, err = purStore.UpsertAsset(ctx, tx, h.B, a)
		return err
	}))
	must(d.InScope(ctx, h.A, func(tx pgx.Tx) error {
		for year, want := range map[int]int{2023: 0, 2024: 1, 2026: 1, 2027: 0, 0: 1} {
			as, err := purStore.ListAssets(ctx, tx, year)
			if err != nil {
				return err
			}
			if len(as) != want {
				t.Errorf("assets in %d: %d, want %d", year, len(as), want)
			}
		}
		if err := purStore.DeletePurchasePref(ctx, tx, "rewe"); err != nil {
			return err
		}
		// Deleting the purchase keeps the asset as a manual one.
		l, err := purStore.GetPurchaseLine(ctx, tx, lineID, false)
		if err != nil {
			return err
		}
		if err := purStore.DeletePurchase(ctx, tx, l.PurchaseID); err != nil {
			return err
		}
		a, err := purStore.GetAsset(ctx, tx, assetID)
		if a.LineID != nil {
			t.Errorf("asset keeps a deleted line %+v", a)
		}
		if err != nil {
			return err
		}
		return purStore.DeleteAsset(ctx, tx, assetID)
	}))
}
