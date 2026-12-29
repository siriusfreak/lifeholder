package tax

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// fakeInsSubs plays the subscriptions module for the insurance register.
type fakeInsSubs struct{ subs []InsuranceSubscription }

func (f *fakeInsSubs) InsuranceSubscriptions(_ context.Context, s scope.Scope, _ int) ([]InsuranceSubscription, error) {
	var out []InsuranceSubscription
	for _, x := range f.subs {
		if x.OwnerID == s.UserID || x.Visibility == scope.Household {
			out = append(out, x)
		}
	}
	return out, nil
}

// insDocs answers the insurance-document pass: a document text and a fake model.
type insDocs struct {
	*fakeRegister
	texts map[uuid.UUID]string
}

func (f insDocs) InsuranceText(_ context.Context, _ scope.Scope, id uuid.UUID) (string, error) {
	if t, ok := f.texts[id]; ok {
		return t, nil
	}
	return "", ErrNotFound
}

type insDocModel struct {
	answer map[string]any
	calls  int
}

func (m *insDocModel) Extract(_ context.Context, req llm.ExtractRequest) (*llm.Extraction, error) {
	m.calls++
	if req.Task != insuranceDocTask {
		return nil, errors.New("unexpected task " + req.Task)
	}
	b, _ := json.Marshal(m.answer)
	return &llm.Extraction{JSON: b, Model: "fake"}, nil
}

type insFixture struct {
	*registerFixture
	subs *fakeInsSubs
}

func newInsFixture(t *testing.T) *insFixture {
	f := &insFixture{registerFixture: newRegisterFixture(t), subs: &fakeInsSubs{}}
	f.svc.sources.InsuranceSubs = f.subs
	return f
}

