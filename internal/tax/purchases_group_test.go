package tax

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func dp(t time.Time) *time.Time { return &t }

func item(desc, amount string) PurchaseItem {
	it := PurchaseItem{Desc: desc}
	if amount != "" {
		it.Amount = ptr(dec(amount))
	}
	return it
}

func mailP(kind, merchant, ref, total string, on time.Time, items ...PurchaseItem) MailPurchase {
	m := MailPurchase{ID: uuid.New(), OwnerID: ownerID, Visibility: scope.Private, Kind: kind, Merchant: merchant,
		OrderRef: ref, Currency: "EUR", Date: dp(on), Items: items}
	if total != "" {
		m.Total = ptr(dec(total))
	}
	return m
}

func outflow(name, amount string, on time.Time) Outflow {
	return Outflow{ID: uuid.New(), OwnerID: ownerID, AccountID: uuid.New(), AccountKind: AccountBank, BookingDate: on,
		Amount: dec(amount), Currency: "EUR", Name: name, MerchantName: name, MerchantKey: normMerchant(name),
		CategoryKey: "shopping.online"}
}

func link(m MailPurchase, o Outflow) paymentLink {
	return paymentLink{FromKind: memberExtraction, FromID: m.ID, TxID: o.ID, Role: rolePayment, Visibility: scope.Private}
}

func only(t *testing.T, ds []purchaseDraft) purchaseDraft {
	t.Helper()
	if len(ds) != 1 {
		for _, d := range ds {
			t.Logf("draft %s %s %s members %d", d.Purchase.Merchant, d.Purchase.AmountOrig, d.Purchase.Status, len(d.Members))
		}
		t.Fatalf("%d purchases, want 1", len(ds))
	}
	return ds[0]
}

func roles(d purchaseDraft) []string {
	var out []string
	for _, m := range d.Members {
		out = append(out, m.SubjectKind+"/"+m.Role)
	}
	slices.Sort(out)
	return out
}

func hasFlag(p Purchase, f string) bool { return slices.Contains(p.Flags, f) }

func TestGroupReceiptWithPayment(t *testing.T) {
	r := mailP("receipt", "Thalia", "", "39.90", day(2025, 3, 2), item("Clean Code", "39.90"))
	o := outflow("Thalia", "-39.90", day(2025, 3, 4))
	d := only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{r}, Outflows: []Outflow{o},
		Links: []paymentLink{link(r, o)}, Matches: map[uuid.UUID]ReceiptMatch{r.ID: {Status: MatchMatched}}}))
	if !slices.Equal(roles(d), []string{"mail_extraction/receipt", "transaction/payment"}) {
		t.Errorf("roles %v", roles(d))
	}
	if !d.Purchase.PaidOn.Equal(day(2025, 3, 4)) || d.Purchase.Year != 2025 || d.Purchase.PaymentChannel != channelBank {
		t.Errorf("purchase %+v", d.Purchase)
	}
	if len(d.Lines) != 1 || d.Lines[0].Line.LineNo != 1 || d.Purchase.LineSource != lineSourceReceipt {
		t.Errorf("lines %+v source %s", d.Lines, d.Purchase.LineSource)
	}
	if d.Purchase.Visibility != scope.Private || hasFlag(d.Purchase, FlagNoPaymentProof) {
		t.Errorf("visibility %s flags %v", d.Purchase.Visibility, d.Purchase.Flags)
	}
	// Without the link: still one purchase (the receipt), the booking a possible duplicate is not
	// created because the booking joins nothing — it is its own bank-only candidate, guarded.
	ds := groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{r}, Outflows: []Outflow{o},
		Matches: map[uuid.UUID]ReceiptMatch{r.ID: {Status: MatchUnmatched}}})
	if len(ds) != 2 {
		t.Fatalf("unlinked: %d drafts", len(ds))
	}
	for _, d := range ds {
		if d.Purchase.LineSource == lineSourceTransaction && d.Purchase.Status != PurchasePossibleDuplicate {
			t.Errorf("bare booking next to an unlinked receipt must be a possible duplicate: %s", d.Purchase.Status)
		}
		if d.Purchase.LineSource != lineSourceTransaction && !hasFlag(d.Purchase, FlagNoPaymentProof) {
			t.Error("unmatched receipt is paid without proof")
		}
	}
	// Same input twice → same fingerprint.
	a := groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{r}, Outflows: []Outflow{o}, Links: []paymentLink{link(r, o)}})
	b := groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{r}, Outflows: []Outflow{o}, Links: []paymentLink{link(r, o)}})
	if a[0].Purchase.Fingerprint != b[0].Purchase.Fingerprint || a[0].Purchase.Fingerprint == "" {
		t.Error("fingerprint not stable")
	}
}

func TestGroupOrderReceiptDocument(t *testing.T) {
	docID := uuid.New()
	order := mailP("order", "Amazon.de", "302-1234567-7654321", "", day(2025, 5, 1), item("Dell Monitor", ""), item("Kabel", ""))
	inv := mailP("invoice", "Amazon EU S.à r.l.", "302-1234567-7654321", "359.00", day(2025, 5, 3))
	inv.DocumentIDs = []uuid.UUID{docID}
	doc := DocumentPurchase{ID: docID, OwnerID: ownerID, Visibility: scope.Private, DocType: "invoice", IssuerName: "Amazon EU S.à r.l.",
		Currency: "EUR", IssuedOn: dp(day(2025, 5, 3)), Total: ptr(dec("359.00")),
		VAT:   []VATPart{{Rate: dec("19"), Amount: dec("57.32")}},
		Items: []PurchaseItem{item("Dell U2723QE Monitor", "349.00"), item("USB-C Kabel", "10.00")}}
	d := only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{order, inv}, Docs: []DocumentPurchase{doc}}))
	if d.Purchase.LineSource != lineSourceDocument || len(d.Lines) != 2 || !d.Purchase.AmountOrig.Equal(dec("359")) {
		t.Fatalf("source %s lines %d amount %s", d.Purchase.LineSource, len(d.Lines), d.Purchase.AmountOrig)
	}
	if d.Lines[0].Line.VATRate == nil || !d.Lines[0].Line.VATRate.Equal(dec("0.19")) {
		t.Errorf("vat %v", d.Lines[0].Line.VATRate)
	}
	if d.Purchase.Merchant != "Amazon EU S.à r.l." {
		t.Errorf("merchant %q (document issuer first)", d.Purchase.Merchant)
	}
	if !slices.Equal(roles(d), []string{"document/document", "mail_extraction/invoice", "mail_extraction/order"}) {
		t.Errorf("roles %v", roles(d))
	}
}

