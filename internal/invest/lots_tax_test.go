package invest

import (
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
)

// Shares bought before 2009 (Altbestand) and fund units bought before 2018 arrive by transfer:
// their sale books no result (tax-free, or §56 InvStG by hand) and says so; units bought here
// later keep their normal result.
func TestLedgerPreReformLots(t *testing.T) {
	tr := ev(KindTransferIn, stockX, "2026-09-22", "10", "1000", "")
	tr.Lots = []TransferLot{knownLot("2005-03-01", "4", "400"), knownLot("2012-06-01", "6", "600")}
	evs := []Event{tr, ev(KindSell, stockX, "2026-10-01", "5", "1000", "")} // 200 / unit
	y := Replay(foreign, evs, PriceBook{}, day("2026-11-20")).Year(2026)
	// 4 Altbestand units: no result; 1 unit of the 2012 lot: 200 − 100.
	eqDec(t, "stock gains", y.StockGains, "100")
	if !slices.Contains(y.Warnings(), "altbestand:"+stockX.ISIN) {
		t.Errorf("warnings = %v", y.Warnings())
	}

	ftr := ev(KindTransferIn, etfW, "2026-09-22", "10", "1000", "")
	ftr.Lots = []TransferLot{knownLot("2015-01-05", "10", "500")}
	fevs := []Event{ftr, ev(KindBuy, etfW, "2026-09-25", "5", "-500", ""), ev(KindSell, etfW, "2026-10-01", "12", "1440", "")}
	fy := Replay(foreign, fevs, PriceBook{}, day("2026-11-20")).Year(2026)
	// 10 pre-2018 units: no result; 2 units bought here: 2 × (120 − 100).
	eqDec(t, "fund result", fy.Realized(), "40")
	if !slices.Contains(fy.Warnings(), "fund_pre2018:"+etfW.ISIN) {
		t.Errorf("fund warnings = %v", fy.Warnings())
	}

	// A lot bought in 2009 or later (stocks) / 2018 or later (funds) books normally.
	tr.Lots = []TransferLot{knownLot("2009-01-01", "10", "1000")}
	evs[0] = tr
	y = Replay(foreign, evs, PriceBook{}, day("2026-11-20")).Year(2026)
	eqDec(t, "stock gains 2009", y.StockGains, "500")
	if len(y.Warnings()) != 0 {
		t.Errorf("warnings 2009 = %v", y.Warnings())
	}
}

// Units of unknown cost are counted, not valued at 0: the position says how many there are.
func TestLedgerUnknownCostPosition(t *testing.T) {
	tr := ev(KindTransferIn, stockX, "2026-09-22", "10", "1000", "")
	tr.Lots = []TransferLot{knownLot("2020-01-02", "5", "400"),
		{AcquiredOn: day("2021-01-02"), Quantity: d("5"), Currency: "EUR", FXRate: d("1")}}
	ps := Replay(foreign, []Event{tr}, PriceBook{}, day("2026-11-20")).Positions()
	if len(ps) != 1 {
		t.Fatalf("positions = %+v", ps)
	}
	eqDec(t, "cost", ps[0].CostEUR, "400")
	eqDec(t, "unknown", ps[0].UnknownCostQty, "5")

	tr.Lots = nil
	ps = Replay(foreign, []Event{tr}, PriceBook{}, day("2026-11-20")).Positions()
	eqDec(t, "unknown without lots", ps[0].UnknownCostQty, "0")
}

// Units leaving without a sale that take the owner's lots are flagged.
func TestLedgerTransferOutTakesUserLots(t *testing.T) {
	tr := ev(KindTransferIn, stockX, "2026-09-22", "5", "500", "")
	tr.Lots = []TransferLot{knownLot("2022-01-03", "5", "250")}
	evs := []Event{ev(KindBuy, stockX, "2026-01-10", "5", "-500", ""), tr, ev(KindTransferOut, stockX, "2026-10-01", "5", "0", "")}
	y := Replay(foreign, evs, PriceBook{}, day("2026-11-20")).Year(2026)
	if !slices.Contains(y.Warnings(), "lots_reduced:"+stockX.ISIN) {
		t.Errorf("warnings = %v", y.Warnings())
	}
	// Taking only units bought here is not flagged.
	evs[1].Lots = []TransferLot{knownLot("2026-09-01", "5", "250")}
	y = Replay(foreign, evs, PriceBook{}, day("2026-11-20")).Year(2026)
	if len(y.Warnings()) != 0 {
		t.Errorf("warnings = %v", y.Warnings())
	}
	// More units leaving than held is oversold, like a sale.
	evs = []Event{ev(KindTransferOut, stockX, "2026-10-01", "1", "0", "")}
	if w := Replay(foreign, evs, PriceBook{}, day("2026-11-20")).Year(2026).Warnings(); !slices.Contains(w, "oversold:"+stockX.ISIN) {
		t.Errorf("transfer out of nothing: %v", w)
	}
}

