package tax

import (
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Synthetic shapes of one payment reaching the register more than once (§9.83).

func vatDoc(docType, issuer, total, vat, ccy string, on time.Time, items ...PurchaseItem) DocumentPurchase {
	d := DocumentPurchase{ID: uuid.New(), OwnerID: ownerID, Visibility: scope.Private, DocType: docType, IssuerName: issuer,
		Currency: ccy, IssuedOn: dp(on), Total: ptr(dec(total)), Items: items}
	if vat != "" {
		d.VAT = []VATPart{{Rate: dec("19"), Amount: dec(vat)}}
	}
	return d
}

func flagged(ds []purchaseDraft) map[string]bool {
	out := map[string]bool{}
	for _, d := range ds {
		out[d.Purchase.Merchant+"|"+date(d.Purchase.PaidOn)+"|"+d.Purchase.AmountOrig.String()] = hasFlag(d.Purchase, FlagPossibleDuplicate)
	}
	return out
}

// TestGroupInvoiceAndReceiptPDFsCountOnce: a vendor mails the invoice and the receipt of one
// charge as two PDFs (net item, 19 % VAT below it): one total, one gross line, no difference line.
func TestGroupInvoiceAndReceiptPDFsCountOnce(t *testing.T) {
	on := day(2025, 3, 30)
	inv := vatDoc("invoice", "Vendor, PBC", "23.80", "3.80", "EUR", on, item("Pro plan", "20.00"))
	rec := vatDoc("receipt", "Vendor, PBC", "23.80", "3.80", "EUR", on, item("Pro plan", "20.00"))
	m := mailP("receipt", "Vendor, PBC", "", "23.80", on, item("Pro plan", "20.00"))
	m.DocumentIDs = []uuid.UUID{inv.ID, rec.ID}
	d := only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{m}, Docs: []DocumentPurchase{inv, rec}}))
	if !d.Purchase.AmountOrig.Equal(dec("23.80")) {
		t.Errorf("total %s, want the charge once", d.Purchase.AmountOrig)
	}
	if len(d.Lines) != 1 || !d.Lines[0].Line.AmountOrig.Equal(dec("23.80")) || d.Lines[0].Line.VATRate == nil {
		for _, l := range d.Lines {
			t.Logf("line %d %s", l.Line.LineNo, l.Line.AmountOrig)
		}
		t.Fatalf("want one gross line of 23.80 with its VAT rate")
	}
	if len(d.Members) != 3 {
		t.Errorf("both PDFs stay members: %v", roles(d))
	}
	// Two sellers' invoices of a marketplace order still add up.
	a := vatDoc("invoice", "Seller", "20.00", "", "EUR", on, item("A", "20.00"))
	b := vatDoc("invoice", "Seller", "20.00", "", "EUR", on, item("B", "20.00"))
	o := mailP("order", "Shop", "", "40.00", on)
	o.DocumentIDs = []uuid.UUID{a.ID, b.ID}
	d = only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{o}, Docs: []DocumentPurchase{a, b}}))
	if !d.Purchase.AmountOrig.Equal(dec("40")) || len(d.Lines) != 2 {
		t.Errorf("marketplace: %s, %d lines", d.Purchase.AmountOrig, len(d.Lines))
	}
}

// TestNetPriceList: a single-rate document listing net prices with the VAT below is grossed up; a
// gross list or one that adds up to neither stays.
func TestNetPriceList(t *testing.T) {
	r := dec("0.19")
	net := vatDoc("invoice", "V", "23.80", "3.80", "EUR", day(2025, 1, 1), item("x", "12.00"), item("y", "8.00"))
	if !netPriceList(&net, &r) {
		t.Error("net list not recognised")
	}
	g := grossItems(&net)
	if !g[0].Amount.Equal(dec("14.28")) || !g[1].Amount.Equal(dec("9.52")) {
		t.Errorf("grossed %s %s", g[0].Amount, g[1].Amount)
	}
	gross := vatDoc("invoice", "V", "23.80", "3.80", "EUR", day(2025, 1, 1), item("x", "23.80"))
	odd := vatDoc("invoice", "V", "23.80", "3.80", "EUR", day(2025, 1, 1), item("x", "15.00"))
	if netPriceList(&gross, &r) || netPriceList(&odd, &r) {
		t.Error("gross or unrelated list taken as net")
	}
}