func TestGroupLines(t *testing.T) {
	// Line sum ≠ total → difference line 999.
	r := mailP("receipt", "Thomann", "", "120.00", day(2025, 2, 1), item("Mikrofon", "99.00"))
	d := only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{r}}))
	if len(d.Lines) != 2 || d.Lines[1].Line.LineNo != differenceLineNo || !d.Lines[1].Line.AmountOrig.Equal(dec("21")) {
		t.Errorf("difference line: %+v", d.Lines)
	}
	if !classifyDeterministic(d.Lines[1].Rule).Final {
		t.Error("the difference line is final none")
	}
	// Null amounts → even split, estimated.
	r = mailP("order", "IKEA", "", "90.00", day(2025, 2, 1), item("Lampe", ""), item("Regal", ""))
	d = only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{r}}))
	for _, l := range d.Lines {
		if !l.Line.AmountEstimated || !l.Line.AmountOrig.Equal(dec("45")) {
			t.Errorf("split line %+v", l.Line)
		}
	}
	// No items → one whole line 0.
	r = mailP("receipt", "Malermeister Schulz", "", "1000.00", day(2025, 6, 1))
	d = only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{r}}))
	if len(d.Lines) != 1 || d.Lines[0].Line.LineNo != 0 || d.Purchase.LineSource != lineSourceWhole {
		t.Errorf("whole line %+v", d.Lines)
	}
}

func TestGroupCurrency(t *testing.T) {
	r := mailP("receipt", "Udemy", "", "14.99", day(2025, 12, 29), item("Go course", "14.99"))
	r.Currency = "USD"
	o := outflow("Udemy", "-13.80", day(2025, 12, 30))
	d := only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{r}, Outflows: []Outflow{o}, Links: []paymentLink{link(r, o)}}))
	if d.Purchase.AmountEUR == nil || !d.Purchase.AmountEUR.Equal(dec("13.80")) || d.Purchase.FXSource != "booking" ||
		!d.Lines[0].Line.AmountEUR.Equal(dec("13.80")) {
		t.Errorf("EUR from the booking: %v %s", d.Purchase.AmountEUR, d.Purchase.FXSource)
	}
	d = only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{r}}))
	if d.Purchase.AmountEUR != nil || !hasFlag(d.Purchase, FlagNeedsFX) || d.Lines[0].Line.AmountEUR != nil {
		t.Errorf("needs_fx: %+v", d.Purchase)
	}
	d = only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{r},
		FX: fxport.NewTable(map[string][]fxport.Quote{"USD": {{Day: day(2025, 12, 29), PerEUR: dec("1.1111")}}})}))
	if d.Purchase.FXSource != "ecb" || !d.Purchase.AmountEUR.Equal(dec("13.49")) {
		t.Errorf("ecb: %v", d.Purchase.AmountEUR)
	}
}

func TestGroupKlarnaAndExclusions(t *testing.T) {
	order := mailP("order", "Amazon.de", "028-1111111-2222222", "487.00", day(2025, 4, 1), item("Logitech MX Keys", "119"),
		item("Bio Kaffee 1kg", "19"), item("Dell Monitor", "349"))
	k := outflow("Amazon", "-487.00", day(2025, 4, 1))
	k.AccountKind = AccountKlarna
	settle := outflow("Klarna Bank AB", "-487.00", day(2025, 4, 20))
	settle.MerchantKey, settle.CategoryKey = "klarna", ""
	ins := outflow("HUK-COBURG", "-300.00", day(2025, 1, 2))
	ins.CategoryKey = "insurance.car"
	policy := mailP("invoice", "Muster Versicherung AG", "", "5.40", day(2025, 1, 3))
	groceries := outflow("REWE", "-54.00", day(2025, 3, 3))
	groceries.CategoryKey = "food.groceries"
	ds := groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{order, policy},
		Outflows: []Outflow{k, settle, ins, groceries}, Links: []paymentLink{link(order, k)}})
	d := only(t, ds)
	if d.Purchase.PaymentChannel != channelKlarna || len(d.Lines) != 3 {
		t.Errorf("klarna purchase: %s %d lines", d.Purchase.PaymentChannel, len(d.Lines))
	}
	for _, m := range d.Members {
		if m.SubjectID == settle.ID {
			t.Error("the settlement debit is never a member")
		}
	}
}

