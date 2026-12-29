package invest

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

// An account is valued on each day with the events up to it: before its first event it has no
// entry, a holding without a mark takes its last trade price, a later mark replaces it, and the
// cash follows deposits and trades.
func TestValueAccount(t *testing.T) {
	a := Account{ID: uuid.New(), OwnerID: uuid.New(), Broker: BrokerIBKR, Label: "IBKR"}
	evs := []Event{
		ev(KindDeposit, nil, "2026-08-04", "", "1500.00", "0"),
		ev(KindBuy, etfW, "2026-08-05", "10", "-1000.00", "1.00"),
		ev(KindTransferIn, stockX, "2026-09-10", "2", "300.00", "0"),
	}
	prices := PriceBook{}
	prices.Add(etfW.ID, PriceMark{AsOf: day("2026-09-30"), PriceEUR: d("120")})
	prices.Add(etfW.ID, PriceMark{AsOf: day("2026-10-15"), PriceEUR: d("130")})
	days := []time.Time{day("2026-07-31"), day("2026-08-31"), day("2026-09-30")}
	vs := valueAccount(a, evs, prices, days)
	if len(vs) != 2 {
		t.Fatalf("valuations %+v", vs)
	}
	eqDec(t, "august securities", vs[0].Securities, "1000.00")
	eqDec(t, "august cash", vs[0].Cash, "499.00")
	// September: the ETF at its 30.9. mark (not the later one), the transferred shares at their
	// transfer value.
	eqDec(t, "september securities", vs[1].Securities, "1500.00")
	eqDec(t, "september cash", vs[1].Cash, "499.00")
}

// A share plan holds no cash: the sell-to-cover's proceeds paid the vest's wage tax (and other
// proceeds go to the owner's bank). Its realized result is unchanged (the ledger, not the cash).
func TestValueAccountPlanNoCash(t *testing.T) {
	plan := Account{ID: uuid.New(), OwnerID: uuid.New(), Broker: BrokerEquatePlus, Label: "EquatePlus"}
	vest := ev(KindTransferIn, stockX, "2026-02-28", "100", "10000.00", "")
	vest.Source, vest.SourceID = SourceEquatePlus, VestSourcePrefix+"r1"
	stc := ev(KindSell, stockX, "2026-02-28", "45", "4500.00", "")
	stc.Source, stc.SourceID = SourceEquatePlus, SellToCoverSourcePrefix+"r1"
	prices := PriceBook{}
	prices.Add(stockX.ID, PriceMark{AsOf: day("2026-03-31"), PriceEUR: d("110")})
	vs := valueAccount(plan, []Event{vest, stc}, prices, []time.Time{day("2026-03-31")})
	if len(vs) != 1 || vs[0].CashUnknown {
		t.Fatalf("valuations %+v", vs)
	}
	eqDec(t, "plan securities", vs[0].Securities, "6050.00")
	eqDec(t, "plan cash", vs[0].Cash, "0")
	if c := cashEffect(stc); !c.IsZero() {
		t.Errorf("sell-to-cover cash effect %s", c)
	}
	// The ledger still realizes the sale (sold at the vest value: no gain).
	l := Replay(plan, []Event{vest, stc}, prices, day("2026-12-31"))
	if y := l.Year(2026); !y.Vests.SoldToCover.Equal(d("4500")) {
		t.Errorf("sold to cover %s", y.Vests.SoldToCover)
	}
}

// An account whose events carry no deposit or withdrawal (an export of trades only) counts its
// securities, not the negative cash its purchases add up to, and says so; with a deposit the cash
// counts again.
func TestValueAccountCashUnknown(t *testing.T) {
	tr := Account{ID: uuid.New(), OwnerID: uuid.New(), Broker: BrokerTradeRepublic, Label: "TR"}
	evs := []Event{
		ev(KindBuy, etfW, "2026-08-05", "10", "-1000.00", "1.00"),
		ev(KindDividend, etfW, "2026-09-01", "", "12.00", ""),
	}
	prices := PriceBook{}
	prices.Add(etfW.ID, PriceMark{AsOf: day("2026-09-30"), PriceEUR: d("120")})
	vs := valueAccount(tr, evs, prices, []time.Time{day("2026-09-30")})
	if len(vs) != 1 || !vs[0].CashUnknown {
		t.Fatalf("valuations %+v", vs)
	}
	eqDec(t, "securities", vs[0].Securities, "1200.00")
	eqDec(t, "cash left out", vs[0].Cash, "0")

	// Units that only arrived by transfer move no cash: nothing unknown.
	moved := valueAccount(tr, []Event{ev(KindTransferIn, etfW, "2026-08-05", "10", "1000.00", "")}, prices,
		[]time.Time{day("2026-09-30")})
	if len(moved) != 1 || moved[0].CashUnknown || !moved[0].Cash.IsZero() {
		t.Errorf("transfer only %+v", moved)
	}

	withDeposit := append([]Event{ev(KindDeposit, nil, "2026-08-01", "", "1500.00", "")}, evs...)
	vs = valueAccount(tr, withDeposit, prices, []time.Time{day("2026-09-30")})
	if len(vs) != 1 || vs[0].CashUnknown {
		t.Fatalf("with deposit %+v", vs)
	}
	eqDec(t, "cash", vs[0].Cash, "511.00")

	// A deposit that covers only part of the purchases: an incomplete history, not negative cash.
	partial := append([]Event{ev(KindDeposit, nil, "2026-08-01", "", "100.00", "")}, evs...)
	vs = valueAccount(tr, partial, prices, []time.Time{day("2026-09-30")})
	if len(vs) != 1 || !vs[0].CashUnknown {
		t.Fatalf("partial deposit %+v", vs)
	}
	eqDec(t, "partial cash left out", vs[0].Cash, "0")
	// IBKR lends on margin: its negative cash counts.
	ibkr := tr
	ibkr.Broker = BrokerIBKR
	vs = valueAccount(ibkr, partial, prices, []time.Time{day("2026-09-30")})
	if len(vs) != 1 || vs[0].CashUnknown {
		t.Fatalf("ibkr margin %+v", vs)
	}
	eqDec(t, "margin", vs[0].Cash, "-889.00")
}
