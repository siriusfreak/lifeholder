package finance

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
)

func dayPtr(s string) *time.Time {
	d := day(s)
	return &d
}

func mdoc(id int, kind, merchant, total, date string) matchDoc {
	return matchDoc{ID: uuid.UUID{byte(id)}, Kind: kind, Merchant: merchant, Total: decimal.RequireFromString(total),
		Currency: "EUR", Date: day(date)}
}

func mtx(id int, date, amount, name, purpose string) matchTx {
	return matchTx{ID: uuid.UUID{0xf0, byte(id)}, Date: day(date), Amount: decimal.RequireFromString(amount), Currency: "EUR",
		Name: name, Purpose: purpose}
}

// background spreads the coverage of the loaded bank data over the whole year, so «period not
// loaded» only shows where a test wants it.
// They are card purchases, so card payments count as loaded too (ReasonCardNotLoaded).
var background = []matchTx{
	asCard(mtx(200, "2026-01-02", "-1.00", "Kiosk am Eck", "")),
	asCard(mtx(201, "2026-12-30", "-1.00", "Kiosk am Eck", "")),
}

func asCard(t matchTx) matchTx {
	t.Card = true
	return t
}

func TestMatchPayables(t *testing.T) {
	today := day("2026-11-20")
	type want struct {
		status     string
		links      []int // tx ids
		roles      []string
		reason     string
		candidates int
	}
	cases := []struct {
		name  string
		docs  []matchDoc
		txs   []matchTx
		hints map[uuid.UUID]string
		// connected payment accounts (connectedPayment)
		connected map[string]bool
		want      map[int]want
	}{
		{
			name: "exact amount, same merchant, card booking two days later",
			docs: []matchDoc{mdoc(1, "receipt", "REWE Markt GmbH", "23.45", "2026-03-10")},
			txs:  []matchTx{mtx(1, "2026-03-12", "-23.45", "REWE SAGT DANKE 4711", "")},
			want: map[int]want{1: {status: ReceiptMatched, links: []int{1}}},
		},
		{
			name: "card FX within half a percent",
			docs: []matchDoc{mdoc(1, "receipt", "Booking.com", "200.00", "2026-04-01")},
			txs:  []matchTx{mtx(1, "2026-04-03", "-200.90", "BOOKING.COM AMSTERDAM", "")},
			want: map[int]want{1: {status: ReceiptMatched, links: []int{1}}},
		},
		{
			name: "outside the tolerance is no match, but a near amount of the merchant is offered",
			docs: []matchDoc{mdoc(1, "receipt", "Booking.com", "200.00", "2026-04-01")},
			txs:  []matchTx{mtx(1, "2026-04-03", "-202.00", "BOOKING.COM AMSTERDAM", "")},
			want: map[int]want{1: {status: ReceiptUnmatched, reason: ReasonAmountDiffers, candidates: 1}},
		},
		{
			name: "outside the date window is no match",
			docs: []matchDoc{mdoc(1, "receipt", "REWE", "23.45", "2026-03-10")},
			txs:  []matchTx{mtx(1, "2026-03-20", "-23.45", "REWE", "")},
			want: map[int]want{1: {status: ReceiptUnmatched, reason: ReasonOtherMethod}},
		},
		{
			name: "PayPal booking: the merchant is in the purpose",
			docs: []matchDoc{mdoc(1, "receipt", "Thalia", "17.99", "2026-05-05")},
			txs: []matchTx{
				mtx(1, "2026-05-06", "-17.99", "PayPal (Europe) S.a r.l. et Cie, S.C.A.", "1043211 PP.4471.PP . Thalia Bücher GmbH, Ihr Einkauf bei Thalia"),
				mtx(2, "2026-05-06", "-17.99", "PayPal (Europe) S.a r.l. et Cie, S.C.A.", "1043212 PP.4471.PP . Spotify AB, Ihr Einkauf bei Spotify"),
			},
			want: map[int]want{1: {status: ReceiptMatched, links: []int{1}}},
		},
		{
			name: "Klarna and Amazon Pay are intermediaries too",
			docs: []matchDoc{
				mdoc(1, "order", "Zalando", "89.90", "2026-06-01"),
				mdoc(2, "receipt", "Flaschenpost", "31.20", "2026-06-02"),
			},
			txs: []matchTx{
				mtx(1, "2026-06-15", "-89.90", "Klarna Bank AB", "Zalando SE Bestellung 10204"),
				mtx(2, "2026-06-03", "-31.20", "AMAZON PAYMENTS EUROPE S.C.A.", "flaschenpost SE"),
			},
			want: map[int]want{1: {status: ReceiptMatched, links: []int{1}}, 2: {status: ReceiptMatched, links: []int{2}}},
		},
		{
			name: "a nameless booking with the only exact amount matches",
			docs: []matchDoc{mdoc(1, "receipt", "Bäckerei Muster", "7.40", "2026-02-14")},
			txs:  []matchTx{mtx(1, "2026-02-15", "-7.40", "", "")},
			want: map[int]want{1: {status: ReceiptMatched, links: []int{1}}},
		},
		{
			name: "same amount at another merchant is a suggestion, not a match nor «ambiguous»",
			docs: []matchDoc{mdoc(1, "receipt", "REWE", "23.45", "2026-03-10")},
			txs:  []matchTx{mtx(1, "2026-03-10", "-23.45", "LIDL DIENSTLEISTUNG", "")},
			want: map[int]want{1: {status: ReceiptUnmatched, reason: ReasonOtherMethod, candidates: 1}},
		},
		{
			name: "two equally good bookings: ambiguous, both offered",
			docs: []matchDoc{mdoc(1, "receipt", "Netflix", "13.99", "2026-07-10")},
			txs: []matchTx{
				mtx(1, "2026-07-09", "-13.99", "NETFLIX.COM", ""),
				mtx(2, "2026-07-11", "-13.99", "NETFLIX.COM", ""),
			},
			want: map[int]want{1: {status: ReceiptUnmatched, reason: ReasonAmbiguous, candidates: 2}},
		},
		{
			name: "two receipts, two bookings: each takes its own",
			docs: []matchDoc{
				mdoc(1, "receipt", "dm-drogerie markt", "12.50", "2026-08-01"),
				mdoc(2, "receipt", "dm-drogerie markt", "12.50", "2026-08-08"),
			},
			txs: []matchTx{
				mtx(1, "2026-08-02", "-12.50", "DM DROGERIE MARKT", ""),
				mtx(2, "2026-08-09", "-12.50", "DM DROGERIE MARKT", ""),
			},
			want: map[int]want{1: {status: ReceiptMatched, links: []int{1}}, 2: {status: ReceiptMatched, links: []int{2}}},
		},
		{
			name: "order shipped in two parts, charged twice",
			docs: []matchDoc{mdoc(1, "order", "Amazon", "75.00", "2026-09-01")},
			txs: []matchTx{
				mtx(1, "2026-09-02", "-30.00", "AMAZON EU S.A R.L.", "Amazon.de 302-1"),
				mtx(2, "2026-09-05", "-45.00", "AMAZON EU S.A R.L.", "Amazon.de 302-1"),
				mtx(3, "2026-09-06", "-12.00", "AMAZON EU S.A R.L.", "Amazon.de 303-9"),
			},
			want: map[int]want{1: {status: ReceiptMatched, links: []int{1, 2}, roles: []string{RolePayment, RolePayment}}},
		},
		{
			name: "a refund of one item is linked to the matched order",
			docs: []matchDoc{func() matchDoc {
				d := mdoc(1, "order", "Zalando", "120.00", "2026-10-01")
				d.Items = []decimal.Decimal{decimal.RequireFromString("70.00"), decimal.RequireFromString("50.00")}
				return d
			}()},
			txs: []matchTx{
				mtx(1, "2026-10-02", "-120.00", "Zalando SE", ""),
				mtx(2, "2026-10-20", "50.00", "Zalando SE", "Erstattung"),
			},
			want: map[int]want{1: {status: ReceiptMatched, links: []int{1, 2}, roles: []string{RolePayment, RoleRefund}}},
		},
		{
			name: "an invoice paid within its term",
			docs: []matchDoc{func() matchDoc {
				d := mdoc(1, "invoice", "Stadtwerke München", "84.00", "2026-06-01")
				d.Due = dayPtr("2026-06-20")
				return d
			}()},
			txs:  []matchTx{mtx(1, "2026-06-19", "-84.00", "SWM Versorgungs GmbH", "Stadtwerke München Rechnung 4471")},
			want: map[int]want{1: {status: ReceiptMatched, links: []int{1}}},
		},
		{
			name: "an invoice not due yet is awaiting payment",
			docs: []matchDoc{func() matchDoc {
				d := mdoc(1, "invoice", "Hausverwaltung Schulz", "310.00", "2026-11-15")
				d.Due = dayPtr("2026-12-01")
				return d
			}()},
			want: map[int]want{1: {status: ReceiptAwaiting}},
		},
		{
			name: "an invoice not due yet with two near-equal payments: ambiguous, not awaiting",
			docs: []matchDoc{func() matchDoc {
				d := mdoc(1, "invoice", "Hausverwaltung Schulz", "310.00", "2026-11-15")
				d.Due = dayPtr("2026-12-01")
				return d
			}()},
			txs: []matchTx{
				mtx(1, "2026-11-16", "-310.00", "Hausverwaltung Schulz", "Miete"),
				mtx(2, "2026-11-17", "-310.00", "Hausverwaltung Schulz", "Miete"),
			},
			want: map[int]want{1: {status: ReceiptUnmatched, reason: ReasonAmbiguous, candidates: 2}},
		},
		{
			name: "an invoice past due without payment",
			docs: []matchDoc{func() matchDoc {
				d := mdoc(1, "invoice", "Hausverwaltung Schulz", "310.00", "2026-05-01")
				d.Due = dayPtr("2026-05-15")
				return d
			}()},
			want: map[int]want{1: {status: ReceiptUnmatched, reason: ReasonUnpaidInvoice}},
		},
		{
			name:  "PayPal receipt without a PayPal booking: PayPal balance",
			docs:  []matchDoc{mdoc(1, "receipt", "Etsy", "25.00", "2026-04-04")},
			hints: map[uuid.UUID]string{{1}: "paypal"},
			want:  map[int]want{1: {status: ReceiptUnmatched, reason: ReasonPayPalBalance}},
		},
		{
			name:  "cash and card hints",
			docs:  []matchDoc{mdoc(1, "receipt", "Café Beispiel", "8.20", "2026-04-04"), mdoc(2, "receipt", "Lufthansa", "420.00", "2026-04-04")},
			hints: map[uuid.UUID]string{{1}: "cash", {2}: "card"},
			want:  map[int]want{1: {status: ReceiptUnmatched, reason: ReasonCash}, 2: {status: ReceiptUnmatched, reason: ReasonOtherAccount}},
		},
		{
			name:  "Klarna is a connected account: a Klarna receipt without a booking is no «not connected»",
			docs:  []matchDoc{mdoc(1, "receipt", "Zalando", "59.95", "2026-04-04")},
			hints: map[uuid.UUID]string{{1}: "klarna"},
			want:  map[int]want{1: {status: ReceiptUnmatched, reason: ReasonOtherMethod}},
		},
		{
			name: "PayPal connected: its booking carries the merchant and pays the receipt",
			docs: []matchDoc{mdoc(1, "receipt", "Etsy Ireland UC", "25.00", "2026-04-04")},
			// The bank side of the PayPal payment is a transfer now (not a candidate); the wallet's
			// booking names the shop.
			txs:       []matchTx{mtx(1, "2026-04-04", "-25.00", "Etsy Ireland", "")},
			hints:     map[uuid.UUID]string{{1}: "paypal"},
			connected: map[string]bool{"paypal": true},
			want:      map[int]want{1: {status: ReceiptMatched, links: []int{1}}},
		},
		{
			name:      "PayPal and a card connected: no booking is no longer blamed on a missing account",
			docs:      []matchDoc{mdoc(1, "receipt", "Etsy", "25.00", "2026-04-04"), mdoc(2, "receipt", "Lufthansa", "420.00", "2026-04-04")},
			hints:     map[uuid.UUID]string{{1}: "paypal", {2}: "card"},
			connected: map[string]bool{"paypal": true, "card": true},
			want:      map[int]want{1: {status: ReceiptUnmatched, reason: ReasonOtherMethod}, 2: {status: ReceiptUnmatched, reason: ReasonOtherMethod}},
		},
		{
			name: "before the loaded bank data: period not loaded",
			docs: []matchDoc{mdoc(1, "receipt", "REWE", "9.99", "2025-06-01")},
			want: map[int]want{1: {status: ReceiptUnmatched, reason: ReasonPeriodNotLoaded}},
		},
		{
			name: "foreign currency",
			docs: []matchDoc{func() matchDoc {
				d := mdoc(1, "receipt", "Steam", "19.99", "2026-04-04")
				d.Currency = "USD"
				return d
			}()},
			want: map[int]want{1: {status: ReceiptUnmatched, reason: ReasonForeignCurrency}},
		},
		{
			name: "a credit never pays a receipt",
			docs: []matchDoc{mdoc(1, "receipt", "REWE", "23.45", "2026-03-10")},
			txs:  []matchTx{mtx(1, "2026-03-11", "23.45", "REWE", "")},
			want: map[int]want{1: {status: ReceiptUnmatched, reason: ReasonOtherMethod}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			txs := append(append([]matchTx{}, background...), tc.txs...)
			res := matchPayables(matchInput{Docs: tc.docs, Txs: txs, Today: today, Hints: tc.hints, Connected: tc.connected})
			if len(res) != len(tc.docs) {
				t.Fatalf("results: %d, want %d", len(res), len(tc.docs))
			}
			for _, r := range res {
				w, ok := tc.want[int(r.DocID[0])]
				if !ok {
					t.Fatalf("unexpected doc %v", r.DocID)
				}
				if r.Status != w.status || r.Reason != w.reason {
					t.Errorf("doc %d: status %s/%s, want %s/%s (candidates %v)", r.DocID[0], r.Status, r.Reason, w.status, w.reason, r.Candidates)
				}
				if len(r.Candidates) != w.candidates {
					t.Errorf("doc %d: %d candidates, want %d", r.DocID[0], len(r.Candidates), w.candidates)
				}
				if len(r.Links) != len(w.links) {
					t.Fatalf("doc %d: links %v, want tx %v", r.DocID[0], r.Links, w.links)
				}
				for i, l := range r.Links {
					if l.TxID != (uuid.UUID{0xf0, byte(w.links[i])}) {
						t.Errorf("doc %d link %d: tx %v, want %d", r.DocID[0], i, l.TxID, w.links[i])
					}
					role := RolePayment
					if w.roles != nil {
						role = w.roles[i]
					}
					if l.Role != role {
						t.Errorf("doc %d link %d: role %s, want %s", r.DocID[0], i, l.Role, role)
					}
					if l.Confidence <= 0 || l.Confidence > 1 {
						t.Errorf("doc %d link %d: confidence %v", r.DocID[0], i, l.Confidence)
					}
				}
			}
		})
	}
}

