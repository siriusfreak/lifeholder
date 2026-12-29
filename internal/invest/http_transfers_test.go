package invest

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type fakeTransfers struct {
	fakeUseCases
	ev      Event
	gotLots []LotInput
	gotNew  TransferInput
}

func (f *fakeTransfers) Transfer(context.Context, scope.Scope, uuid.UUID) (Event, error) {
	return f.ev, f.err
}

func (f *fakeTransfers) SetTransferLots(_ context.Context, _ scope.Scope, _ uuid.UUID, lots []LotInput) (Event, error) {
	f.gotLots = lots
	return f.ev, f.err
}

func (f *fakeTransfers) DeleteTransferLots(context.Context, scope.Scope, uuid.UUID) (bool, error) {
	return true, f.err
}

func (f *fakeTransfers) CreateTransfer(_ context.Context, _ scope.Scope, in TransferInput) (Event, error) {
	f.gotNew = in
	return f.ev, f.err
}

func TestHTTPTransfers(t *testing.T) {
	inst := &Instrument{ID: uuid.New(), OwnerID: me.UserID, ISIN: "US45841N1072", Name: "IBKR", Currency: "USD", Kind: InstrumentStock}
	ev := Event{ID: uuid.New(), OwnerID: me.UserID, AccountID: uuid.New(), Kind: KindTransferIn, Instrument: inst,
		TradeDate: day("2026-09-23"), Quantity: d("10.3928"), Currency: "EUR", AmountEUR: d("1350.9"), Source: SourceIBKR,
		Lots: []TransferLot{knownLot("2022-01-03", "10", "1350.90"),
			{AcquiredOn: day("2023-05-02"), Quantity: d("0.3928"), Currency: "EUR", FXRate: d("1")}}}
	uc := &fakeTransfers{ev: ev}
	h := newHTTP(uc, me)

	rec := do(h, "GET", "/api/invest/transfers/"+ev.ID.String(), nil, "")
	if rec.Code != 200 {
		t.Fatalf("get: %d %s", rec.Code, rec.Body)
	}
	var tr map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &tr); err != nil {
		t.Fatal(err)
	}
	sum := tr["event"].(map[string]any)["lots_summary"].(map[string]any)
	lots := tr["lots"].([]any)
	if tr["editable"] != true || tr["manual"] != false || fmt.Sprint(tr["currencies"]) != "[EUR USD]" || len(lots) != 2 ||
		sum["count"] != 2.0 || sum["cost_eur"] != "1350.90" || sum["unknown_quantity"] != "0.3928" ||
		sum["first_acquired_on"] != "2022-01-03" || lots[1].(map[string]any)["cost_eur"] != nil {
		t.Errorf("transfer = %v", tr)
	}

	body := []byte(`{"lots":[{"acquired_on":"2022-01-03","quantity":"10","price":"150","currency":"USD","fx_rate":"0.9","fees":"1","note":"comdirect"},
		{"acquired_on":"2023-05-02","quantity":"0.3928","unknown_cost":true}]}`)
	if rec := do(h, "PUT", "/api/invest/transfers/"+ev.ID.String()+"/lots", body, "application/json"); rec.Code != 200 {
		t.Fatalf("put: %d %s", rec.Code, rec.Body)
	}
	if len(uc.gotLots) != 2 || !uc.gotLots[0].Price.Equal(d("150")) || !uc.gotLots[0].FXRate.Equal(d("0.9")) ||
		uc.gotLots[0].Note != "comdirect" || !uc.gotLots[1].UnknownCost || uc.gotLots[1].Price != nil {
		t.Errorf("lots = %+v", uc.gotLots)
	}
	if rec := do(h, "PUT", "/api/invest/transfers/"+ev.ID.String()+"/lots", []byte(`{"lots":[]}`), "application/json"); rec.Code != 400 {
		t.Errorf("empty lots: %d", rec.Code)
	}

	uc.err = fmt.Errorf("%w: lots 9, transferred 10", ErrLotsQuantity)
	rec = do(h, "PUT", "/api/invest/transfers/"+ev.ID.String()+"/lots", body, "application/json")
	if rec.Code != 422 || !json.Valid(rec.Body.Bytes()) {
		t.Errorf("mismatch: %d %s", rec.Code, rec.Body)
	}
	uc.err = fmt.Errorf("%w: DE0007164600", ErrLotsBelowSold)
	rec = do(h, "PUT", "/api/invest/transfers/"+ev.ID.String()+"/lots", body, "application/json")
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), "lots_below_sold") {
		t.Errorf("below sold: %d %s", rec.Code, rec.Body)
	}
	uc.err = ErrNotFound
	if rec := do(h, "GET", "/api/invest/transfers/"+ev.ID.String(), nil, ""); rec.Code != 404 {
		t.Errorf("hidden: %d", rec.Code)
	}
	uc.err = ErrForbidden
	if rec := do(h, "DELETE", "/api/invest/transfers/"+ev.ID.String()+"/lots", nil, ""); rec.Code != 403 {
		t.Errorf("not owner: %d", rec.Code)
	}
	uc.err = nil
	rec = do(h, "DELETE", "/api/invest/transfers/"+ev.ID.String()+"/lots", nil, "")
	if rec.Code != 200 || !json.Valid(rec.Body.Bytes()) {
		t.Errorf("delete: %d %s", rec.Code, rec.Body)
	}

	nb := []byte(`{"account_id":"` + ev.AccountID.String() + `","isin":"US45841N1072","received_on":"2026-09-23","from":"comdirect",
		"lots":[{"acquired_on":"2022-01-03","quantity":"10","total":"1500"}]}`)
	if rec := do(h, "POST", "/api/invest/transfers", nb, "application/json"); rec.Code != 201 {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	if uc.gotNew.From != "comdirect" || !uc.gotNew.ReceivedOn.Equal(day("2026-09-23")) || !uc.gotNew.Lots[0].Total.Equal(d("1500")) {
		t.Errorf("new = %+v", uc.gotNew)
	}
}

