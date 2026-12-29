package mail

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/mail/port"
)

// Klarna's order mails in the layout of Gmail's plain-text part. Synthetic: invented shops,
// amounts, references, dates and links in the templates Klarna uses.

const klarnaFullFX = `Your payment of €111.00 was successful.

https://click.example.com/track/a1



Your payment is completed



Hi Anna! Your payment for Paypal *Musterladen was successful. Thanks for choosing
Klarna.



Full payment of €111.00 received!



View in Klarna app

[https://click.example.com/track/a2]

Summary



Paypal *Musterladen

--------------------------------------------------------------------------------

Klarna order reference

AB12CD34

--------------------------------------------------------------------------------

Order placed

March 3, 2026

--------------------------------------------------------------------------------

Payment method

**** 3000

--------------------------------------------------------------------------------

Paid

€111.00

--------------------------------------------------------------------------------

Left to pay

€0.00

--------------------------------------------------------------------------------

Payment option

Pay in 30 days



Order details

Order amount

US$120.00

--------------------------------------------------------------------------------

Exchange rate

US$1 = €0.9250

--------------------------------------------------------------------------------

Total

€111.00



View more details in the Klarna app
`

// The 2025 layout: label and value on one line; paid from the Klarna balance.
const klarnaFullBalance = `Your payment of €14.50 was successful.

https://click.example.com/track/b1

Thanks for your payment

Hi Anna! Your payment for Beispiel Software was successful.

Full payment of €14.50 received!

Summary

Beispiel Software

Order placed     February 14, 2025

Payment method    Klarna balance

Paid             €14.50

Left to pay      €0.00

Payment option   Pay in 30 days

Order details

Total   €14.50
`

// Part of an order paid from the balance, the rest from the bank: the payment is €4.20, «Paid» the
// order's whole €7.50.
const klarnaFullPartial = `Your payment of €4.20 was successful.

Your payment is completed

Hi Anna! Your payment for Muster Musik was successful.

Full payment of €7.50 received!

Summary

Muster Musik

Order placed     July 8, 2025

Payment method    **** 3000

Paid             €7.50

Left to pay      €0.00

Payment option   Pay in 30 days

Order details

Total   €7.50
`

const klarnaReceived2026 = `Your payment of €64.00 was successful.
<url>
Your payment is completed
Hi Anna! Your payment for Beispiel Studio was successful. Thanks for choosing
Klarna.
Full payment of €64.00 received!
Summary
Beispiel Studio
Klarna order reference
QW34ER56
Order date
14 April 2026
Payment method
Klarna balance
Paid
€64.00
Left to pay
€0.00
Payment option
Pay in 30 days
Order details
Total
€64.00
`

const klarnaInProgress = `Your €46.00 payment for Muster Verein will be charged within 2-3 business days.

Payment in progress

Hi Anna! Your payment for Muster Verein has been initiated.

Make sure you have sufficient balance to avoid a bank rejection fee.

€46.00 will be charged to your •••• 3000 bank account.

Summary

Muster Verein

Order placed     August 20, 2025

Payment method    **** 3000

Payment option   Pay in 30 days

Order details

Order amount    US$50.00
Exchange rate   US$1 = €0.9200

Total           €46.00
`

const klarnaInProgressDE = `Zahlung in Bearbeitung für Beispiel Versand

Zahlung in Bearbeitung

Hallo Anna. Deine Zahlung für Beispiel Versand wurde eingeleitet.

12,40 € werden von deinem Bankkonto •••• 000 abgebucht. Es kann bis zu 6
Werktage dauern, bis deine Bank die Zahlung verarbeitet hat.

Zusammenfassung

Beispiel Versand

Bestelldatum   02.09.2025
`

const klarnaInfo = `Your payment of €88.00 is due on October 15, 2025.

Payment information

Hi Anna! Muster Crowd has now processed your order.

Your payment of €88.00 is due on October 15, 2025.

Pay by bank transfer

RecipientKlarna Bank AB (publ)

IBANDE02120300000000202051

Payment reference1234567890123

Amount to pay€88.00

Summary

Muster Crowd

Klarna order reference   ZX98CV76

Order placed             September 15, 2025

Payment option           Pay in 30 days

Order details

Order amount    HK$800.00
Exchange rate   HK$1 = €0.1100

Total           €88.00
`