// TestCrossDuplicatesAliasesAndVAT: the vendor's PDF purchase, its product-name invoice mail and a
// net-amount receipt of the same day are one payment: the document with VAT is kept.
func TestCrossDuplicatesAliasesAndVAT(t *testing.T) {
	on := day(2025, 5, 30)
	doc := vatDoc("invoice", "Anthropic, PBC", "23.80", "3.80", "EUR", on, item("Max plan", "23.80"))
	inv := mailP("invoice", "claude.ai", "", "23.80", on, item("Max plan", "23.80"))
	net := mailP("receipt", "Anthropic", "", "20.00", day(2025, 6, 2), item("Max plan", "20.00"))
	next := mailP("invoice", "claude.ai", "", "23.80", day(2025, 6, 30), item("Max plan", "23.80")) // next month
	ds := groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{inv, net, next}, Docs: []DocumentPurchase{doc}})
	got := flagged(ds)
	want := map[string]bool{"Anthropic, PBC|2025-05-30|23.8": false, "claude.ai|2025-05-30|23.8": true,
		"Anthropic|2025-06-02|20": true, "claude.ai|2025-06-30|23.8": false}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s flagged %v, want %v (all %v)", k, got[k], v, got)
		}
	}
	dupOf := 0
	for _, d := range ds {
		if d.Purchase.PaidOn.Equal(day(2025, 6, 30)) && hasFlag(d.Purchase, FlagPossibleDuplicate) {
			t.Error("the next month's charge is a payment of its own")
		}
		if hasFlag(d.Purchase, FlagPossibleDuplicate) {
			dupOf++
		}
	}
	if dupOf != 2 {
		t.Errorf("%d copies", dupOf)
	}
	// Stable: the same input gives the same flags and fingerprints.
	again := groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{inv, net, next}, Docs: []DocumentPurchase{doc}})
	for i := range ds {
		if ds[i].Purchase.Fingerprint != again[i].Purchase.Fingerprint {
			t.Error("fingerprint not stable")
		}
	}
}

// TestCrossDuplicatesPayPalFXAndForeignItems: a USD invoice PDF, the vendor's receipt listing the
// USD price on the EUR charge, and PayPal's EUR receipt of it. The receipt's item takes the EUR
// total (no 50 EUR line and a negative difference); the EUR amount charged is kept, the others are copies.
func TestCrossDuplicatesPayPalFXAndForeignItems(t *testing.T) {
	on := day(2025, 3, 26) // 1.0788 USD per EUR: 50 USD = 46.35 EUR
	usd := vatDoc("receipt", "Code Host, Inc.", "50.00", "", "USD", on, item("Team plan", "50.00"))
	usdMail := foreignReceipt("Code Host, Inc.", "50.00", "USD", on)
	usdMail.DocumentIDs = []uuid.UUID{usd.ID}
	rec := mailP("receipt", "Code Host, Inc.", "", "48.10", on, item("Team plan", "50.00"))
	pp := mailP("invoice", "PayPal *Code Host Inc", "", "48.10", on)
	ds := groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{usdMail, rec, pp}, Docs: []DocumentPurchase{usd},
		FX: fxTable()})
	if len(ds) != 3 {
		t.Fatalf("%d purchases", len(ds))
	}
	kept := 0
	for _, d := range ds {
		p := d.Purchase
		if p.Merchant == "Code Host, Inc." && p.Currency == "EUR" {
			if len(d.Lines) != 1 || !d.Lines[0].Line.AmountEUR.Equal(dec("48.10")) {
				for _, l := range d.Lines {
					t.Logf("line %d %s", l.Line.LineNo, l.Line.AmountEUR)
				}
				t.Error("the USD item must take the EUR total")
			}
		}
		if !hasFlag(p, FlagPossibleDuplicate) {
			kept++
			if p.Currency != "EUR" || p.LineSource != lineSourceWhole {
				t.Errorf("kept %s %s %s, want the PayPal EUR invoice", p.Merchant, p.Currency, p.LineSource)
			}
		}
	}
	if kept != 1 {
		t.Errorf("%d kept", kept)
	}
}

