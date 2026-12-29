package finance

import (
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// pairWorld builds pairing inputs: accounts by name, bookings by label.
type pairWorld struct {
	me, spouse uuid.UUID
	accounts   map[uuid.UUID]pairAccount
	byName     map[string]uuid.UUID
	txs        []pairTx
	labels     map[uuid.UUID]string
}

func newPairWorld() *pairWorld {
	return &pairWorld{me: uuid.New(), spouse: uuid.New(), accounts: map[uuid.UUID]pairAccount{},
		byName: map[string]uuid.UUID{}, labels: map[uuid.UUID]string{}}
}

func (w *pairWorld) account(name string, owner uuid.UUID, shared bool, kind AccountKind, iban, bank string) {
	id := uuid.New()
	w.byName[name] = id
	w.accounts[id] = pairAccount{ID: id, OwnerID: owner, Shared: shared, Kind: kind, IBAN: iban,
		Words: institutionWords(bank, name)}
}

// tx adds a booking; text is counterparty + purpose, merchant the normalised merchant.
func (w *pairWorld) tx(label, account, date, amount, text, iban string) uuid.UUID {
	acc := w.accounts[w.byName[account]]
	id := uuid.New()
	m, _ := normalizeMerchant(text, text)
	w.txs = append(w.txs, pairTx{ID: id, OwnerID: acc.OwnerID, AccountID: acc.ID, Shared: acc.Shared, Date: day(date),
		Amount: decimal.RequireFromString(amount), Currency: "EUR", Text: pairText(text), CounterpartyIBAN: iban,
		Merchant: m.Name, Name: text})
	w.labels[id] = label
	return id
}

func (w *pairWorld) run(me uuid.UUID) map[string]string {
	edges := findPairs(pairInput{Me: me, Accounts: w.accounts, Txs: w.txs, Fixed: map[uuid.UUID]bool{}})
	out := map[string]string{}
	for _, e := range edges {
		out[w.labels[e.A]+"→"+w.labels[e.B]] = string(e.Kind)
	}
	return out
}

func samePairs(t *testing.T, got, want map[string]string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("pairs = %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("pairs = %v, want %v", got, want)
		}
	}
}

const (
	sparIBAN  = "DE75512108001245126199"
	revIBAN = "DE89370400440532013000"
)

