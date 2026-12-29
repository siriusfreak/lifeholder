package fees

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func dec(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func day(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return t
}

func dp(s string) *time.Time {
	t := day(s)
	return &t
}

func booking(name, purpose, amount string) finport.FeeBooking {
	return finport.FeeBooking{ID: uuid.New(), AccountKind: "checking", BookingDate: day("2026-10-01"), Amount: dec(amount),
		Currency: "EUR", Name: name, Purpose: purpose}
}

func TestClassify(t *testing.T) {
	card := booking("AMERICAN EXPRESS", "Jahresgebühr Gold Card", "-144.00")
	card.AccountKind = "card"
	amexMember := booking("Mitgliedsbeitrag", "American Express Membership Rewards", "-30.00")
	member := booking("ADAC e.V.", "Mitgliedsbeitrag 2026", "-54.00") // a club, not a card
	paypalFee := booking("PayPal Europe", "Gebühr für Zahlung 1,49", "-1.49")
	paypalFee.AccountKind = "wallet"
	code805 := booking("Sparkasse Berlin", "Abschluss", "-7.95")
	code805.BankTxCode = "NMSC+805+000"
	category := booking("Bank", "Sonstiges", "-3.00")
	category.CategoryKey = "fees.bank"
	otherFee := booking("Bürgeramt", "Gebühr Reisepass", "-70.00")
	otherFee.CategoryKey = "fees"
	sep := booking("Sparkasse", "Auslandseinsatzentgelt 1,75 % von 25,00 USD", "-0.40")
	sep.Foreign = &finport.ForeignAmount{Amount: dec("25"), Currency: "USD"}
	purchase := booking("STARBUCKS LONDON", "4,50 GBP inkl. Auslandseinsatzentgelt", "-5.40")
	purchase.Foreign = &finport.ForeignAmount{Amount: dec("4.5"), Currency: "GBP"}
	tests := []struct {
		name   string
		b      finport.FeeBooking
		kind   string
		amount string
	}{
		{"Kontoführung keyword", booking("Sparkasse", "Entgelt Kontoführung 10/2026", "-5.95"), KindAccount, "5.95"},
		{"Rechnungsabschluss", booking("", "Rechnungsabschluss Buchungsposten", "-2.40"), KindAccount, "2.40"},
		{"GVC 805", code805, KindAccount, "7.95"},
		{"category fees.bank", category, KindAccount, "3.00"},
		{"other fee category", otherFee, KindOther, "70.00"},
		{"card annual fee", card, KindCard, "144.00"},
		{"amex membership", amexMember, KindCard, "30.00"},
		{"club membership is no fee", member, "", ""},
		{"separate AEE", booking("Sparkasse", "Auslandseinsatzentgelt Kartenzahlung", "-0.88"), KindFX, "0.88"},
		{"separate AEE naming the foreign amount", sep, KindFX, "0.40"},
		{"converted purchase is no separate fee", purchase, "", ""},
		{"ATM fee embedded", booking("Geldautomat Fremdbank", "Bargeldauszahlung 100,00 Entgelt 4,95 EUR", "-104.95"), KindATM, "4.95"},
		{"ATM fee booking", booking("Sparkasse", "Entgelt Bargeldauszahlung Fremdautomat", "-5.00"), KindATM, "5.00"},
		{"plain withdrawal", booking("GA NR 1234", "Bargeldauszahlung", "-100.00"), "", ""},
		{"Rücklastschrift fee", booking("Vodafone", "Rücklastschrift Gebühr 3,00", "-42.99"), KindReturnDebit, "3.00"},
		{"Rücklastschrift small", booking("Sparkasse", "Entgelt Rücklastschrift", "-3.00"), KindReturnDebit, "3.00"},
		{"Rücklastschrift re-debit without fee", booking("Vodafone", "Rücklastschrift Wiederholung", "-39.99"), "", ""},
		{"Mahngebühr booking", booking("Stadtwerke", "Mahngebühr", "-5.00"), KindDunning, "5.00"},
		{"Mahngebühr embedded", booking("Stadtwerke", "Rechnung 4711 inkl. Mahngebühren 2,50", "-80.50"), KindDunning, "2.50"},
		{"dunning claim paid", booking("Inkasso GmbH", "Inkassokosten Az 99", "-180.00"), "", ""},
		{"PayPal fee", paypalFee, KindPayment, "1.49"},
		{"Klarna fee", booking("Klarna", "Gebühr Rechnungskauf", "-1.95"), KindPayment, "1.95"},
		{"Klarna purchase", booking("Klarna", "Zalando Bestellung", "-89.95"), "", ""},
		{"ordinary payment", booking("REWE", "Kartenzahlung", "-25.00"), "", ""},
		// Regression: a merchant's fee or cost paid through PayPal/Klarna is a purchase.
		{"parking via PayPal", booking("PayPal Europe", "EasyPark GmbH Parkgebühren", "-6.40"), "", ""},
		{"Klarna order with shipping", booking("Klarna", "Bestellung 123 inkl. Versandkosten 4,95", "-39.90"), "", ""},
		{"PayPal Transaktionsgebühr", booking("PayPal Europe", "Transaktionsgebühr 0,35", "-0.35"), KindPayment, "0.35"},
		// Regression: «Grundpreis» alone is a utility's base price, not Kontoführung.
		{"utility Grundpreis", booking("Vattenfall", "Abschlag 11/2026 Strom Grundpreis", "-58.00"), "", ""},
		{"Grundpreis Girokonto", booking("Commerzbank", "Grundpreis für das Girokonto 11/2026", "-4.90"), KindAccount, "4.90"},
		{"credit is never a fee", booking("Sparkasse", "Erstattung Kontoführung", "5.95"), "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f, ok := classify(tc.b)
			if tc.kind == "" {
				if ok {
					t.Fatalf("found %+v", f)
				}
				return
			}
			if !ok || f.Kind != tc.kind || !f.Amount.Equal(dec(tc.amount)) {
				t.Fatalf("got %+v %v, want %s %s", f, ok, tc.kind, tc.amount)
			}
		})
	}
}

