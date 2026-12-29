package invest

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/invest/port"
)

func TestOpenStocks(t *testing.T) {
	d := decimal.RequireFromString
	price := func(s string) *decimal.Decimal { v := d(s); return &v }
	asOf := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	stock := Instrument{ID: uuid.New(), ISIN: "DE000SYN0001", Name: "Synthetik AG", Kind: InstrumentStock}
	etf := Instrument{ID: uuid.New(), ISIN: "IE000SYN0002", Name: "Welt ETF", Kind: InstrumentETF}
	ps := []Position{
		{Instrument: stock, Quantity: d("10"), CostEUR: d("2000"), PriceEUR: price("80"), PriceAsOf: &asOf},
		{Instrument: etf, Quantity: d("10"), CostEUR: d("2000"), PriceEUR: price("80")},                         // a fund: KAP-INV
		{Instrument: stock, Quantity: d("5"), CostEUR: d("500")},                                                // no price
		{Instrument: stock, Quantity: d("5"), CostEUR: d("500"), PriceEUR: price("10"), UnknownCostQty: d("2")}, // cost unknown
	}
	got := openStocks(ps)
	if len(got) != 1 || got[0].Unrealized.String() != "-1200" || got[0].ValueEUR.String() != "800" || got[0].ISIN != "DE000SYN0001" {
		t.Fatalf("open stocks %+v", got)
	}
	// Two accounts at the same foreign broker keep both accounts' positions.
	a := port.AccountIncome{AccountID: uuid.New(), Broker: "ibkr", OpenStocks: got}
	b := port.AccountIncome{AccountID: uuid.New(), Broker: "ibkr", OpenStocks: got}
	if m := addIncome(a, b); len(m.OpenStocks) != 2 || len(a.OpenStocks) != 1 {
		t.Fatalf("merged %+v", m.OpenStocks)
	}
}
