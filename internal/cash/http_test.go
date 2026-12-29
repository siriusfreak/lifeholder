package cash

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// fakeBook is an in-memory finport.CashBook: enough to see the HTTP mapping and the checks around it.
type fakeBook struct {
	mu      sync.Mutex
	wallets []finport.CashWallet
	entries map[string]finport.CashEntry // by client id
	last    finport.CashEntryInput
	counts  map[uuid.UUID][]finport.CashCount // by wallet
	// What each call was asked, so the contract test can hold both APIs to the same request.
	filters []finport.CashEntryFilter
	patches []finport.CashEntryPatch
	calls   []string
}

func (b *fakeBook) saw(call string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls = append(b.calls, call)
}

func (b *fakeBook) CashWallets(context.Context, scope.Scope) ([]finport.CashWallet, error) {
	return b.wallets, nil
}
func (b *fakeBook) CreateCashWallet(_ context.Context, s scope.Scope, in finport.CashWalletInput) (finport.CashWallet, error) {
	w := finport.CashWallet{ID: uuid.New(), OwnerID: s.UserID, Name: in.Name, Currency: "EUR", Balance: in.Opening,
		Shared: in.Shared, Feeds: in.Feed}
	b.wallets = append(b.wallets, w)
	return w, nil
}
func (b *fakeBook) UpdateCashWallet(context.Context, scope.Scope, uuid.UUID, finport.CashWalletPatch) (finport.CashWallet, error) {
	return finport.CashWallet{}, finport.ErrCashSpouseEntries
}
func (b *fakeBook) DeleteCashWallet(context.Context, scope.Scope, uuid.UUID) error {
	return finport.ErrCashForbidden
}
func (b *fakeBook) CashEntries(_ context.Context, _ scope.Scope, f finport.CashEntryFilter) ([]finport.CashEntry, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.filters = append(b.filters, f)
	var out []finport.CashEntry
	for _, e := range b.entries {
		if (f.WalletID != uuid.Nil && e.WalletID != f.WalletID) || (!f.From.IsZero() && e.Date.Before(f.From)) ||
			(!f.To.IsZero() && e.Date.After(f.To)) {
			continue
		}
		out = append(out, e)
	}
	if f.Limit > 0 && len(out) > f.Limit {
		out = out[:f.Limit]
	}
	return out, nil
}
func (b *fakeBook) AddCashEntry(_ context.Context, s scope.Scope, in finport.CashEntryInput) (finport.CashEntry, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.last = in
	if e, ok := b.entries[in.ClientID]; ok {
		return e, false, nil
	}
	e := finport.CashEntry{ID: uuid.New(), WalletID: in.WalletID, OwnerID: s.UserID, Kind: finport.CashKindSpend, Date: in.Date,
		Amount: in.Amount.Neg(), Currency: "EUR", CategoryKey: in.CategoryKey, Note: in.Note, CreatedAt: time.Now(),
		Cash35a: in.CategoryKey == "housing.repairs"}
	if b.entries == nil {
		b.entries = map[string]finport.CashEntry{}
	}
	b.entries[in.ClientID] = e
	return e, true, nil
}
func (b *fakeBook) UpdateCashEntry(_ context.Context, _ scope.Scope, id uuid.UUID, p finport.CashEntryPatch) (finport.CashEntry, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.patches = append(b.patches, p)
	for k, e := range b.entries {
		if e.ID != id {
			continue
		}
		if p.Amount != nil {
			e.Amount = p.Amount.Neg()
		}
		if p.Note != nil {
			e.Note = *p.Note
		}
		if p.CategoryKey != nil {
			e.CategoryKey = *p.CategoryKey
		}
		if p.Date != nil {
			e.Date = *p.Date
		}
		b.entries[k] = e
		return e, nil
	}
	return finport.CashEntry{}, finport.ErrCashNotFound
}
func (b *fakeBook) DeleteCashEntry(_ context.Context, _ scope.Scope, id uuid.UUID) error {
	b.saw("delete " + id.String())
	return nil
}
func (b *fakeBook) RecentCashCategories(context.Context, scope.Scope, int) ([]string, error) {
	return []string{"groceries.bakery"}, nil
}
func (b *fakeBook) CashWithdrawals(_ context.Context, _ scope.Scope, since time.Time) ([]finport.CashWithdrawal, error) {
	return []finport.CashWithdrawal{{TxID: uuid.New(), AccountName: "Giro", Date: since, Amount: decimal.NewFromInt(50),
		Currency: "EUR", Linkable: true}}, nil
}
func (b *fakeBook) LinkCashWithdrawal(_ context.Context, _ scope.Scope, tx, wallet uuid.UUID) error {
	b.saw("link " + tx.String() + " " + wallet.String())
	return nil
}
func (b *fakeBook) UnlinkCashWithdrawal(_ context.Context, _ scope.Scope, tx uuid.UUID) error {
	b.saw("unlink " + tx.String())
	return nil
}
func (b *fakeBook) CountCash(_ context.Context, s scope.Scope, wallet uuid.UUID, counted decimal.Decimal) (finport.CashCount, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	exp := decimal.NewFromInt(20)
	adj := uuid.New()
	c := finport.CashCount{ID: uuid.New(), OwnerID: s.UserID, CountedOn: time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC), Counted: counted,
		Expected: exp, Difference: counted.Sub(exp), Adjustment: &adj}
	if b.counts == nil {
		b.counts = map[uuid.UUID][]finport.CashCount{}
	}
	b.counts[wallet] = append(b.counts[wallet], c)
	return c, nil
}
func (b *fakeBook) CashCounts(_ context.Context, _ scope.Scope, wallet uuid.UUID, limit int) ([]finport.CashCount, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := b.counts[wallet]
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
func (b *fakeBook) UnrecordedCashReceipts(context.Context, scope.Scope) ([]finport.CashReceipt, error) {
	return []finport.CashReceipt{{ID: spaetiReceipt, Source: "mail", Merchant: "Späti", Total: decimal.RequireFromString("4.5"),
		Currency: "EUR", Date: time.Date(2026, 11, 3, 0, 0, 0, 0, time.UTC)}}, nil
}

// spaetiReceipt is the fake book's receipt paid in cash: the same id on every read.
var spaetiReceipt = uuid.New()

type fakeDocs struct{ own map[uuid.UUID]bool }

func (d fakeDocs) OwnDocument(_ context.Context, _ scope.Scope, id uuid.UUID) (bool, error) {
	return d.own[id], nil
}

func TestHTTP(t *testing.T) {
	book := &fakeBook{}
	photo, foreign := uuid.New(), uuid.New()
	now := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	m, err := New(Deps{Book: book, Documents: fakeDocs{own: map[uuid.UUID]bool{photo: true}}, Clock: clock.NewFake(now),
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	m.Routes(mux, httpx.Chain{})
	me := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(scope.With(req.Context(), me))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	rec := do("POST", "/api/cash/wallets", `{"name":"Кошелёк","opening":"40,50","feed":true}`)
	if rec.Code != 201 || !strings.Contains(rec.Body.String(), `"amount":"40.50"`) || !strings.Contains(rec.Body.String(), `"is_mine":true`) {
		t.Fatalf("create wallet %d %s", rec.Code, rec.Body)
	}
	w := book.wallets[0].ID.String()
	body := `{"client_id":"q-123456789","wallet_id":"` + w + `","amount":"12,5","category":"housing.repairs","note":"Schlüsseldienst"}`
	if rec := do("POST", "/api/cash/entries", body); rec.Code != 201 || !strings.Contains(rec.Body.String(), `"amount":"-12.50"`) ||
		!strings.Contains(rec.Body.String(), `"cash_35a":true`) {
		t.Fatalf("create entry %d %s", rec.Code, rec.Body)
	}
	if !book.last.Date.Equal(time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("default date %v", book.last.Date)
	}
	if rec := do("POST", "/api/cash/entries", body); rec.Code != 200 {
		t.Fatalf("offline retry %d %s", rec.Code, rec.Body)
	}
	if rec := do("POST", "/api/cash/entries", `{"wallet_id":"`+w+`","amount":"1","category":"groceries","receipt_document_id":"`+
		foreign.String()+`"}`); rec.Code != 400 {
		t.Fatalf("someone else's document %d %s", rec.Code, rec.Body)
	}
	if rec := do("POST", "/api/cash/entries", `{"wallet_id":"`+w+`","amount":"1","category":"groceries","receipt_document_id":"`+
		photo.String()+`"}`); rec.Code != 201 || book.last.ReceiptDocID == nil || *book.last.ReceiptDocID != photo {
		t.Fatalf("own photo %d %s", rec.Code, rec.Body)
	}
	if rec := do("POST", "/api/cash/entries", `{"wallet_id":"`+w+`","amount":"-1","category":"groceries"}`); rec.Code != 400 {
		t.Fatalf("negative amount %d", rec.Code)
	}
	if rec := do("GET", "/api/cash", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"recent_categories":["groceries.bakery"]`) ||
		!strings.Contains(rec.Body.String(), `"merchant":"Späti"`) {
		t.Fatalf("overview %d %s", rec.Code, rec.Body)
	}
	if rec := do("PATCH", "/api/cash/wallets/"+w, `{"shared":false}`); rec.Code != 409 {
		t.Fatalf("spouse entries %d %s", rec.Code, rec.Body)
	}
	if rec := do("DELETE", "/api/cash/wallets/"+w, ""); rec.Code != 403 {
		t.Fatalf("delete %d", rec.Code)
	}
	if rec := do("PATCH", "/api/cash/entries/"+uuid.NewString(), `{"note":"x"}`); rec.Code != 404 {
		t.Fatalf("missing entry %d", rec.Code)
	}
	if rec := do("POST", "/api/cash/wallets/"+w+"/counts", `{"counted":"15"}`); rec.Code != 201 ||
		!strings.Contains(rec.Body.String(), `"difference":{"amount":"-5.00"`) {
		t.Fatalf("count %d %s", rec.Code, rec.Body)
	}
	if rec := do("GET", "/api/cash/withdrawals", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"date":"2026-08-22"`) {
		t.Fatalf("withdrawals default 90 days %d %s", rec.Code, rec.Body)
	}
	if rec := do("PUT", "/api/cash/withdrawals/"+uuid.NewString(), `{"wallet_id":"`+w+`"}`); rec.Code != 204 {
		t.Fatalf("link %d", rec.Code)
	}
}

func TestParseAmount(t *testing.T) {
	for in, want := range map[string]string{"12,50": "12.5", "3": "3", " 7.05 ": "7.05"} {
		d, err := ParseAmount(in)
		if err != nil || !d.Equal(decimal.RequireFromString(want)) {
			t.Errorf("%q: %v %v", in, d, err)
		}
	}
	for _, bad := range []string{"", "-1", "1.234", "abc"} {
		if _, err := ParseAmount(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