// A debit naming only the intermediary (AMAZON PAYMENTS) is no purchase of its own, but once the
// order is linked to it, it is that order's payment evidence (found by the S6 end-to-end test).
func TestGroupLinkedIntermediaryDebit(t *testing.T) {
	order := mailP("order", "Amazon", "302-1111111-1111111", "1299.00", day(2025, 3, 10), item("Apple MacBook Air 13 M4", "1299.00"))
	pay := outflow("AMAZON PAYMENTS EUROPE", "-1299.00", day(2025, 3, 12))
	if ds := groupPurchases(groupInput{Owner: ownerID, Outflows: []Outflow{pay}}); len(ds) != 0 {
		t.Fatalf("an unlinked intermediary debit became %d purchases", len(ds))
	}
	d := only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{order}, Outflows: []Outflow{pay},
		Links: []paymentLink{link(order, pay)}, Matches: map[uuid.UUID]ReceiptMatch{order.ID: {Status: MatchMatched}}}))
	if !slices.Equal(roles(d), []string{"mail_extraction/order", "transaction/payment"}) {
		t.Errorf("roles %v", roles(d))
	}
	if !d.Purchase.AmountOrig.Equal(dec("1299.00")) || hasFlag(d.Purchase, FlagNoPaymentProof) {
		t.Errorf("purchase %s flags %v", d.Purchase.AmountOrig, d.Purchase.Flags)
	}
}

func TestGroupSplitShipmentsAndCombinedCharges(t *testing.T) {
	// One order shipped twice, charged twice: one purchase, amount = order total.
	order := mailP("order", "Amazon.de", "302-0000000-0000001", "200.00", day(2025, 7, 1), item("A", "120"), item("B", "80"))
	p1, p2 := outflow("Amazon", "-120.00", day(2025, 7, 2)), outflow("Amazon", "-80.00", day(2025, 7, 5))
	d := only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{order}, Outflows: []Outflow{p1, p2},
		Links: []paymentLink{link(order, p1), link(order, p2)}}))
	if !d.Purchase.AmountOrig.Equal(dec("200")) || hasFlag(d.Purchase, FlagPaymentMismatch) || len(roles(d)) != 3 {
		t.Errorf("split shipment %s %v %v", d.Purchase.AmountOrig, d.Purchase.Flags, roles(d))
	}
	// One charge paying two orders: one purchase, both totals.
	o1 := mailP("order", "Amazon.de", "302-0000000-0000002", "30.00", day(2025, 7, 1))
	o2 := mailP("order", "Amazon.de", "302-0000000-0000003", "20.00", day(2025, 7, 1))
	c := outflow("Amazon", "-50.00", day(2025, 7, 2))
	d = only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{o1, o2}, Outflows: []Outflow{c},
		Links: []paymentLink{link(o1, c), link(o2, c)}}))
	if !d.Purchase.AmountOrig.Equal(dec("50")) || hasFlag(d.Purchase, FlagPaymentMismatch) {
		t.Errorf("combined charge %s %v", d.Purchase.AmountOrig, d.Purchase.Flags)
	}
	// Order 120, payment 70 (gift card balance): amount 120, payment_mismatch.
	o := mailP("order", "Amazon.de", "302-0000000-0000004", "120.00", day(2025, 7, 1))
	pay := outflow("Amazon", "-70.00", day(2025, 7, 2))
	d = only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{o}, Outflows: []Outflow{pay}, Links: []paymentLink{link(o, pay)}}))
	if !d.Purchase.AmountOrig.Equal(dec("120")) || !hasFlag(d.Purchase, FlagPaymentMismatch) {
		t.Errorf("gift card part %s %v", d.Purchase.AmountOrig, d.Purchase.Flags)
	}
}

func TestGroupMarketplaceInvoices(t *testing.T) {
	d1, d2 := uuid.New(), uuid.New()
	order := mailP("order", "Amazon.de", "302-0000000-0000009", "60.00", day(2025, 8, 1), item("A", "40"), item("B", "20"))
	order.DocumentIDs = []uuid.UUID{d1, d2}
	inv := func(id uuid.UUID, desc, total string) DocumentPurchase {
		return DocumentPurchase{ID: id, OwnerID: ownerID, Visibility: scope.Private, DocType: "invoice", IssuerName: "Seller",
			Currency: "EUR", IssuedOn: dp(day(2025, 8, 2)), Total: ptr(dec(total)), Items: []PurchaseItem{item(desc, total)}}
	}
	d := only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{order},
		Docs: []DocumentPurchase{inv(d1, "Seller A item", "40.00"), inv(d2, "Seller B item", "20.00")}}))
	if d.Purchase.LineSource != lineSourceDocument || len(d.Lines) != 2 || !d.Purchase.AmountOrig.Equal(dec("60")) {
		t.Errorf("marketplace %s %d %s", d.Purchase.LineSource, len(d.Lines), d.Purchase.AmountOrig)
	}
}

func TestGroupSharedAccountBookingAndVisibility(t *testing.T) {
	// A's private receipt linked to B's shared-account booking (fetched by id): one private purchase.
	r := mailP("receipt", "MediaMarkt", "", "99.00", day(2025, 9, 1))
	b := outflow("MediaMarkt", "-99.00", day(2025, 9, 1))
	b.OwnerID, b.Shared = spouseID, true
	d := only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{r}, Outflows: []Outflow{b}, Links: []paymentLink{link(r, b)}}))
	if len(d.Members) != 2 || d.Purchase.Visibility != scope.Private {
		t.Errorf("shared booking: %v %s", roles(d), d.Purchase.Visibility)
	}
	// A spouse's booking without a link is not the caller's purchase.
	if ds := groupPurchases(groupInput{Owner: ownerID, Outflows: []Outflow{b}}); len(ds) != 0 {
		t.Error("a spouse's booking enters only through the owner's link")
	}
	// Everything shared: household; a private link keeps it private.
	r.Visibility = scope.Household
	l := link(r, b)
	l.Visibility = scope.Household
	d = only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{r}, Outflows: []Outflow{b}, Links: []paymentLink{l}}))
	if d.Purchase.Visibility != scope.Household {
		t.Error("all members shared → household")
	}
	l.Visibility = scope.Private
	d = only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{r}, Outflows: []Outflow{b}, Links: []paymentLink{l}}))
	if d.Purchase.Visibility != scope.Private {
		t.Error("a private link keeps the purchase private")
	}
}

