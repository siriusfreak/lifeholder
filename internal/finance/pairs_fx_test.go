package finance

import (
	"testing"

	"github.com/shopspring/decimal"

	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	investport "github.com/siriusfreak/lifeholder/internal/invest/port"
)

// usdRates: 1 EUR = 1.05 USD on Friday 2026-11-20 (Saturday's booking falls back to it).
func usdRates() fxport.Table {
	return fxport.NewTable(map[string][]fxport.Quote{
		"USD": {{Day: day("2026-11-20"), PerEUR: decimal.RequireFromString("1.05")}},
	})
}

// A EUR account funding a USD account pairs within 3 % at the ECB rate (§9.53), never beyond
// that, and never without the evidence an exact pair needs.
func TestFindPairsAcrossCurrencies(t *testing.T) {
	const usdIBAN = "DE44500105175407324931"
	build := func(credit, text string) (*pairWorld, pairInput) {
		w := newPairWorld()
		w.account("Sparkasse", w.me, false, KindChecking, sparIBAN, "Sparkasse Musterstadt")
		w.account("Dollar", w.me, false, KindChecking, usdIBAN, "Wise")
		w.tx("eur-out", "Sparkasse", "2026-11-20", "-200.00", "Max Mustermann Umbuchung", usdIBAN)
		id := w.tx("usd-in", "Dollar", "2026-11-21", credit, text, "")
		for i := range w.txs {
			if w.txs[i].ID == id {
				w.txs[i].Currency = "USD"
			}
		}
		return w, pairInput{Me: w.me, Accounts: w.accounts, Txs: w.txs, Fixed: nil, FX: usdRates()}
	}
	label := func(w *pairWorld, in pairInput) map[string]string {
		out := map[string]string{}
		for _, e := range findPairs(in) {
			out[w.labels[e.A]+"→"+w.labels[e.B]] = string(e.Kind)
		}
		return out
	}
	// 200 EUR = 210 USD; 205.80 USD is 2 % less (spread): one movement.
	w, in := build("205.80", "Top up from Sparkasse")
	samePairs(t, label(w, in), map[string]string{"eur-out→usd-in": "transfer"})
	// Without rates the currencies never pair.
	in.FX = fxport.Table{}
	samePairs(t, label(w, in), map[string]string{})
	// 199.00 USD is 5 % less: not the same money.
	w, in = build("199.00", "Top up from Sparkasse")
	samePairs(t, label(w, in), map[string]string{})
	// Within the tolerance but the credit names nothing and the debit names no IBAN: no evidence.
	w = newPairWorld()
	w.account("Sparkasse", w.me, false, KindChecking, sparIBAN, "Sparkasse Musterstadt")
	w.account("Dollar", w.me, false, KindChecking, usdIBAN, "Wise")
	w.tx("eur-out", "Sparkasse", "2026-11-20", "-200.00", "Max Mustermann", "")
	w.tx("usd-in", "Dollar", "2026-11-21", "205.80", "Incoming payment", "")
	w.txs[1].Currency = "USD"
	samePairs(t, label(w, pairInput{Me: w.me, Accounts: w.accounts, Txs: w.txs, FX: usdRates()}), map[string]string{})
}

// A EUR transfer to the broker's USD cash account links within 3 % with evidence only.
func TestRateBrokerAcrossCurrencies(t *testing.T) {
	w := newPairWorld()
	w.account("Sparkasse", w.me, false, KindChecking, sparIBAN, "Sparkasse Musterstadt")
	w.tx("eur-out", "Sparkasse", "2026-11-20", "-1000.00", "Interactive Brokers U1234567", "")
	in := pairInput{Me: w.me, Accounts: w.accounts, Txs: w.txs, FX: usdRates()}
	m := investport.CashMovement{OwnerID: w.me, Broker: "ibkr", AccountRef: "U1234567", Date: day("2026-11-21"),
		Amount: decimal.RequireFromString("1040.00"), Currency: "USD"}
	if _, ev, ok := in.rateBroker(w.txs[0], m, rejections{}); !ok || ev == 0 {
		t.Fatalf("EUR → USD deposit within 1 %%: ok=%v ev=%d", ok, ev)
	}
	m.Amount = decimal.RequireFromString("1000.00") // 4.8 % off
	if _, _, ok := in.rateBroker(w.txs[0], m, rejections{}); ok {
		t.Fatal("a deposit 4.8 % off linked")
	}
	w.txs[0].Text = pairText("Max Mustermann")
	m.Amount = decimal.RequireFromString("1050.00")
	if _, _, ok := in.rateBroker(w.txs[0], m, rejections{}); ok {
		t.Fatal("a cross-currency link without evidence")
	}
}