func TestMatchRespectsManualClaims(t *testing.T) {
	doc := mdoc(1, "receipt", "REWE", "23.45", "2026-03-10")
	tx := mtx(1, "2026-03-11", "-23.45", "REWE", "")
	claimed := map[uuid.UUID]map[string]bool{tx.ID: {"receipt": true}}
	res := matchPayables(matchInput{Docs: []matchDoc{doc}, Txs: append([]matchTx{tx}, background...), Today: day("2026-11-20"),
		Claimed: claimed})
	if res[0].Status != ReceiptUnmatched {
		t.Fatalf("a booking a person linked to another receipt was taken: %+v", res[0])
	}
	// The same booking may still pay an order of the same purchase.
	order := mdoc(2, "order", "REWE", "23.45", "2026-03-10")
	res = matchPayables(matchInput{Docs: []matchDoc{order}, Txs: append([]matchTx{tx}, background...), Today: day("2026-11-20"),
		Claimed: claimed})
	if res[0].Status != ReceiptMatched {
		t.Fatalf("order not matched: %+v", res[0])
	}
}

func TestMerchantSim(t *testing.T) {
	cases := []struct {
		merchant, text string
		min, max       float64
	}{
		{"REWE Markt GmbH", "REWE SAGT DANKE 4711", 1, 1},
		{"Deutsche Bahn", "DB Vertrieb GmbH", 1, 1},
		{"Zalando SE", "ZALANDO SE BERLIN", 1, 1},
		{"Thalia", "PayPal Europe", 0, 0},
		{"Hornbach Baumarkt", "HORNBACH 123 BERLIN", 1, 1},
		{"Café Beispiel", "CAFE BEISPIEL", 1, 1},
		{"Stadtwerke München", "SWM Versorgungs GmbH", 0, 0.49},
		{"", "REWE", 0, 0},
	}
	for _, c := range cases {
		if got := merchantSim(c.merchant, c.text); got < c.min || got > c.max {
			t.Errorf("merchantSim(%q, %q) = %v, want %v..%v", c.merchant, c.text, got, c.min, c.max)
		}
	}
}