// TestCrossDuplicatesKeepApart: what is no copy stays apart.
func TestCrossDuplicatesKeepApart(t *testing.T) {
	on := day(2025, 9, 4)
	cases := map[string]groupInput{
		"two receipts of the same kind": {Mail: []MailPurchase{
			mailP("receipt", "Ride Co", "", "6.50", on, item("Ride", "6.50")),
			mailP("receipt", "Ride Co", "", "6.50", day(2025, 9, 6), item("Ride", "6.50"))}},
		"distinct order numbers": {Mail: []MailPurchase{
			mailP("invoice", "Shop", "A-1", "19.99", on, item("Cable", "19.99")),
			mailP("receipt", "Shop", "A-2", "19.99", on, item("Cable", "19.99"))}},
		"outside the window": {Mail: []MailPurchase{
			mailP("invoice", "Host", "", "11.90", on, item("Server", "11.90")),
			mailP("receipt", "Host", "", "11.90", day(2025, 9, 15), item("Server", "11.90"))}},
		"other amounts": {Mail: []MailPurchase{
			mailP("invoice", "Host", "", "11.90", on, item("Server", "11.90")),
			mailP("receipt", "Host", "", "12.40", on, item("Server", "12.40"))}},
		"other vendors": {Mail: []MailPurchase{
			mailP("invoice", "Host A", "", "11.90", on, item("Server", "11.90")),
			mailP("receipt", "Bakery", "", "11.90", on, item("Bread", "11.90"))}},
	}
	for name, in := range cases {
		in.Owner = ownerID
		for _, d := range groupPurchases(in) {
			if hasFlag(d.Purchase, FlagPossibleDuplicate) {
				t.Errorf("%s: %s flagged", name, d.Purchase.Merchant)
			}
		}
	}
	// Two debits are two payments, even next to each other.
	a, b := outflow("Host", "-11.90", on), outflow("Host", "-11.90", day(2025, 9, 5))
	m1, m2 := mailP("invoice", "Host", "", "11.90", on), mailP("receipt", "Host", "", "11.90", on)
	for _, d := range groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{m1, m2}, Outflows: []Outflow{a, b},
		Links: []paymentLink{link(m1, a), link(m2, b)}}) {
		if hasFlag(d.Purchase, FlagPossibleDuplicate) {
			t.Error("two linked debits flagged")
		}
	}
}

// TestCrossDuplicateBankDebit: an unlinked direct debit named after the product, next to the
// vendor's invoice PDF: the debit is the copy (the unlinked-receipt guard compares brands only).
func TestCrossDuplicateBankDebit(t *testing.T) {
	on := day(2025, 7, 17)
	doc := vatDoc("invoice", "Hoster Online GmbH", "11.90", "1.90", "EUR", on, item("Cloud server", "10.00"))
	o := outflow("HOSTER", "-11.90", day(2025, 7, 22))
	o.CategoryKey = "subscriptions.software"
	ds := groupPurchases(groupInput{Owner: ownerID, Docs: []DocumentPurchase{doc}, Outflows: []Outflow{o}})
	if len(ds) != 2 {
		t.Fatalf("%d purchases", len(ds))
	}
	for _, d := range ds {
		isDebit := d.Purchase.LineSource == lineSourceTransaction
		dup := hasFlag(d.Purchase, FlagPossibleDuplicate)
		if isDebit != dup {
			t.Errorf("%s flagged %v (status %s)", d.Purchase.LineSource, dup, d.Purchase.Status)
		}
	}
}

func TestItemsCurrency(t *testing.T) {
	on := day(2025, 3, 26)
	if c, ok := itemsCurrency(fxTable(), dec("50"), dec("48.10"), "EUR", on); !ok || c != "USD" {
		t.Errorf("USD items on an EUR charge: %s %v", c, ok)
	}
	for _, total := range []string{"50.40", "40.00", "49.90"} {
		if _, ok := itemsCurrency(fxTable(), dec("50"), dec(total), "EUR", on); ok {
			t.Errorf("total %s taken as a USD conversion", total)
		}
	}
	// Net prices with 19 % VAT below them (50.00 net, 59.50 paid) match GBP items at 0.84 per euro:
	// items adding up to less than the total are never rescaled up on a guess.
	gbp := fxport.NewTable(map[string][]fxport.Quote{"GBP": {{Day: on, PerEUR: dec("0.8400")}}})
	if c, ok := itemsCurrency(gbp, dec("50"), dec("59.50"), "EUR", on); ok {
		t.Errorf("net price list taken as %s items", c)
	}
	got := rescaleItems([]PurchaseItem{item("a", "30"), item("b", "20")}, dec("50"), dec("48.10"))
	if !got[0].Amount.Equal(dec("28.86")) || !got[1].Amount.Equal(dec("19.24")) {
		t.Errorf("rescaled %s %s", got[0].Amount, got[1].Amount)
	}
}

