package finance

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type fakeReceipts struct {
	filter ReceiptFilter
	ids    []uuid.UUID
	method PaidMethod
	owner  uuid.UUID
	err    error
}

func (f *fakeReceipts) sample() Receipt {
	d := day("2026-03-10")
	email := uuid.New()
	conf := 0.93
	return Receipt{Payable: mailport.Payable{ID: uuid.New(), OwnerID: f.owner, OwnerName: "Anna", Visibility: scope.Household,
		Kind: "receipt", Merchant: "REWE", Total: decimal.RequireFromString("23.45"), Currency: "EUR", OccurredOn: &d,
		EmailID: &email, EmailSubject: "Ihr Kassenbon", Documents: []mailport.PayableDocument{{ID: uuid.New(), Filename: "bon.pdf"}}},
		Status: ReceiptMatched, Confidence: &conf, Links: []TxRef{{ID: uuid.New(), BookingDate: day("2026-03-11"),
			Amount: decimal.RequireFromString("-23.45"), Currency: "EUR", Name: "REWE", AccountName: "Giro", Role: RolePayment,
			Confidence: conf}}}
}

func (f *fakeReceipts) List(_ context.Context, _ scope.Scope, fl ReceiptFilter) (ReceiptList, error) {
	f.filter = fl
	return ReceiptList{Items: []Receipt{f.sample()}, Counts: ReceiptCounts{Matched: 1, Unmatched: 2}}, f.err
}
func (f *fakeReceipts) Get(context.Context, scope.Scope, uuid.UUID) (Receipt, error) {
	return f.sample(), f.err
}
func (f *fakeReceipts) ForTransaction(context.Context, scope.Scope, uuid.UUID) ([]Receipt, error) {
	return []Receipt{f.sample()}, f.err
}
func (f *fakeReceipts) Candidates(context.Context, scope.Scope, uuid.UUID) ([]TxRef, error) {
	return f.sample().Links, f.err
}
func (f *fakeReceipts) MatchManually(_ context.Context, _ scope.Scope, _ uuid.UUID, ids []uuid.UUID) (Receipt, error) {
	f.ids = ids
	return f.sample(), f.err
}
func (f *fakeReceipts) MarkPaidOther(_ context.Context, _ scope.Scope, _ uuid.UUID, m PaidMethod) (Receipt, error) {
	f.method = m
	return f.sample(), f.err
}
func (f *fakeReceipts) Unlink(context.Context, scope.Scope, uuid.UUID) (Receipt, error) {
	return f.sample(), f.err
}

func receiptHandler(rc *fakeReceipts, s scope.Scope) http.Handler {
	mux := http.NewServeMux()
	srv := NewServer(&fakeUseCases{}, &fakeUseCases{}, func() time.Time { return t0 })
	srv.receipts = rc
	Mount(mux, httpx.Chain{withScope(s)}, srv, discard)
	return mux
}

func TestReceiptsHTTP(t *testing.T) {
	rc := &fakeReceipts{owner: me.UserID}
	h := receiptHandler(rc, me)
	id1, id2 := uuid.New(), uuid.New()
	rec := do(t, h, "GET", "/api/finance/receipts?from=2026-03-01&to=2026-03-31&status=matched&kind=receipt&q=rewe&scope=mine&ids="+
		id1.String()+","+id2.String(), "", nil)
	if rec.Code != 200 {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	f := rc.filter
	if f.Status != ReceiptMatched || f.Kind != "receipt" || f.Query != "rewe" || f.Scope != ListMine || len(f.IDs) != 2 ||
		f.From == nil || !f.From.Equal(day("2026-03-01")) {
		t.Errorf("filter: %+v", f)
	}
	var list struct {
		Items  []map[string]any `json:"items"`
		Counts map[string]int   `json:"counts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	it := list.Items[0]
	if it["status"] != "matched" || it["email_id"] == nil || it["date"] != "2026-03-10" || list.Counts["unmatched"] != 2 ||
		len(it["documents"].([]any)) != 1 || len(it["transactions"].([]any)) != 1 {
		t.Errorf("item: %v counts %v", it, list.Counts)
	}
	if rec := do(t, h, "GET", "/api/finance/receipts?status=lost", "", nil); rec.Code != 400 {
		t.Errorf("bad status: %d", rec.Code)
	}

	tx := uuid.New()
	rec = do(t, h, "POST", "/api/finance/receipts/"+uuid.NewString()+"/match", "application/json",
		[]byte(`{"transaction_ids":["`+tx.String()+`"]}`))
	if rec.Code != 200 || len(rc.ids) != 1 || rc.ids[0] != tx {
		t.Errorf("match: %d %s %v", rec.Code, rec.Body, rc.ids)
	}
	if rec := do(t, h, "POST", "/api/finance/receipts/"+uuid.NewString()+"/match", "application/json",
		[]byte(`{"transaction_ids":[]}`)); rec.Code != 400 {
		t.Errorf("empty match: %d", rec.Code)
	}
	rec = do(t, h, "POST", "/api/finance/receipts/"+uuid.NewString()+"/paid-other", "application/json", []byte(`{"method":"cash"}`))
	if rec.Code != 200 || rc.method != PaidCash {
		t.Errorf("paid other: %d %s", rec.Code, rec.Body)
	}
	for _, path := range []string{"/unlink"} {
		if rec := do(t, h, "POST", "/api/finance/receipts/"+uuid.NewString()+path, "", nil); rec.Code != 200 {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}
	for _, path := range []string{"/api/finance/receipts/" + uuid.NewString(), "/api/finance/receipts/" + uuid.NewString() + "/candidates",
		"/api/finance/transactions/" + uuid.NewString() + "/receipts"} {
		if rec := do(t, h, "GET", path, "", nil); rec.Code != 200 {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}
	rc.err = ErrForbidden
	if rec := do(t, h, "POST", "/api/finance/receipts/"+uuid.NewString()+"/unlink", "", nil); rec.Code != 403 {
		t.Errorf("forbidden: %d", rec.Code)
	}
}

// TestReceiptAPIHidesEmail: a receipt of the other member never carries its email, even if a
// use case handed one over.
func TestReceiptAPIHidesEmail(t *testing.T) {
	rc := &fakeReceipts{owner: uuid.New()}
	rec := do(t, receiptHandler(rc, me), "GET", "/api/finance/receipts/"+uuid.NewString(), "", nil)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "email") || strings.Contains(rec.Body.String(), "bon.pdf") ||
		!strings.Contains(rec.Body.String(), `"is_mine":false`) {
		t.Fatalf("spouse's view: %s", rec.Body)
	}
}

func TestReceiptsNotWired(t *testing.T) {
	rec := do(t, newHandler(&fakeUseCases{}, me), "GET", "/api/finance/receipts", "", nil)
	if rec.Code != 404 {
		t.Fatalf("unwired: %d", rec.Code)
	}
}
