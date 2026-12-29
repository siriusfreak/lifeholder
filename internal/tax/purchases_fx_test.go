package tax

import (
	"slices"
	"testing"
	"time"

	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	"github.com/siriusfreak/lifeholder/internal/taxpurchases"
)

// fxTable is a small ECB table: USD with a holiday (1 Jan) and a weekend gap, CZK, JPY; RUB stops
// in 2022 like the real feed.
func fxTable() fxport.Table {
	q := func(y int, m time.Month, d int, per string) fxport.Quote {
		return fxport.Quote{Day: day(y, m, d), PerEUR: dec(per)}
	}
	return fxport.NewTable(map[string][]fxport.Quote{
		"USD": {q(2024, 12, 31, "1.0389"), q(2025, 1, 2, "1.0321"), q(2025, 2, 28, "1.0411"), q(2025, 3, 26, "1.0788"),
			q(2025, 4, 1, "1.0788"), q(2025, 6, 6, "1.1395"), q(2025, 6, 9, "1.1410")},
		"CZK": {q(2025, 5, 22, "24.960")},
		"JPY": {q(2025, 3, 26, "162.50")},
		"RUB": {q(2022, 3, 1, "117.2850")},
	})
}

func foreignReceipt(merchant, total, ccy string, on time.Time) MailPurchase {
	r := mailP("receipt", merchant, "", total, on, item("Plan", total))
	r.Currency = ccy
	return r
}

// TestConvertECBDays: the invoice day's fixing, else the last earlier business day (a TARGET
// holiday, a weekend), never one older than fxMaxGap, never for a currency without quotes.
func TestConvertECBDays(t *testing.T) {
	tbl := fxTable()
	cases := []struct {
		name, amount, ccy string
		on                time.Time
		eur, rateDay      string // "" = not converted
	}{
		{"own fixing", "19.99", "USD", day(2025, 2, 28), "19.20", "2025-02-28"},
		{"new year holiday uses 31 Dec", "5.00", "USD", day(2025, 1, 1), "4.81", "2024-12-31"},
		{"saturday uses friday", "7.50", "USD", day(2025, 6, 7), "6.58", "2025-06-06"},
		{"tiny amount counts", "0.01", "USD", day(2025, 4, 1), "0.01", "2025-04-01"},
		{"tiny below a cent floors at a cent", "1", "JPY", day(2025, 3, 26), "0.01", "2025-03-26"},
		{"zero stays zero", "0.00", "USD", day(2025, 4, 1), "0.00", "2025-04-01"},
		{"stale fixing", "10.00", "USD", day(2025, 5, 20), "", ""},
		{"ecb stopped quoting", "500.00", "RUB", day(2025, 8, 23), "", ""},
		{"unknown currency", "10.00", "XYZ", day(2025, 3, 26), "", ""},
		{"before the first quote", "10.00", "CZK", day(2025, 5, 21), "", ""},
	}
	for _, c := range cases {
		eur, q, ok := convertECB(tbl, dec(c.amount), c.ccy, c.on)
		if c.eur == "" {
			if ok {
				t.Errorf("%s: converted to %s at %v", c.name, eur, q)
			}
			continue
		}
		if !ok || !eur.Equal(dec(c.eur)) || q.Day.Format(time.DateOnly) != c.rateDay {
			t.Errorf("%s: %s %v %v, want %s on %s", c.name, eur, q, ok, c.eur, c.rateDay)
		}
	}
	if _, _, ok := convertECB(fxport.Table{}, dec("10"), "USD", day(2025, 3, 26)); ok {
		t.Error("an empty table converts nothing")
	}
	if _, _, ok := convertECB(tbl, dec("10"), "EUR", day(2025, 3, 26)); ok {
		t.Error("EUR is not an ECB conversion")
	}
}

