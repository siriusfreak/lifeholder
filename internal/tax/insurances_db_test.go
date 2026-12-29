package tax

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func testInsurance(v scope.Visibility) Insurance {
	return Insurance{Visibility: v, Insurer: "Muster Versicherung AG", InsurerNorm: "muster-versicherung", Name: "Privathaftpflicht",
		Type: "haftpflicht", Origin: "mail", PolicyRefTail: "4711"}
}

func newInsuranceRow(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
	return insStore.Insert(ctx, tx, s, testInsurance(v))
}

func newDocumentRow(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
	sum := sha256.Sum256([]byte(uuid.NewString()))
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO documents (owner_id, household_id, visibility, blob_key, sha256, mime_type,
		size_bytes, title, source) VALUES ($1, $2, $3, gen_random_uuid(), $4, 'application/pdf', 1, 'Beitragsbescheinigung', 'upload')
		RETURNING id`, s.UserID, s.HouseholdID, string(v), sum[:]).Scan(&id)
	return id, err
}

func TestInsuranceRegisterIsolation(t *testing.T) {
	d := dbtest.New(t)
	tests := []struct {
		table  string
		insert dbtest.InsertFunc
	}{
		{"tax_insurances", newInsuranceRow},
		{"tax_insurance_years", func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			in, err := newInsuranceRow(ctx, tx, s, v)
			if err != nil {
				return uuid.Nil, err
			}
			y, err := insStore.UpsertYear(ctx, tx, s, InsuranceYear{Visibility: v, InsuranceID: in, Year: 2025,
				PaidBookingsEUR: ptr(dec("60"))})
			return y.ID, err
		}},
		{"tax_insurance_bookings", func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			in, err := newInsuranceRow(ctx, tx, s, v)
			if err != nil {
				return uuid.Nil, err
			}
			return insStore.UpsertBooking(ctx, tx, s, InsuranceBooking{Visibility: v, InsuranceID: in,
				SubjectKind: "transaction", SubjectID: uuid.New(), Year: 2025, AmountEUR: dec("5")})
		}},
		{"tax_insurance_docs", func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			doc, err := newDocumentRow(ctx, tx, s, v)
			if err != nil {
				return uuid.Nil, err
			}
			if err := insStore.PutDoc(ctx, tx, s, v, doc, 1, map[string]string{"ins_type": "haftpflicht"}); err != nil {
				return uuid.Nil, err
			}
			var id uuid.UUID
			err = tx.QueryRow(ctx, `SELECT id FROM tax_insurance_docs WHERE document_id = $1`, doc).Scan(&id)
			return id, err
		}},
	}
	for _, tc := range tests {
		t.Run(tc.table, func(t *testing.T) {
			dbtest.AssertIsolation(t, d, tc.insert, readRow(tc.table))
		})
	}
}

// T-RLS-6/T-RLS-8 (store part): an insurance from A's private mail, its evidence and its cached
// document result stay A's until A shares the policy; shared, B edits it but not its detection.
func TestInsuranceStore(t *testing.T) {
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
	type docResult struct {
		Type string `json:"ins_type"`
	}

	var insID, yearID, doc uuid.UUID
	booking := uuid.New()
	must(in(h.A, func(tx pgx.Tx) error {
		var err error
		if insID, err = insStore.Insert(ctx, tx, h.A, testInsurance(scope.Private)); err != nil {
			return err
		}
		if _, err := insStore.UpsertBooking(ctx, tx, h.A, InsuranceBooking{Visibility: scope.Private, InsuranceID: insID,
			SubjectKind: "mail_extraction", SubjectID: uuid.New(), Year: 2025, AmountEUR: dec("5.90"), EvidenceOnly: true}); err != nil {
			return err
		}
		if _, err := insStore.UpsertBooking(ctx, tx, h.A, InsuranceBooking{Visibility: scope.Private, InsuranceID: insID,
			SubjectKind: "transaction", SubjectID: booking, Year: 2025, Portion: dec("0.6"), AmountEUR: dec("3.54")}); err != nil {
			return err
		}
		y, err := insStore.UpsertYear(ctx, tx, h.A, InsuranceYear{Visibility: scope.Private, InsuranceID: insID, Year: 2025,
			PaidBookingsEUR: ptr(dec("70.80")), BookingsCount: 12, EstimatedEUR: ptr(dec("71"))})
		if err != nil {
			return err
		}
		yearID = y.ID
		if y.AmountSource != "bookings" || !y.AmountEUR.Equal(dec("70.80")) {
			t.Errorf("year amount %+v", y)
		}
		if doc, err = newDocumentRow(ctx, tx, h.A, scope.Private); err != nil {
			return err
		}
		return insStore.PutDoc(ctx, tx, h.A, scope.Private, doc, 1, docResult{Type: "haftpflicht"})
	}))

	visibleToB := func() (ins []Insurance, years []InsuranceYear, bookings []InsuranceBooking) {
		t.Helper()
		must(in(h.B, func(tx pgx.Tx) error {
			var err error
			if ins, err = insStore.List(ctx, tx, false); err != nil {
				return err
			}
			if years, err = insStore.ListYears(ctx, tx, 2025, nil); err != nil {
				return err
			}
			bookings, err = insStore.ListBookings(ctx, tx, 0, nil)
			return err
		}))
		return
	}
	if ins, years, bookings := visibleToB(); len(ins)+len(years)+len(bookings) != 0 {
		t.Fatalf("B sees A's private insurance: %v %v %v", ins, years, bookings)
	}
	must(in(h.B, func(tx pgx.Tx) error {
		found, err := insStore.VisibleByInsurer(ctx, tx, "muster-versicherung")
		if len(found) != 0 {
			t.Errorf("B finds A's private policy as a twin candidate %+v", found)
		}
		var r docResult
		if _, err := insStore.GetDoc(ctx, tx, doc, &r); !errors.Is(err, ErrNotFound) {
			t.Errorf("B reads A's document result: %v", err)
		}
		return err
	}))

	// A shares the policy: B sees it and its year, not A's private bookings.
	must(in(h.A, func(tx pgx.Tx) error { return insStore.SetVisibility(ctx, tx, insID, scope.Household) }))
	ins, years, bookings := visibleToB()
	if len(ins) != 1 || len(years) != 1 || len(bookings) != 0 {
		t.Fatalf("B after sharing: %v %v %v", ins, years, bookings)
	}
	must(in(h.B, func(tx pgx.Tx) error {
		x := ins[0]
		x.Name, x.Type, x.TypeSource, x.Status = "Haftpflicht Familie", "haftpflicht", "user", InsuranceConfirmed
		if err := insStore.Update(ctx, tx, x); err != nil {
			return err
		}
		if _, err := insStore.SetYearManual(ctx, tx, yearID, ptr(dec("68.00"))); err != nil {
			return err
		}
		if err := insStore.UpdateDetection(ctx, tx, x); !errors.Is(err, ErrNotFound) {
			t.Errorf("B rewrote A's detection: %v", err)
		}
		found, err := insStore.VisibleByInsurer(ctx, tx, "muster-versicherung")
		if len(found) != 1 {
			t.Errorf("B misses the shared twin candidate %+v", found)
		}
		return err
	}))
	if err := in(h.B, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE tax_insurances SET creditor_id = 'DE00ZZZ00000000001' WHERE id = $1`, insID)
		return err
	}); err == nil {
		t.Error("B changed the creditor id of A's insurance")
	}
	must(in(h.A, func(tx pgx.Tx) error {
		x, err := insStore.Get(ctx, tx, insID, true)
		if err != nil {
			return err
		}
		if x.Name != "Haftpflicht Familie" || x.Status != InsuranceConfirmed || x.PolicyRefTail != "4711" {
			t.Errorf("after B's edit %+v", x)
		}
		// A refresh keeps the manual amount.
		y, err := insStore.UpsertYear(ctx, tx, h.A, InsuranceYear{Visibility: scope.Household, InsuranceID: insID, Year: 2025,
			PaidBookingsEUR: ptr(dec("75"))})
		if err != nil {
			return err
		}
		if y.ID != yearID || y.AmountSource != "manual" || !y.AmountEUR.Equal(dec("68")) {
			t.Errorf("refresh lost the manual amount %+v", y)
		}
		y, err = insStore.SetYearManual(ctx, tx, yearID, nil)
		if y.AmountSource != "bookings" || !y.AmountEUR.Equal(dec("75")) {
			t.Errorf("cleared manual amount %+v", y)
		}
		var r docResult
		if v, err := insStore.GetDoc(ctx, tx, doc, &r); err != nil || v != 1 || r.Type != "haftpflicht" {
			t.Errorf("document result %v %v %+v", v, err, r)
		}
		return err
	}))
}