func TestGroupPaymentStatus(t *testing.T) {
	mk := func(status, method string) purchaseDraft {
		r := mailP("invoice", "Some Shop", "", "50.00", day(2025, 10, 1))
		r.PaymentHint = ""
		return only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{r},
			Matches: map[uuid.UUID]ReceiptMatch{r.ID: {Status: status, PaidMethod: method}}}))
	}
	if d := mk(MatchUnmatched, ""); d.Purchase.Status != PurchasePaid || !hasFlag(d.Purchase, FlagNoPaymentProof) {
		t.Errorf("unmatched: %s %v", d.Purchase.Status, d.Purchase.Flags)
	}
	if d := mk(MatchAwaiting, ""); d.Purchase.Status != PurchaseUnpaid {
		t.Errorf("awaiting: %s", d.Purchase.Status)
	}
	if d := mk(MatchPaidOther, "cash"); d.Purchase.PaymentChannel != channelCash || d.Purchase.Status != PurchasePaid {
		t.Errorf("paid cash: %s", d.Purchase.PaymentChannel)
	}
	// A cancellation mail of the same order without payment: cancelled.
	o := mailP("order", "Otto", "A-77", "80.00", day(2025, 10, 1), item("Sessel", "80"))
	c := mailP("order", "Otto", "A-77", "", day(2025, 10, 2), item("Stornierung Ihrer Bestellung", ""))
	d := only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{o, c}}))
	if d.Purchase.Status != PurchaseCancelled {
		t.Errorf("cancelled: %s", d.Purchase.Status)
	}
	// A full refund link: refunded.
	r := mailP("receipt", "Saturn", "", "300.00", day(2025, 3, 1))
	pay := outflow("Saturn", "-300.00", day(2025, 3, 1))
	back := outflow("Saturn", "300.00", day(2025, 3, 20))
	d = only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{r}, Outflows: []Outflow{pay, back},
		Links: []paymentLink{link(r, pay), {FromKind: memberExtraction, FromID: r.ID, TxID: back.ID, Role: roleRefund}}}))
	if d.Purchase.Status != PurchaseRefunded || !d.Purchase.RefundedEUR.Equal(dec("300")) || !d.Lines[0].Line.RefundedEUR.Equal(dec("300")) {
		t.Errorf("refund: %s %s", d.Purchase.Status, d.Purchase.RefundedEUR)
	}
}

func TestGroupDatesAndSubscriptions(t *testing.T) {
	// Ordered and paid 2025-12-30, delivered 2026-01-04: acquisition 2026, year boundary.
	o := mailP("order", "Amazon.de", "302-0000000-0000010", "89.00", day(2025, 12, 30), item("Webcam", "89"))
	o.DeliveredOn = dp(day(2026, 1, 4))
	pay := outflow("Amazon", "-89.00", day(2025, 12, 30))
	d := only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{o}, Outflows: []Outflow{pay}, Links: []paymentLink{link(o, pay)}}))
	if d.Purchase.Year != 2025 || !d.Purchase.AcquiredOn.Equal(day(2026, 1, 4)) || !hasFlag(d.Purchase, FlagYearBoundary) {
		t.Errorf("dates %d %v %v", d.Purchase.Year, d.Purchase.AcquiredOn, d.Purchase.Flags)
	}
	// An unlinked Telekom invoice of a subscription marked Werbungskosten: in_subscription.
	inv := mailP("invoice", "Telekom Deutschland GmbH", "", "39.95", day(2025, 5, 3))
	sub := SubscriptionTax{ID: uuid.New(), UserID: ownerID, Name: "Telekom", Kind: "werbungskosten", Category: "telecom",
		LastPaid: dp(day(2025, 12, 3))}
	d = only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{inv}, Subs: []SubscriptionTax{sub}}))
	if !hasFlag(d.Purchase, FlagInSubscription) || classifyDeterministic(d.Lines[0].Rule).Class.Classifier != ruleSubscription {
		t.Errorf("in subscription: %v", d.Purchase.Flags)
	}
	// A same-brand purchase that is not one of the subscription's charges stays a purchase: an
	// AWS subscription does not cover an Amazon.de laptop.
	laptop := mailP("receipt", "Amazon.de", "", "1199.00", day(2025, 6, 3), item("Apple MacBook Air", "1199"))
	aws := SubscriptionTax{ID: uuid.New(), UserID: ownerID, Name: "Amazon Web Services", Kind: "werbungskosten",
		Category: "software", LastPaid: dp(day(2025, 12, 3)), PeriodMonths: 1, Monthly: dec("12.40"),
		ChargeList: []SubscriptionCharge{{On: day(2025, 6, 3), Amount: dec("12.40")}}}
	d = only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{laptop}, Subs: []SubscriptionTax{aws}}))
	if hasFlag(d.Purchase, FlagInSubscription) {
		t.Errorf("AWS covers an Amazon laptop: %v", d.Purchase.Flags)
	}
	awsBill := mailP("invoice", "Amazon Web Services EMEA", "", "12.40", day(2025, 6, 3))
	d = only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{awsBill}, Subs: []SubscriptionTax{aws}}))
	if !hasFlag(d.Purchase, FlagInSubscription) {
		t.Errorf("the AWS bill itself: %v", d.Purchase.Flags)
	}
	// A charge listed in the subscription's evidence: the same.
	b := outflow("Hetzner Online", "-7.00", day(2025, 5, 14))
	sub2 := SubscriptionTax{ID: uuid.New(), UserID: ownerID, Name: "Server", Kind: "werbungskosten",
		Evidence: []EvidenceKey{{Kind: "transaction", ID: b.ID}}}
	d = only(t, groupPurchases(groupInput{Owner: ownerID, Outflows: []Outflow{b}, Subs: []SubscriptionTax{sub2}}))
	if !hasFlag(d.Purchase, FlagInSubscription) {
		t.Error("subscription evidence")
	}
}

