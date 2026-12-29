package finance

import (
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	investport "github.com/siriusfreak/lifeholder/internal/invest/port"
)

func TestRefTokens(t *testing.T) {
	got := refTokens(" NOTPROVIDED ", "4ZJ2224ABCD1234", "5WX12345AB1234567",
		"PP.8392.PP . REWE, Ihr Einkauf bei REWE 1041234567890 DE89370400440532013000 2026-11-05")
	for _, want := range []string{"4ZJ2224ABCD1234", "5WX12345AB1234567", "1041234567890"} {
		if !slices.Contains(got, want) {
			t.Errorf("refTokens = %v, missing %s", got, want)
		}
	}
	for _, not := range []string{"NOTPROVIDED", "DE89370400440532013000", "PP", "8392", "2026"} {
		if slices.Contains(got, not) {
			t.Errorf("refTokens = %v, has %s", got, not)
		}
	}
	// The whole end-to-end id counts (whitespace removed).
	if e := refTokens("E2E-2026-11-05 001", "", ""); !slices.Contains(e, "E2E-2026-11-05001") {
		t.Errorf("e2e tokens = %v", e)
	}
}

// A shared reference settles what amount and date leave open: two equal top-ups on one day.
func TestFindPairsSharedReference(t *testing.T) {
	w := newPairWorld()
	w.account("Sparkasse", w.me, false, KindChecking, sparIBAN, "Sparkasse Musterstadt")
	w.account("Revolut", w.me, false, KindChecking, revIBAN, "Revolut")
	out1 := w.tx("out1", "Sparkasse", "2026-11-02", "-100.00", "Umbuchung", revIBAN)
	out2 := w.tx("out2", "Sparkasse", "2026-11-02", "-100.00", "Umbuchung", revIBAN)
	in1 := w.tx("in1", "Revolut", "2026-11-03", "100.00", "Top up", sparIBAN)
	in2 := w.tx("in2", "Revolut", "2026-11-03", "100.00", "Top up", sparIBAN)
	samePairs(t, w.run(w.me), map[string]string{}) // a tie: nothing

	set := func(id uuid.UUID, refs ...string) {
		for i := range w.txs {
			if w.txs[i].ID == id {
				w.txs[i].Refs = refs
			}
		}
	}
	set(out1, "E2E20261102A0001")
	set(in1, "E2E20261102A0001")
	set(out2, "E2E20261102B0002")
	set(in2, "E2E20261102B0002")
	samePairs(t, w.run(w.me), map[string]string{"out1→in1": "transfer", "out2→in2": "transfer"})

	// A reference on more than two bookings (a mandate) is a series, not one movement.
	set(out1, "MANDATE12345678")
	set(in1, "MANDATE12345678")
	set(out2, "MANDATE12345678")
	set(in2, "MANDATE12345678")
	samePairs(t, w.run(w.me), map[string]string{})
}

// PayPal's SEPA creditor id names PayPal even when the bank text does not.
func TestFindPairsPayPalCreditor(t *testing.T) {
	w := newPairWorld()
	w.account("Sparkasse", w.me, false, KindChecking, sparIBAN, "Sparkasse Musterstadt")
	w.account("PayPal", w.me, false, KindWallet, "", "PayPal")
	for id, a := range w.accounts {
		if a.Kind == KindWallet {
			a.Inst = "paypal"
			w.accounts[id] = a
		}
	}
	d := w.tx("debit", "Sparkasse", "2026-11-12", "-25.00", "PP Europe Lastschrift", "")
	w.tx("funding", "PayPal", "2026-11-11", "25.00", "Bankkonto Lastschrift", "")
	samePairs(t, w.run(w.me), map[string]string{})
	for i := range w.txs {
		if w.txs[i].ID == d {
			w.txs[i].CreditorID = "LU96ZZZ0000000000000000058"
		}
	}
	samePairs(t, w.run(w.me), map[string]string{"debit→funding": "wallet_funding"})
}

// Rejected pairs are never made again.
func TestFindPairsRejected(t *testing.T) {
	w := newPairWorld()
	w.account("Sparkasse", w.me, false, KindChecking, sparIBAN, "Sparkasse Musterstadt")
	w.account("Revolut", w.me, false, KindChecking, revIBAN, "Revolut")
	a := w.tx("out", "Sparkasse", "2026-11-02", "-200.00", "Umbuchung", revIBAN)
	b := w.tx("in", "Revolut", "2026-11-03", "200.00", "Top up", sparIBAN)
	samePairs(t, w.run(w.me), map[string]string{"out→in": "transfer"})
	edges := findPairs(pairInput{Me: w.me, Accounts: w.accounts, Txs: w.txs, Fixed: map[uuid.UUID]bool{},
		Rejected: map[pairKey]bool{keyOf(b, a): true}})
	if len(edges) != 0 {
		t.Fatalf("rejected pair made again: %+v", edges)
	}
}

func move(owner uuid.UUID, shared bool, broker, ref, date, amount string) investport.CashMovement {
	return investport.CashMovement{ID: uuid.New(), AccountID: uuid.New(), OwnerID: owner, Shared: shared, Broker: broker,
		AccountLabel: "IBKR " + ref, AccountRef: ref, Date: day(date), Amount: decimal.RequireFromString(amount), Currency: "EUR"}
}