// TestInvoiceTaskText: the Russian to-do writes amounts with a decimal comma («816,00 EUR»), as
// the UI does; the English one keeps the point.
func TestInvoiceTaskText(t *testing.T) {
	p := mailport.Payable{Merchant: "Vattenfall Europe Sales", Total: decimal.RequireFromString("816"), Currency: "EUR",
		DueOn: dayPtr("2026-11-30")}
	title, notes := invoiceTaskText("ru", p)
	if title != "Оплатить Vattenfall Europe Sales до 30.11.2026" || !strings.Contains(notes, "816,00 EUR") {
		t.Errorf("ru: %q / %q", title, notes)
	}
	if _, notes := invoiceTaskText("en", p); !strings.Contains(notes, "816.00 EUR") {
		t.Errorf("en: %q", notes)
	}
}

// TestMatchSecondPass covers the second pass: aliases, platforms, references, duplicates,
// instalments, late charges, valuta dates, card digits, refunds and the improved reasons.
func TestMatchSecondPass(t *testing.T) {
	today := day("2026-11-20")
	withRefs := func(d matchDoc, refs ...string) matchDoc {
		for _, r := range refs {
			d.Refs = append(d.Refs, foldRef(r))
		}
		return d
	}
	type want struct {
		status string
		links  []int
		reason string
	}
	cases := []struct {
		name    string
		docs    []matchDoc
		txs     []matchTx
		hints   map[uuid.UUID]string
		aliases learnedAliases
		want    map[int]want
	}{
		{
			name: "alias: Amazon Web Services is AWS EMEA",
			docs: []matchDoc{mdoc(1, "receipt", "Amazon Web Services", "4.50", "2026-03-02")},
			txs:  []matchTx{mtx(1, "2026-03-03", "-4.50", "AWS EMEA", ""), mtx(2, "2026-03-04", "-4.50", "ALDI SUED", "")},
			want: map[int]want{1: {status: ReceiptMatched, links: []int{1}}},
		},
		{
			name: "alias: an Apple receipt paid through PayPal names iTunes",
			docs: []matchDoc{mdoc(1, "receipt", "Apple", "2.99", "2026-03-02")},
			txs:  []matchTx{mtx(1, "2026-03-02", "-2.99", "PAYPAL *ITUNESAPPST APPLE", "")},
			want: map[int]want{1: {status: ReceiptMatched, links: []int{1}}},
		},
		{
			name: "Apple Pay at another shop is not Apple",
			docs: []matchDoc{mdoc(1, "receipt", "Apple", "2.99", "2026-03-02")},
			txs: []matchTx{mtx(1, "2026-03-02", "-2.99", "REWE SAGT DANKE", "Apple Pay"),
				mtx(2, "2026-03-03", "-2.99", "EDEKA", "Apple Pay")},
			want: map[int]want{1: {status: ReceiptUnmatched, reason: ReasonAmbiguous}},
		},
		{
			name: "a delivery platform books under its own name",
			docs: []matchDoc{mdoc(1, "receipt", "Imbiss am Markt", "12.30", "2026-04-02")},
			txs:  []matchTx{mtx(1, "2026-04-02", "-12.30", "Wolt", "")},
			want: map[int]want{1: {status: ReceiptMatched, links: []int{1}}},
		},
		{
			name: "the leading word names the shop",
			docs: []matchDoc{mdoc(1, "order", "Kranich Buch & Papier", "40.00", "2026-04-02")},
			txs:  []matchTx{mtx(1, "2026-04-03", "-40.00", "MOL*KRANICH ONLINE E K", ""), mtx(2, "2026-04-04", "-40.00", "TEDI", "")},
			want: map[int]want{1: {status: ReceiptMatched, links: []int{1}}},
		},
		{
			name:    "a learnt alias",
			docs:    []matchDoc{mdoc(1, "invoice", "Muster Telefon", "34.00", "2026-04-02")},
			txs:     []matchTx{mtx(1, "2026-04-05", "-34.00", "BEISPIELTEL GMBH", ""), mtx(2, "2026-04-06", "-34.00", "TEDI", "")},
			aliases: learnedAliases{"muster telefon": {"beispieltel"}},
			want:    map[int]want{1: {status: ReceiptMatched, links: []int{1}}},
		},
		{
			name: "the order number in the remittance text settles a tie",
			docs: []matchDoc{withRefs(mdoc(1, "order", "Zalando", "59.90", "2026-05-01"), "10204-77831")},
			txs: []matchTx{
				mtx(1, "2026-05-02", "-59.90", "Zalando SE", "Bestellung 10204-77831"),
				mtx(2, "2026-05-03", "-59.90", "Zalando SE", "Bestellung 10209-11111"),
			},
			want: map[int]want{1: {status: ReceiptMatched, links: []int{1}}},
		},
		{
			name: "the same order mailed twice shares its booking",
			docs: []matchDoc{
				withRefs(mdoc(1, "order", "Amazon.de", "26.99", "2026-05-01"), "302-1234567-7654321"),
				withRefs(mdoc(2, "order", "Amazon.de", "26.99", "2026-05-03"), "302-1234567-7654321"),
			},
			txs:  []matchTx{mtx(1, "2026-05-02", "-26.99", "AMAZON", "")},
			want: map[int]want{1: {status: ReceiptMatched, links: []int{1}}, 2: {status: ReceiptMatched, links: []int{1}, reason: ReasonDuplicate}},
		},
		{
			name: "two orders with different numbers are two purchases",
			docs: []matchDoc{
				withRefs(mdoc(1, "order", "Amazon.de", "26.99", "2026-05-01"), "302-1234567-7654321"),
				withRefs(mdoc(2, "order", "Amazon.de", "26.99", "2026-05-01"), "302-7777777-1111111"),
			},
			txs:  []matchTx{mtx(1, "2026-05-02", "-26.99", "AMAZON", "")},
			want: map[int]want{1: {status: ReceiptMatched, links: []int{1}}, 2: {status: ReceiptUnmatched, reason: ReasonAmbiguous}},
		},
		{
			name: "Klarna Pay in 3: three equal instalments a month apart",
			docs: []matchDoc{mdoc(1, "order", "Zalando", "90.00", "2026-06-01")},
			txs: []matchTx{
				mtx(1, "2026-06-01", "-30.00", "Klarna", "Zalando SE Ratenkauf 1/3"),
				mtx(2, "2026-07-01", "-30.00", "Klarna", "Zalando SE Ratenkauf 2/3"),
				mtx(3, "2026-07-31", "-30.00", "Klarna", "Zalando SE Ratenkauf 3/3"),
			},
			want: map[int]want{1: {status: ReceiptMatched, links: []int{1, 2, 3}}},
		},
		{
			name: "a monthly subscription is no payment plan",
			docs: []matchDoc{mdoc(1, "invoice", "Spotify", "32.97", "2026-02-01")},
			txs: []matchTx{
				mtx(1, "2026-02-02", "-10.99", "Spotify AB", ""), mtx(2, "2026-03-02", "-10.99", "Spotify AB", ""),
				mtx(3, "2026-04-02", "-10.99", "Spotify AB", ""), mtx(4, "2026-05-02", "-10.99", "Spotify AB", ""),
			},
			want: map[int]want{1: {status: ReceiptUnmatched, reason: ReasonUnpaidInvoice}},
		},
		{
			name: "a hotel booked online and charged at the stay",
			docs: []matchDoc{mdoc(1, "order", "Booking.com", "352.50", "2026-03-01")},
			txs:  []matchTx{mtx(1, "2026-03-20", "-352.50", "BOOKING.COM", "")},
			want: map[int]want{1: {status: ReceiptMatched, links: []int{1}}},
		},
		{
			name: "a shop receipt does not reach for a late booking",
			docs: []matchDoc{mdoc(1, "receipt", "REWE", "23.45", "2026-03-10")},
			txs:  []matchTx{mtx(1, "2026-03-25", "-23.45", "REWE", "")},
			want: map[int]want{1: {status: ReceiptUnmatched, reason: ReasonOtherMethod}},
		},
		{
			name: "the valuta date is in the window though the booking is not",
			docs: []matchDoc{mdoc(1, "receipt", "REWE", "23.45", "2026-03-10")},
			txs: []matchTx{func() matchTx {
				x := mtx(1, "2026-03-20", "-23.45", "REWE", "")
				x.Value = dayPtr("2026-03-11")
				return x
			}()},
			want: map[int]want{1: {status: ReceiptMatched, links: []int{1}}},
		},
		{
			name: "the card's last digits settle a tie",
			docs: []matchDoc{func() matchDoc {
				d := mdoc(1, "receipt", "REWE", "23.45", "2026-03-10")
				d.CardLast4 = "4242"
				return d
			}()},
			txs: []matchTx{
				func() matchTx { x := mtx(1, "2026-03-11", "-23.45", "REWE", ""); x.Cards = []string{"1005"}; return x }(),
				func() matchTx { x := mtx(2, "2026-03-11", "-23.45", "REWE", ""); x.Cards = []string{"4242"}; return x }(),
			},
			want: map[int]want{1: {status: ReceiptMatched, links: []int{2}}},
		},
		{
			name: "a refund of two items",
			docs: []matchDoc{func() matchDoc {
				d := mdoc(1, "order", "Zalando", "120.00", "2026-10-01")
				d.Items = []decimal.Decimal{decimal.RequireFromString("70.00"), decimal.RequireFromString("30.00"),
					decimal.RequireFromString("20.00")}
				return d
			}()},
			txs:  []matchTx{mtx(1, "2026-10-02", "-120.00", "Zalando SE", ""), mtx(2, "2026-10-20", "50.00", "Zalando SE", "")},
			want: map[int]want{1: {status: ReceiptMatched, links: []int{1, 2}}},
		},
		{
			name: "a partial refund naming the order",
			docs: []matchDoc{withRefs(mdoc(1, "order", "Otto", "200.00", "2026-10-01"), "OT-4471199")},
			txs:  []matchTx{mtx(1, "2026-10-02", "-200.00", "OTTO GMBH", ""), mtx(2, "2026-10-25", "17.35", "OTTO GMBH", "Gutschrift OT-4471199")},
			want: map[int]want{1: {status: ReceiptMatched, links: []int{1, 2}}},
		},
		{
			name: "an invoice without due date of a merchant never paid from the connected accounts",
			docs: []matchDoc{
				mdoc(1, "invoice", "iTunes", "2.99", "2026-03-01"), mdoc(2, "invoice", "iTunes", "4.99", "2026-04-01"),
				mdoc(3, "invoice", "iTunes", "0.99", "2026-05-01"),
			},
			want: map[int]want{1: {status: ReceiptUnmatched, reason: ReasonOtherAccount}, 2: {status: ReceiptUnmatched, reason: ReasonOtherAccount},
				3: {status: ReceiptUnmatched, reason: ReasonOtherAccount}},
		},
		{
			name:  "an invoice paid by card is not unpaid, nor awaiting",
			docs:  []matchDoc{mdoc(1, "invoice", "Example AI", "23.80", "2026-11-10"), mdoc(2, "invoice", "Muster Hosting", "6.50", "2026-03-01")},
			hints: map[uuid.UUID]string{{1}: "card", {2}: "card"},
			want:  map[int]want{1: {status: ReceiptUnmatched, reason: ReasonOtherAccount}, 2: {status: ReceiptUnmatched, reason: ReasonOtherAccount}},
		},
		{
			name: "an invoice that says it is paid",
			docs: []matchDoc{func() matchDoc {
				d := mdoc(1, "invoice", "Muster Versicherung", "11.00", "2026-03-01")
				d.PaidStated = true
				return d
			}()},
			want: map[int]want{1: {status: ReceiptUnmatched, reason: ReasonOtherMethod}},
		},
		{
			name: "an invoice with a stated due date stays unpaid",
			docs: []matchDoc{func() matchDoc {
				d := mdoc(1, "invoice", "Hausverwaltung Schulz", "310.00", "2026-05-01")
				d.Due = dayPtr("2026-05-15")
				return d
			}(), func() matchDoc {
				d := mdoc(2, "invoice", "Hausverwaltung Schulz", "310.00", "2026-06-01")
				d.Due = dayPtr("2026-06-15")
				return d
			}(), func() matchDoc {
				d := mdoc(3, "invoice", "Hausverwaltung Schulz", "310.00", "2026-07-01")
				d.Due = dayPtr("2026-07-15")
				return d
			}()},
			want: map[int]want{1: {status: ReceiptUnmatched, reason: ReasonUnpaidInvoice}, 2: {status: ReceiptUnmatched, reason: ReasonUnpaidInvoice},
				3: {status: ReceiptUnmatched, reason: ReasonUnpaidInvoice}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			txs := append(append([]matchTx{}, background...), tc.txs...)
			res := matchPayables(matchInput{Docs: tc.docs, Txs: txs, Today: today, Hints: tc.hints, Aliases: tc.aliases})
			for _, r := range res {
				w := tc.want[int(r.DocID[0])]
				if r.Status != w.status || r.Reason != w.reason {
					t.Errorf("doc %d: %s/%s, want %s/%s (links %v, candidates %v)", r.DocID[0], r.Status, r.Reason, w.status, w.reason,
						r.Links, r.Candidates)
				}
				if len(r.Links) != len(w.links) {
					t.Fatalf("doc %d: links %v, want tx %v", r.DocID[0], r.Links, w.links)
				}
				for i, l := range r.Links {
					if l.TxID != (uuid.UUID{0xf0, byte(w.links[i])}) {
						t.Errorf("doc %d link %d: tx %v, want %d", r.DocID[0], i, l.TxID, w.links[i])
					}
				}
			}
		})
	}
}