func TestBuildLotsBounds(t *testing.T) {
	rules := lotRules{received: day("2026-09-22"), today: day("2026-11-20"), currencies: map[string]bool{"USD": true}}
	for name, in := range map[string]LotInput{
		"huge quantity": {AcquiredOn: day("2020-01-02"), Quantity: d("2000000000"), Price: dp("1")},
		"huge price":    {AcquiredOn: day("2020-01-02"), Quantity: d("0.001"), Price: dp("99999999999")},
		"huge cost":     {AcquiredOn: day("2020-01-02"), Quantity: d("100000"), Price: dp("99999999")},
		"huge total":    {AcquiredOn: day("2020-01-02"), Quantity: d("1"), Total: dp("99999999999999")},
		"huge rate":     {AcquiredOn: day("2020-01-02"), Quantity: d("1"), Total: dp("10"), Currency: "USD", FXRate: dp("9999999")},
		"huge EUR":      {AcquiredOn: day("2020-01-02"), Quantity: d("1"), Total: dp("10"), Currency: "USD", CostEUR: dp("99999999999")},
		"huge via rate": {AcquiredOn: day("2020-01-02"), Quantity: d("1"), Total: dp("9000000000"), Currency: "USD", FXRate: dp("900")},
	} {
		if _, _, err := buildLots([]LotInput{in}, rules); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	many := make([]LotInput, 3)
	for i := range many {
		many[i] = LotInput{AcquiredOn: day("2020-01-02"), Quantity: d("1"), Total: dp("4000000000")}
	}
	if _, _, err := buildLots(many, rules); !errors.Is(err, ErrInvalid) {
		t.Errorf("sum: err = %v", err)
	}
}

func TestManualTransferCannotShrinkBelowSold(t *testing.T) {
	f := newFixture(t)
	a := f.hh.A
	acct, _, err := f.svc.CreateAccount(ctx, a, CreateAccountInput{Broker: BrokerOther, AccountRef: "comdirect", Label: "Depot"})
	if err != nil {
		t.Fatal(err)
	}
	in := TransferInput{AccountID: acct.ID, ISIN: "DE0007164600", Name: "SAP", ReceivedOn: day("2026-09-01"),
		Lots: []LotInput{{AcquiredOn: day("2020-01-02"), Quantity: d("10"), Price: dp("100")}}}
	e, err := f.svc.CreateTransfer(ctx, a, in)
	if err != nil {
		t.Fatal(err)
	}
	// 8 units sold after the transfer arrived.
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO broker_events (owner_id, household_id, visibility, account_id, instrument_id, kind,
			trade_date, quantity, currency, amount, fx_rate, amount_eur, description, source, source_id, raw)
			VALUES ($1, $2, 'private', $3, $4, 'sell', '2026-10-01', 8, 'EUR', 1200, 1, 1200, 'sell', 'manual', 'test-sell', '{}')`,
			a.UserID, a.HouseholdID, acct.ID, e.Instrument.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	five := []LotInput{{AcquiredOn: day("2020-01-02"), Quantity: d("5"), Price: dp("100")}}
	if _, err := f.svc.SetTransferLots(ctx, a, e.ID, five); !errors.Is(err, ErrLotsBelowSold) {
		t.Fatalf("shrink below sold: %v", err)
	}
	if got, err := f.svc.Transfer(ctx, a, e.ID); err != nil || !got.Quantity.Equal(d("10")) || !got.Lots[0].Quantity.Equal(d("10")) {
		t.Fatalf("after refused edit: %+v %v", got, err)
	}
	// Shrinking to what was sold, or growing, is fine.
	eight := []LotInput{{AcquiredOn: day("2020-01-02"), Quantity: d("3"), Price: dp("100")},
		{AcquiredOn: day("2021-01-04"), Quantity: d("5"), Price: dp("120")}}
	if got, err := f.svc.SetTransferLots(ctx, a, e.ID, eight); err != nil || !got.Quantity.Equal(d("8")) {
		t.Fatalf("shrink to sold: %+v %v", got, err)
	}

	// Amounts beyond the columns are a validation error, not a database overflow.
	in.Lots = []LotInput{{AcquiredOn: day("2020-01-02"), Quantity: d("100000"), Price: dp("99999999999")}}
	if _, err := f.svc.CreateTransfer(ctx, a, in); !errors.Is(err, ErrInvalid) {
		t.Errorf("overflow: %v", err)
	}
}
