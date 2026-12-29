package tax

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// A §35a line paid in cash is flagged and never taken by a bulk or automatic accept.
func TestCash35aNotSuggestable(t *testing.T) {
	p := regPurchase(ownerID, scope.Household, "Malermeister Schulz", time.Date(2025, 4, 1, 0, 0, 0, 0, time.UTC),
		lineSpec{desc: "Malerarbeiten", amount: "1000", cat: LineHandwerker})
	p.PaymentChannel = channelCash
	p.Lines[0].LabourEUR = ptr(dec("600"))
	params, _ := ParamsFor(2025)
	c := calcLine(p, p.Lines[0], false, params)
	if !c.Has(LineFlagCashPaid) || c.Suggestable(false) {
		t.Fatalf("flags %v suggestable %v", c.Flags, c.Suggestable(false))
	}
	if !c.Suggestable(true) {
		t.Fatal("R040 must still see the line to warn about cash")
	}
}

// The telecom flat rate is capped per billing month, not on the yearly total.
func TestTelecomFlatPerMonth(t *testing.T) {
	on := func(m int) time.Time { return time.Date(2025, time.Month(m), 5, 0, 0, 0, 0, time.UTC) }
	uneven := SubscriptionTax{Share: dec("0.2"), PeriodMonths: 1, Charges: 12, Paid: dec("700"),
		ChargeList: []SubscriptionCharge{{On: on(1), Amount: dec("150")}}}
	for m := 2; m <= 12; m++ {
		uneven.ChargeList = append(uneven.ChargeList, SubscriptionCharge{On: on(m), Amount: dec("50")})
	}
	if got := telecomFlat(uneven); !got.Equal(dec("130")) {
		t.Errorf("uneven %s, want 130", got)
	}
	quarterly := SubscriptionTax{Share: dec("0.2"), PeriodMonths: 3, Charges: 4, Paid: dec("1600")}
	for _, m := range []int{1, 4, 7, 10} {
		quarterly.ChargeList = append(quarterly.ChargeList, SubscriptionCharge{On: on(m), Amount: dec("400")})
	}
	if got := telecomFlat(quarterly); !got.Equal(dec("240")) {
		t.Errorf("quarterly %s, want 240", got)
	}
	est := SubscriptionTax{Share: dec("0.2"), Estimated: true, Monthly: dec("150"), Paid: dec("900")}
	if got := telecomFlat(est); !got.Equal(dec("120")) {
		t.Errorf("estimated %s, want 6 × 20", got)
	}
}

// R016 counts a private pending line, so its finding must be private; household data alone is not.
func TestR016PrivateLine(t *testing.T) {
	for _, vis := range []scope.Visibility{scope.Private, scope.Household} {
		big := regPurchase(ownerID, vis, "Apple", time.Date(2025, 4, 1, 0, 0, 0, 0, time.UTC),
			lineSpec{desc: "MacBook", amount: "2499", cat: LineArbeitsmittel, sub: "computer"})
		s := withWages(snapshot(2025), employee(ownerID, "60000", scope.Household))
		s.Facts.Purchases = []Purchase{big}
		ds := run(rulePauschbetrag, s)
		if len(ds) != 1 || ds[0].Private != (vis == scope.Private) {
			t.Fatalf("%s: %+v", vis, ds)
		}
	}
}

// From 2026 union fees are outside the lump sum: a suggested union fee does not beat it.
func TestR016UnionFeesOnTop(t *testing.T) {
	s := withWages(snapshot(2026), employee(ownerID, "60000", scope.Household))
	if !s.Params.UnionFeesOnTop {
		t.Skip("2026 params without union fees on top")
	}
	s.Items = []Item{
		{ID: uuid.New(), Category: CatArbeitsmittel, Amount: dec("1000"), DeductibleShare: dec("1"), Status: ItemConfirmed,
			PersonUserID: uid(ownerID), Visibility: scope.Household},
		{ID: uuid.New(), Category: CatGewerkschaft, Amount: dec("300"), DeductibleShare: dec("1"), Status: ItemSuggested,
			PersonUserID: uid(ownerID), Visibility: scope.Household},
	}
	v := NewRuleContext(s).Pauschbetrag()[0]
	if v.Beats != "none" || !v.Suggested.IsZero() || !v.UnionOnTop.Equal(dec("300")) || !v.GainIfAccepted.IsPositive() {
		t.Fatalf("%+v", v)
	}
}