func TestTxCards(t *testing.T) {
	if got := txCards("Kartenzahlung girocard Karte 1234 REWE", "checking", "Giro"); len(got) != 1 || got[0] != "1234" {
		t.Errorf("purpose: %v", got)
	}
	if got := txCards("AMAZON MKTP", string(KindCard), "Amex …1005"); len(got) != 1 || got[0] != "1005" {
		t.Errorf("card account: %v", got)
	}
	if got := txCards("Rechnung 2026 Kundennummer 12345678", "checking", "Giro 3000"); len(got) != 0 {
		t.Errorf("no card: %v", got)
	}
}

// TestMatchReviewFixes pins the cases a review of the second pass found: a monthly bill is no
// duplicate of the next one, a recent order is no payment plan of a subscription, a shared receipt
// never shows its private twin, and a near miss is never a booking another receipt took.
func TestMatchReviewFixes(t *testing.T) {
	today := day("2026-11-20")
	// Bank data from January up to today.
	upToToday := []matchTx{asCard(mtx(200, "2026-01-02", "-1.00", "Kiosk am Eck", "")), asCard(mtx(201, "2026-11-19", "-1.00", "Kiosk am Eck", ""))}
	tx := func(id int) uuid.UUID { return uuid.UUID{0xf0, byte(id)} }
	run := func(docs []matchDoc, txs ...matchTx) map[int]matchResult {
		res := matchPayables(matchInput{Docs: docs, Txs: append(slices.Clone(upToToday), txs...), Today: today})
		out := map[int]matchResult{}
		for _, r := range res {
			out[int(r.DocID[0])] = r
		}
		return out
	}
	t.Run("a monthly bill with the same customer number is not the next month's duplicate", func(t *testing.T) {
		oct := mdoc(1, "invoice", "Vodafone", "39.99", "2026-10-01")
		nov := mdoc(2, "invoice", "Vodafone", "39.99", "2026-11-01")
		oct.AccountRefs, nov.AccountRefs = []string{"kd123456789"}, []string{"kd123456789"}
		oct.Source, nov.Source = SourceDocument, SourceDocument
		res := run([]matchDoc{oct, nov}, mtx(1, "2026-11-02", "-39.99", "Vodafone GmbH", "KD123456789"))
		if r := res[2]; r.Status != ReceiptMatched || r.Reason != "" {
			t.Errorf("november: %+v", r)
		}
		if r := res[1]; r.Status == ReceiptMatched {
			t.Errorf("october shown paid by november's debit: %+v", r)
		}
	})
	t.Run("a subscription id repeated every month is no duplicate either", func(t *testing.T) {
		oct := mdoc(1, "invoice", "Example AI", "23.80", "2026-10-01")
		nov := mdoc(2, "invoice", "Example AI", "23.80", "2026-11-01")
		oct.Refs, nov.Refs = []string{"sub1abc23456"}, []string{"sub1abc23456"}
		oct.PaidStated, nov.PaidStated = true, true
		res := run([]matchDoc{oct, nov}, mtx(1, "2026-11-02", "-23.80", "EXAMPLE AI", ""))
		if r := res[1]; r.Status == ReceiptMatched {
			t.Errorf("october: %+v", r)
		}
	})
	t.Run("the same purchase as mail and scan with different numbers is a duplicate", func(t *testing.T) {
		mail := mdoc(1, "receipt", "Fahrradladen Kiez", "89.00", "2026-10-10")
		scan := mdoc(2, "receipt", "Fahrradladen Kiez", "89.00", "2026-10-10")
		mail.Refs, mail.Source = []string{"best123456"}, SourceMail
		scan.Refs, scan.Source = []string{"re2026100001"}, SourceDocument
		res := run([]matchDoc{mail, scan}, mtx(1, "2026-10-11", "-89.00", "FAHRRADLADEN KIEZ", ""))
		if res[1].Status != ReceiptMatched || res[2].Status != ReceiptMatched || res[2].Reason != ReasonDuplicate {
			t.Errorf("mail %+v, scan %+v", res[1], res[2])
		}
	})
	t.Run("a shared scan of a private mail receipt is the match, the private one the duplicate", func(t *testing.T) {
		private := mdoc(1, "receipt", "Fahrradladen Kiez", "89.00", "2026-10-10")
		shared := mdoc(2, "receipt", "Fahrradladen Kiez", "89.00", "2026-10-10")
		private.Source, shared.Source, shared.Shared = SourceMail, SourceDocument, true
		res := run([]matchDoc{private, shared}, mtx(1, "2026-10-11", "-89.00", "FAHRRADLADEN KIEZ", ""))
		if r := res[2]; r.Status != ReceiptMatched || r.Reason != "" || len(r.Links) != 1 || r.Links[0].TxID != tx(1) {
			t.Errorf("shared: %+v", r)
		}
		if r := res[1]; r.Status != ReceiptMatched || r.Reason != ReasonDuplicate || len(r.Links) != 1 {
			t.Errorf("private: %+v", r)
		}
	})
	t.Run("a shared receipt's reason does not count private receipts", func(t *testing.T) {
		docs := []matchDoc{mdoc(1, "receipt", "Spätkauf Eck", "3.00", "2026-03-01"), mdoc(2, "receipt", "Spätkauf Eck", "4.00", "2026-04-01"),
			mdoc(3, "receipt", "Spätkauf Eck", "5.00", "2026-05-01")}
		docs[2].Shared = true
		res := run(docs)
		if res[1].Reason != ReasonOtherAccount || res[3].Reason != ReasonOtherMethod {
			t.Errorf("private %q, shared %q", res[1].Reason, res[3].Reason)
		}
	})
	t.Run("a recent order is no payment plan of a monthly subscription", func(t *testing.T) {
		res := run([]matchDoc{mdoc(1, "order", "Amazon.de", "17.98", "2026-09-28")},
			mtx(1, "2026-10-01", "-8.99", "AMAZON PRIME", "Prime Mitgliedschaft"),
			mtx(2, "2026-11-01", "-8.99", "AMAZON PRIME", "Prime Mitgliedschaft"))
		if r := res[1]; r.Status == ReceiptMatched {
			t.Errorf("matched to Prime: %+v", r)
		}
	})
	t.Run("instalments that say so match before the plan is over", func(t *testing.T) {
		res := run([]matchDoc{mdoc(1, "order", "Zalando", "100.00", "2026-09-28")},
			mtx(1, "2026-09-29", "-33.34", "Klarna", "Zalando SE Rate 1/3"),
			mtx(2, "2026-10-29", "-33.33", "Klarna", "Zalando SE Rate 2/3"),
			mtx(3, "2026-11-18", "-33.33", "Klarna", "Zalando SE Rate 3/3"))
		if r := res[1]; r.Status != ReceiptMatched || len(r.Links) != 3 {
			t.Errorf("pay in 3 with uneven cents: %+v", r)
		}
	})
	t.Run("an amount that differs never offers a booking another receipt took", func(t *testing.T) {
		res := run([]matchDoc{mdoc(1, "receipt", "Rossmann", "10.00", "2026-10-10"), mdoc(2, "receipt", "Rossmann", "10.80", "2026-10-10")},
			mtx(1, "2026-10-11", "-10.00", "ROSSMANN", ""))
		if res[1].Status != ReceiptMatched {
			t.Fatalf("first: %+v", res[1])
		}
		if r := res[2]; r.Reason == ReasonAmountDiffers || slices.ContainsFunc(r.Candidates, func(c matchCandidate) bool { return c.TxID == tx(1) }) {
			t.Errorf("second: %+v", r)
		}
	})
}