func TestFXFees(t *testing.T) {
	rates := map[string]decimal.Decimal{"2026-10-02": dec("1.1000")} // Friday
	b := booking("SHOP NYC", "", "-92.50")
	b.ValueDate = dp("2026-10-04") // Sunday: Friday's fixing stands in
	b.Foreign = &finport.ForeignAmount{Amount: dec("100"), Currency: "USD", Rate: dec("1.0811")}
	res := fxFees(b, rates, decimal.Zero)
	// fair = 100 / 1.1 = 90.9091; markup = 92.50 − 90.9091 = 1.59 (1.75 %)
	if !res.Checked || !res.Markup.Equal(dec("1.59")) || res.Check == nil || !res.Check.ECBDay.Equal(day("2026-10-02")) ||
		!res.Check.BankRate.Equal(dec("1.0811")) {
		t.Fatalf("markup %+v %+v", res, res.Check)
	}

	// The printed fee is the explicit part; the rest is checked against the ECB rate.
	b.Foreign.Fee = dec("1.59")
	res = fxFees(b, rates, decimal.Zero)
	if !res.Explicit.Equal(dec("1.59")) || res.Markup.Sign() != 0 || !res.Checked {
		t.Fatalf("explicit %+v", res)
	}

	// No rate within the lookback: not judged.
	b.ValueDate = dp("2026-10-20")
	if res := fxFees(b, rates, decimal.Zero); res.Checked || res.Markup.Sign() != 0 {
		t.Fatalf("no rate %+v", res)
	}

	// Amounts that do not belong together (a tip, a partial capture) are no markup.
	b.ValueDate = dp("2026-10-02")
	b.Foreign = &finport.ForeignAmount{Amount: dec("50"), Currency: "USD"}
	if res := fxFees(b, rates, decimal.Zero); res.Checked {
		t.Fatalf("mismatch %+v", res)
	}

	// At (or below) the ECB rate: checked, no markup.
	b.Amount = dec("-45.40")
	if res := fxFees(b, rates, decimal.Zero); !res.Checked || res.Markup.Sign() != 0 {
		t.Fatalf("fair %+v", res)
	}
}

func TestChargesAndSurcharge(t *testing.T) {
	if n := chargesBetween("monthly", day("2026-03-15"), day("2026-11-21")); n != 9 {
		t.Fatalf("monthly %d", n)
	}
	if n := chargesBetween("monthly", day("2026-03-25"), day("2026-11-21")); n != 8 {
		t.Fatalf("monthly before the day %d", n)
	}
	if n := chargesBetween("quarterly", day("2026-01-01"), day("2026-11-21")); n != 4 {
		t.Fatalf("quarterly %d", n)
	}
	if n := chargesBetween("yearly", day("2026-01-01"), day("2026-11-21")); n != 1 {
		t.Fatalf("yearly %d", n)
	}
	if n := chargesBetween("weekly", day("2026-11-01"), day("2026-11-21")); n != 3 {
		t.Fatalf("weekly %d", n)
	}
	// 12 × 21 € = 252 € a year with a 5 % surcharge inside: 252 × 0.05 / 1.05 = 12.00.
	if s, ok := instalmentSurcharge("monthly", dec("21")); !ok || !s.Equal(dec("12")) {
		t.Fatalf("surcharge %s %v", s, ok)
	}
	if _, ok := instalmentSurcharge("yearly", dec("250")); ok {
		t.Fatal("yearly has no Ratenzuschlag")
	}
	if !insurance("insurance.car", "Kfz HUK") || insurance("insurance.health", "Debeka") || insurance("telecom.mobile", "o2") {
		t.Fatal("insurance categories")
	}
	// Regression: subscriptions keep one flat «insurance» category (TK, AOK … are detected as
	// «insurance»), so health insurers are told apart by name and get no Ratenzuschlag.
	for _, name := range []string{"TK", "Techniker Krankenkasse", "AOK Nordost", "BARMER", "DAK-Gesundheit", "Audi BKK",
		"IKK classic", "Debeka Krankenversicherung", "Allianz Private Krankenversicherung", "Pflegeversicherung"} {
		if insurance("insurance", name) {
			t.Errorf("%s: health insurance has no Ratenzuschlag", name)
		}
	}
	for _, name := range []string{"HUK-Coburg Kfz", "Allianz Haftpflicht", "Hausrat Getsafe", "ERGO Rechtsschutz"} {
		if !insurance("insurance", name) {
			t.Errorf("%s: a private insurance", name)
		}
	}
}

