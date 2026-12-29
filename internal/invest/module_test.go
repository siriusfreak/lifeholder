package invest

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/invest/port"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestLoadConfig(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		want    Config
		wantErr bool
	}{
		{"defaults", nil, Config{SyncHour: 6, SyncMinute: 5}, false},
		{"set", map[string]string{"INVEST_IBKR_SYNC_TIME": "07:30"}, Config{SyncHour: 7, SyncMinute: 30}, false},
		// The Flex address is the ibkr plugin's key now (IBKR_FLEX_URL, alias INVEST_IBKR_FLEX_URL).
		{"flex url ignored", map[string]string{"INVEST_IBKR_FLEX_URL": "http://x"}, Config{SyncHour: 6, SyncMinute: 5}, false},
		{"bad time", map[string]string{"INVEST_IBKR_SYNC_TIME": "6"}, Config{}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := LoadConfig(func(k string) string { return tc.env[k] })
			if (err != nil) != tc.wantErr || got != tc.want {
				t.Fatalf("got %+v %v", got, err)
			}
		})
	}
}

// nopDB satisfies ModuleDB for wiring tests that never touch the database.
type nopDB struct{}

func (nopDB) InScope(context.Context, scope.Scope, func(pgx.Tx) error) error {
	return errors.New("no db")
}
func (nopDB) AsSystem(context.Context, string, func(pgx.Tx) error) error { return errors.New("no db") }

type nopPublisher struct{}

func (nopPublisher) Publish(context.Context, pgx.Tx, events.Event) error { return nil }