func TestLearnedAliases(t *testing.T) {
	for name, want := range map[string]string{
		"Klarna Bank AB (publ)":          "",
		"Google Payment Ireland Limited": "",
		"PAYPAL *KRANICH":                "kranich",
		"MOL*KRANICH ON 12 BERLIN":       "mol kranich berlin",
	} {
		if got := aliasName(name); got != want {
			t.Errorf("aliasName(%q) = %q, want %q", name, got, want)
		}
	}
	// A learnt alias matches the booking it was learnt from, whatever lies between its words.
	for _, booking := range []string{"MOL*KRANICH ON 12 BERLIN", "SumUp *Cafe am See"} {
		l := learnedAliases{"kiezladen": {aliasName(booking)}}
		if l.sim("Kiezladen", booking) != 1 {
			t.Errorf("%q: alias %q does not match its own booking", booking, aliasName(booking))
		}
	}
	if (learnedAliases{"kiezladen": {"kranich"}}).sim("Kiezladen", "REWE") != 0 {
		t.Error("alias matches another booking")
	}
}

// TestMatchAuditFixes pins the cases of a receipt audit (synthetic shapes): twins whose
// references differ in format or contain each other share a booking, unmatched copies are listed
// once, an unrelated same-amount booking is no «ambiguous», and a card purchase at a time no card
// booking is loaded is blamed on the card statement.
func TestMatchAuditFixes(t *testing.T) {
	today := day("2026-11-20")
	tx := func(id int) uuid.UUID { return uuid.UUID{0xf0, byte(id)} }
	// Bank data for the whole year, card purchases only from February on (a checking account that
	// pays a card off monthly, the card itself not connected before).
	bank := []matchTx{mtx(200, "2025-01-02", "-1.00", "Stadtwerke", "Abschlag"), mtx(201, "2026-11-19", "-1.00", "Stadtwerke", "Abschlag"),
		asCard(mtx(202, "2026-02-01", "-2.00", "Kiosk am Eck", "")), asCard(mtx(203, "2026-11-18", "-2.00", "Kiosk am Eck", ""))}
	run := func(docs []matchDoc, hints map[uuid.UUID]string, txs ...matchTx) map[int]matchResult {
		res := matchPayables(matchInput{Docs: docs, Txs: append(slices.Clone(bank), txs...), Today: today, Hints: hints})
		out := map[int]matchResult{}
		for _, r := range res {
			out[int(r.DocID[0])] = r
		}
		return out
	}
	t.Run("a shop invoice and the PayPal receipt holding its number share the booking", func(t *testing.T) {
		shop := mdoc(1, "receipt", "Kiezladen Online", "49.90", "2026-06-10")
		pp := mdoc(2, "receipt", "Kiezladen Online", "49.90", "2026-06-11")
		shop.Refs, pp.Refs = []string{"abc1234567"}, []string{"abc1234567a1"}
		shop.Source, pp.Source = SourceMail, SourceMail
		res := run([]matchDoc{shop, pp}, nil, mtx(1, "2026-06-11", "-49.90", "PayPal Europe", "PAYPAL *KIEZLADEN"))
		if !oneDuplicate(res[1], res[2]) {
			t.Errorf("shop %+v, paypal %+v", res[1], res[2])
		}
	})
	t.Run("a provider receipt number and the shop's order id of another format say nothing", func(t *testing.T) {
		a := mdoc(1, "receipt", "Kiezladen Online", "19.00", "2026-06-10")
		b := mdoc(2, "receipt", "Kiezladen Online", "19.00", "2026-06-12")
		a.Refs, b.Refs = []string{"99998888"}, []string{"ord55512a"}
		a.Source, b.Source = SourceMail, SourceMail
		res := run([]matchDoc{a, b}, nil, mtx(1, "2026-06-12", "-19.00", "KIEZLADEN ONLINE", ""))
		if !oneDuplicate(res[1], res[2]) {
			t.Errorf("a %+v, b %+v", res[1], res[2])
		}
	})
	t.Run("a PayPal payee named unlike the shop still shares the booking both reach", func(t *testing.T) {
		shop := mdoc(1, "receipt", "Kiezladen Online", "29.00", "2026-06-10")
		pp := mdoc(2, "receipt", "KL Handels UG", "29.00", "2026-06-10")
		res := run([]matchDoc{shop, pp}, nil, mtx(1, "2026-06-11", "-29.00", "KIEZLADEN ONLINE", "KL Handels UG Bestellung"))
		if !oneDuplicate(res[1], res[2]) || res[2].Links[0].TxID != tx(1) {
			t.Errorf("shop %+v, paypal %+v", res[1], res[2])
		}
	})
	t.Run("two orders of the same shape and different numbers stay two purchases", func(t *testing.T) {
		a := mdoc(1, "order", "Kiezladen Online", "15.00", "2026-06-10")
		b := mdoc(2, "order", "Kiezladen Online", "15.00", "2026-06-11")
		a.Refs, b.Refs = []string{"ord100001"}, []string{"ord100002"}
		a.Source, b.Source = SourceMail, SourceMail
		res := run([]matchDoc{a, b}, nil, mtx(1, "2026-06-12", "-15.00", "KIEZLADEN ONLINE", ""))
		if res[1].Reason == ReasonDuplicate || res[2].Reason == ReasonDuplicate {
			t.Errorf("a %+v, b %+v", res[1], res[2])
		}
	})
	t.Run("two receipts with random ids of one format stay two purchases", func(t *testing.T) {
		a := mdoc(1, "receipt", "Kiezladen Online", "15.00", "2026-06-10")
		b := mdoc(2, "receipt", "Kiezladen Online", "15.00", "2026-06-11")
		a.Refs, b.Refs = []string{"MSD7K2L9QX"}, []string{"M8DKQ2L7XZ"}
		a.Source, b.Source = SourceMail, SourceMail
		if sameDoc(a, b) {
			t.Error("random ids of one format are one purchase")
		}
		res := run([]matchDoc{a, b}, nil)
		if res[1].Reason == ReasonDuplicate || res[2].Reason == ReasonDuplicate {
			t.Errorf("a %+v, b %+v", res[1], res[2])
		}
	})
	t.Run("equal receipts a few days apart each do not chain into one", func(t *testing.T) {
		var docs []matchDoc
		for i, on := range []string{"2026-06-01", "2026-06-03", "2026-06-05", "2026-06-07"} {
			docs = append(docs, mdoc(i+1, "receipt", "Bäckerei Korn", "4.20", on))
		}
		res := run(docs, nil)
		dups := 0
		for _, r := range res {
			if r.Reason == ReasonDuplicate {
				dups++
			}
		}
		if dups != 2 { // 1+2 and 3+4 are copies at most; never one group of four
			t.Errorf("%d duplicates: %+v", dups, res)
		}
	})
	t.Run("unmatched copies of one order are listed once, the shared one is the main", func(t *testing.T) {
		conf := mdoc(1, "order", "Versandhaus Nord", "64.00", "2026-07-01")
		ship := mdoc(2, "order", "Versandhaus Nord", "64.00", "2026-07-03")
		arrived := mdoc(3, "order", "Versandhaus Nord", "64.00", "2026-07-04")
		ship.Shared = true
		other := mdoc(4, "order", "Versandhaus Nord", "64.00", "2026-08-20")
		res := run([]matchDoc{conf, ship, arrived, other}, nil)
		if res[2].Reason == ReasonDuplicate || res[1].Reason != ReasonDuplicate || res[3].Reason != ReasonDuplicate ||
			res[4].Reason == ReasonDuplicate {
			t.Errorf("%+v", res)
		}
		for _, id := range []int{1, 3} {
			if r := res[id]; r.Status != ReceiptUnmatched || len(r.Links) != 0 || len(r.Candidates) != 0 {
				t.Errorf("duplicate %d: %+v", id, r)
			}
		}
	})
	t.Run("a same-amount booking of an unrelated merchant is no «ambiguous»", func(t *testing.T) {
		res := run([]matchDoc{mdoc(1, "order", "Versandhaus Nord", "39.99", "2026-07-01")}, nil,
			mtx(1, "2026-07-02", "-39.99", "Telefonica Germany", "Kundennr 123"))
		if r := res[1]; r.Reason == ReasonAmbiguous || r.Status != ReceiptUnmatched || len(r.Candidates) != 1 {
			t.Errorf("%+v", r)
		}
	})
	t.Run("a card or Klarna purchase before any card booking is loaded: the card is not loaded", func(t *testing.T) {
		docs := []matchDoc{mdoc(1, "receipt", "Buchladen", "12.00", "2025-06-10"), mdoc(2, "receipt", "Buchladen", "13.00", "2025-07-10"),
			mdoc(3, "receipt", "Buchladen", "14.00", "2026-06-10"), mdoc(4, "invoice", "Hausverwaltung", "300.00", "2025-06-01")}
		docs[3].Due = dayPtr("2025-06-15")
		hints := map[uuid.UUID]string{docs[0].ID: "klarna", docs[2].ID: "card", docs[3].ID: "transfer"}
		res := run(docs, hints)
		if res[1].Reason != ReasonCardNotLoaded || res[2].Reason != ReasonCardNotLoaded {
			t.Errorf("before card data: %q %q", res[1].Reason, res[2].Reason)
		}
		if res[3].Reason == ReasonCardNotLoaded {
			t.Errorf("covered card period: %q", res[3].Reason)
		}
		if res[4].Reason != ReasonUnpaidInvoice {
			t.Errorf("transfer invoice: %q", res[4].Reason)
		}
	})
	t.Run("a card purchase of the last days is pending, not a card not loaded", func(t *testing.T) {
		d := mdoc(1, "receipt", "Buchladen", "12.00", "2026-11-17")
		res := run([]matchDoc{d}, map[uuid.UUID]string{d.ID: "card"})
		if res[1].Reason == ReasonCardNotLoaded {
			t.Errorf("recent card purchase: %q", res[1].Reason)
		}
	})
	t.Run("no stated method at a merchant the bank data knows is no card not loaded", func(t *testing.T) {
		d := mdoc(1, "receipt", "Stadtwerke", "55.00", "2025-06-10")
		res := run([]matchDoc{d}, nil)
		if res[1].Reason == ReasonCardNotLoaded {
			t.Errorf("debit merchant: %q", res[1].Reason)
		}
	})
}

// oneDuplicate: both matched, exactly one of them as the other's duplicate.
func oneDuplicate(a, b matchResult) bool {
	return a.Status == ReceiptMatched && b.Status == ReceiptMatched && (a.Reason == ReasonDuplicate) != (b.Reason == ReasonDuplicate)
}