func TestBuildHints(t *testing.T) {
	owner := uuid.New()
	giro := "account:" + uuid.New().String()
	joint := "account:" + uuid.New().String()
	wallet := "account:" + uuid.New().String()
	sub := "subscription:" + uuid.New().String()
	it := func(kind, acct, amount string, vis scope.Visibility) Item {
		return Item{OwnerID: owner, Kind: kind, AccountKey: acct, AccountLabel: acct[:12], Amount: dec(amount), Visibility: vis}
	}
	items := []Item{
		it(KindAccount, giro, "5.95", scope.Private), it(KindAccount, giro, "5.95", scope.Private),
		it(KindAccount, giro, "5.95", scope.Private), it(KindAccount, giro, "5.95", scope.Private),
		it(KindFXMarkup, joint, "1.60", scope.Household), it(KindFX, joint, "2.40", scope.Household),
		it(KindATM, giro, "1.00", scope.Private), // below the minimum
		it(KindPriceRise, sub, "8.00", scope.Private),
		it(KindReturnDebit, giro, "3.00", scope.Private),
	}
	dismissed := it(KindCard, giro, "99.00", scope.Private)
	dismissed.Dismissed = true
	items = append(items, dismissed)
	hs := buildHints(items, hintInput{AccountKinds: map[string]string{giro: "checking", joint: "card"},
		YearlyExtra:  map[string]decimal.Decimal{sub: dec("24")},
		Alternatives: []altCard{{Key: wallet, Label: "Beispiel Wallet", Shared: false}, {Key: "account:x", Label: "Joint Visa", Shared: true}}})
	byCode := map[string]Hint{}
	for _, h := range hs {
		byCode[h.Code] = h
	}
	// Sorted by the yearly saving: the price rise (24 € a year from now on) before the account fees.
	if len(hs) != 4 || hs[0].Code != HintPriceRise || hs[1].Code != HintFreeAccount || !hs[1].Paid.Equal(dec("23.80")) ||
		hs[1].Count != 4 {
		t.Fatalf("hints %+v", hs)
	}
	if h := byCode[HintPriceRise]; !h.Saving.Equal(dec("24")) || !h.Paid.Equal(dec("8")) {
		t.Fatalf("price rise %+v", h)
	}
	// A household hint only names a shared alternative card.
	if h := byCode[HintFXCard]; h.Visibility != scope.Household || h.AltLabel != "Joint Visa" || !h.Paid.Equal(dec("4")) {
		t.Fatalf("fx %+v", h)
	}
	if _, ok := byCode[HintATM]; ok {
		t.Fatal("ATM below minimum")
	}
	if _, ok := byCode[HintCardFee]; ok {
		t.Fatal("dismissed item counted")
	}
	want := taskHints(hs)
	if len(want) != 2 || !want[HintFreeAccount+"|"+giro] || !want[HintPriceRise+"|"+sub] {
		t.Fatalf("task hints %v", want)
	}
	// A wallet's conversions are PayPal's.
	ph := buildHints([]Item{it(KindFXMarkup, wallet, "5", scope.Private)}, hintInput{AccountKinds: map[string]string{wallet: "wallet"}})
	if len(ph) != 1 || ph[0].Code != HintPayPalFX {
		t.Fatalf("paypal %+v", ph)
	}
}