func TestBankOnlyCandidates(t *testing.T) {
	cases := []struct {
		o    Outflow
		want bool
	}{
		{Outflow{CategoryKey: "work.equipment"}, true},
		{Outflow{CategoryKey: "shopping.electronics"}, true},
		{Outflow{CategoryKey: ""}, true},
		{Outflow{CategoryKey: "food.groceries"}, false},
		{Outflow{CategoryKey: "telecom.mobile"}, true}, // telekommunikation_20
		{Outflow{CategoryKey: "food.restaurants", TaxTag: "werbungskosten"}, true},
	}
	for i, c := range cases {
		if got := bankCandidate(c.o, "x"); got != c.want {
			t.Errorf("%d: %v", i, got)
		}
	}
	if !bankCandidate(Outflow{CategoryKey: "leisure"}, "hetzner") || bankCandidate(Outflow{CategoryKey: "leisure"}, "rewe") {
		t.Error("merchant table candidates")
	}
	// PayPal "Ihr Einkauf bei Thalia" resolved by finance to Thalia: a normal member.
	pp := outflow("Thalia", "-20.00", day(2025, 3, 1))
	pp.MerchantKey, pp.Purpose = "thalia", "PayPal Europe Ihr Einkauf bei Thalia"
	pp.CategoryKey = "shopping.books"
	if ds := groupPurchases(groupInput{Owner: ownerID, Outflows: []Outflow{pp}}); len(ds) != 1 || ds[0].Purchase.MerchantNorm != "thalia" {
		t.Errorf("paypal purchase %v", ds)
	}
}

// Finance stories: a reimbursement netted against a purchase joins it as its refund (once, also
// when a receipt's refund link names it), money handed back out of it lowers that refund (as
// finance nets it), a loan and its repayment are no purchases.
func TestGroupStoryNetting(t *testing.T) {
	m := mailP("receipt", "MediaMarkt", "A-1", "300.00", day(2025, 3, 1), item("Monitor", "300.00"))
	pay := outflow("MediaMarkt", "-300.00", day(2025, 3, 1))
	back := outflow("Kollege Anna", "120.00", day(2025, 3, 10))
	back.CategoryKey, back.StoryOf = "income.reimbursement", pay.ID
	loan := outflow("Bruder", "-500.00", day(2025, 4, 1))
	loan.CategoryKey, loan.StoryNone = "", true
	returned := outflow("Kollege Anna", "-20.00", day(2025, 3, 12))
	returned.StoryOf = pay.ID
	stray := outflow("Arbeitgeber", "50.00", day(2025, 5, 1))
	stray.CategoryKey, stray.StoryOf = "income.reimbursement", uuid.New()
	in := groupInput{Owner: ownerID, Mail: []MailPurchase{m}, Outflows: []Outflow{pay, back, loan, returned, stray},
		Links: []paymentLink{link(m, pay), {FromKind: memberExtraction, FromID: m.ID, TxID: back.ID, Role: roleRefund,
			Visibility: scope.Private}}}
	d := only(t, groupPurchases(in))
	if !d.Purchase.RefundedEUR.Equal(dec("100")) || d.Purchase.Status != PurchasePaid {
		t.Errorf("refunded %s status %s", d.Purchase.RefundedEUR, d.Purchase.Status)
	}
	if got := roles(d); !slices.Equal(got, []string{"mail_extraction/receipt", "transaction/payment", "transaction/refund",
		"transaction/refund"}) {
		t.Errorf("members %v", got)
	}
	// Handing back more than came in never makes the refund negative.
	big := returned
	big.ID, big.Amount = uuid.New(), dec("-150.00")
	in.Outflows = []Outflow{pay, back, big}
	if d := only(t, groupPurchases(in)); !d.Purchase.RefundedEUR.IsZero() {
		t.Errorf("over-returned: refunded %s", d.Purchase.RefundedEUR)
	}
	in.Outflows = []Outflow{pay, back, loan, returned, stray}
	// Without the story the reimbursement (category income) is left out.
	back.StoryOf = uuid.Nil
	in.Outflows, in.Links = []Outflow{pay, back}, []paymentLink{link(m, pay)}
	if d := only(t, groupPurchases(in)); !d.Purchase.RefundedEUR.IsZero() {
		t.Errorf("no story: refunded %s", d.Purchase.RefundedEUR)
	}
	// A story whose purchase is no register purchase (unknown, or an excluded transfer) leaves a
	// receipt's refund link in force: the refund still counts.
	full := outflow("MediaMarkt", "300.00", day(2025, 3, 20))
	refundLink := paymentLink{FromKind: memberExtraction, FromID: m.ID, TxID: full.ID, Role: roleRefund,
		Visibility: scope.Private}
	other := outflow("Kollege Anna", "-300.00", day(2025, 3, 2))
	other.CategoryKey = "transfers.people"
	for name, anchor := range map[string]uuid.UUID{"unknown": uuid.New(), "excluded": other.ID} {
		f := full
		f.StoryOf = anchor
		in.Outflows, in.Links = []Outflow{pay, f, other}, []paymentLink{link(m, pay), refundLink}
		d := only(t, groupPurchases(in))
		if !d.Purchase.RefundedEUR.Equal(dec("300")) || d.Purchase.Status != PurchaseRefunded {
			t.Errorf("%s anchor: refunded %s status %s", name, d.Purchase.RefundedEUR, d.Purchase.Status)
		}
	}
}

