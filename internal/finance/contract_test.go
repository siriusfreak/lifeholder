package finance

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"

	financev1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/finance/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/finance/v1/financev1connect"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// vocabKeys are the RPC's vocabulary keys next to the tax tag, source and broker enums (ADR 0002 §4),
// which the REST twin does not have; vocab_test.go checks them.
var vocabKeys = []string{"tax_tag_key", "source_key", "broker_key"}

// The contract between /api/finance and lifeholder.finance.v1 (ARCH-V2 §4.8, §7.2): one seeded
// household, the REST handler and the RPC on the same rows, as the owner and as the spouse, the
// answers compared in the REST API's shape (enums as their short names, Money as {amount,
// currency}, instants as instants) and errors by their catalogue code. A write is either repeated
// on the same row when it is idempotent or made on a twin: the REST call on one booking, account
// or rule, the RPC on an identical one, the answers compared without the ids that tell them apart.
// It holds while both APIs serve the web app.

// contract mounts both APIs behind the same chain as server; who is the caller.
type contract struct {
	t   *testing.T
	h   http.Handler
	who scope.Scope
}

func newContract(t *testing.T, srv *Server, who scope.Scope) *contract {
	t.Helper()
	c := &contract{t: t, who: who}
	asCaller := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(scope.With(r.Context(), c.who)))
		})
	}
	mux := http.NewServeMux()
	chain := httpx.Chain{asCaller, httpx.CSRF(rpctest.Origin, "/api/finance/imports")}
	Mount(mux, chain, srv, discard)
	srvs, err := rpc.New(rpc.Config{Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	NewRPCServer(srv).Register(srvs.Public)
	if err := srvs.Mount(mux, chain); err != nil {
		t.Fatal(err)
	}
	c.h = mux
	return c
}

// shape says how a REST answer and an RPC answer line up.
type shape struct {
	// wrap puts a REST array (or object) under this key, the RPC response's field.
	wrap string
	// rename maps REST keys to the RPC's, at any depth.
	rename map[string]string
	// pick compares only this field of the RPC response with the whole REST answer.
	pick string
	// ignore drops these keys on both sides, at any depth (the ids of twins).
	ignore []string
	// rest rewrites the REST answer before the comparison.
	rest func(any) any
	// between runs after the REST call with its answer, before the RPC: it undoes what the REST
	// call left that would change the RPC's answer (a rule suggestion it created).
	between func(rest any)
}

// rest is one REST request.
type rest struct{ method, path, body string }

// same sends both requests and requires both to succeed with the same answer. It returns the REST
// answer.
func (c *contract) same(name string, r rest, procedure string, req, resp proto.Message, sh shape) any {
	c.t.Helper()
	return c.compare(name, r, procedure, req, resp, sh, true)
}

// either is same where failing is a fine outcome too, as long as both fail with the same code.
func (c *contract) either(name string, r rest, procedure string, req, resp proto.Message, sh shape) any {
	c.t.Helper()
	return c.compare(name, r, procedure, req, resp, sh, false)
}

func (c *contract) compare(name string, r rest, procedure string, req, resp proto.Message, sh shape, ok bool) any {
	c.t.Helper()
	code, body := rpctest.Do(c.t, c.h, r.method, r.path, r.body)
	if ok && code/100 != 2 {
		c.t.Errorf("%s: REST %d %s", name, code, body)
	}
	if sh.between != nil && code/100 == 2 && len(body) > 0 {
		sh.between(rpctest.REST(c.t, body))
	}
	rc, reason := rpctest.Call(c.t, c.h, procedure, req, resp)
	if code/100 != 2 {
		if rc == http.StatusOK {
			c.t.Errorf("%s: REST %d %s, RPC succeeded", name, code, body)
			return nil
		}
		if want := rpctest.Problem(c.t, body); reason != want {
			c.t.Errorf("%s: REST %d %q, RPC %d %q", name, code, want, rc, reason)
		}
		return nil
	}
	if rc != http.StatusOK {
		c.t.Errorf("%s: REST %d, RPC %d %q", name, code, rc, reason)
		return nil
	}
	if len(body) == 0 {
		return nil
	}
	got := rpctest.RESTShapeMoney(c.t, resp)
	if sh.pick != "" {
		got = got.(map[string]any)[sh.pick]
	}
	want := rpctest.REST(c.t, body)
	keep := rpctest.REST(c.t, body)
	if sh.rest != nil {
		want = sh.rest(want)
	}
	if sh.wrap != "" {
		want = map[string]any{sh.wrap: want}
	}
	ignore := append(slices.Clone(sh.ignore), vocabKeys...)
	want = normalize(rename(want, sh.rename), ignore)
	got = normalize(got, ignore)
	rpctest.Equal(c.t, name, want, got)
	return keep
}

// fails is same for a call both must refuse with code.
func (c *contract) fails(name, code string, r rest, procedure string, req, resp proto.Message) {
	c.t.Helper()
	rc, body := rpctest.Do(c.t, c.h, r.method, r.path, r.body)
	if rc/100 == 2 || rpctest.Problem(c.t, body) != code {
		c.t.Errorf("%s: REST %d %s, want %s", name, rc, body, code)
	}
	c.either(name, r, procedure, req, resp, shape{})
}

// normalize drops nulls, empty lists and the ignored keys: REST writes a nil list or a required
// nullable field as null, protojson writes an empty list and leaves an unset field out.
func normalize(v any, ignore []string) any {
	switch x := v.(type) {
	case map[string]any:
		for k, y := range x {
			if slices.Contains(ignore, k) {
				delete(x, k)
				continue
			}
			y = normalize(y, ignore)
			if l, ok := y.([]any); y == nil || (ok && len(l) == 0) {
				delete(x, k)
				continue
			}
			x[k] = y
		}
	case []any:
		for i, y := range x {
			x[i] = normalize(y, ignore)
		}
	}
	return v
}

func rename(v any, names map[string]string) any {
	if len(names) == 0 {
		return v
	}
	switch x := v.(type) {
	case map[string]any:
		for k, y := range x {
			y = rename(y, names)
			if n, ok := names[k]; ok {
				delete(x, k)
				k = n
			}
			x[k] = y
		}
	case []any:
		for i, y := range x {
			x[i] = rename(y, names)
		}
	}
	return v
}

// paged moves REST's next_cursor to the PageInfo's next_page_token and renames items.
func paged(items string) func(any) any {
	return func(v any) any {
		m := v.(map[string]any)
		page := map[string]any{"next_page_token": "", "total_size": float64(0), "truncated": false}
		if n, ok := m["next_cursor"]; ok && n != nil {
			page["next_page_token"] = n
		}
		delete(m, "next_cursor")
		m[items] = m["items"]
		delete(m, "items")
		m["page"] = page
		return m
	}
}

// field reads a key path of a REST answer.
func field(v any, path ...string) any {
	for _, p := range path {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[p]
	}
	return v
}

// seed is one household: A's account giro and its twin with the same four bookings (REST writes on
// giro's, RPC writes on twin's), B's account shared with the household and B's private one.
type seed struct {
	f                          *fixture
	srv                        *Server
	A, B                       scope.Scope
	giro, twin, shared, spouse Account
}

func newSeed(t *testing.T) *seed {
	t.Helper()
	f := newFixture(t)
	s := &seed{f: f, A: f.hh.A, B: f.hh.B}
	s.giro = f.account(t, s.A, "DE89370400440532013000", scope.Private)
	s.twin = f.account(t, s.A, "DE89370400440532014000", scope.Private)
	s.shared = f.account(t, s.B, "DE02120300000000202051", scope.Household)
	s.spouse = f.account(t, s.B, "DE02500105170137075030", scope.Private)
	rows := []RawTransaction{raw("2026-11-03", "-45.99", "REWE Markt", "Einkauf"), raw("2026-11-04", "-80.00", "IKEA", "Regal"),
		raw("2026-11-05", "2500.00", "Muster GmbH", "Gehalt November"), raw("2026-11-06", "-12.99", "Netflix", "Abo")}
	f.ingest(t, s.A, s.giro, rows...)
	f.ingest(t, s.A, s.twin, rows...)
	f.ingest(t, s.B, s.shared, raw("2026-11-07", "-60.00", "Stadtwerke", "Strom"))
	f.ingest(t, s.B, s.spouse, raw("2026-11-08", "-9.99", "Rossmann", "Drogerie"))
	s.srv = NewServer(f.svc, f.bank, f.clock.Now)
	s.srv.cats, s.srv.splits, s.srv.recon = f.svc, NewSplitService(f.svc, nil), NewReconcileService(f.svc, nil)
	s.srv.views, s.srv.bulk, s.srv.scopes, s.srv.previews = f.svc, f.svc, f.svc, f.svc
	return s
}

// twins are the ids that tell a twin's answer from the other's.
var twins = []string{"id", "account_id", "account_name", "transaction_id", "run_id", "created_at", "updated_at", "owner_id"}

func path(format string, args ...any) string { return fmt.Sprintf(format, args...) }

func TestContractAccounts(t *testing.T) {
	s := newSeed(t)
	c := newContract(t, s.srv, s.A)
	A, B := s.A, s.B
	for _, who := range []scope.Scope{A, B} {
		c.who = who
		for _, q := range []struct {
			query string
			scope commonv1.ListScope
		}{{"", 0}, {"?scope=mine", commonv1.ListScope_LIST_SCOPE_MINE}, {"?scope=household", commonv1.ListScope_LIST_SCOPE_HOUSEHOLD}} {
			c.same("ListAccounts"+q.query, rest{"GET", "/api/finance/accounts" + q.query, ""},
				financev1connect.AccountServiceListAccountsProcedure, &financev1.ListAccountsRequest{Scope: q.scope},
				&financev1.ListAccountsResponse{}, shape{wrap: "accounts"})
		}
		c.same("GetFeedHealth", rest{"GET", "/api/finance/health?all=true", ""}, financev1connect.AccountServiceGetFeedHealthProcedure,
			&financev1.GetFeedHealthRequest{All: true}, &financev1.GetFeedHealthResponse{}, shape{})
		c.same("GetSummary default", rest{"GET", "/api/finance/summary", ""}, financev1connect.AccountServiceGetSummaryProcedure,
			&financev1.GetSummaryRequest{}, &financev1.GetSummaryResponse{}, shape{})
		giro := s.giro.ID.String()
		c.same("GetSummary filtered", rest{"GET", "/api/finance/summary?scope=mine&from=2026-11-01&to=2026-11-30&account_id=" + giro +
			"&q=rewe", ""}, financev1connect.AccountServiceGetSummaryProcedure,
			&financev1.GetSummaryRequest{Scope: commonv1.ListScope_LIST_SCOPE_MINE, From: proto.String("2026-11-01"),
				To: proto.String("2026-11-30"), AccountId: &giro, Q: proto.String("rewe")}, &financev1.GetSummaryResponse{}, shape{})
	}
	c.who = A

	// Idempotent: the same patch twice gives the same account (but its updated_at).
	name, kind := "Giro", financev1.AccountKind_ACCOUNT_KIND_CHECKING
	c.same("UpdateAccount", rest{"PATCH", path("/api/finance/accounts/%s", s.giro.ID), `{"name":"Giro","kind":"checking"}`},
		financev1connect.AccountServiceUpdateAccountProcedure,
		&financev1.UpdateAccountRequest{Id: s.giro.ID.String(), Name: &name, Kind: &kind}, &financev1.UpdateAccountResponse{},
		shape{pick: "account", ignore: []string{"updated_at"}})
	// B's shared account: A sees it, only B may change it; B's private one does not exist for A.
	c.fails("UpdateAccount not owner", "not_owner", rest{"PATCH", path("/api/finance/accounts/%s", s.shared.ID), `{"name":"x"}`},
		financev1connect.AccountServiceUpdateAccountProcedure, &financev1.UpdateAccountRequest{Id: s.shared.ID.String(),
			Name: proto.String("x")}, &financev1.UpdateAccountResponse{})
	c.fails("UpdateAccount hidden", "not_found", rest{"PATCH", path("/api/finance/accounts/%s", s.spouse.ID), `{"name":"x"}`},
		financev1connect.AccountServiceUpdateAccountProcedure, &financev1.UpdateAccountRequest{Id: s.spouse.ID.String(),
			Name: proto.String("x")}, &financev1.UpdateAccountResponse{})
	// A file account is not linked to a bank.
	c.fails("SyncAccount", "not_linked", rest{"POST", path("/api/finance/accounts/%s/sync", s.giro.ID), ""},
		financev1connect.AccountServiceSyncAccountProcedure, &financev1.SyncAccountRequest{Id: s.giro.ID.String()},
		&financev1.SyncAccountResponse{})
	// A file account has no balance from a bank to accept.
	c.fails("AcceptAccountBalance", "bad_request", rest{"POST", path("/api/finance/accounts/%s/health/accept", s.giro.ID), ""},
		financev1connect.AccountServiceAcceptAccountBalanceProcedure, &financev1.AcceptAccountBalanceRequest{Id: s.giro.ID.String()},
		&financev1.AcceptAccountBalanceResponse{})
	c.either("AcceptAccountBalance hidden", rest{"POST", path("/api/finance/accounts/%s/health/accept", s.spouse.ID), ""},
		financev1connect.AccountServiceAcceptAccountBalanceProcedure, &financev1.AcceptAccountBalanceRequest{Id: s.spouse.ID.String()},
		&financev1.AcceptAccountBalanceResponse{}, shape{})
	missing := uuid.New()
	c.fails("DismissDebitAlert", "not_found", rest{"POST", path("/api/finance/debit-alerts/%s/dismiss", missing), ""},
		financev1connect.AccountServiceDismissDebitAlertProcedure, &financev1.DismissDebitAlertRequest{Id: missing.String()},
		&financev1.DismissDebitAlertResponse{})

	// Delete: two empty accounts, one through each API.
	del1 := s.f.account(t, A, "DE75512108001245126199", scope.Private)
	del2 := s.f.account(t, A, "DE12500105170648489890", scope.Private)
	code, body := rpctest.Do(t, c.h, "DELETE", path("/api/finance/accounts/%s", del1.ID), "")
	rc, reason := rpctest.Call(t, c.h, financev1connect.AccountServiceDeleteAccountProcedure,
		&financev1.DeleteAccountRequest{Id: del2.ID.String()}, &financev1.DeleteAccountResponse{})
	if code != http.StatusNoContent || rc != http.StatusOK {
		t.Errorf("DeleteAccount: REST %d %s, RPC %d %s", code, body, rc, reason)
	}
	c.fails("DeleteAccount again", "not_found", rest{"DELETE", path("/api/finance/accounts/%s", del1.ID), ""},
		financev1connect.AccountServiceDeleteAccountProcedure, &financev1.DeleteAccountRequest{Id: del2.ID.String()},
		&financev1.DeleteAccountResponse{})
}

func TestContractTransactions(t *testing.T) {
	s := newSeed(t)
	c := newContract(t, s.srv, s.A)
	A, B := s.A, s.B
	giro, twin := s.giro.ID.String(), s.twin.ID.String()
	nextPages := 0
	for _, who := range []scope.Scope{A, B} {
		c.who = who
		for _, q := range []struct {
			query string
			req   *financev1.ListTransactionsRequest
		}{
			{"", &financev1.ListTransactionsRequest{}},
			{"?scope=household", &financev1.ListTransactionsRequest{Scope: commonv1.ListScope_LIST_SCOPE_HOUSEHOLD}},
			{"?scope=mine&review=true&q=ikea", &financev1.ListTransactionsRequest{Scope: commonv1.ListScope_LIST_SCOPE_MINE, Review: true,
				Q: proto.String("ikea")}},
			{"?from=2026-11-04&to=2026-11-06&account_id=" + giro, &financev1.ListTransactionsRequest{From: proto.String("2026-11-04"),
				To: proto.String("2026-11-06"), AccountId: &giro}},
			{"?limit=3", &financev1.ListTransactionsRequest{PageSize: 3}},
		} {
			got := c.same("ListTransactions"+q.query, rest{"GET", "/api/finance/transactions" + q.query, ""},
				financev1connect.TransactionServiceListTransactionsProcedure, q.req, &financev1.ListTransactionsResponse{},
				shape{rest: paged("transactions")})
			// The next page through both: got is the REST answer, whose cursor same has already
			// held equal to the RPC's next_page_token.
			if next, ok := field(got, "next_cursor").(string); ok && next != "" {
				nextPages++
				c.same("ListTransactions next page", rest{"GET", "/api/finance/transactions?limit=3&cursor=" + url.QueryEscape(next), ""},
					financev1connect.TransactionServiceListTransactionsProcedure,
					&financev1.ListTransactionsRequest{PageSize: 3, PageToken: next}, &financev1.ListTransactionsResponse{},
					shape{rest: paged("transactions")})
			}
		}
		c.same("SearchTransactions", rest{"POST", "/api/finance/transactions/search", `{"filter":{"direction":"out","amount_min":"20"}}`},
			financev1connect.TransactionServiceSearchTransactionsProcedure, &financev1.SearchTransactionsRequest{
				Filter: &financev1.BookingFilter{Direction: financev1.Direction_DIRECTION_OUT.Enum(), AmountMin: proto.String("20")}},
			&financev1.SearchTransactionsResponse{}, shape{rest: func(v any) any { return eurTotals(paged("transactions")(v)) }})
		c.same("SearchTransactions household", rest{"POST", "/api/finance/transactions/search",
			`{"filter":{"scope":"household","counterparty":"stadt"},"limit":1}`},
			financev1connect.TransactionServiceSearchTransactionsProcedure, &financev1.SearchTransactionsRequest{PageSize: 1,
				Filter: &financev1.BookingFilter{Scope: commonv1.ListScope_LIST_SCOPE_HOUSEHOLD.Enum(), Counterparty: proto.String("stadt")}},
			&financev1.SearchTransactionsResponse{}, shape{rest: func(v any) any { return eurTotals(paged("transactions")(v)) }})
	}
	// ?limit=3 has a second page for A at least: paging with a token is compared, not skipped.
	if nextPages == 0 {
		t.Error("ListTransactions: no second page compared")
	}
	c.who = A
	c.fails("SearchTransactions bad iban", "bad_request", rest{"POST", "/api/finance/transactions/search", `{"filter":{"iban":"nope"}}`},
		financev1connect.TransactionServiceSearchTransactionsProcedure,
		&financev1.SearchTransactionsRequest{Filter: &financev1.BookingFilter{Iban: proto.String("nope")}}, &financev1.SearchTransactionsResponse{})

	ikea, ikea2 := s.f.find(t, A, s.giro.ID, "-80.00"), s.f.find(t, A, s.twin.ID, "-80.00")
	rewe, rewe2 := s.f.find(t, A, s.giro.ID, "-45.99"), s.f.find(t, A, s.twin.ID, "-45.99")
	netflix, netflix2 := s.f.find(t, A, s.giro.ID, "-12.99"), s.f.find(t, A, s.twin.ID, "-12.99")
	salary, salary2 := s.f.find(t, A, s.giro.ID, "2500.00"), s.f.find(t, A, s.twin.ID, "2500.00")
	strom := s.f.find(t, B, s.shared.ID, "-60.00")
	drogerie := s.f.find(t, B, s.spouse.ID, "-9.99")

	getTx := func(name string, id uuid.UUID) {
		t.Helper()
		c.same(name, rest{"GET", path("/api/finance/transactions/%s", id), ""}, financev1connect.TransactionServiceGetTransactionProcedure,
			&financev1.GetTransactionRequest{Id: id.String()}, &financev1.GetTransactionResponse{}, shape{pick: "transaction"})
	}
	getTx("GetTransaction", ikea.ID)
	getTx("GetTransaction shared", strom.ID)
	c.fails("GetTransaction hidden", "not_found", rest{"GET", path("/api/finance/transactions/%s", drogerie.ID), ""},
		financev1connect.TransactionServiceGetTransactionProcedure, &financev1.GetTransactionRequest{Id: drogerie.ID.String()},
		&financev1.GetTransactionResponse{})

	// Twins: REST on giro's booking, RPC on twin's.
	c.sameTwin("CategorizeTransaction", rest{"PATCH", path("/api/finance/transactions/%s", rewe.ID),
		`{"category":"groceries.supermarket","tax_tag":""}`}, financev1connect.TransactionServiceCategorizeTransactionProcedure,
		&financev1.CategorizeTransactionRequest{Id: rewe2.ID.String(), Category: "groceries.supermarket", TaxTag: proto.String("")},
		&financev1.CategorizeTransactionResponse{}, shape{between: func(v any) {
			// The suggestion is the merchant's, not the booking's: drop it so the twin gets its own.
			if id, ok := field(v, "suggested_rule", "id").(string); ok {
				if code, body := rpctest.Do(t, c.h, "DELETE", "/api/finance/rules/"+id, ""); code != http.StatusNoContent {
					t.Fatalf("delete suggestion %d %s", code, body)
				}
			} else {
				t.Errorf("CategorizeTransaction: no suggested rule in %v", v)
			}
		}})
	c.fails("CategorizeTransaction unknown category", "bad_request", rest{"PATCH", path("/api/finance/transactions/%s", rewe.ID),
		`{"category":"no.such"}`}, financev1connect.TransactionServiceCategorizeTransactionProcedure,
		&financev1.CategorizeTransactionRequest{Id: rewe2.ID.String(), Category: "no.such"}, &financev1.CategorizeTransactionResponse{})
	c.sameTwin("SetTransactionTransfer", rest{"PUT", path("/api/finance/transactions/%s/transfer", ikea.ID), `{"mode":"spending"}`},
		financev1connect.TransactionServiceSetTransactionTransferProcedure, &financev1.SetTransactionTransferRequest{Id: ikea2.ID.String(),
			Mode: financev1.TransferMode_TRANSFER_MODE_SPENDING}, &financev1.SetTransactionTransferResponse{}, shape{pick: "transaction"})
	c.sameTwin("SetTransactionTransfer auto", rest{"PUT", path("/api/finance/transactions/%s/transfer", ikea.ID), `{"mode":"auto"}`},
		financev1connect.TransactionServiceSetTransactionTransferProcedure, &financev1.SetTransactionTransferRequest{Id: ikea2.ID.String(),
			Mode: financev1.TransferMode_TRANSFER_MODE_AUTO}, &financev1.SetTransactionTransferResponse{}, shape{pick: "transaction"})
	c.fails("SetTransactionTransfer not owner", "not_owner", rest{"PUT", path("/api/finance/transactions/%s/transfer", strom.ID),
		`{"mode":"internal"}`}, financev1connect.TransactionServiceSetTransactionTransferProcedure,
		&financev1.SetTransactionTransferRequest{Id: strom.ID.String(), Mode: financev1.TransferMode_TRANSFER_MODE_INTERNAL},
		&financev1.SetTransactionTransferResponse{})

	// Bulk: by ids and by a filter, then undo; the runs list is the same afterwards.
	r1 := c.sameTwin("BulkEditTransactions ids", rest{"POST", "/api/finance/transactions/bulk",
		`{"ids":["` + netflix.ID.String() + `"],"op":{"kind":"set_category","category":"subscriptions.streaming"}}`},
		financev1connect.TransactionServiceBulkEditTransactionsProcedure, &financev1.BulkEditTransactionsRequest{
			Ids: []string{netflix2.ID.String()}, Op: &financev1.BulkOp{Kind: financev1.BulkOpKind_BULK_OP_KIND_SET_CATEGORY,
				Category: proto.String("subscriptions.streaming")}}, &financev1.BulkEditTransactionsResponse{}, shape{pick: "result"})
	resp := &financev1.BulkEditTransactionsResponse{}
	c.sameTwin("BulkEditTransactions filter", rest{"POST", "/api/finance/transactions/bulk",
		`{"filter":{"account_id":"` + giro + `","direction":"in"},"op":{"kind":"set_tax_tag","tax_tag":"werbungskosten"}}`},
		financev1connect.TransactionServiceBulkEditTransactionsProcedure, &financev1.BulkEditTransactionsRequest{
			Filter: &financev1.BookingFilter{AccountId: &twin, Direction: financev1.Direction_DIRECTION_IN.Enum()},
			Op:     &financev1.BulkOp{Kind: financev1.BulkOpKind_BULK_OP_KIND_SET_TAX_TAG, TaxTag: financev1.TaxTag_TAX_TAG_WERBUNGSKOSTEN.Enum()}},
		resp, shape{pick: "result"})
	c.same("ListBulkRuns", rest{"GET", "/api/finance/bulk-runs", ""}, financev1connect.TransactionServiceListBulkRunsProcedure,
		&financev1.ListBulkRunsRequest{}, &financev1.ListBulkRunsResponse{}, shape{wrap: "runs"})
	run1, _ := field(r1, "run_id").(string)
	run2 := resp.GetResult().GetRunId()
	c.sameTwin("UndoBulkRun", rest{"POST", "/api/finance/bulk-runs/" + run1 + "/undo", ""},
		financev1connect.TransactionServiceUndoBulkRunProcedure, &financev1.UndoBulkRunRequest{Id: run2}, &financev1.UndoBulkRunResponse{},
		shape{pick: "result"})
	c.same("ListBulkRuns after undo", rest{"GET", "/api/finance/bulk-runs", ""}, financev1connect.TransactionServiceListBulkRunsProcedure,
		&financev1.ListBulkRunsRequest{}, &financev1.ListBulkRunsResponse{}, shape{wrap: "runs"})
	missing := uuid.New().String()
	c.fails("UndoBulkRun missing", "not_found", rest{"POST", "/api/finance/bulk-runs/" + missing + "/undo", ""},
		financev1connect.TransactionServiceUndoBulkRunProcedure, &financev1.UndoBulkRunRequest{Id: missing}, &financev1.UndoBulkRunResponse{})

	// Splits.
	getSplit := func(name string, id uuid.UUID) {
		t.Helper()
		c.same(name, rest{"GET", path("/api/finance/transactions/%s/split", id), ""},
			financev1connect.TransactionServiceGetTransactionSplitProcedure, &financev1.GetTransactionSplitRequest{Id: id.String()},
			&financev1.GetTransactionSplitResponse{}, shape{pick: "split"})
	}
	getSplit("GetTransactionSplit", ikea.ID)
	c.sameTwin("SetTransactionSplit", rest{"PUT", path("/api/finance/transactions/%s/split", ikea.ID),
		`{"parts":[{"category":"housing.furnishing","amount":"-60.00","label":"Regal"},{"category":"groceries.supermarket","amount":"-20,00","remainder":true}]}`},
		financev1connect.TransactionServiceSetTransactionSplitProcedure, &financev1.SetTransactionSplitRequest{Id: ikea2.ID.String(),
			Parts: []*financev1.SplitPartInput{
				{Category: "housing.furnishing", Amount: euros("-60.00"), Label: proto.String("Regal")},
				{Category: "groceries.supermarket", Amount: euros("-20.00"), Remainder: true}}},
		&financev1.SetTransactionSplitResponse{}, shape{pick: "split"})
	getSplit("GetTransactionSplit split", ikea.ID)
	c.fails("SetTransactionSplit wrong sum", "bad_request", rest{"PUT", path("/api/finance/transactions/%s/split", ikea.ID),
		`{"parts":[{"category":"housing.furnishing","amount":"-60.00"},{"category":"groceries.supermarket","amount":"-1.00"}]}`},
		financev1connect.TransactionServiceSetTransactionSplitProcedure, &financev1.SetTransactionSplitRequest{Id: ikea2.ID.String(),
			Parts: []*financev1.SplitPartInput{{Category: "housing.furnishing", Amount: euros("-60.00")},
				{Category: "groceries.supermarket", Amount: euros("-1.00")}}}, &financev1.SetTransactionSplitResponse{})
	c.eitherTwin("ShareTransactionSplitLabels", rest{"PUT", path("/api/finance/transactions/%s/split/labels", ikea.ID), `{"shared":true}`},
		financev1connect.TransactionServiceShareTransactionSplitLabelsProcedure,
		&financev1.ShareTransactionSplitLabelsRequest{Id: ikea2.ID.String(), Shared: true}, &financev1.ShareTransactionSplitLabelsResponse{},
		shape{pick: "split"})
	c.sameTwin("DeleteTransactionSplit", rest{"DELETE", path("/api/finance/transactions/%s/split", ikea.ID), ""},
		financev1connect.TransactionServiceDeleteTransactionSplitProcedure, &financev1.DeleteTransactionSplitRequest{Id: ikea2.ID.String()},
		&financev1.DeleteTransactionSplitResponse{}, shape{pick: "split"})

	// Reconciliation: both accounts on the same day, then the booking locks.
	suggest := func(name string, id uuid.UUID) {
		t.Helper()
		c.same(name, rest{"GET", path("/api/finance/accounts/%s/reconcile", id), ""},
			financev1connect.TransactionServiceReconcileSuggestionProcedure, &financev1.ReconcileSuggestionRequest{Id: id.String()},
			&financev1.ReconcileSuggestionResponse{}, shape{})
	}
	suggest("ReconcileSuggestion", s.giro.ID)
	rec := &financev1.ReconcileAccountResponse{}
	r := c.sameTwin("ReconcileAccount", rest{"POST", "/api/finance/reconciliations",
		`{"account_id":"` + giro + `","as_of":"2026-11-19","statement_balance":"2.361,02","note":"Kontoauszug"}`},
		financev1connect.TransactionServiceReconcileAccountProcedure, &financev1.ReconcileAccountRequest{AccountId: twin,
			AsOf: "2026-11-19", StatementBalance: euros("2361.02"), Note: proto.String("Kontoauszug")}, rec, shape{pick: "reconciliation"})
	suggest("ReconcileSuggestion after", s.giro.ID)
	for _, q := range []struct {
		query string
		req   *financev1.ListReconciliationsRequest
	}{{"", &financev1.ListReconciliationsRequest{}}, {"?account_id=" + giro + "&limit=1",
		&financev1.ListReconciliationsRequest{AccountId: &giro, Limit: 1}}} {
		c.same("ListReconciliations"+q.query, rest{"GET", "/api/finance/reconciliations" + q.query, ""},
			financev1connect.TransactionServiceListReconciliationsProcedure, q.req, &financev1.ListReconciliationsResponse{},
			shape{wrap: "reconciliations"})
	}
	c.fails("CategorizeTransaction locked", "locked", rest{"PATCH", path("/api/finance/transactions/%s", salary.ID),
		`{"category":"income.salary"}`}, financev1connect.TransactionServiceCategorizeTransactionProcedure,
		&financev1.CategorizeTransactionRequest{Id: salary2.ID.String(), Category: "income.salary"}, &financev1.CategorizeTransactionResponse{})
	c.same("GetTransactionLock", rest{"GET", path("/api/finance/transactions/%s/lock", salary.ID), ""},
		financev1connect.TransactionServiceGetTransactionLockProcedure, &financev1.GetTransactionLockRequest{Id: salary.ID.String()},
		&financev1.GetTransactionLockResponse{}, shape{pick: "lock"})
	c.sameTwin("UnlockTransaction", rest{"POST", path("/api/finance/transactions/%s/unlock", salary.ID), `{"reason":"Kategorie falsch"}`},
		financev1connect.TransactionServiceUnlockTransactionProcedure,
		&financev1.UnlockTransactionRequest{Id: salary2.ID.String(), Reason: "Kategorie falsch"}, &financev1.UnlockTransactionResponse{},
		shape{pick: "lock", ignore: []string{"reconciliation_id", "at"}})
	c.sameTwin("RelockTransaction", rest{"POST", path("/api/finance/transactions/%s/relock", salary.ID), ""},
		financev1connect.TransactionServiceRelockTransactionProcedure, &financev1.RelockTransactionRequest{Id: salary2.ID.String()},
		&financev1.RelockTransactionResponse{}, shape{pick: "lock", ignore: []string{"reconciliation_id"}})
	id1, _ := field(r, "id").(string)
	c.sameTwin("UnlockReconciliation", rest{"POST", "/api/finance/reconciliations/" + id1 + "/unlock", `{"reason":"Auszug korrigiert"}`},
		financev1connect.TransactionServiceUnlockReconciliationProcedure, &financev1.UnlockReconciliationRequest{
			Id: rec.GetReconciliation().GetId(), Reason: "Auszug korrigiert"}, &financev1.UnlockReconciliationResponse{},
		shape{pick: "reconciliation", ignore: []string{"unlocked_at"}})
	c.fails("ReconcileAccount hidden", "not_found", rest{"POST", "/api/finance/reconciliations",
		`{"account_id":"` + s.spouse.ID.String() + `","as_of":"2026-11-19","statement_balance":"1"}`},
		financev1connect.TransactionServiceReconcileAccountProcedure, &financev1.ReconcileAccountRequest{AccountId: s.spouse.ID.String(),
			AsOf: "2026-11-19", StatementBalance: euros("1")}, &financev1.ReconcileAccountResponse{})

	// The spouse sees the shared booking and none of A's private ones.
	c.who = B
	getTx("GetTransaction as spouse", strom.ID)
	c.fails("GetTransaction as spouse hidden", "not_found", rest{"GET", path("/api/finance/transactions/%s", ikea.ID), ""},
		financev1connect.TransactionServiceGetTransactionProcedure, &financev1.GetTransactionRequest{Id: ikea.ID.String()},
		&financev1.GetTransactionResponse{})
	c.same("ListBulkRuns as spouse", rest{"GET", "/api/finance/bulk-runs", ""}, financev1connect.TransactionServiceListBulkRunsProcedure,
		&financev1.ListBulkRunsRequest{}, &financev1.ListBulkRunsResponse{}, shape{wrap: "runs"})
}

// eitherTwin is either for twins.
func (c *contract) eitherTwin(name string, r rest, procedure string, req, resp proto.Message, sh shape) any {
	c.t.Helper()
	sh.ignore = append(slices.Clone(twins), sh.ignore...)
	return c.either(name, r, procedure, req, resp, sh)
}

// sameTwin is same for a write the two APIs make on twins: the ids that tell them apart are left
// out of the comparison.
func (c *contract) sameTwin(name string, r rest, procedure string, req, resp proto.Message, sh shape) any {
	c.t.Helper()
	sh.ignore = append(slices.Clone(twins), sh.ignore...)
	return c.same(name, r, procedure, req, resp, sh)
}

func euros(amount string) *commonv1.Money { return &commonv1.Money{Amount: amount, Currency: "EUR"} }

// eurTotals writes REST's view totals (decimal strings and a currency) as the RPC's Money.
func eurTotals(v any) any {
	tot, ok := field(v, "totals").(map[string]any)
	if !ok {
		return v
	}
	cur, _ := tot["currency"].(string)
	for _, k := range []string{"sum", "income", "expenses"} {
		tot[k] = map[string]any{"amount": tot[k], "currency": cur}
	}
	delete(tot, "currency")
	return v
}

func TestContractCategories(t *testing.T) {
	s := newSeed(t)
	c := newContract(t, s.srv, s.A)
	A, B := s.A, s.B
	giro, twin := s.giro.ID.String(), s.twin.ID.String()
	rewe, rewe2 := s.f.find(t, A, s.giro.ID, "-45.99"), s.f.find(t, A, s.twin.ID, "-45.99")
	ikea, ikea2 := s.f.find(t, A, s.giro.ID, "-80.00"), s.f.find(t, A, s.twin.ID, "-80.00")
	netflix, netflix2 := s.f.find(t, A, s.giro.ID, "-12.99"), s.f.find(t, A, s.twin.ID, "-12.99")
	strom := s.f.find(t, B, s.shared.ID, "-60.00")

	c.same("ListCategories", rest{"GET", "/api/finance/categories", ""}, financev1connect.CategoryServiceListCategoriesProcedure,
		&financev1.ListCategoriesRequest{}, &financev1.ListCategoriesResponse{}, shape{wrap: "categories"})
	review := func(name string) {
		t.Helper()
		for _, q := range []struct {
			query string
			req   *financev1.CategoryReviewRequest
		}{{"", &financev1.CategoryReviewRequest{}}, {"?scope=household&low=false", &financev1.CategoryReviewRequest{
			Scope: commonv1.ListScope_LIST_SCOPE_HOUSEHOLD, Low: proto.Bool(false)}}} {
			c.same(name+q.query, rest{"GET", "/api/finance/category-review" + q.query, ""},
				financev1connect.CategoryServiceCategoryReviewProcedure, q.req, &financev1.CategoryReviewResponse{}, shape{})
		}
	}
	review("CategoryReview")

	// Rules: one per twin account, so neither touches the other's bookings.
	ruleBody := func(account string) string {
		return `{"field":"counterparty","op":"contains","value":"netflix","category":"subscriptions.streaming","name":"Netflix",` +
			`"direction":"debit","amount_min":"5","amount_max":"20.5","account_id":"` + account + `","tax_tag":"werbungskosten"}`
	}
	created := &financev1.CreateRuleResponse{}
	r1 := c.sameTwin("CreateRule", rest{"POST", "/api/finance/rules", ruleBody(giro)}, financev1connect.CategoryServiceCreateRuleProcedure,
		&financev1.CreateRuleRequest{Field: financev1.RuleField_RULE_FIELD_COUNTERPARTY, Op: financev1.RuleOp_RULE_OP_CONTAINS,
			Value: "netflix", Category: "subscriptions.streaming", Name: proto.String("Netflix"),
			Direction: financev1.RuleDirection_RULE_DIRECTION_DEBIT.Enum(), AmountMin: proto.String("5"), AmountMax: proto.String("20.5"),
			AccountId: &twin, TaxTag: financev1.TaxTag_TAX_TAG_WERBUNGSKOSTEN.Enum()}, created, shape{pick: "rule"})
	rule1, _ := field(r1, "id").(string)
	rule2 := created.GetRule().GetId()
	// The same conditions again: the rule there is.
	c.same("CreateRule again", rest{"POST", "/api/finance/rules", ruleBody(twin)},
		financev1connect.CategoryServiceCreateRuleProcedure, &financev1.CreateRuleRequest{Field: financev1.RuleField_RULE_FIELD_COUNTERPARTY,
			Op: financev1.RuleOp_RULE_OP_CONTAINS, Value: "netflix", Category: "subscriptions.streaming", Name: proto.String("Netflix"),
			Direction: financev1.RuleDirection_RULE_DIRECTION_DEBIT.Enum(), AmountMin: proto.String("5"), AmountMax: proto.String("20.5"),
			AccountId: &twin, TaxTag: financev1.TaxTag_TAX_TAG_WERBUNGSKOSTEN.Enum()}, &financev1.CreateRuleResponse{}, shape{pick: "rule"})
	c.fails("CreateRule bad category", "bad_request", rest{"POST", "/api/finance/rules",
		`{"field":"merchant","op":"equals","value":"x","category":"no.such"}`}, financev1connect.CategoryServiceCreateRuleProcedure,
		&financev1.CreateRuleRequest{Field: financev1.RuleField_RULE_FIELD_MERCHANT, Op: financev1.RuleOp_RULE_OP_EQUALS, Value: "x",
			Category: "no.such"}, &financev1.CreateRuleResponse{})
	listRules := func(name string) {
		t.Helper()
		c.same(name, rest{"GET", "/api/finance/rules", ""}, financev1connect.CategoryServiceListRulesProcedure,
			&financev1.ListRulesRequest{}, &financev1.ListRulesResponse{}, shape{wrap: "rules"})
	}
	listRules("ListRules")
	c.sameTwin("UpdateRule", rest{"PATCH", "/api/finance/rules/" + rule1, `{"name":"Streaming","clear":["amount_max"],"priority":50}`},
		financev1connect.CategoryServiceUpdateRuleProcedure, &financev1.UpdateRuleRequest{Id: rule2, Name: proto.String("Streaming"),
			Clear: []financev1.RuleCondition{financev1.RuleCondition_RULE_CONDITION_AMOUNT_MAX}, Priority: proto.Int32(50)},
		&financev1.UpdateRuleResponse{}, shape{pick: "rule"})
	c.sameTwin("UpdateRule status", rest{"PATCH", "/api/finance/rules/" + rule1, `{"status":"disabled"}`},
		financev1connect.CategoryServiceUpdateRuleProcedure, &financev1.UpdateRuleRequest{Id: rule2,
			Status: financev1.RuleStatus_RULE_STATUS_DISABLED.Enum()}, &financev1.UpdateRuleResponse{}, shape{pick: "rule"})
	c.sameTwin("UpdateRule active", rest{"PATCH", "/api/finance/rules/" + rule1, `{"status":"active"}`},
		financev1connect.CategoryServiceUpdateRuleProcedure, &financev1.UpdateRuleRequest{Id: rule2,
			Status: financev1.RuleStatus_RULE_STATUS_ACTIVE.Enum()}, &financev1.UpdateRuleResponse{}, shape{pick: "rule"})
	// Moving either rule to the other's account makes the two the same.
	c.fails("UpdateRule exists", "rule_exists", rest{"PATCH", "/api/finance/rules/" + rule1, `{"account_id":"` + twin + `"}`},
		financev1connect.CategoryServiceUpdateRuleProcedure, &financev1.UpdateRuleRequest{Id: rule2, AccountId: &giro},
		&financev1.UpdateRuleResponse{})
	c.fails("UpdateRule nothing", "bad_request", rest{"PATCH", "/api/finance/rules/" + rule1, `{}`},
		financev1connect.CategoryServiceUpdateRuleProcedure, &financev1.UpdateRuleRequest{Id: rule2}, &financev1.UpdateRuleResponse{})
	c.sameTwin("ApplyRule", rest{"POST", "/api/finance/rules/" + rule1 + "/apply", ""}, financev1connect.CategoryServiceApplyRuleProcedure,
		&financev1.ApplyRuleRequest{Id: rule2}, &financev1.ApplyRuleResponse{}, shape{})
	previewBody := `{"field":"counterparty","op":"contains","value":"e","category":"groceries.supermarket","direction":"any"}`
	previewReq := &financev1.PreviewRuleRequest{Field: financev1.RuleField_RULE_FIELD_COUNTERPARTY, Op: financev1.RuleOp_RULE_OP_CONTAINS,
		Value: "e", Category: "groceries.supermarket", Direction: financev1.RuleDirection_RULE_DIRECTION_ANY.Enum()}
	c.same("PreviewRule", rest{"POST", "/api/finance/rules/preview", previewBody}, financev1connect.CategoryServicePreviewRuleProcedure,
		previewReq, &financev1.PreviewRuleResponse{}, shape{})
	c.same("ReorderRules", rest{"PUT", "/api/finance/rules/order", `{"ids":["` + rule2 + `","` + rule1 + `"]}`},
		financev1connect.CategoryServiceReorderRulesProcedure, &financev1.ReorderRulesRequest{Ids: []string{rule2, rule1}},
		&financev1.ReorderRulesResponse{}, shape{wrap: "rules"})

	// Corrections on twins (scope one learns nothing that reaches the other account).
	c.sameTwin("CategorizeScoped", rest{"POST", path("/api/finance/transactions/%s/category-scope", ikea.ID),
		`{"category":"housing.furnishing","scope":"one","never_auto":true}`}, financev1connect.CategoryServiceCategorizeScopedProcedure,
		&financev1.CategorizeScopedRequest{Id: ikea2.ID.String(), Category: "housing.furnishing",
			Scope: financev1.CorrectionScope_CORRECTION_SCOPE_ONE, NeverAuto: proto.Bool(true)}, &financev1.CategorizeScopedResponse{}, shape{})
	c.same("PreviewCategoryScope", rest{"POST", path("/api/finance/transactions/%s/category-scope/preview", rewe.ID),
		`{"category":"groceries.supermarket","rule_visibility":"household"}`}, financev1connect.CategoryServicePreviewCategoryScopeProcedure,
		&financev1.PreviewCategoryScopeRequest{Id: rewe.ID.String(), Category: "groceries.supermarket",
			RuleVisibility: commonv1.Visibility_VISIBILITY_HOUSEHOLD.Enum()}, &financev1.PreviewCategoryScopeResponse{}, shape{})
	c.sameTwin("Recategorize", rest{"POST", "/api/finance/category-review/apply", `{"ids":["` + rewe.ID.String() +
		`"],"category":"groceries.supermarket","rule":{"field":"counterparty","op":"equals","value":"REWE Markt","account_id":"` + giro + `"}}`},
		financev1connect.CategoryServiceRecategorizeProcedure, &financev1.RecategorizeRequest{Ids: []string{rewe2.ID.String()},
			Category: "groceries.supermarket", Rule: &financev1.BulkRule{Field: financev1.RuleField_RULE_FIELD_COUNTERPARTY,
				Op: financev1.RuleOp_RULE_OP_EQUALS, Value: "REWE Markt", AccountId: &twin}}, &financev1.RecategorizeResponse{}, shape{})
	review("CategoryReview after")
	for _, tx := range []Transaction{rewe, netflix, ikea, strom} {
		c.same("ExplainCategory "+tx.Counterparty, rest{"GET", path("/api/finance/transactions/%s/category-explanation", tx.ID), ""},
			financev1connect.CategoryServiceExplainCategoryProcedure, &financev1.ExplainCategoryRequest{Id: tx.ID.String()},
			&financev1.ExplainCategoryResponse{}, shape{})
	}
	c.sameTwin("ExplainCategory twins", rest{"GET", path("/api/finance/transactions/%s/category-explanation", netflix.ID), ""},
		financev1connect.CategoryServiceExplainCategoryProcedure, &financev1.ExplainCategoryRequest{Id: netflix2.ID.String()},
		&financev1.ExplainCategoryResponse{}, shape{ignore: []string{"priority"}})

	// «Never guess»: CategorizeScoped set one for IKEA; add and remove another through each API.
	listNoAuto := func(name string) {
		t.Helper()
		c.same(name, rest{"GET", "/api/finance/merchant-noauto", ""}, financev1connect.CategoryServiceListMerchantNoAutoProcedure,
			&financev1.ListMerchantNoAutoRequest{}, &financev1.ListMerchantNoAutoResponse{}, shape{wrap: "merchants"})
	}
	listNoAuto("ListMerchantNoAuto")
	added := &financev1.AddMerchantNoAutoResponse{}
	c.sameTwin("AddMerchantNoAuto", rest{"POST", "/api/finance/merchant-noauto", `{"field":"counterparty","value":"Muster GmbH","label":"Muster"}`},
		financev1connect.CategoryServiceAddMerchantNoAutoProcedure, &financev1.AddMerchantNoAutoRequest{
			Field: financev1.MerchantField_MERCHANT_FIELD_COUNTERPARTY, Value: "Muster GmbH", Label: proto.String("Muster")}, added,
		shape{pick: "merchant", between: func(v any) {
			if code, body := rpctest.Do(t, c.h, "DELETE", "/api/finance/merchant-noauto/"+field(v, "id").(string), ""); code != http.StatusNoContent {
				t.Fatalf("delete noauto %d %s", code, body)
			}
		}})
	listNoAuto("ListMerchantNoAuto after")
	code, body := rpctest.Do(t, c.h, "POST", "/api/finance/merchant-noauto", `{"field":"merchant","value":"netflix"}`)
	other, _ := field(rpctest.REST(t, body), "id").(string)
	if code != http.StatusOK || other == "" {
		t.Fatalf("add noauto %d %s", code, body)
	}
	c.same("DeleteMerchantNoAuto", rest{"DELETE", "/api/finance/merchant-noauto/" + other, ""},
		financev1connect.CategoryServiceDeleteMerchantNoAutoProcedure, &financev1.DeleteMerchantNoAutoRequest{Id: added.GetMerchant().GetId()},
		&financev1.DeleteMerchantNoAutoResponse{}, shape{})
	c.fails("DeleteMerchantNoAuto again", "not_found", rest{"DELETE", "/api/finance/merchant-noauto/" + other, ""},
		financev1connect.CategoryServiceDeleteMerchantNoAutoProcedure, &financev1.DeleteMerchantNoAutoRequest{Id: added.GetMerchant().GetId()},
		&financev1.DeleteMerchantNoAutoResponse{})

	// The spouse: the household rule A made shows no hits; A's private ones do not show.
	shared := &financev1.CreateRuleResponse{}
	c.sameTwin("CreateRule household", rest{"POST", "/api/finance/rules", `{"field":"merchant","op":"equals","value":"stadtwerke",` +
		`"category":"housing.utilities","visibility":"household"}`}, financev1connect.CategoryServiceCreateRuleProcedure,
		&financev1.CreateRuleRequest{Field: financev1.RuleField_RULE_FIELD_MERCHANT, Op: financev1.RuleOp_RULE_OP_EQUALS,
			Value: "stadtwerke", Category: "housing.utilities", Visibility: commonv1.Visibility_VISIBILITY_HOUSEHOLD.Enum()}, shared,
		shape{pick: "rule", between: func(v any) {
			if code, body := rpctest.Do(t, c.h, "DELETE", "/api/finance/rules/"+field(v, "id").(string), ""); code != http.StatusNoContent {
				t.Fatalf("delete rule %d %s", code, body)
			}
		}})
	c.who = B
	listRules("ListRules as spouse")
	review("CategoryReview as spouse")
	c.fails("UpdateRule as spouse", "not_owner", rest{"PATCH", "/api/finance/rules/" + shared.GetRule().GetId(), `{"name":"x"}`},
		financev1connect.CategoryServiceUpdateRuleProcedure, &financev1.UpdateRuleRequest{Id: shared.GetRule().GetId(),
			Name: proto.String("x")}, &financev1.UpdateRuleResponse{})
	c.fails("ApplyRule hidden", "not_found", rest{"POST", "/api/finance/rules/" + rule1 + "/apply", ""},
		financev1connect.CategoryServiceApplyRuleProcedure, &financev1.ApplyRuleRequest{Id: rule2}, &financev1.ApplyRuleResponse{})
	c.same("ExplainCategory as spouse", rest{"GET", path("/api/finance/transactions/%s/category-explanation", strom.ID), ""},
		financev1connect.CategoryServiceExplainCategoryProcedure, &financev1.ExplainCategoryRequest{Id: strom.ID.String()},
		&financev1.ExplainCategoryResponse{}, shape{})
	c.who = A

	code, body = rpctest.Do(t, c.h, "DELETE", "/api/finance/rules/"+rule1, "")
	rc, reason := rpctest.Call(t, c.h, financev1connect.CategoryServiceDeleteRuleProcedure, &financev1.DeleteRuleRequest{Id: rule2},
		&financev1.DeleteRuleResponse{})
	if code != http.StatusNoContent || rc != http.StatusOK {
		t.Errorf("DeleteRule: REST %d %s, RPC %d %s", code, body, rc, reason)
	}
	c.fails("DeleteRule again", "not_found", rest{"DELETE", "/api/finance/rules/" + rule1, ""},
		financev1connect.CategoryServiceDeleteRuleProcedure, &financev1.DeleteRuleRequest{Id: rule2}, &financev1.DeleteRuleResponse{})
	listRules("ListRules after delete")
}

func TestContractSavedViews(t *testing.T) {
	s := newSeed(t)
	c := newContract(t, s.srv, s.A)
	list := func(name string) {
		t.Helper()
		for _, q := range []struct {
			query string
			req   *financev1.ListSavedViewsRequest
		}{{"", &financev1.ListSavedViewsRequest{}}, {"?module=bookings&pinned=true", &financev1.ListSavedViewsRequest{
			Module: financev1.ViewModule_VIEW_MODULE_BOOKINGS.Enum(), Pinned: true}}} {
			c.same(name+q.query, rest{"GET", "/api/finance/views" + q.query, ""}, financev1connect.SavedViewServiceListSavedViewsProcedure,
				q.req, &financev1.ListSavedViewsResponse{}, shape{wrap: "views"})
		}
	}
	list("ListSavedViews")
	filter, err := structpb.NewStruct(map[string]any{"direction": "out", "counterparty": "rewe", "amount_min": "10"})
	if err != nil {
		t.Fatal(err)
	}
	created := &financev1.CreateSavedViewResponse{}
	c.sameTwin("CreateSavedView", rest{"POST", "/api/finance/views",
		`{"module":"bookings","name":"Einkäufe","filter":{"direction":"out","counterparty":"rewe","amount_min":"10"},"pinned":true,"visibility":"household"}`},
		financev1connect.SavedViewServiceCreateSavedViewProcedure, &financev1.CreateSavedViewRequest{
			Module: financev1.ViewModule_VIEW_MODULE_BOOKINGS, Name: "Einkäufe", Filter: filter, Pinned: true,
			Visibility: commonv1.Visibility_VISIBILITY_HOUSEHOLD.Enum()}, created,
		shape{pick: "view", between: func(v any) {
			// View names are unique per owner: the REST one goes before the RPC makes its own.
			if code, body := rpctest.Do(t, c.h, "DELETE", "/api/finance/views/"+field(v, "id").(string), ""); code != http.StatusNoContent {
				t.Fatalf("delete view %d %s", code, body)
			}
		}})
	id := created.GetView().GetId()
	c.fails("CreateSavedView bad filter", "bad_request", rest{"POST", "/api/finance/views",
		`{"module":"bookings","name":"x","filter":{"direction":"sideways"}}`}, financev1connect.SavedViewServiceCreateSavedViewProcedure,
		&financev1.CreateSavedViewRequest{Module: financev1.ViewModule_VIEW_MODULE_BOOKINGS, Name: "x",
			Filter: mustStruct(t, map[string]any{"direction": "sideways"})}, &financev1.CreateSavedViewResponse{})
	list("ListSavedViews after create")
	c.same("UpdateSavedView", rest{"PATCH", "/api/finance/views/" + id, `{"name":"Lebensmittel","pinned":false}`},
		financev1connect.SavedViewServiceUpdateSavedViewProcedure, &financev1.UpdateSavedViewRequest{Id: id,
			Name: proto.String("Lebensmittel"), Pinned: proto.Bool(false)}, &financev1.UpdateSavedViewResponse{}, shape{pick: "view"})
	c.same("UpdateSavedView filter", rest{"PATCH", "/api/finance/views/" + id, `{"filter":{"q":"markt"},"visibility":"private"}`},
		financev1connect.SavedViewServiceUpdateSavedViewProcedure, &financev1.UpdateSavedViewRequest{Id: id,
			Filter: mustStruct(t, map[string]any{"q": "markt"}), Visibility: commonv1.Visibility_VISIBILITY_PRIVATE.Enum()},
		&financev1.UpdateSavedViewResponse{}, shape{pick: "view"})
	c.who = s.B
	list("ListSavedViews as spouse")
	c.fails("UpdateSavedView as spouse", "not_found", rest{"PATCH", "/api/finance/views/" + id, `{"name":"x"}`},
		financev1connect.SavedViewServiceUpdateSavedViewProcedure, &financev1.UpdateSavedViewRequest{Id: id, Name: proto.String("x")},
		&financev1.UpdateSavedViewResponse{})
	c.who = s.A
	code, body := rpctest.Do(t, c.h, "POST", "/api/finance/views", `{"module":"documents","name":"Belege","filter":{"type":"receipt"}}`)
	other, _ := field(rpctest.REST(t, body), "id").(string)
	if code != http.StatusCreated || other == "" {
		t.Fatalf("create view %d %s", code, body)
	}
	c.same("DeleteSavedView", rest{"DELETE", "/api/finance/views/" + other, ""}, financev1connect.SavedViewServiceDeleteSavedViewProcedure,
		&financev1.DeleteSavedViewRequest{Id: id}, &financev1.DeleteSavedViewResponse{}, shape{})
	c.fails("DeleteSavedView again", "not_found", rest{"DELETE", "/api/finance/views/" + other, ""},
		financev1connect.SavedViewServiceDeleteSavedViewProcedure, &financev1.DeleteSavedViewRequest{Id: id}, &financev1.DeleteSavedViewResponse{})
	list("ListSavedViews after delete")
}

func mustStruct(t *testing.T, m map[string]any) *structpb.Struct {
	t.Helper()
	s, err := structpb.NewStruct(m)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// TestContractValidation: what protovalidate refuses before a use case runs answers invalid_argument
// with the field's violation, where REST's request check answers bad_request.
func TestContractValidation(t *testing.T) {
	s := newSeed(t)
	c := newContract(t, s.srv, s.A)
	for _, tc := range []struct {
		name      string
		procedure string
		req       proto.Message
		resp      proto.Message
	}{
		{"id", financev1connect.TransactionServiceGetTransactionProcedure, &financev1.GetTransactionRequest{Id: "nope"},
			&financev1.GetTransactionResponse{}},
		{"date", financev1connect.TransactionServiceListTransactionsProcedure, &financev1.ListTransactionsRequest{From: proto.String("2026-13-01")},
			&financev1.ListTransactionsResponse{}},
		{"page size", financev1connect.TransactionServiceListTransactionsProcedure, &financev1.ListTransactionsRequest{PageSize: 501},
			&financev1.ListTransactionsResponse{}},
		{"money", financev1connect.TransactionServiceReconcileAccountProcedure, &financev1.ReconcileAccountRequest{
			AccountId: s.giro.ID.String(), AsOf: "2026-11-19", StatementBalance: euros("1.234,56")}, &financev1.ReconcileAccountResponse{}},
		{"mode", financev1connect.TransactionServiceSetTransactionTransferProcedure, &financev1.SetTransactionTransferRequest{
			Id: uuid.NewString()}, &financev1.SetTransactionTransferResponse{}},
		{"split parts", financev1connect.TransactionServiceSetTransactionSplitProcedure, &financev1.SetTransactionSplitRequest{
			Id: uuid.NewString(), Parts: []*financev1.SplitPartInput{{Category: "x", Amount: euros("-1")}}}, &financev1.SetTransactionSplitResponse{}},
		{"rule amount", financev1connect.CategoryServiceCreateRuleProcedure, &financev1.CreateRuleRequest{
			Field: financev1.RuleField_RULE_FIELD_MERCHANT, Op: financev1.RuleOp_RULE_OP_EQUALS, Value: "x", Category: "groceries",
			AmountMin: proto.String("-5")}, &financev1.CreateRuleResponse{}},
		{"view name", financev1connect.SavedViewServiceCreateSavedViewProcedure, &financev1.CreateSavedViewRequest{
			Module: financev1.ViewModule_VIEW_MODULE_BOOKINGS, Filter: mustStruct(t, map[string]any{})}, &financev1.CreateSavedViewResponse{}},
	} {
		if rc, reason := rpctest.Call(t, c.h, tc.procedure, tc.req, tc.resp); rc != http.StatusBadRequest || reason != "invalid_argument" {
			t.Errorf("%s: RPC %d %q, want 400 invalid_argument", tc.name, rc, reason)
		}
	}
}