func acceptLine(t *testing.T, f *registerFixture, s scope.Scope, id uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	if err := f.db.InScope(ctx, s, func(tx pgx.Tx) error {
		return purStore.SetLineVerdict(ctx, tx, id, s.UserID, today, LineVerdict{Decision: DecisionAccepted, WorkShare: ptr(dec("1"))})
	}); err != nil {
		t.Fatal(err)
	}
}

// A refresh of the next year reads a window without the purchase's mail: its partial bank-only
// draft must not overwrite the stored purchase of the previous year nor drop its accepted line.
func TestRefreshNeighbourYearKeepsPurchase(t *testing.T) {
	f := newRegisterFixture(t)
	A := f.hh.A
	r := MailPurchase{ID: uuid.New(), OwnerID: A.UserID, Visibility: scope.Private, Kind: "order", Merchant: "Amazon.de",
		Currency: "EUR", Total: ptr(dec("368.00")), Date: dp(day(2024, 12, 28)),
		Items: []PurchaseItem{item("Dell U2723QE Monitor", "349.00"), item("Bio Kaffee 1kg", "19.00")}}
	o := Outflow{ID: uuid.New(), OwnerID: A.UserID, AccountID: uuid.New(), AccountKind: AccountBank, BookingDate: day(2025, 1, 5),
		Amount: dec("-368.00"), Currency: "EUR", Name: "Amazon", MerchantName: "Amazon", MerchantKey: "amazon",
		CategoryKey: "shopping.online"}
	f.src.mail, f.src.out = []MailPurchase{r}, []Outflow{o}
	f.link(t, A, r, o, scope.Private)
	f.refresh(t, A, 2025)
	ps := f.purchases(t, A, 2025)
	if len(ps) != 1 || len(ps[0].Lines) != 2 {
		t.Fatalf("2025: %+v", ps)
	}
	monitor, _ := lineByDesc(ps[0], "Dell")
	acceptLine(t, f, A, monitor.ID)

	if st := f.refresh(t, A, 2026); st.Updated != 0 || st.Created != 0 {
		t.Fatalf("2026 refresh touched the 2025 purchase: %+v", st)
	}
	ps = f.purchases(t, A, 2025)
	if len(ps) != 1 || len(ps[0].Lines) != 2 || ps[0].LineSource == lineSourceTransaction {
		t.Fatalf("2025 after the 2026 refresh: %+v", ps)
	}
	if m, ok := lineByDesc(ps[0], "Dell"); !ok || m.ID != monitor.ID || m.Decision != DecisionAccepted {
		t.Fatalf("accepted line lost: %+v", m)
	}
	if st := f.refresh(t, A, 2025); st.Changed() {
		t.Errorf("2025 again changed: %+v", st)
	}
}

// A source that lists the items in another order keeps each decision on its item.
func TestRefreshReorderedLinesKeepDecision(t *testing.T) {
	f := newRegisterFixture(t)
	A := f.hh.A
	r := MailPurchase{ID: uuid.New(), OwnerID: A.UserID, Visibility: scope.Private, Kind: "receipt", Merchant: "Amazon.de",
		Currency: "EUR", Total: ptr(dec("368.00")), Date: dp(day(2025, 3, 2)),
		Items: []PurchaseItem{item("Dell U2723QE Monitor", "349.00"), item("Bio Kaffee 1kg", "19.00")}}
	f.src.mail = []MailPurchase{r}
	f.src.matches[r.ID] = ReceiptMatch{Status: MatchUnmatched}
	f.refresh(t, A, 2025)
	ps := f.purchases(t, A, 2025)
	monitor, _ := lineByDesc(ps[0], "Dell")
	acceptLine(t, f, A, monitor.ID)

	r.Items = []PurchaseItem{item("Bio Kaffee 1kg", "19.00"), item("Dell U2723QE Monitor", "349.00")}
	f.src.mail = []MailPurchase{r}
	f.refresh(t, A, 2025)
	ps = f.purchases(t, A, 2025)
	if len(ps) != 1 || len(ps[0].Lines) != 2 {
		t.Fatalf("%+v", ps)
	}
	m, _ := lineByDesc(ps[0], "Dell")
	k, _ := lineByDesc(ps[0], "Bio Kaffee")
	if m.ID != monitor.ID || m.Decision != DecisionAccepted || k.Decision != DecisionPending ||
		k.Class.Category == LineArbeitsmittel {
		t.Fatalf("monitor %+v coffee %+v", m, k)
	}
}