// A union fee booking (finance's work.union, or a known union as creditor) is classified
// wk.gewerkschaft by the rules, so R064 sees it without the LLM.
func TestGroupUnionFee(t *testing.T) {
	cases := map[string]struct {
		name, cat string
		union     bool
	}{
		"work.union":           {"Mitgliedsbeitrag", "work.union", true},
		"union creditor":       {"ver.di Bundesverwaltung", "", true},
		"union creditor, work": {"IG Metall Vorstand", "work", true},
		"union word in shop":   {"GEW Shop", "shopping.online", false},
		"no union":             {"Hetzner Online", "work", false},
	}
	for name, c := range cases {
		o := outflow(c.name, "-25.00", day(2025, 2, 1))
		o.CategoryKey = c.cat
		ds := groupPurchases(groupInput{Owner: ownerID, Outflows: []Outflow{o}})
		if len(ds) != 1 {
			if c.union {
				t.Errorf("%s: %d purchases", name, len(ds))
			}
			continue
		}
		r := classifyDeterministic(ds[0].Lines[0].Rule)
		if got := r.Final && r.Class.Category == LineGewerkschaft; got != c.union {
			t.Errorf("%s: union=%v class %+v", name, got, r.Class)
		}
	}
}

// A refunded return (shipments) joins its order as a refund; a booking that a receipt's refund
// link or a finance story already places is not added again, so nothing counts twice.
func TestGroupOrderRefunds(t *testing.T) {
	o := mailP("order", "Zalando", "10203040", "120.00", day(2025, 6, 1), item("Schuhe", "120.00"))
	pay := outflow("Zalando", "-120.00", day(2025, 6, 2))
	back := outflow("Zalando", "120.00", day(2025, 6, 20))
	links := withOrderRefunds([]paymentLink{link(o, pay)}, []MailPurchase{o}, []Outflow{pay, back}, []OrderRefund{
		{OrderExtractionID: o.ID, TransactionID: back.ID},
		{OrderExtractionID: o.ID, TransactionID: back.ID},          // reported twice
		{OrderExtractionID: o.ID},                                  // refund without a booking
		{OrderExtractionID: uuid.New(), TransactionID: uuid.New()}, // order outside the input
	})
	if len(links) != 2 {
		t.Fatalf("links %+v", links)
	}
	d := only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{o}, Outflows: []Outflow{pay, back},
		Links: links}))
	if d.Purchase.Status != PurchaseRefunded || !d.Purchase.RefundedEUR.Equal(dec("120")) {
		t.Errorf("refund: %s %s", d.Purchase.Status, d.Purchase.RefundedEUR)
	}
	// The receipt's own refund link already names the booking: kept, not doubled.
	own := []paymentLink{link(o, pay), {FromKind: memberExtraction, FromID: o.ID, TxID: back.ID, Role: roleRefund}}
	if got := withOrderRefunds(own, []MailPurchase{o}, nil, []OrderRefund{{OrderExtractionID: o.ID, TransactionID: back.ID}}); len(got) != 2 {
		t.Errorf("doubled link %+v", got)
	}
	// A story give-back that is also the return's refund counts once.
	back.StoryOf = pay.ID
	d = only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{o}, Outflows: []Outflow{pay, back},
		Links: withOrderRefunds([]paymentLink{link(o, pay)}, []MailPurchase{o}, []Outflow{pay, back},
			[]OrderRefund{{OrderExtractionID: o.ID, TransactionID: back.ID}})}))
	if !d.Purchase.RefundedEUR.Equal(dec("120")) || d.Purchase.Status != PurchaseRefunded {
		t.Errorf("story + return: %s %s", d.Purchase.Status, d.Purchase.RefundedEUR)
	}
	// The story nets the refund against another purchase (a bank-only one) than the one shipments
	// guessed: the story wins, the two purchases stay apart.
	other := outflow("Zalando", "-120.00", day(2025, 6, 3))
	back.StoryOf = other.ID
	links = withOrderRefunds([]paymentLink{link(o, pay)}, []MailPurchase{o}, []Outflow{pay, other, back},
		[]OrderRefund{{OrderExtractionID: o.ID, TransactionID: back.ID}})
	if len(links) != 1 {
		t.Errorf("story-placed refund linked to the order %+v", links)
	}
	ds := groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{o}, Outflows: []Outflow{pay, other, back}, Links: links})
	if len(ds) != 2 {
		t.Errorf("%d purchases, want 2 (the order and the story's purchase)", len(ds))
	}
}