func (f *insFixture) refreshIns(t *testing.T, s scope.Scope, year int) InsuranceRefreshStats {
	t.Helper()
	st, err := f.svc.RefreshInsurances(context.Background(), s, year)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func (f *insFixture) views(t *testing.T, s scope.Scope, year int) []InsuranceView {
	t.Helper()
	var out []InsuranceView
	if err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		var err error
		out, err = withModules(&Service{}).loadInsuranceViews(context.Background(), tx, year)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func (f *insFixture) items(t *testing.T, s scope.Scope, year int) []Item {
	t.Helper()
	if _, err := f.svc.Evaluate(context.Background(), s, year, "system"); err != nil {
		t.Fatal(err)
	}
	its, err := f.svc.Items(context.Background(), s, year)
	if err != nil {
		t.Fatal(err)
	}
	return its
}

func monthly(owner uuid.UUID, name, amount string, year int, firstDay int) []Outflow {
	var out []Outflow
	for m := time.January; m <= time.December; m++ {
		out = append(out, Outflow{ID: uuid.New(), OwnerID: owner, AccountKind: AccountBank, BookingDate: day(year, m, firstDay),
			Amount: dec(amount).Neg(), Currency: "EUR", Name: name, CreditorID: "DE98ZZZ09999999999", MandateRef: "M-" + name})
	}
	return out
}

func TestInsuranceRefreshFromBookings(t *testing.T) {
	f := newInsFixture(t)
	a := f.hh.A
	f.src.out = append(f.src.out, monthly(a.UserID, "Kappa Rechtsschutzversicherung", "24.50", 2025, 2)...)
	f.src.out = append(f.src.out,
		Outflow{ID: uuid.New(), OwnerID: a.UserID, BookingDate: day(2025, 3, 3), Amount: dec("-98"), Name: "BARMER"},
		Outflow{ID: uuid.New(), OwnerID: a.UserID, BookingDate: day(2025, 3, 4), Amount: dec("-39"), Name: "TK Maxx"},
		Outflow{ID: uuid.New(), OwnerID: a.UserID, BookingDate: day(2025, 5, 1), Amount: dec("-120"), Name: "Allianz",
			CreditorID: "DE11ALLIANZ", MandateRef: "HR-1", Purpose: "Hausratversicherung"},
		Outflow{ID: uuid.New(), OwnerID: a.UserID, BookingDate: day(2025, 5, 1), Amount: dec("-80"), Name: "Allianz",
			CreditorID: "DE11ALLIANZ", MandateRef: "HP-2", Purpose: "Privathaftpflicht"},
		// A monthly premium paid on 28 Dec counts for the next year (10-day rule).
		Outflow{ID: uuid.New(), OwnerID: a.UserID, BookingDate: day(2025, 12, 28), Amount: dec("-24.50"),
			Name: "Kappa Rechtsschutzversicherung", CreditorID: "DE98ZZZ09999999999", MandateRef: "M-Kappa Rechtsschutzversicherung"})
	st := f.refreshIns(t, a, 2025)
	vs := f.views(t, a, 2025)
	byType := map[string][]InsuranceView{}
	for _, v := range vs {
		byType[v.Type] = append(byType[v.Type], v)
	}
	if st.Created != 4 || len(vs) != 4 {
		t.Fatalf("created %d: %+v", st.Created, vs)
	}
	r := byType[InsRechtsschutz]
	if len(r) != 1 || r[0].Year == nil || r[0].Year.BookingsCount != 12 || !r[0].Year.AmountEUR.Equal(dec("294.00")) {
		t.Fatalf("rechtsschutz %+v", r)
	}
	if len(byType[InsGKVStatutory]) != 1 || len(byType[InsHausrat]) != 1 || len(byType[InsHaftpflicht]) != 1 {
		t.Fatalf("types %v", byType)
	}
	// A second run changes nothing.
	if st := f.refreshIns(t, a, 2025); st.Created != 0 {
		t.Fatalf("second run %+v", st)
	}
	if vs2 := f.views(t, a, 2025); len(vs2) != 4 {
		t.Fatalf("second run %d policies", len(vs2))
	}
	// Items: Haftpflicht (Kz 502) only; the Kasse, Hausrat and Rechtsschutz without a share give none.
	its := f.items(t, a, 2025)
	var ins []Item
	for _, it := range its {
		if it.InsuranceID != nil {
			ins = append(ins, it)
		}
	}
	if len(ins) != 1 || ins[0].Category != CatVersicherung || ins[0].Kz != "502" || !ins[0].Amount.Equal(dec("80")) ||
		ins[0].Status != ItemSuggested {
		t.Fatalf("items %+v", ins)
	}
	// Setting the Arbeitsrecht share gives a Werbungskosten item.
	row, err := f.svc.UpdateInsurance(context.Background(), a, r[0].ID, 2025,
		InsurancePatch{Splits: InsuranceSplits{RechtsschutzWork: ptr(dec("0.4"))}})
	if err != nil {
		t.Fatal(err)
	}
	if !row.Deductible.Equal(dec("117.60")) || row.ItemID == nil || row.Effect == nil {
		t.Fatalf("row %+v", row)
	}
}

func TestInsuranceRefreshSubscriptionDedupe(t *testing.T) {
	f := newInsFixture(t)
	a := f.hh.A
	outs := monthly(a.UserID, "HUK-COBURG", "7", 2025, 1)
	for i := range outs {
		outs[i].CategoryKey = "insurance.liability"
		outs[i].Shared = true // the household account (a private one keeps the policy private)
	}
	f.src.out = outs
	ids := make([]uuid.UUID, len(outs))
	for i, o := range outs {
		ids[i] = o.ID
	}
	// A mail-only charge in the same month as a booking is proof, not a second payment.
	mail := MailPurchase{ID: uuid.New(), OwnerID: a.UserID, Visibility: scope.Private, Kind: "invoice", Merchant: "HUK-COBURG",
		Currency: "EUR", Total: ptr(dec("7")), Date: ptr(day(2025, 4, 3))}
	f.src.mail = []MailPurchase{mail}
	sub := uuid.New()
	f.subs.subs = []InsuranceSubscription{{ID: sub, OwnerID: a.UserID, Visibility: scope.Household, Name: "HUK Haftpflicht",
		Merchant: "HUK-COBURG", Amount: dec("7"), Cadence: "monthly", Active: true, TaxKind: "vorsorge", TransactionIDs: ids,
		ExtractionIDs: []uuid.UUID{mail.ID}}}
	// A confirmed legacy R014 item of the subscription (before the register).
	yr := f.ensureYear(t, a, 2025)
	f.db.MustExec(t, a, `INSERT INTO tax_items (owner_id, household_id, visibility, tax_year_id, person_user_id, category,
		description, amount, deductible_share, status, origin, origin_key)
		VALUES (lh_user_id(), lh_household_id(), 'household', $1, lh_user_id(), 'vors.versicherung', 'HUK Haftpflicht', 84, 1,
		'confirmed', 'rule:de:R014', $2)`, yr, "subscription:"+sub.String())
	st := f.refreshIns(t, a, 2025)
	vs := f.views(t, a, 2025)
	if len(vs) != 1 || vs[0].Type != InsHaftpflicht || vs[0].Year.BookingsCount != 12 || !vs[0].Year.AmountEUR.Equal(dec("84")) {
		t.Fatalf("%+v", vs)
	}
	evidence := 0
	for _, b := range vs[0].Bookings {
		if b.EvidenceOnly {
			evidence++
		}
	}
	if evidence != 1 || st.Rekeyed != 1 {
		t.Fatalf("evidence %d rekeyed %d", evidence, st.Rekeyed)
	}
	its := f.items(t, a, 2025)
	n := 0
	for _, it := range its {
		if it.Category.IsVorsorge() {
			n++
			if it.Status != ItemConfirmed || it.OriginKey != insuranceKey(vs[0].ID, partMain) || it.InsuranceID == nil ||
				it.Kz != "502" {
				t.Fatalf("re-keyed %+v", it)
			}
		}
	}
	if n != 1 {
		t.Fatalf("%d Vorsorge items, want the re-keyed one only", n)
	}
}

func TestInsuranceNoTwinsAcrossSpouses(t *testing.T) {
	f := newInsFixture(t)
	a, b := f.hh.A, f.hh.B
	outs := monthly(b.UserID, "Muster Versicherung AG", "5.40", 2025, 5)
	for i := range outs {
		outs[i].Shared = true
		outs[i].Purpose = "Haftpflicht"
	}
	f.src.out = outs
	f.refreshIns(t, b, 2025)
	for m := 1; m <= 3; m++ {
		f.src.mail = append(f.src.mail, MailPurchase{ID: uuid.New(), OwnerID: a.UserID, Visibility: scope.Private,
			Kind: "invoice", Merchant: "Muster Versicherung AG", Currency: "EUR", Total: ptr(dec("5.40")),
			Date: ptr(day(2025, time.Month(m), 5))})
	}
	f.refreshIns(t, a, 2025)
	va := f.views(t, a, 2025)
	if len(va) != 1 || va[0].OwnerID != b.UserID || !va[0].Year.AmountEUR.Equal(dec("64.80")) {
		t.Fatalf("A sees %+v", va)
	}
	own := 0
	for _, bk := range va[0].Bookings {
		if bk.OwnerID == a.UserID {
			own++
			if !bk.EvidenceOnly || bk.Visibility != scope.Private {
				t.Fatalf("A's booking %+v", bk)
			}
		}
	}
	if own != 3 {
		t.Fatalf("A's evidence rows %d", own)
	}
	// B sees neither A's private evidence nor a second policy (T-RLS-8).
	vb := f.views(t, b, 2025)
	if len(vb) != 1 || slices.ContainsFunc(vb[0].Bookings, func(bk InsuranceBooking) bool { return bk.OwnerID == a.UserID }) {
		t.Fatalf("B sees %+v", vb)
	}
}

func TestInsuranceCertificateOverridesBookings(t *testing.T) {
	f := newInsFixture(t)
	a := f.hh.A
	f.src.out = monthly(a.UserID, "Muster Versicherung AG", "5.40", 2025, 5)
	for i := range f.src.out {
		f.src.out[i].Purpose = "Privathaftpflicht"
	}
	var doc uuid.UUID
	if err := f.db.InScope(context.Background(), a, func(tx pgx.Tx) error {
		var err error
		doc, err = newDocumentRow(context.Background(), tx, a, scope.Private)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	f.src.docs = []DocumentPurchase{{ID: doc, OwnerID: a.UserID, Visibility: scope.Private, DocType: "insurance",
		Title: "Beitragsbescheinigung 2025", IssuerName: "Muster Versicherung AG", IssuedOn: ptr(day(2026, 1, 15))}}
	model := &insDocModel{answer: map[string]any{"doc_kind": "beitragsbescheinigung", "insurer": "Muster Versicherung AG",
		"policy_ref_tail": "4711", "ins_type": "haftpflicht", "confidence": 0.95, "policyholder_name": nil,
		"contract_start": nil, "year": 2025, "annual_premium": "72.00", "basis_share_amount": nil, "haftpflicht_part": nil,
		"arbeitsrecht_part": nil, "refund_amount": nil}}
	f.svc.extractor = model
	f.svc.sources.DocPurchases = insDocs{fakeRegister: f.src, texts: map[uuid.UUID]string{doc: "Beitragsbescheinigung …"}}
	f.refreshIns(t, a, 2025)
	vs := f.views(t, a, 2025)
	if len(vs) != 1 || vs[0].Year.AmountSource != "certificate" || !vs[0].Year.AmountEUR.Equal(dec("72")) ||
		vs[0].Year.CertifiedDocumentID == nil || *vs[0].Year.CertifiedDocumentID != doc || vs[0].PolicyRefTail != "4711" {
		t.Fatalf("%+v %+v", vs, vs[0].Year)
	}
	// Cached: a second refresh makes no model call.
	f.refreshIns(t, a, 2025)
	if model.calls != 1 {
		t.Fatalf("model calls %d", model.calls)
	}
	// 72 vs 64.80 is more than 5 % apart: R039 mismatch.
	if _, err := f.svc.Evaluate(context.Background(), a, 2025, "system"); err != nil {
		t.Fatal(err)
	}
	fs, _, err := f.svc.Findings(context.Background(), a, 2025, false)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(fs, func(x Finding) bool { return x.RuleID == "R039" && x.Variant == "mismatch" }) {
		t.Fatalf("findings %+v", fs)
	}
}

func TestManualInsurance(t *testing.T) {
	f := newInsFixture(t)
	a, b := f.hh.A, f.hh.B
	ctx := context.Background()
	row, err := f.svc.CreateInsurance(ctx, a, NewInsurance{Name: "HUK-COBURG Autoversicherung", Insurer: "HUK-COBURG", Type: InsKfz,
		Year: 2025, ManualEUR: ptr(dec("1000"))})
	if err != nil {
		t.Fatal(err)
	}
	if row.Status != InsuranceConfirmed || row.Year == nil || !row.Year.AmountEUR.Equal(dec("1000")) ||
		!slices.Contains(row.Missing, MissingKfzSplit) || row.ItemID != nil {
		t.Fatalf("created %+v", row)
	}
	// The spouse edits the household policy's split; an item of 550 € follows.
	row, err = f.svc.UpdateInsurance(ctx, b, row.ID, 2025, InsurancePatch{Splits: InsuranceSplits{KfzHaftpflicht: ptr(dec("0.55"))}})
	if err != nil {
		t.Fatal(err)
	}
	if !row.Deductible.Equal(dec("550")) || row.ItemID == nil || row.Kz != "502" {
		t.Fatalf("after split %+v", row)
	}
	// Visibility is the owner's.
	if _, err := f.svc.UpdateInsurance(ctx, b, row.ID, 2025, InsurancePatch{Visibility: ptr(scope.Private)}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("spouse visibility: %v", err)
	}
	// A certificate typed by hand wins over nothing, manual still wins over it.
	row, err = f.svc.SetInsuranceYear(ctx, a, row.ID, 2025, InsuranceYearInput{CertifiedEUR: ptr(dec("900"))})
	if err != nil {
		t.Fatal(err)
	}
	if row.Year.AmountSource != "certificate" || !row.Deductible.Equal(dec("495")) {
		t.Fatalf("certificate %+v", row.Year)
	}
	if err := f.svc.DeleteInsurance(ctx, b, row.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("spouse delete: %v", err)
	}
	if err := f.svc.DeleteInsurance(ctx, a, row.ID); err != nil {
		t.Fatal(err)
	}
	if vs := f.views(t, a, 2025); len(vs) != 0 {
		t.Fatalf("left %+v", vs)
	}
	// A detected policy is dismissed, not deleted.
	f.src.out = monthly(a.UserID, "Kappa Rechtsschutzversicherung", "24.50", 2025, 2)
	f.refreshIns(t, a, 2025)
	vs := f.views(t, a, 2025)
	if err := f.svc.DeleteInsurance(ctx, a, vs[0].ID); !errors.Is(err, ErrDetectedInsurance) {
		t.Fatalf("delete detected: %v", err)
	}
	ov, err := f.svc.InsurancesOverview(ctx, a, 2025)
	if err != nil || len(ov.Rows) != 1 || ov.Rows[0].Pool != PoolWK {
		t.Fatalf("overview %+v %v", ov, err)
	}
}

func (f *insFixture) ensureYear(t *testing.T, s scope.Scope, year int) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		y, _, err := ensureYear(context.Background(), tx, s, year)
		id = y.ID
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

// Finance names a booking's merchant after the first refresh (merchant normalisation). The next
// refresh keeps the bookings on the policy they were counted on instead of starting a twin under
// the new name (a regression: one insurer twice, the second one with nothing counted).
func TestInsuranceRefreshMerchantRenamed(t *testing.T) {
	f := newInsFixture(t)
	a := f.hh.A
	var outs []Outflow
	for m := time.January; m <= time.December; m++ {
		outs = append(outs, Outflow{ID: uuid.New(), OwnerID: a.UserID, AccountKind: AccountBank, Shared: true,
			BookingDate: day(2025, m, 15), Amount: dec("-24.50"), Currency: "EUR",
			Name: "Kappa Rechtsschutz-Versicherungs-AG", Purpose: "Rechtsschutzversicherung Beitrag"})
	}
	outs = append(outs, Outflow{ID: uuid.New(), OwnerID: a.UserID, AccountKind: AccountBank, Shared: true,
		BookingDate: day(2025, 1, 10), Amount: dec("-488"), Currency: "EUR", Name: "HUK-COBURG Versicherung AG",
		Purpose: "Kfz-Versicherung Jahresbeitrag 2025"})
	f.src.out = outs
	f.refreshIns(t, a, 2025)
	if vs := f.views(t, a, 2025); len(vs) != 2 {
		t.Fatalf("first run %d policies", len(vs))
	}
	for i := range f.src.out {
		switch {
		case f.src.out[i].Name == "HUK-COBURG Versicherung AG":
			f.src.out[i].MerchantName = "HUK-COBURG"
		default:
			f.src.out[i].MerchantName = "Kappa Rechtsschutz-Versicherungs"
		}
	}
	if st := f.refreshIns(t, a, 2025); st.Created != 0 {
		t.Fatalf("second run created %d", st.Created)
	}
	vs := f.views(t, a, 2025)
	if len(vs) != 2 {
		t.Fatalf("second run %d policies: %+v", len(vs), vs)
	}
	for _, v := range vs {
		if v.Year == nil || v.Year.BookingsCount == 0 {
			t.Fatalf("%s lost its bookings: %+v", v.Name, v.Year)
		}
	}
}

type fakeInsContracts struct{ cs []InsuranceContract }

func (f fakeInsContracts) InsuranceContracts(context.Context, scope.Scope) ([]InsuranceContract, error) {
	return f.cs, nil
}

// The contracts register (§9.20) adds the policy number's tail and the start to the policy its
// subscription made; a policy's own facts are kept.
func TestInsuranceRefreshFromContract(t *testing.T) {
	f := newInsFixture(t)
	a := f.hh.A
	sub := uuid.New()
	f.subs.subs = []InsuranceSubscription{{ID: sub, OwnerID: a.UserID, Visibility: scope.Private, Name: "Allianz Leben",
		Merchant: "Allianz", Amount: dec("50"), Cadence: "monthly", Active: true}}
	start := day(2003, 7, 1)
	f.svc.sources.InsuranceContracts = fakeInsContracts{cs: []InsuranceContract{
		{ID: sub, OwnerID: a.UserID, Insurer: "Allianz Lebensversicherungs-AG", ContractNumber: "LV 123/45-678 9", Start: &start},
		{ID: uuid.New(), OwnerID: f.hh.B.UserID, Insurer: "Other", ContractNumber: "X1"}, // the spouse's: ignored
	}}
	f.refreshIns(t, a, 2025)
	vs := f.views(t, a, 2025)
	if len(vs) != 1 || vs[0].PolicyRefTail != "6789" || vs[0].ContractStart == nil || !vs[0].ContractStart.Equal(start) ||
		vs[0].Insurer != "Allianz Lebensversicherungs-AG" {
		t.Fatalf("%+v", vs)
	}
	if got := contractTail("ab-1"); got != "AB1" {
		t.Errorf("tail %q", got)
	}
}

// The policy document's own Versicherungsbeginn and number come before the contract's (a renewal
// letter's date typed into the contract must not hide a pre-2005 start).
func TestInsuranceDocumentBeforeContract(t *testing.T) {
	f := newInsFixture(t)
	a := f.hh.A
	sub := uuid.New()
	f.subs.subs = []InsuranceSubscription{{ID: sub, OwnerID: a.UserID, Visibility: scope.Private, Name: "Allianz Leben",
		Merchant: "Allianz", Amount: dec("50"), Cadence: "monthly", Active: true}}
	renewal := day(2019, 1, 1)
	f.svc.sources.InsuranceContracts = fakeInsContracts{cs: []InsuranceContract{
		{ID: sub, OwnerID: a.UserID, Insurer: "Allianz", ContractNumber: "LV-0000-1111", Start: &renewal}}}
	var doc uuid.UUID
	if err := f.db.InScope(context.Background(), a, func(tx pgx.Tx) error {
		var err error
		doc, err = newDocumentRow(context.Background(), tx, a, scope.Private)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	f.src.docs = []DocumentPurchase{{ID: doc, OwnerID: a.UserID, Visibility: scope.Private, DocType: "insurance",
		Title: "Versicherungsschein", IssuerName: "Allianz", IssuedOn: ptr(day(2025, 3, 1))}}
	f.svc.extractor = &insDocModel{answer: map[string]any{"doc_kind": "versicherungsschein", "insurer": "Allianz",
		"policy_ref_tail": "4711", "ins_type": "kapital_lv_alt", "confidence": 0.95, "policyholder_name": nil,
		"contract_start": "2003-07-01", "year": 2025, "annual_premium": nil, "basis_share_amount": nil, "haftpflicht_part": nil,
		"arbeitsrecht_part": nil, "refund_amount": nil}}
	f.svc.sources.DocPurchases = insDocs{fakeRegister: f.src, texts: map[uuid.UUID]string{doc: "Versicherungsschein …"}}
	f.refreshIns(t, a, 2025)
	vs := f.views(t, a, 2025)
	if len(vs) != 1 || vs[0].ContractStart == nil || !vs[0].ContractStart.Equal(day(2003, 7, 1)) || vs[0].PolicyRefTail != "4711" {
		t.Fatalf("%+v", vs)
	}
}