func TestModuleWiring(t *testing.T) {
	if _, err := New(Config{}, Deps{}); err == nil {
		t.Fatal("New without deps succeeded")
	}
	m, err := New(Config{SyncHour: 6, SyncMinute: 5}, Deps{DB: nopDB{}, Publisher: nopPublisher{}, Jobs: &recordingInserter{},
		Loc: time.UTC, Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	set, err := module.NewSet(m)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := set.EventCatalog(); err != nil {
		t.Fatal(err)
	}
	c := jobs.NewCollector()
	if err := set.RegisterJobs(c); err != nil {
		t.Fatal(err)
	}
	if len(c.Periodic()) != 2 { // the daily IBKR sync and the upload upkeep
		t.Errorf("periodic jobs = %d", len(c.Periodic()))
	}
	if _, err := set.ToolRegistry(); err != nil {
		t.Fatal(err)
	}
	if _, err := set.RefRegistry(); err != nil {
		t.Fatal(err)
	}
	if chunkers, err := set.Chunkers(); err != nil || chunkers[SubjectAccount] == nil {
		t.Fatalf("chunkers = %v %v", chunkers, err)
	}
	if len(m.Tools()) != 1 || m.Tools()[0].Name() != "query_portfolio" || m.Tools()[0].Mutating() {
		t.Error("query_portfolio tool missing or mutating")
	}
	if acts := m.Actions(); len(acts) != 1 || acts[0].Kind() != ActionFundTypeSet {
		t.Errorf("actions = %v", acts)
	}
	// With a Planner the module also serves plan_fund_type (§9.84).
	mp, err := New(Config{SyncHour: 6, SyncMinute: 5}, Deps{DB: nopDB{}, Publisher: nopPublisher{}, Jobs: &recordingInserter{},
		Loc: time.UTC, Logger: discard, Planner: &recordingPlanner{}})
	if err != nil {
		t.Fatal(err)
	}
	if ts := mp.Tools(); len(ts) != 2 || ts[1].Name() != "plan_fund_type" || !ts[1].Mutating() || ts[0].Mutating() {
		t.Errorf("tools with a planner = %v", ts)
	}
	mux := http.NewServeMux()
	m.Routes(mux, httpx.Chain{withScope(me)})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/invest/ibkr", nil))
	if rec.Code != 500 { // the nop DB fails: the route is mounted and reaches the service
		t.Fatalf("ibkr route: %d %s", rec.Code, rec.Body)
	}
}

type fakePortfolio struct {
	pos    []Position
	rep    IncomeReport
	page   EventPage
	filter EventFilter
	basis  port.EquityBasis
	inst   []Instrument
}

func (f *fakePortfolio) Positions(context.Context, scope.Scope, ListScope, *uuid.UUID) ([]Position, error) {
	return f.pos, nil
}
func (f *fakePortfolio) Income(context.Context, scope.Scope, ListScope, int) (IncomeReport, error) {
	return f.rep, nil
}
func (f *fakePortfolio) EquityBasis(context.Context, scope.Scope, int) (port.EquityBasis, error) {
	return f.basis, nil
}

func (f *fakePortfolio) Instruments(context.Context, scope.Scope, ListScope) ([]Instrument, error) {
	return f.inst, nil
}

func (f *fakePortfolio) Events(_ context.Context, _ scope.Scope, fl EventFilter) (EventPage, error) {
	f.filter = fl
	return f.page, nil
}

func TestQueryPortfolio(t *testing.T) {
	inst := &Instrument{ISIN: "US0378331005", Name: "Apple", Kind: InstrumentStock}
	p := &fakePortfolio{
		pos:  []Position{{OwnerID: me.UserID, AccountID: uuid.New(), Broker: BrokerTradeRepublic, Instrument: *inst, Quantity: d("2"), CostEUR: d("300")}},
		page: EventPage{Items: []Event{{ID: uuid.New(), Kind: KindSell, Instrument: inst, TradeDate: day("2026-03-02"), Quantity: d("2"), AmountEUR: d("380")}}},
	}
	out, err := queryPortfolio(context.Background(), p, me, QueryPortfolioInput{}, t0)
	if err != nil || len(out.Positions) != 1 || !out.Positions[0].ValuedAtCost || out.Positions[0].ValueEUR != "300.00" ||
		!out.Positions[0].Mine || out.Positions[0].Broker != "Trade Republic" {
		t.Fatalf("positions = %+v %v", out, err)
	}
	out, err = queryPortfolio(context.Background(), p, me, QueryPortfolioInput{View: "events", Kind: "sell", Limit: 500}, t0)
	if err != nil || len(out.Events) != 1 || out.Events[0].AmountEUR != "380.00" || p.filter.Limit != 100 || p.filter.Kind != KindSell {
		t.Fatalf("events = %+v %+v %v", out, p.filter, err)
	}
	out, err = queryPortfolio(context.Background(), p, me, QueryPortfolioInput{View: "income"}, t0)
	if err != nil || out.Year != 2026 {
		t.Fatalf("income = %+v %v", out, err)
	}
	free := d("2000")
	p.basis = port.EquityBasis{Year: 2026, Available: true, Tranches: []port.VestTranche{{PersonID: me.UserID, PayslipID: uuid.New(),
		Employer: "Example Widgets GmbH", Period: day("2026-03-01"), Value: d("10100"), TaxFree: &free, ISIN: "US00000EQP03",
		Record: &port.VestRecord{Date: day("2026-03-16"), Shares: d("100"), PriceEUR: d("101")},
		Lots:   []port.BasisLot{{EventID: uuid.New(), Kind: port.LotVest, Acquired: day("2026-03-16"), Quantity: d("100"), CostEUR: &free}},
		Sales:  []port.BasisSale{{EventID: uuid.New(), Date: day("2026-03-16"), Quantity: d("45"), ProceedsEUR: d("4545"), SellToCover: true}}}}}
	out, err = queryPortfolio(context.Background(), p, me, QueryPortfolioInput{View: "vests"}, t0)
	if err != nil || len(out.Vests) != 1 || out.Vests[0].TaxFreeEUR != "2000.00" || out.Vests[0].VestDate != "2026-03-16" ||
		len(out.Vests[0].Lots) != 1 || out.Vests[0].Sales[0].Description != "sell_to_cover" || !out.Vests[0].Mine {
		t.Fatalf("vests = %+v %v", out, err)
	}
	p.inst = []Instrument{{OwnerID: me.UserID, ISIN: "IE00BK5BQT80", Kind: InstrumentETF},
		{OwnerID: uuid.New(), ISIN: "IE00B3F81R35", Kind: InstrumentETF, FundCategory: port.SonstigerFonds, Confirmed: true},
		{OwnerID: me.UserID, ISIN: "US0378331005", Kind: InstrumentStock}}
	out, err = queryPortfolio(context.Background(), p, me, QueryPortfolioInput{View: "instruments"}, t0)
	if err != nil || len(out.Instruments) != 3 || !out.Instruments[0].FundTypeUnknown || !out.Instruments[0].Mine ||
		out.Instruments[1].FundTypeUnknown || out.Instruments[1].Teilfreistellung != "0" || out.Instruments[1].Mine ||
		out.Instruments[2].FundTypeUnknown || out.Instruments[2].Teilfreistellung != "" {
		t.Fatalf("instruments = %+v %v", out, err)
	}
	if _, err := queryPortfolio(context.Background(), p, me, QueryPortfolioInput{View: "secrets"}, t0); !errors.Is(err, ErrInvalid) {
		t.Errorf("unknown view: %v", err)
	}
}