func TestFindPairs(t *testing.T) {
	tests := []struct {
		name  string
		build func(w *pairWorld)
		want  map[string]string
	}{
		{"rev top-ups both ways", func(w *pairWorld) {
			w.account("Sparkasse", w.me, false, KindChecking, sparIBAN, "Sparkasse Musterstadt")
			w.account("Revolut", w.me, false, KindChecking, revIBAN, "Revolut")
			w.tx("spar-out", "Sparkasse", "2026-11-02", "-200.00", "Max Mustermann Umbuchung", revIBAN)
			w.tx("rev-in", "Revolut", "2026-11-03", "200.00", "Top up from Sparkasse", sparIBAN)
			w.tx("rev-out", "Revolut", "2026-11-10", "-50.00", "Transfer", sparIBAN)
			w.tx("spar-in", "Sparkasse", "2026-11-11", "50.00", "REVOLUT BANK UAB", "")
			// Salary of the same amount on another day: no evidence, no pair.
			w.tx("salary", "Sparkasse", "2026-11-03", "200.00", "Arbeitgeber GmbH Lohn", "DE02120300000000202051")
		}, map[string]string{"spar-out→rev-in": "transfer", "rev-out→spar-in": "transfer"}},

		{"amex settlement, several statements", func(w *pairWorld) {
			w.account("Sparkasse", w.me, false, KindChecking, sparIBAN, "Sparkasse Musterstadt")
			w.account("Kreditkarte", w.me, false, KindCard, "", "American Express")
			w.tx("sett-oct", "Sparkasse", "2026-10-05", "-1234.56", "AMERICAN EXPRESS EUROPE S.A. Lastschrift", "")
			w.tx("pay-oct", "Kreditkarte", "2026-10-09", "1234.56", "ZAHLUNG/ÜBERWEISUNG ERHALTEN BESTEN DANK", "")
			w.tx("sett-nov", "Sparkasse", "2026-11-05", "-980.10", "AMERICAN EXPRESS EUROPE S.A. Lastschrift", "")
			w.tx("pay-nov", "Kreditkarte", "2026-11-06", "980.10", "ZAHLUNG ERHALTEN", "")
			// A purchase on the card stays spending.
			w.tx("rewe", "Kreditkarte", "2026-11-04", "-980.10", "REWE Markt Berlin", "")
		}, map[string]string{"sett-oct→pay-oct": "card_settlement", "sett-nov→pay-nov": "card_settlement"}},

		{"paypal funding and purchase", func(w *pairWorld) {
			w.account("Sparkasse", w.me, false, KindChecking, sparIBAN, "Sparkasse Musterstadt")
			w.account("PayPal", w.me, false, KindWallet, "", "PayPal")
			w.tx("bank", "Sparkasse", "2026-11-12", "-59.90", "PayPal Europe S.a.r.l. et Cie Ihr Einkauf bei Zalando SE", "")
			w.tx("funding", "PayPal", "2026-11-10", "59.90", "Bankkonto Lastschrift", "")
			w.tx("purchase", "PayPal", "2026-11-10", "-59.90", "Zalando SE", "")
		}, map[string]string{"bank→funding": "wallet_funding"}},

		{"paypal purchase without a funding row", func(w *pairWorld) {
			w.account("Sparkasse", w.me, false, KindChecking, sparIBAN, "Sparkasse Musterstadt")
			w.account("PayPal", w.me, false, KindWallet, "", "PayPal")
			w.tx("bank", "Sparkasse", "2026-11-12", "-12.99", "PayPal Europe Ihr Einkauf bei Netflix", "")
			w.tx("netflix", "PayPal", "2026-11-11", "-12.99", "Netflix International B.V.", "")
			// Another PayPal purchase of the same amount at another merchant does not compete.
			w.tx("spotify", "PayPal", "2026-11-11", "-12.99", "Spotify AB", "")
		}, map[string]string{"bank→netflix": "wallet_purchase"}},

		{"klarna repayment weeks after the purchase", func(w *pairWorld) {
			w.account("Sparkasse", w.me, false, KindChecking, sparIBAN, "Sparkasse Musterstadt")
			w.account("Klarna", w.me, false, KindBNPL, "", "Klarna")
			w.tx("purchase", "Klarna", "2026-10-01", "-89.00", "H&M", "")
			w.tx("repay", "Sparkasse", "2026-10-30", "-89.00", "Klarna Bank AB Zahlung", "")
			// Repayment credited on the Klarna account: a funding pair (wins over the purchase).
			w.tx("repay2", "Sparkasse", "2026-11-14", "-45.00", "KLARNA BANK AB", "")
			w.tx("credit2", "Klarna", "2026-11-15", "45.00", "Payment received", "")
			w.tx("purchase2", "Klarna", "2026-11-01", "-45.00", "Zara", "")
		}, map[string]string{"repay→purchase": "wallet_purchase", "repay2→credit2": "wallet_funding"}},

		{"partial refund stays alone", func(w *pairWorld) {
			w.account("Sparkasse", w.me, false, KindChecking, sparIBAN, "Sparkasse Musterstadt")
			w.account("PayPal", w.me, false, KindWallet, "", "PayPal")
			w.tx("bank", "Sparkasse", "2026-11-12", "-50.00", "PayPal Europe Ihr Einkauf bei Otto", "")
			w.tx("funding", "PayPal", "2026-11-12", "50.00", "Bankkonto", "")
			w.tx("purchase", "PayPal", "2026-11-12", "-50.00", "Otto GmbH", "")
			w.tx("refund", "PayPal", "2026-11-14", "20.00", "Otto GmbH Rückerstattung", "")
			// A refund sent back to the bank: wallet withdrawal ↔ bank credit.
			w.tx("withdraw", "PayPal", "2026-11-20", "-20.00", "Abbuchung auf Bankkonto", "")
			w.tx("bank-in", "Sparkasse", "2026-11-21", "20.00", "PayPal Europe Gutschrift", "")
		}, map[string]string{"bank→funding": "wallet_funding", "withdraw→bank-in": "transfer"}},

		{"same amount twice on the same day: ambiguous", func(w *pairWorld) {
			w.account("Sparkasse", w.me, false, KindChecking, sparIBAN, "Sparkasse Musterstadt")
			w.account("Revolut", w.me, false, KindChecking, revIBAN, "Revolut")
			w.tx("out1", "Sparkasse", "2026-11-02", "-100.00", "Revolut", "")
			w.tx("out2", "Sparkasse", "2026-11-02", "-100.00", "Revolut", "")
			w.tx("in1", "Revolut", "2026-11-03", "100.00", "Top up", "")
			w.tx("in2", "Revolut", "2026-11-03", "100.00", "Top up", "")
		}, map[string]string{}},

		{"too far apart", func(w *pairWorld) {
			w.account("Sparkasse", w.me, false, KindChecking, sparIBAN, "Sparkasse Musterstadt")
			w.account("Revolut", w.me, false, KindChecking, revIBAN, "Revolut")
			w.tx("out", "Sparkasse", "2026-11-02", "-100.00", "Revolut", "")
			w.tx("in", "Revolut", "2026-11-09", "100.00", "Top up", "")
		}, map[string]string{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := newPairWorld()
			tc.build(w)
			samePairs(t, w.run(w.me), tc.want)
		})
	}
}