// TestGroupForeignCurrencies: several currencies in one refresh, each at its own day's fixing,
// stored with the rate and its day; without a fixing the purchase waits (needs_fx, R019 «fx»).
func TestGroupForeignCurrencies(t *testing.T) {
	gh := foreignReceipt("Code Host", "50.00", "USD", day(2025, 3, 26))
	do := foreignReceipt("Cloud VM", "0.03", "USD", day(2025, 1, 1))
	cz := foreignReceipt("Shop CZ", "250.00", "CZK", day(2025, 5, 22))
	ru := foreignReceipt("Shop RU", "500.00", "RUB", day(2025, 8, 23))
	in := groupInput{Owner: ownerID, Mail: []MailPurchase{gh, do, cz, ru}, FX: fxTable()}
	got := map[string]purchaseDraft{}
	for _, d := range groupPurchases(in) {
		got[d.Purchase.Merchant] = d
	}
	want := map[string]struct{ eur, rate, rateDay string }{
		"Code Host": {"46.35", "1.0788", "2025-03-26"},
		"Cloud VM":  {"0.03", "1.0389", "2024-12-31"},
		"Shop CZ":   {"10.02", "24.96", "2025-05-22"},
	}
	for m, w := range want {
		d, ok := got[m]
		p := d.Purchase
		if !ok || p.AmountEUR == nil || !p.AmountEUR.Equal(dec(w.eur)) || p.FXSource != fxSourceECB ||
			!p.FXRate.Equal(dec(w.rate)) || p.FXRateDay == nil || p.FXRateDay.Format(time.DateOnly) != w.rateDay {
			t.Errorf("%s: %+v", m, p)
			continue
		}
		if hasFlag(p, FlagNeedsFX) || d.Lines[0].Line.AmountEUR == nil || !d.Lines[0].Line.AmountEUR.Equal(dec(w.eur)) {
			t.Errorf("%s: flags %v line %v", m, p.Flags, d.Lines[0].Line.AmountEUR)
		}
		if taxpurchases.FXRateArg(p) == nil || taxpurchases.FXDayArg(p) == nil {
			t.Errorf("%s: the fixing is not stored", m)
		}
	}
	if p := got["Shop RU"].Purchase; p.AmountEUR != nil || !hasFlag(p, FlagNeedsFX) || p.FXSource != "" || p.FXRateDay != nil {
		t.Errorf("RUB without a rate must wait: %+v", p)
	}
	// The fixing is part of the fingerprint: a corrected rate rewrites the purchase.
	other := fxport.NewTable(map[string][]fxport.Quote{"USD": {{Day: day(2025, 3, 26), PerEUR: dec("1.0800")}}})
	again := only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{gh}, FX: other}))
	if again.Purchase.Fingerprint == got["Code Host"].Purchase.Fingerprint {
		t.Error("another fixing must change the fingerprint")
	}
}

// TestGroupEURBookingBeatsRate: an EUR booking linked as the payment (a card or PayPal charge)
// gives the EUR amount even when a fixing exists, and nothing of the rate is kept.
func TestGroupEURBookingBeatsRate(t *testing.T) {
	r := foreignReceipt("AI Lab", "19.99", "USD", day(2025, 2, 28))
	o := outflow("AI Lab", "-19.40", day(2025, 3, 3))
	o.AccountKind = AccountCard
	d := only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{r}, Outflows: []Outflow{o},
		Links: []paymentLink{link(r, o)}, FX: fxTable()}))
	p := d.Purchase
	if p.AmountEUR == nil || !p.AmountEUR.Equal(dec("19.40")) || p.FXSource != "booking" || taxpurchases.FXRateArg(p) != nil || taxpurchases.FXDayArg(p) != nil {
		t.Errorf("booking must win: %+v", p)
	}
	// A USD booking (a USD card) is no EUR amount: the rate of the payment day converts.
	o.Currency, o.Amount = "USD", dec("-19.99")
	d = only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{r}, Outflows: []Outflow{o},
		Links: []paymentLink{link(r, o)}, FX: fxTable()}))
	if d.Purchase.FXSource != fxSourceECB || d.Purchase.FXRateDay == nil {
		t.Errorf("USD booking converts at the rate: %+v", d.Purchase)
	}
}

func TestPurchaseCurrencies(t *testing.T) {
	in := groupInput{Mail: []MailPurchase{foreignReceipt("a", "1", "usd", day(2025, 1, 2)), mailP("receipt", "b", "", "1", day(2025, 1, 2))},
		Docs:     []DocumentPurchase{{Currency: "CZK"}, {Currency: ""}},
		Outflows: []Outflow{{Currency: "USD"}, {Currency: "EUR"}}}
	got := purchaseCurrencies(in)
	// With receipts or documents the item currencies (§9.83) are read too.
	if !slices.Equal(got, []string{"CHF", "CZK", "GBP", "USD"}) {
		t.Errorf("currencies %v", got)
	}
	if got := purchaseCurrencies(groupInput{Outflows: in.Outflows}); !slices.Equal(got, []string{"USD"}) {
		t.Errorf("bookings only: %v", got)
	}
}