const klarnaInfoDE = `Deine Zahlung von 1.150,40 € ist am 01.04.2025 fällig.

Zahlungsinformation

Hallo Anna. Hier findest du Anweisungen, wie du deinen Einkauf bei Spielewelt
Eu100200300 bezahlen kannst.

Fälligkeitsdatum01.04.2025

Zu bezahlen1.150,40 €

Zusammenfassung

Spielewelt Eu100200300

Bestelldatum      25.02.2025

Zahlungsmethode   Später bezahlen

Bestelldetails

Purchase with Spielewelt EU100200300   1.150,40 €

Gesamtbetrag                           1.150,40 €
`

// A German full payment as Klarna's German template words it.
const klarnaFullDE = `Deine Zahlung von 389,90 € war erfolgreich.

Zahlung abgeschlossen

Hallo Anna! Deine Zahlung für Musterreisen war erfolgreich.

Zusammenfassung

Musterreisen

Klarna-Bestellnummer   LK45JH23

Bestellt am   11. November 2025

Zahlungsart   **** 3000

Bezahlt   389,90 €

Noch zu zahlen   0,00 €

Zahlungsoption   In 30 Tagen bezahlen

Gesamtbetrag   389,90 €
`

func dec(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func kday(s string) time.Time {
	d, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return d
}

func TestParseKlarna(t *testing.T) {
	mailDay := kday("2026-01-19")
	type want struct {
		kind, shop, amount, ref, ordered, method, option, digits string
		balance                                                  bool
		paid, left, total, orig, origCur                         string
	}
	for _, tc := range []struct {
		name, subject, body string
		want                want
	}{
		{"full payment, foreign currency", "We got your full Paypal *Musterladen payment", klarnaFullFX, want{kind: port.KlarnaFullPayment,
			shop: "Paypal *Musterladen", amount: "111.00", ref: "AB12CD34", ordered: "2026-03-03", method: "**** 3000", option: "Pay in 30 days",
			digits: "3000", paid: "111.00", left: "0", total: "111.00", orig: "120.00", origCur: "USD"}},
		{"full payment from the balance", "Full payment received for Beispiel Software", klarnaFullBalance, want{kind: port.KlarnaFullPayment,
			shop: "Beispiel Software", amount: "14.50", ordered: "2025-02-14", method: "Klarna balance", option: "Pay in 30 days", balance: true,
			paid: "14.50", left: "0", total: "14.50"}},
		{"partly from the balance: the payment, not the order", "We got your full Muster Musik payment", klarnaFullPartial,
			want{kind: port.KlarnaFullPayment, shop: "Muster Musik", amount: "4.20", ordered: "2025-07-08", method: "**** 3000",
				option: "Pay in 30 days", digits: "3000", paid: "7.50", left: "0", total: "7.50"}},
		{"2026 layout", "We received your payment for Beispiel Studio", klarnaReceived2026, want{kind: port.KlarnaFullPayment,
			shop: "Beispiel Studio", amount: "64.00", ref: "QW34ER56", ordered: "2026-04-14", method: "Klarna balance",
			option: "Pay in 30 days", balance: true, paid: "64.00", left: "0", total: "64.00"}},
		{"in progress", "Payment in progress for Muster Verein", klarnaInProgress, want{kind: port.KlarnaInProgress,
			shop: "Muster Verein", amount: "46.00", ordered: "2025-08-20", method: "**** 3000", option: "Pay in 30 days",
			digits: "3000", total: "46.00", orig: "50.00", origCur: "USD"}},
		{"in progress, German", "Zahlung in Bearbeitung für Beispiel Versand", klarnaInProgressDE, want{kind: port.KlarnaInProgress,
			shop: "Beispiel Versand", amount: "12.40", ordered: "2025-09-02", digits: "000"}},
		{"payment information", "Your payment information for Muster Crowd", klarnaInfo, want{kind: port.KlarnaPaymentInfo,
			shop: "Muster Crowd", amount: "88.00", ref: "ZX98CV76", ordered: "2025-09-15", option: "Pay in 30 days",
			total: "88.00", orig: "800.00", origCur: "HKD"}},
		{"payment information, German", "Deine Zahlungsinformationen für Spielewelt Eu100200300", klarnaInfoDE,
			want{kind: port.KlarnaPaymentInfo, shop: "Spielewelt Eu100200300", amount: "1150.40", ordered: "2025-02-25",
				option: "Später bezahlen", total: "1150.40"}},
		{"full payment, German", "Wir haben deine vollständige Zahlung erhalten", klarnaFullDE, want{kind: port.KlarnaFullPayment,
			shop: "Musterreisen", amount: "389.90", ref: "LK45JH23", ordered: "2025-11-11", method: "**** 3000",
			option: "In 30 Tagen bezahlen", digits: "3000", paid: "389.90", left: "0", total: "389.90"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ParseKlarna(tc.subject, tc.body, mailDay)
			if !ok {
				t.Fatal("not read")
			}
			w := tc.want
			str := func(d *time.Time) string {
				if d == nil {
					return ""
				}
				return d.Format(time.DateOnly)
			}
			num := func(d *decimal.Decimal) string {
				if d == nil {
					return ""
				}
				return d.String()
			}
			if got.Kind != w.kind || got.Shop != w.shop || !got.Amount.Equal(dec(w.amount)) || got.OrderRef != w.ref ||
				str(got.OrderedOn) != w.ordered || got.PaymentMethod != w.method || got.PaymentOption != w.option ||
				got.BankDigits != w.digits || got.Balance != w.balance || !got.MailDay.Equal(mailDay) {
				t.Fatalf("got %+v", got)
			}
			for _, c := range []struct {
				name string
				got  *decimal.Decimal
				want string
			}{{"paid", got.Paid, w.paid}, {"left", got.Left, w.left}, {"total", got.Total, w.total}, {"orig", got.OrigAmount, w.orig}} {
				if (c.want == "") != (c.got == nil) || (c.got != nil && !c.got.Equal(dec(c.want))) {
					t.Fatalf("%s = %s, want %s", c.name, num(c.got), c.want)
				}
			}
			if got.OrigCurrency != w.origCur {
				t.Fatalf("orig currency = %q", got.OrigCurrency)
			}
		})
	}
}

func TestParseKlarnaOtherMail(t *testing.T) {
	for _, tc := range []struct{ subject, body string }{
		{"Klarna Card added to Apple Pay", "Your Klarna Card is ready to use with Apple Pay."},
		{"123456 is your 6-digit code", "Your code is 123456."},
		{"Refund confirmation for Musterladen", "Your refund of €19.99 is on its way."},
		{"Updates to your Klarna bank account terms", "Paid €1.00"},
		// An order mail without any amount is no payment.
		{"We got your full Shop payment", "Summary\nShop\nOrder placed\nJanuary 2, 2026\n"},
	} {
		if got, ok := ParseKlarna(tc.subject, tc.body, kday("2026-01-19")); ok {
			t.Errorf("%q read as %+v", tc.subject, got)
		}
	}
}

func TestParseKlarnaMoney(t *testing.T) {
	for in, want := range map[string]struct{ amount, cur string }{
		"€1,234.56":      {"1234.56", "EUR"},
		"€0.00":          {"0", "EUR"},
		"12,99 €":        {"12.99", "EUR"},
		"1 234,56 €":     {"1234.56", "EUR"},
		"1.150,40 €":     {"1150.40", "EUR"},
		"US$120.00":      {"120.00", "USD"},
		"HK$1,250.00":    {"1250.00", "HKD"},
		"€ 2,345.67":     {"2345.67", "EUR"},
		"1,000 €":        {"1000", "EUR"},
		"CHF 45.50":      {"45.50", "CHF"},
		"250 Kč":         {"250", "CZK"},
		"€20":            {"20", "EUR"},
		"−€5.00":         {"-5.00", "EUR"},
		"€2,345.67 paid": {"2345.67", "EUR"},
	} {
		a, cur, ok := parseKlarnaMoney(in)
		if !ok || !a.Equal(dec(want.amount)) || cur != want.cur {
			t.Errorf("%q = %s %s %v, want %s %s", in, a, cur, ok, want.amount, want.cur)
		}
	}
	for _, in := range []string{"", "Pay in 30 days", "€"} {
		if a, _, ok := parseKlarnaMoney(in); ok {
			t.Errorf("%q = %s", in, a)
		}
	}
}

func TestIsKlarnaSender(t *testing.T) {
	for addr, want := range map[string]bool{"noreply-de@klarna.de": true, "service@klarna.ie": true, "x@mail.klarna.com": true,
		"kundensupport@klarna.de": true, "klarna@evil.example": false, "noreply@notklarna.de": false, "": false} {
		if got := IsKlarnaSender(addr); got != want {
			t.Errorf("%q = %v", addr, got)
		}
	}
}
