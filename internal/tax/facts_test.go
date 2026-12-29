package tax

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	investport "github.com/siriusfreak/lifeholder/internal/invest/port"
	"github.com/siriusfreak/lifeholder/internal/platform/investtax"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

// The German capital-tax ledger's figures become the broker years the root's capital adapter
// made from them (server taxCapital): the same cases, through kapBrokerYears.
func TestKapBrokerYears(t *testing.T) {
	dec := decimal.RequireFromString
	ev := uuid.New()
	ibkr := investport.AccountIncome{OwnerID: uuid.New(), Broker: "ibkr", Visibility: scope.Private, Evidence: []uuid.UUID{ev},
		Warnings: []string{"missing_cost:US0378331005", "altbestand:DE0007164600", "missing_cost:US0378331005", " "},
		Lines: investport.Lines{Dividends: dec("100"), StockGains: dec("50"), StockLosses: dec("80"), ForeignTaxCreditable: dec("15"),
			Funds: []investport.FundLines{{Category: investport.Aktienfonds, Distributions: dec("10"), Vorabpauschale: dec("5"),
				Teilfreistellung: dec("0.3"), TaxableAfterExemption: dec("10.50")}}}}
	tr := investport.AccountIncome{OwnerID: uuid.New(), Broker: "trade_republic", Label: "TR", Domestic: true, Visibility: scope.Household,
		Withheld: investport.Withheld{Total: dec("26.38")}, ExemptionUsed: dec("200"),
		Lines: investport.Lines{Funds: []investport.FundLines{{Category: investport.Aktienfonds, Distributions: dec("100"),
			Teilfreistellung: dec("0.3"), TaxableAfterExemption: dec("70")}}},
		Statement: &investport.Statement{CapitalIncome: dec("1200"), StockGains: dec("300"), KapESt: dec("250"), Soli: dec("13.75"),
			ExemptionUsed: dec("1000")}}
	got := kapBrokerYears(investport.CapitalIncome{Accounts: []investport.AccountIncome{ibkr, tr}})
	if len(got) != 2 {
		t.Fatalf("got %+v", got)
	}
	a := got[0]
	if !a.Foreign || a.Broker != "ibkr" || !a.Income.Equal(dec("100")) || !a.StockLosses.Equal(dec("30")) || !a.FundIncome.Equal(dec("15")) ||
		!a.FundTaxable.Equal(dec("10.50")) || !a.ForeignTax.Equal(dec("15")) || len(a.Evidence) != 1 || a.Evidence[0].Kind != "broker_event" ||
		len(a.Warnings) != 2 || a.Warnings[0] != "missing_cost:US0378331005" || a.Warnings[1] != "altbestand:DE0007164600" {
		t.Errorf("ibkr = %+v", a)
	}
	if !a.StockNet.Equal(dec("-30")) || !a.StockGains.Equal(dec("50")) || !a.StockLossesGross.Equal(dec("80")) {
		t.Errorf("ibkr stock net %s gains %s losses %s", a.StockNet, a.StockGains, a.StockLossesGross)
	}
	b := got[1]
	// The certificate's capital income already holds the funds: nothing is added on top.
	if b.Foreign || b.Broker != "TR" || !b.Income.Equal(dec("1200")) || !b.FundTaxable.IsZero() || !b.KapESt.Equal(dec("250")) ||
		!b.AllowanceUsed.Equal(dec("1000")) || b.Visibility != scope.Household || len(b.Warnings) != 0 || !b.StockNet.Equal(dec("300")) {
		t.Errorf("tr (statement wins) = %+v", b)
	}

	// Without a certificate: a CSV's total-only withholding stays combined for SplitWithheld, the
	// itemised part is passed as is; a domestic broker's share gain is Zeile 8's net figure.
	acc := investport.AccountIncome{OwnerID: uuid.New(), Broker: "csv", Domestic: true,
		Withheld: investport.Withheld{Total: dec("110.55"), KapESt: dec("5"), Soli: dec("0.27")},
		Lines:    investport.Lines{Dividends: dec("100"), StockGains: dec("900"), StockLosses: dec("300")}}
	c := kapBrokerYears(investport.CapitalIncome{Accounts: []investport.AccountIncome{acc}})[0]
	if !c.KapESt.Equal(dec("5")) || !c.Soli.Equal(dec("0.27")) || !c.WithheldCombined.Equal(dec("105.28")) ||
		!c.StockGains.Equal(dec("600")) || !c.StockLossesGross.IsZero() {
		t.Errorf("csv = %+v", c)
	}
	acc.Withheld = investport.Withheld{Total: dec("26.38"), KapESt: dec("25"), Soli: dec("1.38"), Split: true}
	if c := kapBrokerYears(investport.CapitalIncome{Accounts: []investport.AccountIncome{acc}})[0]; !c.WithheldCombined.IsZero() ||
		!c.KapESt.Equal(dec("25")) {
		t.Errorf("split: %+v", c)
	}
}

type kapLedger struct {
	ci  investport.CapitalIncome
	err error
}

func (kapLedger) Jurisdiction() string { return "DE" }
func (l kapLedger) YearFacts(context.Context, scope.Scope, int) (any, error) {
	return l.ci, l.err
}
func (kapLedger) Checks(context.Context, scope.Scope, int) ([]investtax.Finding, error) {
	return nil, nil
}

type fakeCapitalYears struct{ out []BrokerYear }

func (f fakeCapitalYears) CapitalIncome(context.Context, scope.Scope, int) ([]BrokerYear, error) {
	return f.out, nil
}

type fakeFact struct {
	kind  taxsys.FactKind
	value any
	calls *int
}