// One booking counts at most once across policies: portions of counted rows sum to ≤ 1, evidence
// rows do not count, and one insurer may hold several policies under one creditor id.
func TestInsuranceBookingPortions(t *testing.T) {
	d := dbtest.New(t)
	h := seedCouple(t, d)
	ctx := context.Background()
	var kfz, hausrat uuid.UUID
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(d.InScope(ctx, h.A, func(tx pgx.Tx) error {
		for i, name := range []string{"Kfz", "Hausrat"} {
			id, err := insStore.Insert(ctx, tx, h.A, Insurance{Visibility: scope.Household, Insurer: "Allianz",
				InsurerNorm: "allianz", Name: name, Type: "unknown", Origin: "transaction",
				CreditorID: "DE47ZZZ00000002113", MandateRef: []string{"M-1", "M-2"}[i]})
			if err != nil {
				return err
			}
			if i == 0 {
				kfz = id
			} else {
				hausrat = id
			}
		}
		found, err := insStore.FindByCreditor(ctx, tx, "DE47ZZZ00000002113", "M-2", "allianz")
		if err != nil || found.ID != hausrat {
			t.Errorf("by creditor %v %v", found.ID, err)
		}
		return nil
	}))
	if err := d.InScope(ctx, h.A, func(tx pgx.Tx) error {
		_, err := insStore.Insert(ctx, tx, h.A, Insurance{Visibility: scope.Household, Insurer: "Allianz",
			InsurerNorm: "allianz", Name: "dup", Type: "unknown", Origin: "transaction", CreditorID: "DE47ZZZ00000002113",
			MandateRef: "M-1"})
		return err
	}); err == nil {
		t.Error("second policy with the same creditor, mandate and insurer")
	}
	tx := uuid.New()
	book := func(s scope.Scope, ins uuid.UUID, portion string, evidence bool) error {
		return d.InScope(ctx, s, func(t pgx.Tx) error {
			_, err := insStore.UpsertBooking(ctx, t, s, InsuranceBooking{Visibility: scope.Household, InsuranceID: ins,
				SubjectKind: "transaction", SubjectID: tx, Year: 2025, Portion: dec(portion),
				AmountEUR: dec("100").Mul(dec(portion)), EvidenceOnly: evidence})
			return err
		})
	}
	must(book(h.A, kfz, "0.6", false))
	if err := book(h.A, hausrat, "0.5", false); !errors.Is(err, ErrPortionExceeded) {
		t.Errorf("1.1 of one booking counted: %v", err)
	}
	must(book(h.A, hausrat, "0.4", false))
	must(book(h.A, kfz, "0.6", false)) // re-assigning the same row is not double counting
	// The spouse's policy cannot take a share of a booking already fully counted.
	var bIns uuid.UUID
	must(d.InScope(ctx, h.B, func(t pgx.Tx) error {
		var err error
		bIns, err = insStore.Insert(ctx, t, h.B, testInsurance(scope.Household))
		return err
	}))
	if err := book(h.B, bIns, "0.1", false); !errors.Is(err, ErrPortionExceeded) {
		t.Errorf("B counted a fully assigned booking: %v", err)
	}
	must(book(h.B, bIns, "1", true)) // evidence only: never summed
	if err := book(h.A, kfz, "0", false); !errors.Is(err, ErrPortionExceeded) {
		t.Errorf("a zero portion means the whole booking (0.4 is on Hausrat): %v", err)
	}
	must(d.InScope(ctx, h.A, func(t2 pgx.Tx) error {
		if err := insStore.DeleteBookingsExcept(ctx, t2, hausrat, nil); err != nil {
			return err
		}
		bs, err := insStore.ListBookings(ctx, t2, 2025, []uuid.UUID{kfz, hausrat})
		if len(bs) != 1 || bs[0].InsuranceID != kfz || !bs[0].Portion.Equal(dec("0.6")) {
			t.Errorf("bookings left %+v", bs)
		}
		return err
	}))
}