func TestHTTPPositionLots(t *testing.T) {
	price := d("110")
	recv := day("2026-09-22")
	uc := &fakeUseCases{positions: []Position{{ID: uuid.New(), OwnerID: me.UserID, AccountID: uuid.New(), Broker: BrokerIBKR,
		Quantity: d("6"), CostEUR: d("100"), UnknownCostQty: d("4"), PriceEUR: &price, PriceSource: "mark",
		Instrument: Instrument{ID: uuid.New(), ISIN: "DE0007164600", Kind: InstrumentStock},
		Lots: []OpenLot{
			{EventID: uuid.New(), Kind: KindTransferIn, Acquired: day("2019-11-20"), Received: &recv, Quantity: d("2"), CostEUR: d("100"), CostSource: CostUser},
			{EventID: uuid.New(), Kind: KindTransferIn, Acquired: day("2021-06-01"), Received: &recv, Quantity: d("4"), CostSource: CostUnknown},
		}}}}
	rec := do(newHTTP(uc, me), "GET", "/api/invest/positions", nil, "")
	if rec.Code != 200 {
		t.Fatalf("status %d", rec.Code)
	}
	var out struct {
		Items []struct {
			Unknown string           `json:"unknown_cost_quantity"`
			Lots    []map[string]any `json:"lots"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Items[0].Unknown != "4" {
		t.Errorf("unknown_cost_quantity = %q", out.Items[0].Unknown)
	}
	l := out.Items[0].Lots
	if len(l) != 2 || l[0]["holding_days"] != 2557.0 || l[0]["unrealized_eur"] != "120.00" || l[0]["value_eur"] != "220.00" ||
		l[0]["received_on"] != "2026-09-22" || l[1]["cost_eur"] != nil || l[1]["unrealized_eur"] != nil || l[1]["cost_source"] != "unknown" {
		t.Errorf("lots = %v", l)
	}
}

func TestQueryPortfolioLots(t *testing.T) {
	recv := day("2026-09-22")
	p := &fakePortfolio{pos: []Position{{OwnerID: me.UserID, AccountID: uuid.New(), Broker: BrokerIBKR,
		Instrument: Instrument{ISIN: "XX0000000002", Kind: InstrumentStock}, Quantity: d("1230"), CostEUR: d("5000"),
		Lots: []OpenLot{
			{Kind: KindTransferIn, Acquired: day("2021-04-01"), Received: &recv, Quantity: d("1000"), CostEUR: d("5000"), CostSource: CostUser, Note: "comdirect"},
			{Kind: KindTransferIn, Acquired: day("2022-04-01"), Received: &recv, Quantity: d("230"), CostSource: CostUnknown},
		}}}}
	out, err := queryPortfolio(context.Background(), p, me, QueryPortfolioInput{View: "positions"}, t0)
	if err != nil || len(out.Positions) != 1 {
		t.Fatalf("out = %+v %v", out, err)
	}
	l := out.Positions[0].Lots
	if len(l) != 2 || l[0].AcquiredOn != "2021-04-01" || l[0].ReceivedOn != "2026-09-22" || l[0].CostEUR != "5000.00" ||
		l[0].Note != "comdirect" || l[1].CostEUR != "" || l[1].CostSource != "unknown" {
		t.Errorf("lots = %+v", l)
	}
}