func TestMoneyAndTexts(t *testing.T) {
	if got := money(dec("1234.5"), "ru"); got != "1 234,50 €" {
		t.Fatalf("ru %q", got)
	}
	if got := money(dec("71.4"), "en"); got != "€71.40" {
		t.Fatalf("en %q", got)
	}
	for _, code := range []string{HintFreeAccount, HintCardFee, HintFXCard, HintPayPalFX, HintATM, HintPayment, HintReturnDebit,
		HintDunning, HintBroker, HintPriceRise, HintPayYearly} {
		for _, loc := range []string{"ru", "en"} {
			title, notes := taskText(Hint{Code: code, AccountLabel: "Giro", Paid: dec("10"), Saving: dec("12")}, loc)
			if title == "" || notes == "" {
				t.Errorf("%s/%s: empty text", code, loc)
			}
		}
	}
	title, _ := taskText(Hint{Code: HintFXCard, AccountLabel: "Sparkasse", Paid: dec("74"), AltLabel: "Beispiel Wallet"}, "ru")
	if title != "Комиссии: 74,00 € за валюту (Sparkasse) — за границей платить картой Beispiel Wallet" {
		t.Fatalf("fx title %q", title)
	}
}

func TestSummarize(t *testing.T) {
	me := uuid.New()
	a1 := "account:" + uuid.New().String()
	items := []Item{
		{OwnerID: me, Kind: KindAccount, AccountKey: a1, AccountLabel: "Giro", Amount: dec("5.95"), Visibility: scope.Household},
		{OwnerID: me, Kind: KindFXMarkup, AccountKey: a1, AccountLabel: "Giro", Amount: dec("1.05"), Visibility: scope.Household},
		{OwnerID: me, Kind: KindDunning, AccountKey: "dunning", Amount: dec("12"), Claimed: true, Visibility: scope.Private},
		{OwnerID: me, Kind: KindInstalment, AccountKey: "subscription:x", Amount: dec("10"), Estimated: true, Visibility: scope.Private},
		{OwnerID: me, Kind: KindCard, AccountKey: a1, Amount: dec("50"), Dismissed: true, Visibility: scope.Household},
	}
	var o Overview
	summarize(&o, items)
	if !o.Total.Paid.Equal(dec("7")) || !o.Total.Claimed.Equal(dec("12")) || !o.Total.Estimated.Equal(dec("10")) || o.Total.Count != 4 {
		t.Fatalf("total %+v", o.Total)
	}
	if len(o.Categories) != 4 || o.Categories[0].Kind != KindAccount || !o.AccountFees {
		t.Fatalf("categories %+v", o.Categories)
	}
	if len(o.Accounts) != 3 || o.Accounts[0].Key != "dunning" || o.Accounts[0].Shared {
		t.Fatalf("accounts %+v", o.Accounts)
	}
	for _, a := range o.Accounts {
		if a.Key == a1 && (!a.Shared || len(a.Kinds) != 2 || !a.Paid.Equal(dec("7"))) {
			t.Fatalf("giro %+v", a)
		}
	}
}

// TestBookingFeesCountOnce: a fee printed inside a converted payment counts once (regression).
func TestBookingFeesCountOnce(t *testing.T) {
	rates := map[string]decimal.Decimal{"2026-10-01": dec("0.9375")}
	// ATM abroad: 100 CHF / 0.9375 = 106.67 fair; 112.00 − 4.95 Entgelt − 106.67 = 0.38 markup.
	atm := booking("Geldautomat Zürich", "Bargeldauszahlung Original 100,00 CHF Entgelt 4,95 EUR", "-112.00")
	atm.Foreign = &finport.ForeignAmount{Amount: dec("100"), Currency: "CHF"}
	_, fs := bookingFees(atm, rates)
	total := decimal.Zero
	for _, f := range fs {
		total = total.Add(f.Amount)
	}
	if len(fs) != 2 || fs[0].Kind != KindATM || !fs[0].Amount.Equal(dec("4.95")) || fs[1].Kind != KindFXMarkup ||
		!fs[1].Amount.Equal(dec("0.38")) || !total.Equal(dec("5.33")) {
		t.Fatalf("ATM abroad %+v", fs)
	}

	// PayPal conversion with its «Provision» printed: one conversion fee, not a payment fee as well.
	pp := booking("PayPal Europe", "Original 20,00 USD Provision 0,50", "-18.70")
	pp.AccountKind = "wallet"
	pp.Foreign = &finport.ForeignAmount{Amount: dec("20"), Currency: "USD", Fee: dec("0.50")}
	_, fs = bookingFees(pp, map[string]decimal.Decimal{"2026-10-01": dec("1.1")})
	var kinds []string
	total = decimal.Zero
	for _, f := range fs {
		kinds = append(kinds, f.Kind)
		total = total.Add(f.Amount)
	}
	if len(fs) == 0 || fs[0].Kind != KindFX || !fs[0].Amount.Equal(dec("0.50")) {
		t.Fatalf("PayPal conversion %v %+v", kinds, fs)
	}
	for _, f := range fs {
		if f.Kind == KindPayment {
			t.Fatalf("Provision counted twice %+v", fs)
		}
	}
}