func TestGroupCopiesSharingOneBooking(t *testing.T) {
	// A mail order and a scanned invoice of it (or finance's duplicate pass) both linked to one
	// −100 booking: one purchase of 100, not 200.
	order := mailP("order", "Thomann", "", "100.00", day(2025, 9, 1), item("Mic", "100"))
	pay := outflow("Thomann", "-100.00", day(2025, 9, 2))
	scan := DocumentPurchase{ID: uuid.New(), OwnerID: ownerID, Visibility: scope.Private, DocType: "invoice", IssuerName: "Thomann",
		Currency: "EUR", IssuedOn: dp(day(2025, 9, 1)), Total: ptr(dec("100.00")), Items: []PurchaseItem{item("Mic SM58", "100")}}
	d := only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{order}, Docs: []DocumentPurchase{scan},
		Outflows: []Outflow{pay}, Links: []paymentLink{link(order, pay),
			{FromKind: memberDocument, FromID: scan.ID, TxID: pay.ID, Role: rolePayment, Visibility: scope.Private}}}))
	if !d.Purchase.AmountOrig.Equal(dec("100")) || hasFlag(d.Purchase, FlagPaymentMismatch) || len(d.Lines) != 1 ||
		d.Purchase.LineSource != lineSourceDocument || len(roles(d)) != 3 {
		t.Errorf("mail+scan %s %v lines %d %s %v", d.Purchase.AmountOrig, d.Purchase.Flags, len(d.Lines), d.Purchase.LineSource, roles(d))
	}
	// Two receipts without an order number, one booking.
	r1 := mailP("receipt", "Bauhaus", "", "45.00", day(2025, 9, 3))
	r2 := mailP("receipt", "Bauhaus", "", "45.00", day(2025, 9, 3))
	b := outflow("Bauhaus", "-45.00", day(2025, 9, 3))
	d = only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{r1, r2}, Outflows: []Outflow{b},
		Links: []paymentLink{link(r1, b), link(r2, b)}}))
	if !d.Purchase.AmountOrig.Equal(dec("45")) || hasFlag(d.Purchase, FlagPaymentMismatch) {
		t.Errorf("two receipts %s %v", d.Purchase.AmountOrig, d.Purchase.Flags)
	}
	// Two equal orders paid by one booking of their sum stay two units.
	o1 := mailP("order", "Bauhaus", "", "25.00", day(2025, 9, 4))
	o2 := mailP("order", "Bauhaus", "", "25.00", day(2025, 9, 4))
	c := outflow("Bauhaus", "-50.00", day(2025, 9, 5))
	d = only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{o1, o2}, Outflows: []Outflow{c},
		Links: []paymentLink{link(o1, c), link(o2, c)}}))
	if !d.Purchase.AmountOrig.Equal(dec("50")) || hasFlag(d.Purchase, FlagPaymentMismatch) {
		t.Errorf("two orders one charge %s %v", d.Purchase.AmountOrig, d.Purchase.Flags)
	}
}

// An e-invoice's labour flags (documents) become the lines' §35a labour part: the work-time line
// counts in full, the material line not at all; an item without the flag leaves it unknown.
func TestGroupEinvoiceLabour(t *testing.T) {
	yes, no := true, false
	work, mat, other := item("Arbeitszeit Monteur", "240.00"), item("Montagematerial", "60.00"), item("Anfahrt", "")
	work.Labour, mat.Labour = &yes, &no
	doc := DocumentPurchase{ID: uuid.New(), OwnerID: ownerID, Visibility: scope.Private, DocType: "invoice",
		IssuerName: "Sanitär Meier GmbH", Currency: "EUR", IssuedOn: dp(day(2025, 4, 2)), Total: ptr(dec("330.00")),
		Items: []PurchaseItem{work, mat, other}}
	d := only(t, groupPurchases(groupInput{Owner: ownerID, Docs: []DocumentPurchase{doc}}))
	if len(d.Lines) < 3 {
		t.Fatalf("lines %+v", d.Lines)
	}
	byDesc := map[string]PurchaseLine{}
	for _, l := range d.Lines {
		byDesc[l.Line.Description] = l.Line
	}
	if l := byDesc["Arbeitszeit Monteur"]; l.LabourEUR == nil || !l.LabourEUR.Equal(dec("240")) {
		t.Errorf("work line labour %v", l.LabourEUR)
	}
	if l := byDesc["Montagematerial"]; l.LabourEUR == nil || !l.LabourEUR.IsZero() {
		t.Errorf("material line labour %v", l.LabourEUR)
	}
	if l := byDesc["Anfahrt"]; l.LabourEUR != nil {
		t.Errorf("unflagged line labour %v", l.LabourEUR)
	}
}

// An e-invoice's lines are net: the register grosses them up at their rate, so the §35a labour part
// is gross and no VAT "difference" line appears; a net line without a rate uses the document's rate.
func TestGroupEinvoiceNetGrossedUp(t *testing.T) {
	yes, no := true, false
	r19 := dec("0.19")
	work, mat, travel := item("Arbeitslohn", "200.00"), item("Material", "100.00"), item("Anfahrt", "50.00")
	work.Labour, mat.Labour, travel.Labour = &yes, &no, &yes
	work.Net, mat.Net, travel.Net = true, true, true
	work.VATRate, mat.VATRate = &r19, &r19
	doc := DocumentPurchase{ID: uuid.New(), OwnerID: ownerID, Visibility: scope.Private, DocType: "invoice",
		IssuerName: "Sanitär Meier GmbH", Currency: "EUR", IssuedOn: dp(day(2025, 4, 2)), Total: ptr(dec("416.50")),
		VAT:   []VATPart{{Rate: dec("19"), Amount: dec("66.50")}},
		Items: []PurchaseItem{work, mat, travel}}
	d := only(t, groupPurchases(groupInput{Owner: ownerID, Docs: []DocumentPurchase{doc}}))
	if len(d.Lines) != 3 {
		t.Fatalf("lines %+v", d.Lines)
	}
	want := map[string][2]string{"Arbeitslohn": {"238", "238"}, "Material": {"119", "0"}, "Anfahrt": {"59.5", "59.5"}}
	for _, l := range d.Lines {
		w, ok := want[l.Line.Description]
		if !ok {
			t.Fatalf("unexpected line %+v", l.Line)
		}
		if l.Line.AmountEUR == nil || !l.Line.AmountEUR.Equal(dec(w[0])) || l.Line.LabourEUR == nil || !l.Line.LabourEUR.Equal(dec(w[1])) {
			t.Errorf("%s amount %v labour %v, want %s/%s", l.Line.Description, l.Line.AmountEUR, l.Line.LabourEUR, w[0], w[1])
		}
		if l.Line.VATRate == nil || !l.Line.VATRate.Equal(r19) {
			t.Errorf("%s vat %v", l.Line.Description, l.Line.VATRate)
		}
	}
}

