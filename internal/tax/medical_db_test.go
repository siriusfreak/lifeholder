package tax

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// tax_medical_care is private only: the carer's row, never the spouse's.
func TestMedicalCareIsolation(t *testing.T) {
	d := dbtest.New(t)
	dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
		var id uuid.UUID
		err := tx.QueryRow(ctx, `INSERT INTO tax_medical_care (owner_id, household_id, visibility, year, cared_name, pflegegrad,
			at_home, unpaid) VALUES ($1, $2, $3, 2025, 'Mama', 3, true, true) RETURNING id`, s.UserID, s.HouseholdID, string(v)).Scan(&id)
		return id, err
	}, func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
		var n int
		err := tx.QueryRow(ctx, `SELECT count(*) FROM tax_medical_care WHERE id = $1`, id).Scan(&n)
		return n > 0, err
	}, dbtest.PrivateOnly())
}

func itemsOf(t *testing.T, f *fixture, s scope.Scope, cat Category) []Item {
	t.Helper()
	items, err := f.svc.Items(context.Background(), s, 2025)
	if err != nil {
		t.Fatal(err)
	}
	var out []Item
	for _, it := range items {
		if it.Category == cat {
			out = append(out, it)
		}
	}
	return out
}

// A Pflege-Pauschbetrag entry is the carer's alone; its item reaches the joint return only when the
// carer shares it, and the spouse never sees or changes the entry.
func TestMedicalCareFlow(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	in := CareInput{CaredName: "Mama", Pflegegrad: 3, Carers: 1, AtHome: true, Unpaid: true}
	if _, err := f.svc.CreateCare(ctx, a, 2025, CareInput{CaredName: "Mama", Pflegegrad: 3, Carers: 1, AtHome: true}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("care for pay accepted: %v", err)
	}
	e, err := f.svc.CreateCare(ctx, a, 2025, in)
	if err != nil {
		t.Fatal(err)
	}
	got := itemsOf(t, f, a, CatPflege)
	if len(got) != 1 || !got[0].Amount.Equal(dec("1100")) || got[0].Visibility != scope.Private || got[0].Status != ItemConfirmed ||
		got[0].PersonUserID == nil || *got[0].PersonUserID != a.UserID {
		t.Fatalf("owner's items %+v", got)
	}
	if len(itemsOf(t, f, b, CatPflege)) != 0 {
		t.Fatal("the spouse sees the private Pauschbetrag")
	}
	if _, err := f.svc.UpdateCare(ctx, b, e.ID, in); !errors.Is(err, ErrNotFound) {
		t.Fatalf("spouse updated the entry: %v", err)
	}
	ov, err := f.svc.MedicalOverview(ctx, b, 2025)
	if err != nil || len(ov.Care) != 0 {
		t.Fatalf("spouse's view %+v %v", ov.Care, err)
	}

	in.Shared, in.Carers = true, 2
	if _, err := f.svc.UpdateCare(ctx, a, e.ID, in); err != nil {
		t.Fatal(err)
	}
	got = itemsOf(t, f, b, CatPflege)
	if len(got) != 1 || !got[0].Amount.Equal(dec("550")) || got[0].Visibility != scope.Household {
		t.Fatalf("shared item for the spouse %+v", got)
	}
	snap, err := f.svc.Snapshot(ctx, b, 2025)
	if err != nil {
		t.Fatal(err)
	}
	if in := snap.Input(); !in.Persons[0].Pflege.Add(in.Persons[1].Pflege).Equal(dec("550")) {
		t.Errorf("spouse's calculation %+v", in.Persons)
	}
	if err := f.svc.DeleteCare(ctx, a, e.ID); err != nil {
		t.Fatal(err)
	}
	if len(itemsOf(t, f, a, CatPflege)) != 0 || len(itemsOf(t, f, b, CatPflege)) != 0 {
		t.Fatal("the item outlived its entry")
	}

	// Merkzeichen H gives 1,800 € whatever the grade: deleting the entry must drop its item too
	// (review: the item used to be rewritten as confirmed 1,800 € and stay without an entry).
	h, err := f.svc.CreateCare(ctx, a, 2025, CareInput{CaredName: "Papa", Pflegegrad: 3, Helpless: true, Carers: 1,
		AtHome: true, Unpaid: true, Shared: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := itemsOf(t, f, b, CatPflege); len(got) != 1 || !got[0].Amount.Equal(dec("1800")) {
		t.Fatalf("Merkzeichen H item %+v", got)
	}
	if err := f.svc.DeleteCare(ctx, a, h.ID); err != nil {
		t.Fatal(err)
	}
	if got := itemsOf(t, f, a, CatPflege); len(got) != 0 || len(itemsOf(t, f, b, CatPflege)) != 0 {
		t.Fatalf("the Merkzeichen H item outlived its entry: %+v", got)
	}
}

// The owner moves a total into the joint return: the spouse sees one figure without details and
// counts it; the owner's calculation counts it once; only the owner's own private items move.
func TestMedicalShareFlow(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	add := func(amount string) {
		t.Helper()
		if _, err := f.svc.CreateItem(ctx, a, 2025, NewItem{PersonUserID: &a.UserID, Category: CatKrankheit,
			Description: "Zahnarzt Dr. Weiß: Krone", Amount: dec(amount), Visibility: scope.Private}); err != nil {
			t.Fatal(err)
		}
	}
	add("3000")
	if _, err := f.svc.ShareMedical(ctx, b, 2025, a.UserID, true); !errors.Is(err, ErrInvalid) {
		t.Fatalf("the spouse shared the owner's costs: %v", err)
	}
	ov, err := f.svc.ShareMedical(ctx, a, 2025, a.UserID, true)
	if err != nil {
		t.Fatal(err)
	}
	if ov.Persons[0].Shared == nil || !ov.Persons[0].Shared.Equal(dec("3000")) || ov.Persons[0].Stale {
		t.Fatalf("owner's view %+v", ov.Persons)
	}
	seen := itemsOf(t, f, b, CatKrankheit)
	if len(seen) != 1 || !seen[0].Amount.Equal(dec("3000")) || seen[0].Visibility != scope.Household ||
		strings.Contains(seen[0].Description, "Zahnarzt") || len(seen[0].Evidence) != 0 {
		t.Fatalf("spouse sees %+v", seen)
	}
	count := func(s scope.Scope) decimal.Decimal {
		t.Helper()
		snap, err := f.svc.Snapshot(ctx, s, 2025)
		if err != nil {
			t.Fatal(err)
		}
		in := snap.Input()
		sum := in.Krankheit
		for _, p := range in.Persons {
			sum = sum.Add(p.Krankheit)
		}
		return sum
	}
	if got := count(a); !got.Equal(dec("3000")) {
		t.Errorf("owner counts %s", got)
	}
	if got := count(b); !got.Equal(dec("3000")) {
		t.Errorf("spouse counts %s", got)
	}

	// A new private cost makes the total stale until the owner updates it.
	add("500")
	if _, err := f.svc.Evaluate(ctx, a, 2025, "user"); err != nil {
		t.Fatal(err)
	}
	fa, _, err := f.svc.Findings(ctx, a, 2025, false)
	if err != nil {
		t.Fatal(err)
	}
	var stale bool
	for _, x := range fa {
		if strings.HasPrefix(x.RuleID, "R09") {
			if x.Visibility != scope.Private || x.Form != FormAGB {
				t.Errorf("medical finding %s is %s on %s", x.RuleID, x.Visibility, x.Form)
			}
			stale = stale || (x.RuleID == "R092" && x.Variant == "stale")
		}
	}
	if !stale {
		t.Errorf("no stale finding: %v", rules(fa))
	}
	fb, _, err := f.svc.Findings(ctx, b, 2025, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range fb {
		if strings.HasPrefix(x.RuleID, "R09") {
			t.Errorf("the spouse sees %s", x.RuleID)
		}
	}
	if _, err := f.svc.ShareMedical(ctx, a, 2025, a.UserID, true); err != nil {
		t.Fatal(err)
	}
	if seen := itemsOf(t, f, b, CatKrankheit); len(seen) != 1 || !seen[0].Amount.Equal(dec("3500")) {
		t.Fatalf("updated total %+v", seen)
	}
	if _, err := f.svc.ShareMedical(ctx, a, 2025, a.UserID, false); err != nil {
		t.Fatal(err)
	}
	if seen := itemsOf(t, f, b, CatKrankheit); len(seen) != 0 {
		t.Fatalf("removed total still seen %+v", seen)
	}
	if got := count(a); !got.Equal(dec("3500")) {
		t.Errorf("owner counts %s after removing the total", got)
	}
}

// Register lines of Krankheitskosten are suggested by R090 as private items, even on a shared
// purchase, and an accepted line stays private.
func TestMedicalRegisterLines(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	tx := uuid.New()
	seedPurchase(t, f.db, a, purchaseSpec{vis: scope.Household, merchant: "Apotheke am Markt", paid: time.Date(2025, 3, 2, 0, 0, 0, 0, time.UTC),
		members: []PurchaseMember{{SubjectKind: memberTransaction, SubjectID: tx, Role: rolePayment}},
		lines:   []lineSpec{{desc: "Rezept", amount: "86.40", cat: LineKrankheit, sub: "medical"}}})
	if _, err := f.svc.Evaluate(ctx, a, 2025, "user"); err != nil {
		t.Fatal(err)
	}
	own := itemsOf(t, f, a, CatKrankheit)
	if len(own) != 1 || own[0].Status != ItemSuggested || own[0].Visibility != scope.Private || !own[0].Amount.Equal(dec("86.40")) ||
		own[0].Origin != "rule:R090" {
		t.Fatalf("owner's suggestion %+v", own)
	}
	if len(itemsOf(t, f, b, CatKrankheit)) != 0 {
		t.Fatal("the spouse sees the medical suggestion")
	}
	if _, err := f.svc.Evaluate(ctx, b, 2025, "user"); err != nil {
		t.Fatal(err)
	}
	if len(itemsOf(t, f, b, CatKrankheit)) != 0 {
		t.Fatal("the spouse's evaluation suggested the owner's medical line")
	}
	ov, err := f.svc.MedicalOverview(ctx, a, 2025)
	if err != nil {
		t.Fatal(err)
	}
	if len(ov.Lines) != 1 || !ov.Pending.Equal(dec("86.40")) {
		t.Fatalf("overview %+v", ov)
	}
	if ovb, err := f.svc.MedicalOverview(ctx, b, 2025); err != nil || len(ovb.Lines) != 0 {
		t.Fatalf("spouse's overview %+v %v", ovb.Lines, err)
	}
	l := ov.Lines[0].Line
	acc := DecisionAccepted
	// The spouse sees the household purchase but never decides its medical line: their accept
	// would make a second private item the owner cannot see (counted twice once both share).
	if _, err := f.svc.UpdatePurchaseLine(ctx, b, l.ID, LinePatch{Decision: &acc}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("spouse accepted the owner's medical line: %v", err)
	}
	pend := DecisionPending
	if _, err := f.svc.UpdatePurchaseLine(ctx, b, l.ID, LinePatch{Decision: &pend}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("spouse changed the owner's medical line: %v", err)
	}
	if len(itemsOf(t, f, b, CatKrankheit)) != 0 {
		t.Fatal("the spouse's refused accept left an item")
	}
	if _, err := f.svc.UpdatePurchaseLine(ctx, a, l.ID, LinePatch{Decision: &acc}); err != nil {
		t.Fatal(err)
	}
	own = itemsOf(t, f, a, CatKrankheit)
	if len(own) != 1 || own[0].Status != ItemConfirmed || own[0].Visibility != scope.Private {
		t.Fatalf("accepted %+v", own)
	}
}

func TestMedicalHTTP(t *testing.T) {
	f := newFixture(t)
	a := f.hh.A
	mux := http.NewServeMux()
	mountViewsJSON(mux, httpx.Chain{}, f.svc, discard)
	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(scope.With(req.Context(), a))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	rec := do(http.MethodPost, "/api/tax/years/2025/care", `{"cared_name":"Mama","pflegegrad":4,"helpless":false,"carers":1,
		"at_home":true,"unpaid":true,"shared":false}`)
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"amount":"1800.00"`) {
		t.Fatalf("create care %d %s", rec.Code, rec.Body)
	}
	rec = do(http.MethodPost, "/api/tax/years/2025/care", `{"cared_name":"Mama","pflegegrad":4,"helpless":false,"carers":1,
		"at_home":true,"unpaid":false,"shared":false}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("paid care %d", rec.Code)
	}
	rec = do(http.MethodGet, "/api/tax/years/2025/medical", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"pflege":"1800.00"`) ||
		!strings.Contains(rec.Body.String(), `"rates":["0.04","0.05","0.06"]`) {
		t.Fatalf("overview %d %s", rec.Code, rec.Body)
	}
	rec = do(http.MethodPut, "/api/tax/years/2025/medical/share", `{"person_user_id":"`+a.UserID.String()+`","share":true}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("share without costs %d %s", rec.Code, rec.Body)
	}
	rec = do(http.MethodGet, "/api/tax/years/2025/params", "")
	if !strings.Contains(rec.Body.String(), "zumutbar_split_rate1") {
		t.Errorf("params lack the medical ones")
	}
}

type fakeCredits struct{ os []Outflow }

func (f fakeCredits) Outflows(_ context.Context, s scope.Scope, _ OutflowFilter) ([]Outflow, error) {
	var out []Outflow
	for _, o := range f.os {
		if o.OwnerID == s.UserID {
			out = append(out, o)
		}
	}
	return out, nil
}

// An insurer's reimbursement on the owner's account becomes a private negative adjustment the
// owner confirms; the spouse sees neither the suggestion nor the finding.
func TestMedicalRefundFlow(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	credit := Outflow{ID: uuid.New(), OwnerID: a.UserID, BookingDate: time.Date(2025, 6, 3, 0, 0, 0, 0, time.UTC),
		Amount: dec("120"), Currency: "EUR", Name: "Debeka Krankenversicherung", Purpose: "Leistungsabrechnung Rechnung Dr. Weiß"}
	f.svc.sources.Outflows = fakeCredits{os: []Outflow{credit}}
	if _, err := f.svc.CreateItem(ctx, a, 2025, NewItem{PersonUserID: &a.UserID, Category: CatKrankheit,
		Description: "Zahnarzt", Amount: dec("900"), Visibility: scope.Private}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Evaluate(ctx, a, 2025, "user"); err != nil {
		t.Fatal(err)
	}
	ov, err := f.svc.MedicalOverview(ctx, a, 2025)
	if err != nil {
		t.Fatal(err)
	}
	if len(ov.Refunds) != 1 || ov.Refunds[0].Status != ItemSuggested || ov.Refunds[0].ItemID == nil {
		t.Fatalf("refunds %+v", ov.Refunds)
	}
	st := ItemConfirmed
	if _, err := f.svc.UpdateItem(ctx, a, *ov.Refunds[0].ItemID, ItemPatch{Status: &st}); err != nil {
		t.Fatal(err)
	}
	snap, err := f.svc.Snapshot(ctx, a, 2025)
	if err != nil {
		t.Fatal(err)
	}
	if in := snap.Input(); !in.Persons[0].Krankheit.Add(in.Persons[1].Krankheit).Equal(dec("780")) {
		t.Errorf("net costs %+v", in.Persons)
	}
	if len(itemsOf(t, f, b, CatKrankheit)) != 0 {
		t.Error("the spouse sees the reimbursement")
	}
}