// storedDup is a stored purchase with one line for the read side.
func storedDup(merchant, role, kind, amount string, on time.Time, d LineDecision, dup bool) Purchase {
	amt := dec(amount)
	p := Purchase{ID: uuid.New(), OwnerID: ownerID, Visibility: scope.Private, Year: on.Year(), Merchant: merchant,
		MerchantNorm: normMerchant(merchant), PaidOn: on, AmountOrig: amt, Currency: "EUR", AmountEUR: &amt,
		Status: PurchasePaid, LineSource: lineSourceWhole,
		Members: []PurchaseMember{{SubjectKind: kind, SubjectID: uuid.New(), Role: role}},
		Lines: []PurchaseLine{{ID: uuid.New(), OwnerID: ownerID, LineNo: 0, Description: "Plan", AmountOrig: &amt,
			AmountEUR: &amt, Decision: d, Class: LineClass{Category: LineArbeitsmittel, Subcategory: "software_cloud"},
			Visibility: scope.Private}}}
	if kind == memberDocument {
		p.Lines[0].VATRate = ptr(dec("0.19"))
	}
	if dup {
		p.Flags = []string{FlagPossibleDuplicate}
	}
	return p
}

// TestDuplicateGroupsAndAcceptedFinding: the read side finds the purchase kept for each copy,
// blocks bulk accepts of copies and of a kept purchase already accepted in a copy, and R019 lists a
// payment accepted twice.
func TestDuplicateGroupsAndAcceptedFinding(t *testing.T) {
	on := day(2025, 3, 18)
	kept := storedDup("Hoster Online GmbH", roleDocument, memberDocument, "11.90", on, DecisionPending, false)
	inv := storedDup("Hoster", roleInvoice, memberExtraction, "11.90", day(2025, 3, 19), DecisionAccepted, true)
	rec := storedDup("Hoster", roleReceipt, memberExtraction, "11.90", day(2025, 3, 25), DecisionPending, true)
	other := storedDup("Hoster", roleReceipt, memberExtraction, "11.90", day(2025, 5, 19), DecisionAccepted, false)
	ps := []Purchase{kept, inv, rec, other}
	groups := duplicateGroups(ps)
	if g := groups[inv.ID]; g == nil || g.Kept.ID != kept.ID || len(g.Copies) != 2 {
		t.Fatalf("group %+v", g)
	}
	if groups[other.ID] != nil {
		t.Error("another month's receipt joined the group")
	}
	if !dupBulkBlocked(groups, rec) || !dupBulkBlocked(groups, kept) || dupBulkBlocked(groups, other) {
		t.Error("blocked: copies and the kept purchase of an accepted copy, nothing else")
	}
	v := lineDupOf(groups, &ps[2])
	if v.Of == nil || *v.Of != kept.Lines[0].ID || !v.Blocked {
		t.Errorf("copy view %+v", v)
	}
	if kv := lineDupOf(groups, &ps[0]); len(kv.Copies) != 2 || kv.Of != nil {
		t.Errorf("kept view %+v", kv)
	}
	// One accepted copy: no finding. The kept one accepted too: the payment counts twice.
	c := &RuleContext{Snapshot: Snapshot{Year: Year{Year: 2025}}, dupGroups: groups}
	if f := acceptedDuplicates(c); len(f) != 0 {
		t.Errorf("one accepted copy is no double count: %+v", f)
	}
	ps[0].Lines[0].Decision = DecisionAccepted
	c.dupGroups = duplicateGroups(ps)
	f := acceptedDuplicates(c)
	if len(f) != 1 || f[0].Variant != "accepted_duplicate" || f[0].Params["count"] != "2" || f[0].Severity != SevWarn {
		t.Fatalf("finding %+v", f)
	}
	if len(f[0].Cites) != 2 || !f[0].Private {
		t.Errorf("cites %d private %v", len(f[0].Cites), f[0].Private)
	}
	if _, ok := findingTexts["R019.accepted_duplicate"]; !ok {
		t.Error("no text")
	}
}

// TestDupBrand: PayPal and www. wrappers and product aliases name the vendor.
func TestDupBrand(t *testing.T) {
	for in, want := range map[string]string{"paypal-code-host-inc": "code", "claude.ai": "anthropic", "anthropic-pbc": "anthropic",
		"www.shop.de": "shop", "paypal": "", "?": ""} {
		if got, _ := dupBrand(in); got != want {
			t.Errorf("%s → %q, want %q", in, got, want)
		}
	}
	if _, wrapped := dupBrand("paypal-code-host-inc"); !wrapped {
		t.Error("PayPal wrapper not seen")
	}
	if !slices.Contains(itemCurrencies, "USD") || decimal.NewFromInt(1).LessThan(dupFXSpread) {
		t.Error("constants")
	}
}