func (f fakeFact) Kind() taxsys.FactKind { return f.kind }
func (f fakeFact) Gather(context.Context, scope.Scope, int, taxsys.FactRequest) (any, taxsys.SourceState, error) {
	if f.calls != nil {
		*f.calls++
	}
	return f.value, "", nil
}

func statusByName(f Facts) map[SourceName]SourceStatus {
	out := map[SourceName]SourceStatus{}
	for _, st := range f.Status {
		out[st.Name] = st
	}
	return out
}

// The engine asks exactly what the German system needs, in its order: the legacy sources, the
// German capital-tax ledger in place of Sources.Capital, and a contributed provider in place of
// either; a value of the wrong type is a failed source, never a panic.
func TestGatherFactsByKind(t *testing.T) {
	sc := scope.Scope{UserID: ownerID, HouseholdID: uuid.New()}
	ctx := context.Background()
	legacy := BrokerYear{UserID: ownerID, Broker: "legacy", Income: decimal.NewFromInt(1), Visibility: scope.Household}
	svc := NewService(nil, nil, Sources{Wages: fakeWages{out: []WageSummary{employee(ownerID, "1", scope.Household)}},
		Capital: fakeCapitalYears{out: []BrokerYear{legacy}}}, clock.NewFake(time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)), discard)

	f := svc.gatherFacts(ctx, sc, deSystem{}, 2025)
	var keys []string
	for _, st := range f.Status {
		keys = append(keys, st.Key)
	}
	if want := []string{"wages", "workdays", "de:capital_kap", "documents", "subscriptions"}; !reflect.DeepEqual(keys, want) {
		t.Fatalf("status keys %v, want %v", keys, want)
	}
	st := statusByName(f)
	if st[SrcWages].State != SourceOK || st[SrcWorkdays].State != SourceNotConnected || st[SrcCapital].State != SourceOK ||
		len(f.Capital) != 1 || f.Capital[0].Broker != "legacy" {
		t.Fatalf("legacy: %+v %+v", f.Status, f.Capital)
	}

	// The German ledger replaces Sources.Capital: invest's figures, counted by broker year.
	ci := investport.CapitalIncome{Accounts: []investport.AccountIncome{
		{OwnerID: ownerID, Broker: "ibkr", Visibility: scope.Household, Lines: investport.Lines{Dividends: decimal.NewFromInt(7)}},
		{OwnerID: ownerID, Broker: "trade_republic", Domestic: true, Visibility: scope.Private}}}
	if err := svc.UseCapitalTax(kapLedger{ci: ci}); err != nil {
		t.Fatal(err)
	}
	f = svc.gatherFacts(ctx, sc, deSystem{}, 2025)
	if st := statusByName(f)[SrcCapital]; st.State != SourceOK || st.Count != 2 || len(f.Capital) != 2 || f.Capital[0].Broker != "ibkr" ||
		!f.Capital[0].Income.Equal(decimal.NewFromInt(7)) {
		t.Fatalf("ledger: %+v %+v", st, f.Capital)
	}
	if err := svc.UseCapitalTax(kapLedger{}); err != nil {
		t.Fatal(err)
	}
	if st := statusByName(svc.gatherFacts(ctx, sc, deSystem{}, 2025))[SrcCapital]; st.State != SourceEmpty || st.Count != 0 {
		t.Errorf("an empty ledger year: %+v", st)
	}
	if err := svc.UseCapitalTax(kapLedger{err: errors.New("invest down")}); err != nil {
		t.Fatal(err)
	}
	if st := statusByName(svc.gatherFacts(ctx, sc, deSystem{}, 2025))[SrcCapital]; st.State != SourceFailed {
		t.Errorf("a failing ledger: %+v", st)
	}

	// A contributed provider wins over the ledger; one that is not needed is never asked.
	calls := 0
	contributed := BrokerYear{UserID: ownerID, Broker: "contributed"}
	if err := svc.UseFactSources(fakeFact{kind: FactCapitalKAP, value: []BrokerYear{contributed}},
		fakeFact{kind: taxsys.FactBalancesAt, calls: &calls},
		fakeFact{kind: taxsys.FactDocuments, value: []string{"not a document"}}); err != nil {
		t.Fatal(err)
	}
	f = svc.gatherFacts(ctx, sc, deSystem{}, 2025)
	if len(f.Capital) != 1 || f.Capital[0].Broker != "contributed" || calls != 0 {
		t.Errorf("contributed: %+v, balances asked %d times", f.Capital, calls)
	}
	if st := statusByName(f)[SrcDocuments]; st.State != SourceFailed || f.Documents != nil {
		t.Errorf("a value of the wrong type: %+v", st)
	}
	// A nil provider, typed or not, is skipped and never asked for its kind.
	if err := svc.UseFactSources(nil, (*fakeFact)(nil)); err != nil {
		t.Fatal(err)
	}
	if st := statusByName(svc.gatherFacts(ctx, sc, deSystem{}, 2025)); st[SrcWages].State != SourceOK || st[SrcCapital].State != SourceFailed {
		t.Errorf("nil providers: %+v", st)
	}
	if err := svc.UseFactSources(fakeFact{kind: taxsys.FactWages}, fakeFact{kind: taxsys.FactWages}); !errors.Is(err, taxsys.ErrFactSource) {
		t.Errorf("two providers of one kind: %v", err)
	}
	if err := svc.UseCapitalTax(kapLedger{}, kapLedger{}); !errors.Is(err, investtax.ErrLedger) {
		t.Errorf("two German ledgers: %v", err)
	}
}