// A refund booked after the line was accepted (same year) takes the item out of the return.
func TestRefundAfterAcceptWithdrawsItem(t *testing.T) {
	f := newRegisterFixture(t)
	ctx := context.Background()
	A := f.hh.A
	r := MailPurchase{ID: uuid.New(), OwnerID: A.UserID, Visibility: scope.Private, Kind: "receipt", Merchant: "Amazon.de",
		Currency: "EUR", Total: ptr(dec("349.00")), Date: dp(day(2025, 3, 2)),
		Items: []PurchaseItem{item("Dell U2723QE Monitor", "349.00")}}
	o := Outflow{ID: uuid.New(), OwnerID: A.UserID, AccountID: uuid.New(), AccountKind: AccountBank, BookingDate: day(2025, 3, 3),
		Amount: dec("-349.00"), Currency: "EUR", Name: "Amazon", MerchantName: "Amazon", MerchantKey: "amazon",
		CategoryKey: "shopping.online"}
	f.src.mail, f.src.out = []MailPurchase{r}, []Outflow{o}
	f.link(t, A, r, o, scope.Private)
	f.refresh(t, A, 2025)
	ps := f.purchases(t, A, 2025)
	v, err := f.svc.UpdatePurchaseLine(ctx, A, ps[0].Lines[0].ID, LinePatch{Decision: ptr(DecisionAccepted), WorkShare: ptr(dec("1")),
		Category: ptr(LineArbeitsmittel), Subcategory: ptr("peripheral")})
	if err != nil || v.Item == nil || v.Item.Status != ItemConfirmed {
		t.Fatalf("accept: %+v %v", v, err)
	}
	refund := Outflow{ID: uuid.New(), OwnerID: A.UserID, AccountID: o.AccountID, AccountKind: AccountBank,
		BookingDate: day(2025, 3, 20), Amount: dec("349.00"), Currency: "EUR", Name: "Amazon", MerchantName: "Amazon",
		MerchantKey: "amazon", CategoryKey: "shopping.online"}
	f.src.out = append(f.src.out, refund)
	f.db.MustExec(t, A, `INSERT INTO evidence_links (owner_id, household_id, visibility, from_kind, from_id, to_kind, to_id, role)
		VALUES (lh_user_id(), lh_household_id(), 'private', 'mail_extraction', $1, 'transaction', $2, 'refund')`, r.ID, refund.ID)
	if st := f.refresh(t, A, 2025); st.Resynced != 1 {
		t.Fatalf("refresh %+v", st)
	}
	items, err := f.svc.Items(ctx, A, 2025)
	if err != nil || len(items) != 1 || items[0].Status != ItemRejected {
		t.Fatalf("items after refund %+v %v", items, err)
	}
	if st := f.refresh(t, A, 2025); st.Changed() {
		t.Errorf("second refresh changed %+v", st)
	}
}