// TestGroupForeignDocNextToEURBooking: a USD invoice without a payment and an unlinked EUR booking
// of its converted amount (plus a card markup) are one purchase and its possible duplicate, never
// two counted purchases.
func TestGroupForeignDocNextToEURBooking(t *testing.T) {
	inv := foreignReceipt("Code Host", "100.00", "USD", day(2025, 3, 26)) // 92.70 EUR at 1.0788
	o := outflow("Code Host", "-94.10", day(2025, 3, 27))                 // +1.5 % markup
	o.CategoryKey = ""
	ds := groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{inv}, Outflows: []Outflow{o}, FX: fxTable()})
	if len(ds) != 2 {
		t.Fatalf("%d drafts, want the invoice and its guarded booking", len(ds))
	}
	counted := 0
	for _, d := range ds {
		if d.Purchase.LineSource == lineSourceTransaction {
			if d.Purchase.Status != PurchasePossibleDuplicate || !hasFlag(d.Purchase, FlagPossibleDuplicate) {
				t.Errorf("booking next to the USD invoice: %s %v", d.Purchase.Status, d.Purchase.Flags)
			}
			continue
		}
		counted++
		if d.Purchase.AmountEUR == nil || !d.Purchase.AmountEUR.Equal(dec("92.70")) {
			t.Errorf("invoice EUR %v", d.Purchase.AmountEUR)
		}
	}
	if counted != 1 {
		t.Errorf("%d counted purchases", counted)
	}
	// A booking far off the converted amount is another purchase.
	o.Amount = dec("-120.00")
	for _, d := range groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{inv}, Outflows: []Outflow{o}, FX: fxTable()}) {
		if d.Purchase.LineSource == lineSourceTransaction && d.Purchase.Status == PurchasePossibleDuplicate {
			t.Error("a 120 EUR booking is no duplicate of a 92.70 EUR invoice")
		}
	}
}

// TestGroupForeignRefundMail: a USD refund mail on a USD purchase is subtracted in EUR, so a partial
// refund stays partial.
func TestGroupForeignRefundMail(t *testing.T) {
	r := mailP("receipt", "Code Host", "INV-9", "100.00", day(2025, 3, 26), item("Plan", "100.00"))
	r.Currency = "USD"
	back := mailP("receipt", "Code Host", "INV-9", "-10.00", day(2025, 3, 26), item("Refund", "-10.00"))
	back.Currency = "USD"
	d := only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{r, back}, FX: fxTable()}))
	p := d.Purchase
	if p.AmountEUR == nil || !p.AmountEUR.Equal(dec("92.70")) || !p.RefundedEUR.Equal(dec("9.27")) || p.Status == PurchaseRefunded {
		t.Errorf("partial USD refund: eur %v refunded %s status %s", p.AmountEUR, p.RefundedEUR, p.Status)
	}
	// 95 USD back is still partial (88.06 of 92.70 EUR), not a full refund.
	back.Total, back.Items = ptr(dec("-95.00")), []PurchaseItem{item("Refund", "-95.00")}
	p = only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{r, back}, FX: fxTable()})).Purchase
	if !p.RefundedEUR.Equal(dec("88.06")) || p.Status == PurchaseRefunded || hasFlag(p, "refunded") {
		t.Errorf("95 USD refund: refunded %s status %s flags %v", p.RefundedEUR, p.Status, p.Flags)
	}
	// Without a fixing for the refund day the purchase's own rate converts it.
	back.Date = dp(day(2025, 5, 20))
	back.Total, back.Items = ptr(dec("-10.00")), []PurchaseItem{item("Refund", "-10.00")}
	p = only(t, groupPurchases(groupInput{Owner: ownerID, Mail: []MailPurchase{r, back}, FX: fxTable()})).Purchase
	if !p.RefundedEUR.Equal(dec("9.27")) {
		t.Errorf("refund at the purchase's rate: %s", p.RefundedEUR)
	}
}