func TestBrokerEdges(t *testing.T) {
	w := newPairWorld()
	w.account("Sparkasse", w.me, false, KindChecking, sparIBAN, "Sparkasse Musterstadt")
	w.account("Joint", w.spouse, true, KindChecking, revIBAN, "Sparkasse Musterstadt")
	dep := w.tx("dep", "Sparkasse", "2026-11-03", "-1000.00", "Interactive Brokers Ireland U1234567", "")
	wd := w.tx("wd", "Sparkasse", "2026-11-20", "500.00", "INTERACTIVE BROKERS IRELAND LIMITED", "")
	weak := w.tx("weak", "Sparkasse", "2026-11-04", "-300.00", "Max Mustermann", "")
	far := w.tx("far", "Sparkasse", "2026-10-01", "-1000.00", "Interactive Brokers", "")
	joint := w.tx("joint", "Joint", "2026-11-05", "-700.00", "Trade Republic", "")
	moves := []investport.CashMovement{
		move(w.me, false, "ibkr", "U1234567", "2026-11-05", "1000.00"),
		move(w.me, false, "ibkr", "U1234567", "2026-11-18", "-500.00"),
		move(w.me, false, "ibkr", "U1234567", "2026-11-05", "300.00"),
		// The spouse's shared booking never links to the caller's private broker account.
		move(w.me, false, "trade_republic", "", "2026-11-06", "700.00"),
	}
	in := pairInput{Me: w.me, Accounts: w.accounts, Txs: w.txs, Fixed: map[uuid.UUID]bool{}}
	auto, weakEdges := in.brokerEdges(moves, map[uuid.UUID]bool{}, rejections{broker: map[[2]uuid.UUID]bool{}})
	got := map[uuid.UUID]uuid.UUID{}
	for _, e := range auto {
		got[e.A] = e.B
	}
	if got[dep] != moves[0].ID || got[wd] != moves[1].ID || len(got) != 2 {
		t.Fatalf("auto = %+v", auto)
	}
	if _, ok := got[far]; ok {
		t.Fatal("a debit a month earlier linked")
	}
	if len(weakEdges) != 1 || weakEdges[0].A != weak || weakEdges[0].B != moves[2].ID {
		t.Fatalf("weak = %+v", weakEdges)
	}
	for _, e := range append(auto, weakEdges...) {
		if e.A == joint {
			t.Fatal("a shared booking linked to a private broker account")
		}
	}
	// Rejected: neither linked nor offered.
	auto, weakEdges = in.brokerEdges(moves, map[uuid.UUID]bool{},
		rejections{broker: map[[2]uuid.UUID]bool{{weak, moves[2].ID}: true, {dep, moves[0].ID}: true}})
	if len(weakEdges) != 0 || len(auto) != 1 || auto[0].A != wd {
		t.Fatalf("after rejection auto = %+v weak = %+v", auto, weakEdges)
	}
}

func TestFindDuplicates(t *testing.T) {
	w := newPairWorld()
	w.account("Sparkasse", w.me, false, KindChecking, sparIBAN, "Sparkasse Musterstadt")
	csv := w.tx("csv", "Sparkasse", "2026-11-10", "-42.00", "REWE Markt GmbH", "")
	eb := w.tx("eb", "Sparkasse", "2026-11-12", "-42.00", "REWE", "")
	coffee1 := w.tx("c1", "Sparkasse", "2026-11-14", "-3.20", "Bäckerei", "")
	coffee2 := w.tx("c2", "Sparkasse", "2026-11-15", "-3.20", "Bäckerei", "")
	pend := w.tx("pend", "Sparkasse", "2026-11-16", "-19.99", "Netflix", "")
	booked := w.tx("booked", "Sparkasse", "2026-11-18", "-19.99", "NETFLIX.COM", "")
	imp1, imp2 := uuid.New(), uuid.New()
	for i := range w.txs {
		x := &w.txs[i]
		x.Source = TxCSV
		switch x.ID {
		case eb:
			x.Source, x.SourceID = TxEnableBanking, true
		case coffee1, coffee2:
			x.ImportID = imp1
		case pend:
			x.ImportID = imp1
		case booked:
			x.ImportID = imp2
		}
	}
	in := pairInput{Me: w.me, Accounts: w.accounts, Txs: w.txs}
	in.refs = refIndex(w.txs)
	got := findDuplicates(in, nil, nil, nil, nil)
	byHide := map[uuid.UUID]dupEdge{}
	for _, d := range got {
		byHide[d.hide] = d
	}
	if d, ok := byHide[csv]; !ok || d.keep != eb || d.reason != ReasonCrossSource {
		t.Fatalf("csv/eb: %+v", got)
	}
	if d, ok := byHide[pend]; !ok || d.keep != booked || d.reason != ReasonPendingBooked {
		t.Fatalf("pending/booked: %+v", got)
	}
	if len(got) != 2 {
		t.Fatalf("two coffees of one file are not duplicates: %+v", got)
	}
	// Rejected or already decided: gone.
	if got := findDuplicates(in, nil, nil, nil, map[pairKey]bool{keyOf(csv, eb): true, keyOf(pend, booked): true}); len(got) != 0 {
		t.Fatalf("after rejection: %+v", got)
	}
}