// An item keyed before the bank match (extraction) and the spouse's bank-only item on the same
// booking are one payment; so are two debits of a split order.
func TestDuplicateItemsAnyPaymentKey(t *testing.T) {
	booking, booking2, receipt := uuid.New(), uuid.New(), uuid.New()
	s := withWages(snapshot(2025), employee(ownerID, "60000", scope.Household))
	s.Viewer = ownerID
	mine := regPurchase(ownerID, scope.Private, "Amazon", time.Date(2025, 3, 2, 0, 0, 0, 0, time.UTC),
		lineSpec{desc: "Monitor", amount: "349", cat: LineArbeitsmittel})
	mine.Members = []PurchaseMember{{SubjectKind: memberExtraction, SubjectID: receipt, Role: roleReceipt},
		{SubjectKind: memberTransaction, SubjectID: booking, Role: rolePayment},
		{SubjectKind: memberTransaction, SubjectID: booking2, Role: rolePayment}}
	s.Facts.Purchases = []Purchase{mine}
	early := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	spouseItem := Item{ID: uuid.New(), OwnerID: spouseID, Visibility: scope.Household, Category: CatArbeitsmittel,
		Amount: dec("349"), DeductibleShare: dec("1"), Status: ItemConfirmed, DedupeKey: "transaction:" + booking.String() + "#0",
		CreatedAt: early}
	myItem := Item{ID: uuid.New(), OwnerID: ownerID, Visibility: scope.Private, Category: CatArbeitsmittel,
		Amount: dec("349"), DeductibleShare: dec("1"), Status: ItemConfirmed, PurchaseLineID: uid(mine.Lines[0].ID),
		DedupeKey: "extraction:" + receipt.String() + "#0", CreatedAt: early.Add(time.Hour)}
	s.Items = []Item{spouseItem, myItem}
	if d := s.duplicateItems(); d[myItem.ID] != spouseItem.ID {
		t.Fatalf("stale key: %v", d)
	}
	spouseItem.DedupeKey = "transaction:" + booking2.String() + "#0" // the split order's other debit
	s.Items = []Item{spouseItem, myItem}
	if d := s.duplicateItems(); d[myItem.ID] != spouseItem.ID {
		t.Fatalf("second debit: %v", d)
	}
}

// The backfill is offered until the year's estimate is confirmed; after a nightly refresh built the
// register it is «pending» (collected, waiting for the classification), not «none» (nothing
// collected); confirming 2026 does not send 2025's lines to the LLM.
func TestBackfillPerYear(t *testing.T) {
	f := newRegisterFixture(t)
	ctx := context.Background()
	A := f.hh.A
	mk := func(on time.Time, desc string) MailPurchase {
		return MailPurchase{ID: uuid.New(), OwnerID: A.UserID, Visibility: scope.Private, Kind: "receipt", Merchant: "Amazon.de",
			Currency: "EUR", Total: ptr(dec("349")), Date: dp(on), Items: []PurchaseItem{item(desc, "349")}}
	}
	f.src.mail = []MailPurchase{mk(day(2025, 5, 1), "Dell P2422H Monitor"), mk(day(2026, 5, 1), "Dell U2723QE Monitor")}
	if ov, err := f.svc.PurchasesOverview(ctx, A, 2025, PurchaseFilter{}); err != nil || ov.Backfill.State != "none" {
		t.Fatalf("empty register: %+v %v", ov.Backfill, err)
	}
	f.refresh(t, A, 2025)
	f.refresh(t, A, 2026)
	ov, err := f.svc.PurchasesOverview(ctx, A, 2026, PurchaseFilter{})
	if err != nil || ov.Backfill.State != "pending" || ov.Backfill.Unclassified != 1 {
		t.Fatalf("before confirm: %+v %v", ov.Backfill, err)
	}
	if err := f.svc.StartPurchaseBackfill(ctx, A, 2026, true); err != nil {
		t.Fatal(err)
	}
	if ov, _ = f.svc.PurchasesOverview(ctx, A, 2026, PurchaseFilter{}); ov.Backfill.State == "none" || ov.Backfill.State == "pending" {
		t.Fatalf("after confirm: %+v", ov.Backfill)
	}
	if ov, _ = f.svc.PurchasesOverview(ctx, A, 2025, PurchaseFilter{}); ov.Backfill.State != "pending" {
		t.Fatalf("2025 is not confirmed: %+v", ov.Backfill)
	}
	if _, err := f.svc.ClassifyPurchases(ctx, A, false); err != nil {
		t.Fatal(err)
	}
	for _, req := range f.llm.reqs {
		if strings.Contains(req.Text, "P2422H") {
			t.Fatal("a line of an unconfirmed year was sent to the LLM")
		}
	}
	if f.llm.count() != 1 {
		t.Fatalf("calls %d", f.llm.count())
	}
}