// A split booking (finance §9.47): a bank-only purchase gets a line per part with the part's tax tag,
// and a receipt's line the split took the Werbungskosten tag from carries it — the rest of the order
// does not; the lines always sum to the one payment.
func TestGroupSplitBooking(t *testing.T) {
	o := outflow("Amazon", "-50.00", day(2025, 3, 4))
	o.CategoryKey = "shopping.online"
	o.Parts = []OutflowPart{{CategoryKey: "work.equipment", Amount: dec("-30.00"), TaxTag: "werbungskosten", Label: "Toner"},
		{CategoryKey: "groceries", Amount: dec("-20.00")}}
	d := only(t, groupPurchases(groupInput{Owner: ownerID, Outflows: []Outflow{o}}))
	if d.Purchase.LineSource != lineSourceTransaction || len(d.Lines) != 2 {
		t.Fatalf("source %s lines %+v", d.Purchase.LineSource, d.Lines)
	}
	sum := decimal.Zero
	for _, l := range d.Lines {
		sum = sum.Add(*l.Line.AmountEUR)
	}
	if !sum.Equal(dec("50")) || d.Lines[0].Line.Description != "Toner" ||
		!slices.Equal(d.Lines[0].Rule.TaxTags, []string{"werbungskosten"}) || len(d.Lines[1].Rule.TaxTags) != 0 {
		t.Fatalf("lines %+v", d.Lines)
	}
	// On a shared purchase a private item name stays out of the line.
	o.Shared = true
	d = only(t, groupPurchases(groupInput{Owner: ownerID, Outflows: []Outflow{o}}))
	if d.Purchase.Visibility == scope.Household && d.Lines[0].Line.Description == "Toner" {
		t.Fatalf("private name on a shared line: %+v", d.Lines[0].Line)
	}

	// With the receipt: its lines, the tag on the split's line only.
	r := mailP("receipt", "Amazon", "", "50.00", day(2025, 3, 2), item("Toner", "30.00"), item("Kaffee", "20.00"))
	o.Shared = false
	d = only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{r}, Outflows: []Outflow{o},
		Links: []paymentLink{link(r, o)}, Matches: map[uuid.UUID]ReceiptMatch{r.ID: {Status: MatchMatched}}}))
	if len(d.Lines) != 2 || !slices.Equal(d.Lines[0].Rule.TaxTags, []string{"werbungskosten"}) || len(d.Lines[1].Rule.TaxTags) != 0 {
		t.Fatalf("receipt lines %+v", d.Lines)
	}
	// A split with a candidate part makes a non-candidate booking a candidate.
	g := Outflow{CategoryKey: "food.groceries", Parts: []OutflowPart{{CategoryKey: "food.groceries"}, {CategoryKey: "work.equipment"}}}
	if !bankCandidate(g, "x") {
		t.Fatal("split candidate")
	}
}

// Review fix: a split part reaches its receipt line by the receipt and line index even when its
// item name was clipped (a long Amazon title) or edited; a clipped name without them still
// matches the line's start.
func TestGroupSplitTagByItemIndex(t *testing.T) {
	long := "Logitech MX Keys S kabellose Tastatur, beleuchtete Tasten, Bluetooth, USB-C, " + strings.Repeat("kompatibel mit Windows, macOS, Linux, iOS, Android, ", 4)
	r := mailP("order", "Amazon", "", "150.00", day(2025, 3, 2), item(long, "120.00"), item("Kaffee", "30.00"))
	cases := map[string]OutflowPart{
		"edited":  {CategoryKey: "work.equipment", Amount: dec("-120.00"), TaxTag: "werbungskosten", Label: "Tastatur fürs Homeoffice", SourceID: r.ID, ItemIndex: 0},
		"clipped": {CategoryKey: "work.equipment", Amount: dec("-120.00"), TaxTag: "werbungskosten", Label: string([]rune(long)[:199]) + "…", ItemIndex: -1},
	}
	for name, pt := range cases {
		o := outflow("Amazon", "-150.00", day(2025, 3, 4))
		o.Parts = []OutflowPart{pt, {CategoryKey: "groceries", Amount: dec("-30.00"), Label: "Kaffee", SourceID: r.ID, ItemIndex: 1}}
		d := only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{r}, Outflows: []Outflow{o},
			Links: []paymentLink{link(r, o)}, Matches: map[uuid.UUID]ReceiptMatch{r.ID: {Status: MatchMatched}}}))
		if len(d.Lines) != 2 || !slices.Equal(d.Lines[0].Rule.TaxTags, []string{"werbungskosten"}) || len(d.Lines[1].Rule.TaxTags) != 0 {
			t.Errorf("%s: lines %+v", name, d.Lines)
		}
	}
}

func TestBackfillState(t *testing.T) {
	for _, c := range []struct {
		confirmed            bool
		stored, unclassified int
		classify             bool
		want                 string
	}{
		{false, 0, 0, true, "none"},
		{false, 12, 3, true, "pending"}, // collected by the nightly refresh: not «not collected»
		{false, 12, 0, true, "ready"},   // collected and classified: nothing to offer
		{true, 12, 3, true, "classifying"},
		{true, 12, 3, false, "ready"},
		{true, 0, 0, true, "ready"},
	} {
		if got := backfillState(c.confirmed, c.stored, c.unclassified, c.classify); got.State != c.want ||
			got.Unclassified != c.unclassified {
			t.Errorf("backfillState(%v, %d, %d, %v) = %+v, want %s", c.confirmed, c.stored, c.unclassified, c.classify, got, c.want)
		}
	}
}