// The tax_items extension: register links, Kennzahl, negative adjustments, the new Vorsorge
// categories, and one household item per payment and category family (I7).
func TestItemRegisterColumns(t *testing.T) {
	d := dbtest.New(t)
	h := seedCouple(t, d)
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	var yearID, insID uuid.UUID
	pay := "transaction:" + uuid.NewString()
	must(d.InScope(ctx, h.A, func(tx pgx.Tx) error {
		y, _, err := ensureYear(ctx, tx, h.A, 2025)
		if err != nil {
			return err
		}
		yearID = y.ID
		insID, err = newInsuranceRow(ctx, tx, h.A, scope.Household)
		return err
	}))
	row := func(v scope.Visibility, cat Category, amount string, key string) newItemRow {
		return newItemRow{scope: h.A, visibility: v, yearID: yearID, category: cat, desc: "x", amount: dec(amount),
			share: decimal.NewFromInt(1), status: ItemSuggested, origin: "manual", dedupeKey: key}
	}
	insert := func(s scope.Scope, n newItemRow) (uuid.UUID, bool, error) {
		n.scope = s
		var id uuid.UUID
		var ok bool
		err := d.InScope(ctx, s, func(tx pgx.Tx) error {
			var err error
			id, ok, err = insertItem(ctx, tx, n)
			return err
		})
		return id, ok, err
	}

	n := row(scope.Household, "vors.pkv_basis", "1200", pay)
	n.insurance, n.kz = &insID, "326"
	first, ok, err := insert(h.A, n)
	if err != nil || !ok {
		t.Fatalf("new category item: %v %v", ok, err)
	}
	if _, ok, err := insert(h.B, row(scope.Household, CatVersicherung, "50", pay)); err != nil || ok {
		t.Errorf("second household vors item for one payment: ok=%v err=%v", ok, err)
	}
	if _, ok, err := insert(h.B, row(scope.Household, CatWKOther, "50", pay+"#1")); err != nil || !ok {
		t.Errorf("another family for the same payment: ok=%v err=%v", ok, err)
	}
	if _, ok, err := insert(h.B, row(scope.Private, CatVersicherung, "50", pay)); err != nil || !ok {
		t.Errorf("private item (checked in the service, not the index): ok=%v err=%v", ok, err)
	}
	if _, _, err := insert(h.A, row(scope.Household, "vors.kv_refund", "-80", "")); err == nil {
		t.Error("negative amount without adjustment")
	}
	adj := row(scope.Household, "vors.kv_refund", "-80", "")
	adj.adjustment = true
	if _, ok, err := insert(h.A, adj); err != nil || !ok {
		t.Errorf("negative adjustment: %v %v", ok, err)
	}
	if _, _, err := insert(h.A, row(scope.Household, "vors.unknown", "1", "")); err == nil {
		t.Error("unknown category accepted")
	}

	must(d.InScope(ctx, h.A, func(tx pgx.Tx) error {
		it, err := getItem(ctx, tx, first, false)
		if err != nil {
			return err
		}
		if it.InsuranceID == nil || *it.InsuranceID != insID || it.Kz != "326" || it.DedupeKey != pay || it.Adjustment {
			t.Errorf("item %+v", it)
		}
		got, err := itemsByPayment(ctx, tx, yearID, "vors", []string{DedupePrefix(pay + "#3")})
		if len(got) != 1 || got[0].ID != first {
			t.Errorf("A's vors items for the payment %+v", got)
		}
		_, err = tx.Exec(ctx, `INSERT INTO tax_findings (owner_id, household_id, visibility, tax_year_id, rule_id,
			rule_version, key, severity, form) VALUES ($1, $2, 'household', $3, 'de:R033', 'v', 'av', 'info', 'AV')`,
			h.A.UserID, h.A.HouseholdID, yearID)
		return err
	}))
	must(d.InScope(ctx, h.B, func(tx pgx.Tx) error {
		got, err := itemsByPayment(ctx, tx, yearID, "vors", []string{pay})
		if len(got) != 2 || got[0].ID != first || got[1].Visibility != scope.Private {
			t.Errorf("B's vors items for the payment %+v", got)
		}
		return err
	}))
	// A rejected household item frees the payment for another one.
	must(d.InScope(ctx, h.A, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE tax_items SET status = 'rejected' WHERE id = $1`, first)
		return err
	}))
	if _, ok, err := insert(h.B, row(scope.Household, CatVersicherung, "50", pay)); err != nil || !ok {
		t.Errorf("after rejecting: ok=%v err=%v", ok, err)
	}
	for c, want := range map[Category]string{CatArbeitsmittel: "wk", "vors.pkv_basis": "vors", CatHandwerker: "35a", CatSpende: "sa"} {
		if got := CategoryFamily(c); got != want {
			t.Errorf("family(%s) = %s", c, got)
		}
	}
}
