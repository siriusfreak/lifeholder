package invest

import (
	"testing"

	"github.com/google/uuid"

	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	payrollport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// A vest whose window holds no record of the security (the shares stayed at the plan, a later
// transfer moved another tranche) still names the employer's security: the plan's records first,
// else the nearest depot record. Shares the plan withheld for the tax (net settlement) are counted.
func TestEquityBasisInstrumentFallback(t *testing.T) {
	owner := uuid.New()
	tr := Account{ID: uuid.New(), OwnerID: owner, Broker: BrokerTradeRepublic, Label: "TR", Visibility: scope.Private}
	plan := Account{ID: uuid.New(), OwnerID: owner, Broker: BrokerEquatePlus, Label: "EquatePlus", Visibility: scope.Private}
	inst := &Instrument{ID: uuid.New(), ISIN: eqpISIN, Name: "EXAMPLE WIDGETS INC"}
	other := &Instrument{ID: uuid.New(), ISIN: "US0378331005", Name: "UNRELATED CORP"}
	buy := Event{ID: uuid.New(), Instrument: inst, Kind: KindBuy, TradeDate: eqpDay("2026-02-10"), Quantity: d("5"), AmountEUR: d("-500")}
	otherBuy := Event{ID: uuid.New(), Instrument: other, Kind: KindBuy, TradeDate: eqpDay("2026-08-10"), Quantity: d("1"), AmountEUR: d("-100")}
	vests := []payrollport.EquityVest{{PersonID: owner, PayslipID: uuid.New(), Employer: "Example Widgets GmbH",
		Period: eqpDay("2026-08-01"), Kind: payrollport.EquityRSU, Amount: d("8000")}}
	b := equityBasis(2026, vests, []accountData{{acct: tr, events: []Event{buy, otherBuy}}}, PriceBook{})
	if len(b.Tranches) != 1 || b.Tranches[0].ISIN != eqpISIN || b.Tranches[0].Name != "EXAMPLE WIDGETS INC" || len(b.Tranches[0].Lots) != 0 {
		t.Fatalf("fallback %+v", b.Tranches)
	}
	// Someone else's records: still unknown.
	b = equityBasis(2026, []payrollport.EquityVest{{PersonID: uuid.New(), PayslipID: uuid.New(), Employer: "Example Widgets GmbH",
		Period: eqpDay("2026-08-01"), Kind: payrollport.EquityRSU, Amount: d("8000")}}, []accountData{{acct: tr, events: []Event{buy}}}, PriceBook{})
	if b.Tranches[0].ISIN != "" {
		t.Errorf("another person's buy named the security: %+v", b.Tranches[0])
	}
	// Net settlement: the plan's vest and the shares it withheld.
	vest := Event{ID: uuid.New(), Instrument: inst, Kind: KindTransferIn, TradeDate: eqpDay("2026-08-14"), Quantity: d("80"),
		AmountEUR: d("8000"), Source: SourceEquatePlus, SourceID: "vest:R-7"}
	wh := Event{ID: uuid.New(), Instrument: inst, Kind: KindTransferOut, TradeDate: eqpDay("2026-08-14"), Quantity: d("36"),
		Source: SourceEquatePlus, SourceID: WithholdSourcePrefix + "R-7"}
	b = equityBasis(2026, vests, []accountData{{acct: plan, events: []Event{vest, wh}}}, PriceBook{})
	if got := b.Tranches[0]; !got.NetSettled.Equal(d("36")) || len(got.Sales) != 0 || got.Record == nil {
		t.Errorf("net settlement %+v", got)
	}
}

// Net settlement rows: the plan withheld shares for the tax instead of selling them; the batch
// books them out without proceeds.
func TestEquatePlusWithholding(t *testing.T) {
	f := EquatePlusFile{Rows: []EquatePlusRow{
		{Kind: PlanVest, Date: eqpDay("2026-03-16"), ISIN: eqpISIN, Quantity: d("100"), Price: d("110"), Currency: "EUR",
			Amount: d("11000"), SourceID: VestSourcePrefix + "R-9"},
		{Kind: PlanWithhold, Date: eqpDay("2026-03-16"), ISIN: eqpISIN, Quantity: d("45"), Price: d("110"), Currency: "EUR",
			Amount: d("4950"), SourceID: WithholdSourcePrefix + "R-9"},
	}}
	b, _ := EquatePlusBatch(f, fxport.Table{})
	w := b.Events[1]
	if w.Kind != KindTransferOut || !w.Amount.IsZero() || !IsNetSettlementEvent(SourceEquatePlus, w.SourceID, w.Kind) ||
		IsSellToCoverEvent(w.SourceID, w.Kind) || w.SourceID != WithholdSourcePrefix+"R-9" {
		t.Errorf("withholding event %+v", w)
	}
}

// Shares withheld at vest (net settlement) leave the vest's own lot, not the oldest one: FIFO would
// swap an older lot's cost for the new one's.
func TestNetSettlementTakesTheVestLot(t *testing.T) {
	plan := Account{ID: uuid.New(), Broker: BrokerEquatePlus, Label: "Plan", Domestic: false}
	old := ev(KindTransferIn, stockU, "2025-05-01", "100", "5000", "")   // 50 / share
	vest := ev(KindTransferIn, stockU, "2026-05-01", "100", "10000", "") // 100 / share
	held := ev(KindTransferOut, stockU, "2026-05-01", "40", "0", "")     // withheld for the tax
	held.Source, held.SourceID = SourceEquatePlus, WithholdSourcePrefix+"R-1"
	ps := Replay(plan, []Event{old, vest, held}, PriceBook{}, day("2026-11-20")).Positions()
	if len(ps) != 1 {
		t.Fatalf("positions %+v", ps)
	}
	eqDec(t, "qty", ps[0].Quantity, "160")
	eqDec(t, "cost", ps[0].CostEUR, "11000") // 100 × 50 + 60 × 100
}