// TestCrossDuplicatesForeignRefScheme: the vendor's receipt (its own receipt number, with the
// PDFs) and the payment service's mail for the same charge (the service's reference, the product
// domain as merchant) are one payment; two order numbers of one scheme still keep purchases apart.
func TestCrossDuplicatesForeignRefScheme(t *testing.T) {
	on := day(2025, 9, 10)
	doc := vatDoc("receipt", "Anthropic, PBC", "47.60", "7.60", "EUR", on, item("Team plan", "40.00"))
	rec := mailP("receipt", "Anthropic, PBC", "2101-3344-5566", "47.60", on, item("Team plan", "40.00"))
	rec.DocumentIDs = []uuid.UUID{doc.ID}
	inv := mailP("invoice", "Claude.ai", "7QXK2M4P", "47.60", on, item("Subscription", "47.60"))
	inv.PaymentHint = "klarna"
	paid := mailP("receipt", "Claude.ai", "7QXK2M4P", "47.60", on)
	next := mailP("invoice", "Claude.ai", "9RTZ5W2L", "47.60", day(2025, 10, 10), item("Subscription", "47.60"))
	ds := groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{rec, inv, paid, next}, Docs: []DocumentPurchase{doc}})
	got := flagged(ds)
	want := map[string]bool{"Anthropic, PBC|2025-09-10|47.6": false, "Claude.ai|2025-09-10|47.6": true,
		"Claude.ai|2025-10-10|47.6": false}
	for k, v := range want {
		if f, ok := got[k]; !ok || f != v {
			t.Errorf("%s flagged %v (present %v), want %v (all %v)", k, f, ok, v, got)
		}
	}
	if !dupRefsConflict([]string{"2101-3344-5566"}, []string{"2101-3344-7788"}) ||
		dupRefsConflict([]string{"2101-3344-5566"}, []string{"7QXK2M4P"}) || dupRefsConflict(nil, []string{"A-1"}) {
		t.Error("ref schemes")
	}
}

// TestCrossDuplicateLooseBankDebit: a debit whose booking text starts with something else than
// the vendor (a mandate word, the legal name) next to the vendor's invoice of the same amount:
// a shared vendor token within three days links them; an unrelated merchant, another amount or a
// later debit does not.
func TestCrossDuplicateLooseBankDebit(t *testing.T) {
	on := day(2025, 7, 17)
	doc := func() DocumentPurchase {
		return vatDoc("invoice", "Nimbus Labs, Inc.", "29.75", "4.75", "EUR", on, item("Cloud plan", "25.00"))
	}
	debit := func(name, amount string, at time.Time) Outflow {
		o := outflow(name, amount, at)
		o.CategoryKey = "subscriptions.software"
		return o
	}
	cases := []struct {
		name string
		o    Outflow
		dup  bool
	}{
		{"shared token", debit("SEPA Nimbus Labs", "-29.75", day(2025, 7, 19)), true},
		{"unrelated merchant", debit("Bakery Sonne", "-29.75", on), false},
		{"other amount", debit("SEPA Nimbus Labs", "-30.75", on), false},
		{"outside the loose window", debit("SEPA Nimbus Labs", "-29.75", day(2025, 7, 22)), false},
	}
	for _, c := range cases {
		ds := groupPurchases(groupInput{Owner: ownerID, Docs: []DocumentPurchase{doc()}, Outflows: []Outflow{c.o}})
		if len(ds) != 2 {
			t.Fatalf("%s: %d purchases", c.name, len(ds))
		}
		for _, d := range ds {
			isDebit := d.Purchase.LineSource == lineSourceTransaction
			if hasFlag(d.Purchase, FlagPossibleDuplicate) != (isDebit && c.dup) {
				t.Errorf("%s: %s (%s) flagged %v", c.name, d.Purchase.Merchant, d.Purchase.MerchantNorm,
					hasFlag(d.Purchase, FlagPossibleDuplicate))
			}
		}
	}
	// Two papers of different spellings without a debit stay apart under the loose rule.
	a := mailP("receipt", "Nimbus Labs", "", "29.75", on)
	b := mailP("invoice", "Get Nimbus", "", "29.75", on)
	for _, d := range groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{a, b}}) {
		if hasFlag(d.Purchase, FlagPossibleDuplicate) {
			t.Errorf("papers only: %s flagged", d.Purchase.Merchant)
		}
	}
}

// TestDupTokens: legal forms, channels and short tokens are no vendor tokens; aliases apply.
func TestDupTokens(t *testing.T) {
	for in, want := range map[string][]string{"sepa-nimbus-labs": {"nimbus", "labs"}, "claude.ai": {"anthropic"},
		"anthropic-pbc": {"anthropic"}, "klarna-claude.ai": {"anthropic"}, "nimbus-labs-gmbh": {"nimbus", "labs"},
		"paypal": nil} {
		if got := dupTokens(in); !slices.Equal(got, want) {
			t.Errorf("%s → %v, want %v", in, got, want)
		}
	}
}
