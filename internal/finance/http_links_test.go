package finance

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// fakeLinkUseCases adds the review queue to fakeUseCases.
type fakeLinkUseCases struct {
	fakeUseCases
	linkErr  error
	decision [4]string // confirm|reject, kind, a, b
}

func (f *fakeLinkUseCases) LinkSuggestions(context.Context, scope.Scope) ([]LinkSuggestion, error) {
	b := TxBrief{ID: uuid.New(), AccountID: uuid.New(), AccountName: "Revolut", Date: day("2026-11-03"),
		Amount: decimal.RequireFromString("300"), Currency: "EUR", Name: "Top up", Source: TxEnableBanking}
	return []LinkSuggestion{
		{Kind: LinkPair, PairKind: PairTransfer, Reason: ReasonNoEvidence, Confidence: 0.4,
			A: TxBrief{ID: uuid.New(), AccountID: uuid.New(), AccountName: "Giro", Date: day("2026-11-02"),
				Amount: decimal.RequireFromString("-300"), Currency: "EUR", Name: "Umbuchung", Source: TxCSV}, B: &b},
		{Kind: LinkBroker, PairKind: kindBroker, Reason: ReasonTie, Confidence: 0.5, A: b,
			Event: &BrokerBrief{ID: uuid.New(), Broker: "ibkr", AccountLabel: "IBKR", Date: day("2026-11-04"),
				Amount: decimal.RequireFromString("-300"), Currency: "EUR"}},
	}, f.linkErr
}

func (f *fakeLinkUseCases) ConfirmLink(_ context.Context, _ scope.Scope, k LinkKind, a, b uuid.UUID) error {
	f.decision = [4]string{"confirm", string(k), a.String(), b.String()}
	return f.linkErr
}

func (f *fakeLinkUseCases) RejectLink(_ context.Context, _ scope.Scope, k LinkKind, a, b uuid.UUID) error {
	f.decision = [4]string{"reject", string(k), a.String(), b.String()}
	return f.linkErr
}

func TestHTTPLinks(t *testing.T) {
	uc := &fakeLinkUseCases{}
	h := newHandler(&uc.fakeUseCases, me)
	// Without the review queue wired: 404.
	if rec := do(t, h, "GET", "/api/finance/links/suggestions", "", nil); rec.Code != 404 {
		t.Fatalf("unwired: %d", rec.Code)
	}
	h = newLinkHandler(uc, me)
	rec := do(t, h, "GET", "/api/finance/links/suggestions", "", nil)
	if rec.Code != 200 {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	var items []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &items); err != nil || len(items) != 2 {
		t.Fatalf("items = %s", rec.Body)
	}
	if items[0]["pair_kind"] != "transfer" || items[0]["b"] == nil || items[1]["event"] == nil || items[1]["pair_kind"] != nil {
		t.Errorf("items = %v", items)
	}
	a, b := uuid.NewString(), uuid.NewString()
	body := []byte(`{"kind":"duplicate","a_id":"` + a + `","b_id":"` + b + `"}`)
	if rec := do(t, h, "POST", "/api/finance/links/confirm", "application/json", body); rec.Code != 204 {
		t.Fatalf("confirm: %d %s", rec.Code, rec.Body)
	}
	if uc.decision != [4]string{"confirm", "duplicate", a, b} {
		t.Errorf("decision = %v", uc.decision)
	}
	if rec := do(t, h, "POST", "/api/finance/links/reject", "application/json", body); rec.Code != 204 ||
		uc.decision[0] != "reject" {
		t.Fatalf("reject: %d %v", rec.Code, uc.decision)
	}
	if rec := do(t, h, "POST", "/api/finance/links/confirm", "application/json",
		[]byte(`{"kind":"nope","a_id":"`+a+`","b_id":"`+b+`"}`)); rec.Code != 400 {
		t.Errorf("bad kind: %d", rec.Code)
	}
	uc.linkErr = ErrAlreadyLinked
	if rec := do(t, h, "POST", "/api/finance/links/confirm", "application/json", body); rec.Code != 409 {
		t.Errorf("conflict: %d %s", rec.Code, rec.Body)
	}
	uc.linkErr = ErrRejectedByOther
	if rec := do(t, h, "POST", "/api/finance/links/confirm", "application/json", body); rec.Code != 409 ||
		!strings.Contains(rec.Body.String(), "rejected_by_other") {
		t.Errorf("rejected by the other member: %d %s", rec.Code, rec.Body)
	}
	uc.linkErr = ErrForbidden
	if rec := do(t, h, "POST", "/api/finance/links/reject", "application/json", body); rec.Code != 403 {
		t.Errorf("forbidden: %d", rec.Code)
	}
}