// A policy paid from a private account stays private; the caller's private mail and documents
// never feed amounts or facts into a household policy the spouse reads (spec §2.2, T-RLS-8).
func TestInsurancePrivacy(t *testing.T) {
	t.Run("private account", func(t *testing.T) {
		f := newInsFixture(t)
		a, b := f.hh.A, f.hh.B
		f.src.out = monthly(a.UserID, "Allianz", "9.90", 2025, 3)
		for i := range f.src.out {
			f.src.out[i].Purpose = "Privathaftpflicht"
		}
		f.refreshIns(t, a, 2025)
		if va := f.views(t, a, 2025); len(va) != 1 || va[0].Visibility != scope.Private {
			t.Fatalf("A %+v", va)
		}
		if vb := f.views(t, b, 2025); len(vb) != 0 {
			t.Fatalf("B sees %+v", vb)
		}
	})
	t.Run("private invoice on a household policy", func(t *testing.T) {
		f := newInsFixture(t)
		a, b := f.hh.A, f.hh.B
		f.src.out = monthly(a.UserID, "Kappa Rechtsschutzversicherung", "24.50", 2025, 2)
		for i := range f.src.out {
			f.src.out[i].Shared = true
		}
		f.src.mail = []MailPurchase{{ID: uuid.New(), OwnerID: a.UserID, Visibility: scope.Private, Kind: "invoice",
			Merchant: "Kappa Rechtsschutzversicherung", Currency: "EUR", Total: ptr(dec("777")), Date: dp(day(2025, 6, 15))}}
		f.refreshIns(t, a, 2025)
		vb := f.views(t, b, 2025)
		if len(vb) != 1 || vb[0].Year == nil || vb[0].Year.BookingsCount != 12 || !vb[0].Year.PaidBookingsEUR.Equal(dec("294.00")) {
			t.Fatalf("B %+v %+v", vb, vb[0].Year)
		}
	})
	t.Run("private certificate on a household policy", func(t *testing.T) {
		f := newInsFixture(t)
		a, b := f.hh.A, f.hh.B
		f.src.out = monthly(a.UserID, "Muster Versicherung AG", "5.40", 2025, 5)
		for i := range f.src.out {
			f.src.out[i].Purpose, f.src.out[i].Shared = "Privathaftpflicht", true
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
		f.svc.extractor = &insDocModel{answer: map[string]any{"doc_kind": "beitragsbescheinigung", "insurer": "Muster Versicherung AG",
			"policy_ref_tail": "4711", "ins_type": "haftpflicht", "confidence": 0.95, "policyholder_name": nil,
			"contract_start": nil, "year": 2025, "annual_premium": "72.00", "basis_share_amount": nil, "haftpflicht_part": nil,
			"arbeitsrecht_part": nil, "refund_amount": nil}}
		f.svc.sources.DocPurchases = insDocs{fakeRegister: f.src, texts: map[uuid.UUID]string{doc: "Beitragsbescheinigung …"}}
		f.refreshIns(t, a, 2025)
		vb := f.views(t, b, 2025)
		if len(vb) != 1 || vb[0].Year == nil || vb[0].Year.CertifiedEUR != nil || vb[0].Year.CertifiedDocumentID != nil ||
			vb[0].PolicyRefTail != "" || !vb[0].Year.AmountEUR.Equal(dec("64.80")) {
			t.Fatalf("B %+v %+v", vb, vb[0].Year)
		}
	})
}

// The API drops a certificate's document id the caller cannot see.
func TestInsuranceAPIHidesCertificateDoc(t *testing.T) {
	doc := uuid.New()
	row := InsuranceRow{InsuranceView: InsuranceView{Insurance: Insurance{ID: uuid.New(), OwnerID: ownerID},
		Year: &InsuranceYear{CertifiedDocumentID: &doc}}}
	if got := insuranceToAPI(row, scope.Scope{UserID: spouseID}); got.Year.CertifiedDocumentId != nil {
		t.Fatal("spouse got the hidden document id")
	}
	if got := insuranceToAPI(row, scope.Scope{UserID: ownerID}); got.Year.CertifiedDocumentId == nil {
		t.Fatal("owner lost the document id")
	}
}

// A shared item of a private purchase carries no line id for the spouse.
func TestSharedItemHidesPrivateLineID(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	f.src.wages = []WageSummary{employee(a.UserID, "60000", scope.Household), employee(b.UserID, "30000", scope.Household)}
	mac := seedPurchase(t, f.db, a, purchaseSpec{vis: scope.Private, merchant: "Apple", paid: day(2025, 5, 2),
		members: []PurchaseMember{{SubjectKind: memberTransaction, SubjectID: uuid.New(), Role: rolePayment}},
		lines:   []lineSpec{{desc: "MacBook Air 13", amount: "1199", cat: LineArbeitsmittel, sub: "computer"}}})
	if _, err := f.svc.UpdatePurchaseLine(ctx, a, mac.Lines[0].ID, LinePatch{Decision: ptr(DecisionAccepted),
		WorkShare: ptr(dec("0.5")), ShareToHousehold: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	ia, _ := f.svc.Items(ctx, a, 2025)
	ib, err := f.svc.Items(ctx, b, 2025)
	if err != nil || len(ib) != 1 || len(ia) != 1 {
		t.Fatalf("items A %d B %d %v", len(ia), len(ib), err)
	}
	if ia[0].PurchaseLineID == nil || ib[0].PurchaseLineID != nil {
		t.Fatalf("line id A %v B %v", ia[0].PurchaseLineID, ib[0].PurchaseLineID)
	}
}

// A bulk accept leaves a peripheral at the default 100 % for the person's own ≥ 90 % confirmation,
// unless the bulk names the share.
func TestBulkAcceptNeedsWorkUseConfirmation(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.hh.A
	f.src.wages = []WageSummary{employee(a.UserID, "60000", scope.Household)}
	p := seedPurchase(t, f.db, a, purchaseSpec{vis: scope.Private, merchant: "Logitech", paid: day(2025, 5, 2),
		members: []PurchaseMember{{SubjectKind: memberTransaction, SubjectID: uuid.New(), Role: rolePayment}},
		lines:   []lineSpec{{desc: "MX Keys Tastatur", amount: "119", cat: LineArbeitsmittel, sub: "peripheral"}}})
	res, err := f.svc.BulkPurchases(ctx, a, 2025, BulkInput{MerchantNorm: p.MerchantNorm, Action: "accept"})
	if err != nil || res.Changed != 0 || len(res.Skipped) != 1 {
		t.Fatalf("without a share: %+v %v", res, err)
	}
	res, err = f.svc.BulkPurchases(ctx, a, 2025, BulkInput{MerchantNorm: p.MerchantNorm, Action: "accept", WorkShare: ptr(dec("1"))})
	if err != nil || res.Changed != 1 {
		t.Fatalf("with a share: %+v %v", res, err)
	}
}

// A refused accept says why (its own problem code), not "invalid request".
func TestLineAcceptProblemCodes(t *testing.T) {
	for err, code := range map[error]string{ErrLineNotDeductible: "line_not_deductible", ErrLineNeedsEUR: "line_needs_eur",
		ErrLineUnpaid: "line_unpaid", ErrLineRefunded: "line_refunded"} {
		p, ok := errProblem(fmt.Errorf("wrapped: %w", err))
		if !ok || p.status != 422 || p.body.Code == nil || *p.body.Code != code {
			t.Errorf("%v → %+v", err, p)
		}
	}
}

// An Amazon Payments debit stays a settlement after finance folded its merchant key into "amazon".
func TestIntermediaryByAnyName(t *testing.T) {
	o := Outflow{Amount: dec("-119"), Name: "AMAZON PAYMENTS EUROPE", MerchantName: "Amazon", MerchantKey: "amazon",
		Purpose: "AMZN Mktp DE 302-5555555-5555555", AccountKind: AccountBank}
	if !isIntermediarySettlement(o) {
		t.Fatal("categorised Amazon Payments debit counted as a purchase")
	}
	o.Name = "Amazon EU S.a.r.l."
	if isIntermediarySettlement(o) {
		t.Fatal("a plain Amazon debit is a purchase payment")
	}
}