func TestFindPairsVisibility(t *testing.T) {
	w := newPairWorld()
	// Owner: shared Sparkasse, private Revolut. Spouse: shared N26.
	w.account("Sparkasse", w.me, true, KindChecking, sparIBAN, "Sparkasse Musterstadt")
	w.account("Revolut", w.me, false, KindChecking, revIBAN, "Revolut")
	w.account("N26", w.spouse, true, KindChecking, "DE02100100100006820101", "N26")
	w.tx("spar-out", "Sparkasse", "2026-11-02", "-300.00", "Revolut Umbuchung", revIBAN)
	w.tx("rev-in", "Revolut", "2026-11-02", "300.00", "Top up", sparIBAN)
	w.tx("spar-out2", "Sparkasse", "2026-11-05", "-80.00", "N26 Anna", "DE02100100100006820101")
	w.tx("n26-in", "N26", "2026-11-05", "80.00", "Sparkasse Max", sparIBAN)

	// The owner pairs the shared row with the private one (both theirs) and the two shared rows.
	samePairs(t, w.run(w.me), map[string]string{"spar-out→rev-in": "transfer", "spar-out2→n26-in": "transfer"})

	// The spouse sees no private booking of the owner (RLS): only the shared pair is possible.
	var spouseView []pairTx
	for _, x := range w.txs {
		if x.Shared || x.OwnerID == w.spouse {
			spouseView = append(spouseView, x)
		}
	}
	w.txs = spouseView
	samePairs(t, w.run(w.spouse), map[string]string{"spar-out2→n26-in": "transfer"})

	// A private booking of one member never pairs with the other member's booking.
	w2 := newPairWorld()
	w2.account("Sparkasse", w2.me, false, KindChecking, sparIBAN, "Sparkasse Musterstadt")
	w2.account("N26", w2.spouse, true, KindChecking, "DE02100100100006820101", "N26")
	w2.tx("out", "Sparkasse", "2026-11-05", "-80.00", "N26", "DE02100100100006820101")
	w2.tx("in", "N26", "2026-11-05", "80.00", "Max", sparIBAN)
	samePairs(t, w2.run(w2.me), map[string]string{})
}

func TestFindPairsOverrides(t *testing.T) {
	w := newPairWorld()
	w.account("Sparkasse", w.me, false, KindChecking, sparIBAN, "Sparkasse Musterstadt")
	w.account("Revolut", w.me, false, KindChecking, revIBAN, "Revolut")
	out := w.tx("out", "Sparkasse", "2026-11-02", "-100.00", "Revolut", "")
	w.tx("in", "Revolut", "2026-11-02", "100.00", "Top up", "")
	for i := range w.txs {
		if w.txs[i].ID == out {
			w.txs[i].Override = OverrideSpending
		}
	}
	samePairs(t, w.run(w.me), map[string]string{})
}

func TestGuessKind(t *testing.T) {
	tests := []struct {
		bank, name, product, cash string
		want                      AccountKind
	}{
		{"American Express", "Kreditkarte", "", "CARD", KindCard},
		{"American Express", "", "", "", KindCard},
		{"PayPal", "PayPal", "", "CACC", KindWallet},
		{"Klarna", "Klarna Konto", "", "", KindBNPL},
		{"Revolut", "Main account", "", "CACC", KindChecking},
		{"Sparkasse Musterstadt", "Giro …1234", "Girokonto", "CACC", KindChecking},
		{"DKB", "Visa Kreditkarte", "", "", KindCard},
		{"ING", "Extra-Konto", "Tagesgeld", "SVGS", KindSavings},
	}
	for _, tc := range tests {
		if got := guessKind(tc.bank, tc.name, tc.product, tc.cash); got != tc.want {
			t.Errorf("guessKind(%q, %q) = %s, want %s", tc.bank, tc.name, got, tc.want)
		}
	}
}

