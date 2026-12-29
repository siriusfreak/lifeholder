package tax

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	investport "github.com/siriusfreak/lifeholder/internal/invest/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/taxsys"
)

type fakeBank struct {
	out []finport.Balance
	err error
	on  time.Time
}

func (f *fakeBank) BalanceAt(context.Context, scope.Scope, uuid.UUID, time.Time) (finport.Balance, error) {
	return finport.Balance{}, errors.New("not used")
}

func (f *fakeBank) BalancesAt(_ context.Context, _ scope.Scope, on time.Time) ([]finport.Balance, error) {
	f.on = on
	return f.out, f.err
}

type fakeBrokers struct{ out []investport.AccountValue }

func (f fakeBrokers) ValuationAt(context.Context, scope.Scope, uuid.UUID, time.Time) (investport.AccountValue, error) {
	return investport.AccountValue{}, errors.New("not used")
}

func (f fakeBrokers) ValuationsAt(context.Context, scope.Scope, time.Time) ([]investport.AccountValue, error) {
	return f.out, nil
}

type fakeStatements struct{ out []finport.Statement }

func (f fakeStatements) StatementsAt(context.Context, scope.Scope, time.Time) ([]finport.Statement, error) {
	return f.out, nil
}

// balances_at holds every account's value of the day with its origin: finance's bank balances as
// they are (an entered value is finance's to apply), invest's broker values in EUR, an entered or
// statement value of a broker account in place of the computed one, and unknown values without an
// amount.
func TestBalanceFacts(t *testing.T) {
	dec := decimal.RequireFromString
	jan := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	checking, savings, depot, plan, tr := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	v := func(s string) *decimal.Decimal { d := dec(s); return &d }
	bank := &fakeBank{out: []finport.Balance{
		{AccountID: checking, OwnerID: ownerID, Name: "Giro", Kind: "checking", Currency: "EUR", Shared: true, On: jan,
			Amount: v("1200.50"), Origin: finport.OriginComputed},
		{AccountID: savings, OwnerID: ownerID, Name: "Tagesgeld", Kind: "savings", Currency: "EUR", On: jan, Origin: finport.OriginUnknown,
			Reason: finport.ReasonNoBalance},
	}}
	brokers := fakeBrokers{out: []investport.AccountValue{
		{Valuation: investport.Valuation{AccountID: depot, OwnerID: ownerID, Visibility: scope.Household, Broker: "ibkr", Label: "Depot",
			Securities: dec("1000"), Cash: dec("20")}, Origin: investport.ValueBrokerMark},
		{Valuation: investport.Valuation{AccountID: plan, OwnerID: ownerID, Visibility: scope.Private, Broker: "trade_republic",
			Securities: dec("500")}, Origin: investport.ValueUnknown, Reason: investport.ReasonPriceMissing},
		{Valuation: investport.Valuation{AccountID: tr, OwnerID: ownerID, Visibility: scope.Private, Broker: "trade_republic",
			Securities: dec("700")}, Origin: investport.ValueUnknown, Reason: investport.ReasonPriceMissing},
	}}
	sts := fakeStatements{out: []finport.Statement{
		{SubjectKind: finport.SubjectBrokerAccount, SubjectID: tr, OwnerID: ownerID, On: jan, Amount: dec("750.00"), Currency: "EUR",
			Origin: finport.OriginStatement},
		// Another member's value of the owner's private account does not count.
		{SubjectKind: finport.SubjectBrokerAccount, SubjectID: plan, OwnerID: uuid.New(), Shared: true, On: jan, Amount: dec("9.00"),
			Currency: "EUR", Origin: finport.OriginEntered},
		{SubjectKind: finport.SubjectBankAccount, SubjectID: checking, On: jan, Amount: dec("1.00"), Currency: "EUR", Origin: finport.OriginEntered},
	}}
	fs, err := taxsys.NewFactSources(BalanceFacts{Bank: bank, Brokers: brokers, Statements: sts})
	if err != nil {
		t.Fatal(err)
	}
	req := taxsys.On(taxsys.FactBalancesAt, jan.Add(15*time.Hour))
	set := fs.Gather(context.Background(), scope.Scope{UserID: ownerID}, 2026, []taxsys.FactRequest{req}, nil)
	got, st, err := taxsys.FactOf[[]taxsys.Balance](set, req)
	if err != nil || st != taxsys.SourceOK || len(got) != 5 || !bank.on.Equal(jan) {
		t.Fatalf("balances %+v %s %v (asked for %s)", got, st, err, bank.on)
	}
	want := []struct {
		kind   string
		amount string
		origin taxsys.BalanceOrigin
		shared bool
	}{
		{taxsys.SubjectBankAccount, "1200.50", taxsys.OriginComputed, true}, // finance's figure, not the statement fake's
		{taxsys.SubjectBankAccount, "", taxsys.OriginUnknown, false},
		{taxsys.SubjectBrokerAccount, "1020.00", taxsys.OriginBrokerMark, true},
		{taxsys.SubjectBrokerAccount, "", taxsys.OriginUnknown, false},
		{taxsys.SubjectBrokerAccount, "750.00", taxsys.OriginStatement, false}, // the statement wins over unknown
	}
	for i, w := range want {
		g := got[i]
		amount := ""
		if g.Amount != nil {
			amount = g.Amount.StringFixed(2)
		}
		if g.SubjectKind != w.kind || amount != w.amount || g.Origin != w.origin || g.Shared != w.shared || !g.On.Equal(jan) ||
			g.Known() != (w.amount != "") {
			t.Errorf("balance %d = %s %s %s shared %v, want %s %s %s %v", i, g.SubjectKind, amount, g.Origin, g.Shared, w.kind, w.amount,
				w.origin, w.shared)
		}
	}
	if got[1].Reason != finport.ReasonNoBalance || got[3].Reason != investport.ReasonPriceMissing || got[4].Reason != "" {
		t.Errorf("reasons %q %q %q", got[1].Reason, got[3].Reason, got[4].Reason)
	}
	if got[2].Kind != "broker" || got[2].Label != "Depot" || got[3].Label != "trade_republic" {
		t.Errorf("broker labels %+v %+v", got[2], got[3])
	}

	bank.err = errors.New("finance down")
	if f, _ := fs.Gather(context.Background(), scope.Scope{}, 2026, []taxsys.FactRequest{req}, nil).Get(req); f.State != taxsys.SourceFailed {
		t.Errorf("a failing part fails the fact: %s", f.State)
	}
	if _, _, err := (BalanceFacts{}).Gather(context.Background(), scope.Scope{}, 2026, taxsys.FactRequest{Kind: taxsys.FactBalancesAt}); err == nil {
		t.Error("balances_at without a day")
	}
	if out, err := (BalanceFacts{}).BalancesAt(context.Background(), scope.Scope{}, jan); err != nil || len(out) != 0 {
		t.Errorf("nothing connected: %v %v", out, err)
	}
}
