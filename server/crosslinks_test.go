package server

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/networth"
	"github.com/siriusfreak/lifeholder/internal/receivables"
	recvport "github.com/siriusfreak/lifeholder/internal/receivables/port"
	"github.com/siriusfreak/lifeholder/internal/subscriptions"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type fakeRecvReader struct {
	rs []recvport.Receivable
	sc scope.Scope
}

func (f *fakeRecvReader) OpenReceivables(_ context.Context, s scope.Scope) ([]recvport.Receivable, error) {
	f.sc = s
	return f.rs, nil
}

type fakeRecvProposer struct{ got []recvport.NewReceivable }

func (f *fakeRecvProposer) ProposeReceivable(_ context.Context, _ scope.Scope, r recvport.NewReceivable) (uuid.UUID, bool, error) {
	f.got = append(f.got, r)
	return uuid.New(), true, nil
}

func decp(s string) *decimal.Decimal { d := decimal.RequireFromString(s); return &d }

// Net worth counts what is still outstanding of an open EUR receivable from the day the money went
// out; one with an unknown amount, nothing left or another currency is no asset yet.
func TestNetworthClaimsAdapter(t *testing.T) {
	origin := time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC)
	kaution, loan := uuid.New(), uuid.New()
	owner := uuid.New()
	r := &fakeRecvReader{rs: []recvport.Receivable{
		{ID: kaution, OwnerID: owner, Kind: recvport.KindDeposit, Title: "Kaution", Amount: decp("2400"),
			Received: decimal.Zero, Outstanding: decp("2400"), Currency: "EUR", OriginOn: &origin, Shared: true},
		{ID: loan, OwnerID: owner, Kind: recvport.KindLoanToPerson, Title: "Max", Amount: decp("500"),
			Received: decimal.RequireFromString("200"), Outstanding: decp("300"), Currency: "EUR"},
		{ID: uuid.New(), OwnerID: owner, Kind: recvport.KindRailComp, Title: "DB", Currency: "EUR"},
		{ID: uuid.New(), OwnerID: owner, Kind: recvport.KindOther, Title: "CHF", Amount: decp("50"), Outstanding: decp("50"), Currency: "CHF"},
		{ID: uuid.New(), OwnerID: owner, Kind: recvport.KindOther, Title: "done", Amount: decp("50"), Outstanding: decp("0"), Currency: "EUR"},
	}}
	sc := scope.Scope{UserID: owner, HouseholdID: uuid.New()}
	got, err := networthClaims{r: r}.Claims(context.Background(), sc)
	if err != nil {
		t.Fatal(err)
	}
	if r.sc != sc {
		t.Errorf("read in scope %+v, want the caller's", r.sc)
	}
	if len(got) != 2 {
		t.Fatalf("claims %+v", got)
	}
	if got[0].ID != kaution || !got[0].Amount.Equal(decimal.NewFromInt(2400)) || !got[0].Shared || got[0].Since == nil ||
		!got[0].Since.Equal(origin) || got[0].Kind != recvport.KindDeposit || got[0].Name != "Kaution" {
		t.Errorf("kaution %+v", got[0])
	}
	if got[1].ID != loan || !got[1].Amount.Equal(decimal.NewFromInt(300)) || got[1].Shared || got[1].Since != nil {
		t.Errorf("loan %+v", got[1])
	}
}

// A Neukundenbonus becomes a bonus proposal, keyed by its promo, with the promo's visibility.
func TestPromoBonusAdapter(t *testing.T) {
	p := &fakeRecvProposer{}
	promo, sub := uuid.New(), uuid.New()
	on := time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC)
	if err := (promoBonusReceivables{p: p}).ProposeBonus(context.Background(), scope.Scope{UserID: uuid.New()},
		subscriptions.BonusClaim{PromoID: promo, SubscriptionID: sub, Company: "Vattenfall", Amount: decimal.NewFromInt(120),
			ExpectedOn: on, Visibility: scope.Household}); err != nil {
		t.Fatal(err)
	}
	if len(p.got) != 1 {
		t.Fatalf("proposals %+v", p.got)
	}
	g := p.got[0]
	if g.Kind != recvport.KindBonus || g.Counterparty != "Vattenfall" || g.Amount == nil || !g.Amount.Equal(decimal.NewFromInt(120)) ||
		g.ExpectedBy == nil || !g.ExpectedBy.Equal(on) || g.SourceKind != "subscription" || g.SourceID != sub ||
		g.SourceKey != "subscriptions.promo_bonus:"+promo.String() || g.Visibility != scope.Household {
		t.Errorf("proposal %+v", g)
	}
}

// Over the real modules: the promo's bonus is proposed once (also when proposed again), and once the
// owner confirms it, net worth counts it among the receivables — read through the receivables port.
func TestReceivablesCrossWiring(t *testing.T) {
	e := newE2E(t)
	alice := client{t: t, base: e.srv.URL, token: e.idp.token(t, "sub-anna", "anna@example.test")}
	var me struct {
		ID        string `json:"id"`
		Household struct {
			ID string `json:"id"`
		} `json:"household"`
	}
	alice.json("GET", "/api/identity/me", nil, "", 200, &me)
	sc := scope.Scope{UserID: uuid.MustParse(me.ID), HouseholdID: uuid.MustParse(me.Household.ID)}
	var recv *receivables.Module
	var nw *networth.Module
	for _, m := range e.app.modules.Modules() {
		switch x := m.(type) {
		case *receivables.Module:
			recv = x
		case *networth.Module:
			nw = x
		}
	}
	if recv == nil || nw == nil {
		t.Fatal("receivables or networth not wired")
	}
	ctx := context.Background()
	b := subscriptions.BonusClaim{PromoID: uuid.New(), SubscriptionID: uuid.New(), Company: "Vattenfall",
		Amount: decimal.NewFromInt(120), ExpectedOn: time.Now().AddDate(0, 2, 0), Visibility: scope.Private}
	adapter := promoBonusReceivables{p: recv.Service()}
	for range 2 {
		if err := adapter.ProposeBonus(ctx, sc, b); err != nil {
			t.Fatal(err)
		}
	}
	id, created, err := recv.Service().ProposeReceivable(ctx, sc, recvport.NewReceivable{Kind: recvport.KindBonus,
		Title: "again", SourceKey: bonusSourceKey(b)})
	if err != nil || created {
		t.Fatalf("proposed again: created %v, %v", created, err)
	}
	if open, err := recv.Service().OpenReceivables(ctx, sc); err != nil || len(open) != 0 {
		t.Fatalf("a proposal is not expected money yet: %+v %v", open, err)
	}
	if _, err := recv.Service().SetStatus(ctx, sc, id, receivables.ActionConfirm, nil); err != nil {
		t.Fatal(err)
	}
	ov, err := nw.Service().Overview(ctx, sc, networth.ViewMine)
	if err != nil {
		t.Fatal(err)
	}
	if !ov.Totals.Receivables.Equal(decimal.NewFromInt(120)) {
		t.Errorf("net worth receivables %s, want 120", ov.Totals.Receivables)
	}
}