// txParty adds a booking with a counterparty name of its own (party) and a purpose text.
func (w *pairWorld) txParty(label, account, date, amount, party, purpose string) uuid.UUID {
	id := w.tx(label, account, date, amount, party+" "+purpose, "")
	w.txs[len(w.txs)-1].Party = matchKey(party)
	return id
}

// Review findings: a lookalike on the card or wallet must not take the real payment's place, tied
// funding credits are taken once the purchase names the debit, Klarna instalments and invoices,
// chains of equal transfers.
func TestFindPairsReview(t *testing.T) {
	tests := []struct {
		name  string
		build func(w *pairWorld)
		want  map[string]string
	}{
		{"amex merchant refund does not replace the card payment", func(w *pairWorld) {
			w.account("Sparkasse", w.me, false, KindChecking, sparIBAN, "Sparkasse Musterstadt")
			w.account("Kreditkarte", w.me, false, KindCard, "", "American Express")
			w.tx("sett", "Sparkasse", "2026-11-05", "-120.00", "AMERICAN EXPRESS EUROPE S.A. Lastschrift", "")
			w.txParty("refund", "Kreditkarte", "2026-11-04", "120.00", "AMAZON EU SARL", "Gutschrift")
			w.tx("pay", "Kreditkarte", "2026-11-08", "120.00", "ZAHLUNG ERHALTEN BESTEN DANK", "")
		}, map[string]string{"sett→pay": "card_settlement"}},

		{"paypal friend's payment is not funding; the debit goes to the purchase", func(w *pairWorld) {
			w.account("Sparkasse", w.me, false, KindChecking, sparIBAN, "Sparkasse Musterstadt")
			w.account("PayPal", w.me, false, KindWallet, "", "PayPal")
			w.tx("bank", "Sparkasse", "2026-11-12", "-25.00", "PayPal Europe S.a.r.l. et Cie PP.4512.PP", "")
			w.txParty("friend", "PayPal", "2026-11-11", "25.00", "Anna Schmidt", "Zahlung erhalten")
			w.txParty("ebay", "PayPal", "2026-11-11", "-25.00", "eBay GmbH", "Zahlung gesendet")
		}, map[string]string{"bank→ebay": "wallet_purchase"}},

		{"paypal refund on the bank is not the purchase's counterpart", func(w *pairWorld) {
			w.account("Sparkasse", w.me, false, KindChecking, sparIBAN, "Sparkasse Musterstadt")
			w.account("PayPal", w.me, false, KindWallet, "", "PayPal")
			w.txParty("purchase", "PayPal", "2026-11-10", "-59.90", "Zalando SE", "Bestellung 4711")
			w.tx("bank-in", "Sparkasse", "2026-11-12", "59.90", "PayPal Europe Rückzahlung Zalando", "")
		}, map[string]string{}},

		{"two equal paypal purchases: interchangeable funding credits are taken", func(w *pairWorld) {
			w.account("Sparkasse", w.me, false, KindChecking, sparIBAN, "Sparkasse Musterstadt")
			w.account("PayPal", w.me, false, KindWallet, "", "PayPal")
			w.tx("bank-spotify", "Sparkasse", "2026-11-12", "-9.99", "PayPal Europe Ihr Einkauf bei Spotify AB", "")
			w.tx("bank-disney", "Sparkasse", "2026-11-12", "-9.99", "PayPal Europe Ihr Einkauf bei Disney Plus", "")
			w.tx("f1", "PayPal", "2026-11-11", "9.99", "Bankkonto Lastschrift", "")
			w.tx("f2", "PayPal", "2026-11-11", "9.99", "Bankkonto Lastschrift", "")
			w.tx("spotify", "PayPal", "2026-11-11", "-9.99", "Spotify AB", "")
			w.tx("disney", "PayPal", "2026-11-11", "-9.99", "Disney Plus", "")
		}, nil},

		{"klarna instalments", func(w *pairWorld) {
			w.account("Sparkasse", w.me, false, KindChecking, sparIBAN, "Sparkasse Musterstadt")
			w.account("Klarna", w.me, false, KindBNPL, "", "Klarna")
			w.tx("ikea", "Klarna", "2026-09-01", "-100.00", "IKEA", "")
			w.tx("r1", "Sparkasse", "2026-09-02", "-33.33", "Klarna Bank AB Rate 1/3", "")
			w.tx("r2", "Sparkasse", "2026-10-02", "-33.33", "Klarna Bank AB Rate 2/3", "")
			w.tx("r3", "Sparkasse", "2026-11-02", "-33.34", "Klarna Bank AB Rate 3/3", "")
		}, map[string]string{"r1→ikea": "wallet_purchase", "r2→ikea": "wallet_purchase", "r3→ikea": "wallet_purchase"}},

		{"klarna instalment that may repay another purchase: left alone", func(w *pairWorld) {
			w.account("Sparkasse", w.me, false, KindChecking, sparIBAN, "Sparkasse Musterstadt")
			w.account("Klarna", w.me, false, KindBNPL, "", "Klarna")
			w.tx("ikea", "Klarna", "2026-09-01", "-90.00", "IKEA", "")
			w.tx("r1", "Sparkasse", "2026-09-02", "-30.00", "Klarna Bank AB", "")
			w.tx("r2", "Sparkasse", "2026-10-02", "-30.00", "Klarna Bank AB", "")
			w.tx("hm", "Klarna", "2026-10-20", "-30.00", "H&M", "")
			w.tx("r3", "Sparkasse", "2026-11-01", "-30.00", "Klarna Bank AB", "")
		}, map[string]string{}},

		{"klarna monthly invoice", func(w *pairWorld) {
			w.account("Sparkasse", w.me, false, KindChecking, sparIBAN, "Sparkasse Musterstadt")
			w.account("Klarna", w.me, false, KindBNPL, "", "Klarna")
			w.tx("a", "Klarna", "2026-10-03", "-20.00", "Zara", "")
			w.tx("b", "Klarna", "2026-10-15", "-40.00", "Otto", "")
			w.tx("c", "Klarna", "2026-10-20", "-15.00", "dm", "")
			w.tx("invoice", "Sparkasse", "2026-11-10", "-60.00", "Klarna Bank AB Monatsrechnung", "")
		}, map[string]string{"invoice→b": "wallet_purchase"}},

		{"chain of equal top-ups", func(w *pairWorld) {
			w.account("Sparkasse", w.me, false, KindChecking, sparIBAN, "Sparkasse Musterstadt")
			w.account("Revolut", w.me, false, KindChecking, revIBAN, "Revolut")
			w.tx("o1", "Sparkasse", "2026-11-01", "-50.00", "Revolut", "")
			w.tx("i1", "Revolut", "2026-11-02", "50.00", "Top up", "")
			w.tx("o2", "Sparkasse", "2026-11-03", "-50.00", "Revolut", "")
			w.tx("i2", "Revolut", "2026-11-04", "50.00", "Top up", "")
			w.tx("o3", "Sparkasse", "2026-11-05", "-50.00", "Revolut", "")
			w.tx("i3", "Revolut", "2026-11-06", "50.00", "Top up", "")
		}, map[string]string{"o1→i1": "transfer", "o2→i2": "transfer", "o3→i3": "transfer"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := newPairWorld()
			tc.build(w)
			got := w.run(w.me)
			if tc.want == nil {
				// The funding case: each debit takes one of the (interchangeable) credits; the
				// purchases stay the spending.
				a, b := map[string]string{"bank-spotify→f1": "wallet_funding", "bank-disney→f2": "wallet_funding"},
					map[string]string{"bank-spotify→f2": "wallet_funding", "bank-disney→f1": "wallet_funding"}
				if got["bank-spotify→f1"] != "" {
					samePairs(t, got, a)
				} else {
					samePairs(t, got, b)
				}
				return
			}
			samePairs(t, got, tc.want)
		})
	}
}

func TestSparkasseIsNotACard(t *testing.T) {
	if got := guessKind("Landesbank Berlin AG - Sparkasse Musterstadt", "Girokonto", "", "CACC"); got != KindChecking {
		t.Fatalf("kind = %s", got)
	}
	if _, ok := cardSettlementRule(candidate{Amount: decimal.RequireFromString("-10"),
		Counterparty: "Landesbank Berlin AG", Purpose: "Entgelt Kontoführung"}, map[string]bool{}); ok {
		t.Fatal("a Landesbank Berlin debit is not a card settlement")
	}
}
