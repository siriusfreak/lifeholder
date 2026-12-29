package cash

import (
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	cashv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/cash/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/cash/v1/cashv1connect"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The contract between /api/cash and lifeholder.cash.v1.CashService (ARCH-V2 §7.2): every
// operation through both APIs on the same in-memory cash book (the ledger is finance's, reached
// through finance/port.CashBook only, whose own tests hold its RLS), the answers compared in the
// REST shape (Money as {amount, currency}) and refusals by their code.

func contractApp(t *testing.T, book *fakeBook, me scope.Scope) http.Handler {
	t.Helper()
	m, err := New(Deps{Book: book, Documents: fakeDocs{}, Clock: clock.NewFake(time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)),
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}
	return rpctest.Mount(t, &me, m.Routes, m.RPC)
}

func TestContractCash(t *testing.T) {
	book := &fakeBook{}
	me := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	h := contractApp(t, book, me)
	money := rpctest.Shape{MoneyObject: true}
	op := func(method, target, body, procedure string, req, resp proto.Message) rpctest.Op {
		return rpctest.Op{Method: method, Target: target, Body: body, Procedure: procedure, Req: req, Resp: resp}
	}

	// Two wallets, one through each API: the same answer but the id.
	rpctest.Same(t, h, "CreateCashWallet", op("POST", "/api/cash/wallets", `{"name":"Кошелёк","opening":"40,50","feed":true,"shared":true}`,
		cashv1connect.CashServiceCreateCashWalletProcedure, &cashv1.CreateCashWalletRequest{Name: "Кошелёк", Opening: proto.String("40,50"),
			Feed: true, Shared: true}, &cashv1.CreateCashWalletResponse{}),
		rpctest.Shape{MoneyObject: true, Wrap: "wallet", Ignore: []string{"id"}})
	got := rpctest.Same(t, h, "GetCashOverview", op("GET", "/api/cash", "", cashv1connect.CashServiceGetCashOverviewProcedure,
		&cashv1.GetCashOverviewRequest{}, &cashv1.GetCashOverviewResponse{}), money)
	if ws, _ := got.(map[string]any)["wallets"].([]any); len(ws) != 2 {
		t.Fatalf("overview wallets: %v", got)
	}
	w := book.wallets[0].ID.String()
	rpctest.Fails(t, h, "UpdateCashWallet", "spouse_entries", op("PATCH", "/api/cash/wallets/"+w, `{"shared":false}`,
		cashv1connect.CashServiceUpdateCashWalletProcedure, &cashv1.UpdateCashWalletRequest{Id: w, Shared: proto.Bool(false)},
		&cashv1.UpdateCashWalletResponse{}))
	rpctest.Fails(t, h, "DeleteCashWallet", "forbidden", op("DELETE", "/api/cash/wallets/"+w, "",
		cashv1connect.CashServiceDeleteCashWalletProcedure, &cashv1.DeleteCashWalletRequest{Id: w}, &cashv1.DeleteCashWalletResponse{}))
	rpctest.Same(t, h, "CountCash", op("POST", "/api/cash/wallets/"+w+"/counts", `{"counted":"17,30"}`, cashv1connect.CashServiceCountCashProcedure,
		&cashv1.CountCashRequest{Id: w, Counted: "17,30"}, &cashv1.CountCashResponse{}),
		rpctest.Shape{MoneyObject: true, Wrap: "count", Ignore: []string{"id", "adjustment_id"}})
	// After the counts, so the list holds them and their conversion is compared.
	counts := rpctest.Same(t, h, "ListCashCounts", op("GET", "/api/cash/wallets/"+w+"/counts", "",
		cashv1connect.CashServiceListCashCountsProcedure, &cashv1.ListCashCountsRequest{Id: w}, &cashv1.ListCashCountsResponse{}), money)
	if items, _ := counts.(map[string]any)["items"].([]any); len(items) != 2 {
		t.Errorf("ListCashCounts: %v, want the two counts", counts)
	}
	// The offline queue's retry: REST books the entry, the RPC with the same client_id answers it.
	rpctest.Same(t, h, "CreateCashEntry", op("POST", "/api/cash/entries", `{"client_id":"q-123456789","wallet_id":"`+w+
		`","amount":"12,5","category":"housing.repairs","note":"Schlüsseldienst","date":"2026-11-19"}`,
		cashv1connect.CashServiceCreateCashEntryProcedure, &cashv1.CreateCashEntryRequest{ClientId: proto.String("q-123456789"),
			WalletId: w, Amount: "12,5", Category: "housing.repairs", Note: proto.String("Schlüsseldienst"), Date: proto.String("2026-11-19")},
		&cashv1.CreateCashEntryResponse{}),
		rpctest.Shape{MoneyObject: true, Rest: func(v any) any { return map[string]any{"entry": v, "created": false} }})
	rpctest.Fails(t, h, "CreateCashEntry foreign photo", "bad_request", op("POST", "/api/cash/entries", `{"wallet_id":"`+w+
		`","amount":"1","category":"groceries","receipt_document_id":"`+uuid.NewString()+`"}`, cashv1connect.CashServiceCreateCashEntryProcedure,
		&cashv1.CreateCashEntryRequest{WalletId: w, Amount: "1", Category: "groceries", ReceiptDocumentId: proto.String(uuid.NewString())},
		&cashv1.CreateCashEntryResponse{}))
	listed := rpctest.Same(t, h, "ListCashEntries", op("GET", "/api/cash/entries?wallet="+w+"&from=2026-11-01&to=2026-11-30&limit=10", "",
		cashv1connect.CashServiceListCashEntriesProcedure, &cashv1.ListCashEntriesRequest{Wallet: &w, From: proto.String("2026-11-01"),
			To: proto.String("2026-11-30"), Limit: proto.Int32(10)}, &cashv1.ListCashEntriesResponse{}), money)
	if items, _ := listed.(map[string]any)["items"].([]any); len(items) != 1 {
		t.Errorf("ListCashEntries: %v, want the entry", listed)
	}
	// Both APIs hand the book the same filter, every field of it.
	want := finport.CashEntryFilter{WalletID: book.wallets[0].ID, From: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC),
		To: time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC), Limit: 10}
	if n := len(book.filters); n < 2 || !sameFilter(book.filters[n-2], want) || !sameFilter(book.filters[n-1], want) {
		t.Errorf("ListCashEntries filters %+v, want both %+v", book.filters, want)
	}
	entry := book.entries["q-123456789"].ID.String()
	rpctest.Same(t, h, "UpdateCashEntry", op("PATCH", "/api/cash/entries/"+entry, `{"amount":"3","note":"Bäcker"}`,
		cashv1connect.CashServiceUpdateCashEntryProcedure, &cashv1.UpdateCashEntryRequest{Id: entry, Amount: proto.String("3"),
			Note: proto.String("Bäcker")}, &cashv1.UpdateCashEntryResponse{}), rpctest.Shape{MoneyObject: true, Wrap: "entry"})
	if n := len(book.patches); n < 2 || book.patches[n-1].Amount == nil || book.patches[n-1].Note == nil ||
		!book.patches[n-1].Amount.Equal(*book.patches[n-2].Amount) || *book.patches[n-1].Note != *book.patches[n-2].Note {
		t.Errorf("UpdateCashEntry patches %+v: the APIs differ", book.patches)
	}
	e := uuid.NewString()
	rpctest.Fails(t, h, "UpdateCashEntry missing", "not_found", op("PATCH", "/api/cash/entries/"+e, `{"amount":"3"}`,
		cashv1connect.CashServiceUpdateCashEntryProcedure, &cashv1.UpdateCashEntryRequest{Id: e, Amount: proto.String("3")},
		&cashv1.UpdateCashEntryResponse{}))
	rpctest.Same(t, h, "DeleteCashEntry", op("DELETE", "/api/cash/entries/"+e, "", cashv1connect.CashServiceDeleteCashEntryProcedure,
		&cashv1.DeleteCashEntryRequest{Id: e}, &cashv1.DeleteCashEntryResponse{}), money)
	lastTwo(t, book, "DeleteCashEntry", "delete "+e)

	rpctest.Same(t, h, "ListCashWithdrawals", op("GET", "/api/cash/withdrawals?since=2026-10-01", "",
		cashv1connect.CashServiceListCashWithdrawalsProcedure, &cashv1.ListCashWithdrawalsRequest{Since: proto.String("2026-10-01")},
		&cashv1.ListCashWithdrawalsResponse{}), rpctest.Shape{MoneyObject: true, Ignore: []string{"transaction_id"}})
	tx := uuid.NewString()
	rpctest.Same(t, h, "LinkCashWithdrawal", op("PUT", "/api/cash/withdrawals/"+tx, `{"wallet_id":"`+w+`"}`,
		cashv1connect.CashServiceLinkCashWithdrawalProcedure, &cashv1.LinkCashWithdrawalRequest{Id: tx, WalletId: w},
		&cashv1.LinkCashWithdrawalResponse{}), money)
	lastTwo(t, book, "LinkCashWithdrawal", "link "+tx+" "+w)
	rpctest.Same(t, h, "UnlinkCashWithdrawal", op("DELETE", "/api/cash/withdrawals/"+tx, "",
		cashv1connect.CashServiceUnlinkCashWithdrawalProcedure, &cashv1.UnlinkCashWithdrawalRequest{Id: tx},
		&cashv1.UnlinkCashWithdrawalResponse{}), money)
	lastTwo(t, book, "UnlinkCashWithdrawal", "unlink "+tx)

	// protovalidate refuses a malformed request first.
	for name, req := range map[string]proto.Message{
		"amount": &cashv1.CreateCashEntryRequest{WalletId: w, Amount: "-3", Category: "x"},
		"client": &cashv1.CreateCashEntryRequest{WalletId: w, Amount: "3", Category: "x", ClientId: proto.String("short")},
		"limit":  &cashv1.ListCashEntriesRequest{Limit: proto.Int32(501)},
		"count":  &cashv1.CountCashRequest{Id: w, Counted: "1,234"},
	} {
		procedure := cashv1connect.CashServiceCreateCashEntryProcedure
		switch name {
		case "limit":
			procedure = cashv1connect.CashServiceListCashEntriesProcedure
		case "count":
			procedure = cashv1connect.CashServiceCountCashProcedure
		}
		if rc, reason := rpctest.Call(t, h, procedure, req, &cashv1.CreateCashEntryResponse{}); rc != http.StatusBadRequest || reason != "invalid_argument" {
			t.Errorf("%s: RPC %d %q, want invalid_argument", name, rc, reason)
		}
	}
}

// sameFilter compares two entry filters (time.Time by instant).
func sameFilter(a, b finport.CashEntryFilter) bool {
	return a.WalletID == b.WalletID && a.From.Equal(b.From) && a.To.Equal(b.To) && a.Limit == b.Limit
}

// lastTwo checks that the REST call and the RPC after it both reached the book as want.
func lastTwo(t *testing.T, book *fakeBook, name, want string) {
	t.Helper()
	book.mu.Lock()
	defer book.mu.Unlock()
	if n := len(book.calls); n < 2 || book.calls[n-2] != want || book.calls[n-1] != want {
		t.Errorf("%s: the book saw %q, want %q twice", name, book.calls, want)
	}
}
