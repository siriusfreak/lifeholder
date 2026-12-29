package invest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	investv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/invest/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/invest/v1/investv1connect"
	payrollport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobstest"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// vocabKeys are the RPC's vocabulary keys next to the broker and source enums (ADR 0002 §4), which
// the REST twin does not have; vocab_test.go checks them.
var vocabKeys = []string{"broker_key", "price_source_key", "source_key", "match_source_key"}

// The contract between /api/invest and lifeholder.invest.v1.InvestService (ARCH-V2 §7.2): Anna's
// IBKR login synced from a Flex statement (a private account), her Trade Republic depot shared with
// the household (an exemption order, a transfer entered by hand with lots in dollars and one of
// unknown cost), her EquatePlus plan with payslip vests, her RSU schedule and a broker PDF waiting
// for extraction; Boris's own private Trade Republic depot from the same export. Every read runs as
// Anna and as Boris in every scope, the answers in the REST shape (Money as its amount) and
// refusals by their code; the REST imports take the file in their multipart form, the RPCs an
// upload of it (POST /api/invest/imports/uploads).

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
	chain := httpx.Chain{asCaller, httpx.CSRF(rpctest.Origin, "/api/invest/imports", "/api/invest/upcoming-vests")}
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

func op(method, target, body, procedure string, req, resp proto.Message) rpctest.Op {
	return rpctest.Op{Method: method, Target: target, Body: body, Procedure: procedure, Req: req, Resp: resp}
}

// refused requires both APIs to refuse op with the same code, and returns it.
func (c *contract) refused(name string, o rpctest.Op) string {
	c.t.Helper()
	code, body := rpctest.Do(c.t, c.h, o.Method, o.Target, o.Body)
	rc, reason := rpctest.Call(c.t, c.h, o.Procedure, o.Req, o.Resp)
	if code/100 == 2 || rc == http.StatusOK || rpctest.Problem(c.t, body) != reason {
		c.t.Errorf("%s: REST %d %s, RPC %d %q", name, code, body, rc, reason)
	}
	return reason
}

// multipartDo posts a multipart form (the file and fields) as the web app does.
func (c *contract) multipartDo(target, filename string, content []byte, fields map[string]string) (int, []byte) {
	c.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			c.t.Fatal(err)
		}
	}
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		c.t.Fatal(err)
	}
	_, _ = fw.Write(content)
	if err := mw.Close(); err != nil {
		c.t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, target, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Origin", rpctest.Origin)
	req.Header.Set(httpx.CSRFHeader, "1")
	rec := httptest.NewRecorder()
	c.h.ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes()
}

// upload puts a file up for the RPCs and returns its id.
func (c *contract) upload(filename string, content []byte) string {
	c.t.Helper()
	code, body := c.multipartDo(UploadPath, filename, content, nil)
	if code != http.StatusCreated {
		c.t.Fatalf("upload: %d %s", code, body)
	}
	var up commonv1.UploadResult
	if err := protojson.Unmarshal(body, &up); err != nil {
		c.t.Fatalf("upload: %v %s", err, body)
	}
	if up.GetFilename() != filename || up.GetSize() != int64(len(content)) || len(up.GetSha256()) != 64 {
		c.t.Fatalf("upload = %v", &up)
	}
	return up.GetId()
}

// sameUpload compares a REST multipart answer with an RPC answer (both succeed alike, or fail with
// the same code); it returns the REST answer as compared.
// mustUpload is sameUpload where both must succeed.
func (c *contract) mustUpload(name, target, filename string, content []byte, fields map[string]string, procedure string, req,
	resp proto.Message, sh rpctest.Shape) any {
	c.t.Helper()
	got := c.sameUpload(name, target, filename, content, fields, procedure, req, resp, sh)
	if got == nil {
		c.t.Errorf("%s: refused", name)
	}
	return got
}

func (c *contract) sameUpload(name, target, filename string, content []byte, fields map[string]string, procedure string, req,
	resp proto.Message, sh rpctest.Shape) any {
	c.t.Helper()
	code, body := c.multipartDo(target, filename, content, fields)
	rc, reason := rpctest.Call(c.t, c.h, procedure, req, resp)
	if code/100 != 2 || rc != http.StatusOK {
		if code/100 == 2 || rc == http.StatusOK || rpctest.Problem(c.t, body) != reason {
			c.t.Errorf("%s: REST %d %s, RPC %d %q", name, code, body, rc, reason)
		}
		return nil
	}
	want := rpctest.REST(c.t, body)
	if sh.Rest != nil {
		want = sh.Rest(want)
	}
	if sh.Wrap != "" {
		want = map[string]any{sh.Wrap: want}
	}
	rpctest.Equal(c.t, name, rpctest.Normalize(want, sh.Ignore), rpctest.Normalize(rpctest.RESTShape(c.t, resp), sh.Ignore))
	return want
}

// uploadFails requires the REST form and the RPC on an upload to refuse alike with code.
func (c *contract) uploadFails(name, code, target, filename string, content []byte, fields map[string]string, procedure string, req,
	resp proto.Message) {
	c.t.Helper()
	rc, body := c.multipartDo(target, filename, content, fields)
	if rc/100 == 2 || rpctest.Problem(c.t, body) != code {
		c.t.Errorf("%s: REST %d %s, want %s", name, rc, body, code)
	}
	if rc, reason := rpctest.Call(c.t, c.h, procedure, req, resp); rc == http.StatusOK || reason != code {
		c.t.Errorf("%s: RPC %d %q, want %s", name, rc, reason, code)
	}
}

func asJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// fresh are the keys of a record a call made anew: its id and times.
var fresh = []string{"id", "created_at", "finished_at"}

func TestContractInvest(t *testing.T) {
	f := newFixture(t)
	a, b := f.hh.A, f.hh.B

	// Anna's IBKR login, synced from the Flex statement.
	conn, err := f.svc.AddIBKR(ctx, a, "Anna IBKR", "123456789012345678901234", "987654")
	if err != nil {
		t.Fatal(err)
	}
	f.flex.body = flexFixture(t, "activity")
	if _, err := jobstest.Run(t, f.db, NewIBKRSyncWorker(f.db, f.svc, f.flex, discard), jobsOf[IBKRSyncArgs](f.jobs)[0], nil); err != nil {
		t.Fatal(err)
	}
	// Her Trade Republic depot, shared, with an exemption order; Boris's own from the same export.
	tr, err := f.svc.ImportTRCSV(ctx, a, ImportFile{Filename: "anna.csv", Data: readFixture(t, "tr_export.batch.json")})
	if err != nil {
		t.Fatal(err)
	}
	household := scope.Household
	if _, err := f.svc.UpdateAccount(ctx, a, *tr.AccountID, AccountPatch{Visibility: &household}); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.SetExemption(ctx, a, *tr.AccountID, 2026, d("500"), true); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.ImportTRCSV(ctx, b, ImportFile{Filename: "boris.csv", Data: readFixture(t, "tr_export.batch.json")}); err != nil {
		t.Fatal(err)
	}
	// A transfer into the shared depot entered by hand: dollars with fees, and units of unknown cost.
	manual, err := f.svc.CreateTransfer(ctx, a, TransferInput{AccountID: *tr.AccountID, ISIN: "XX0000000002", Name: "Muster Corp",
		ReceivedOn: day("2026-03-02"), From: "Muster Bank", Lots: []LotInput{
			{AcquiredOn: day("2024-05-10"), Quantity: d("10"), Price: dp("101.25"), Fees: dp("4.90"), Currency: "USD", FXRate: dp("1.08")},
			{AcquiredOn: day("2025-01-15"), Quantity: d("2.5"), UnknownCost: true, Note: "Sparplan"}}})
	if err != nil {
		t.Fatal(err)
	}
	// Her EquatePlus plan and the payslip vests it books against.
	f.svc.UseFX(fakeFX{vestRates()})
	f.svc.WithEquity(fakeEquity{vests: []payrollport.EquityVest{
		{PersonID: a.UserID, PayslipID: uuid.New(), DocumentID: uuid.New(), Employer: "Muster GmbH", Period: eqpDay("2026-03-01"),
			Kind: payrollport.EquityRSU, Label: "GWV RSU", Amount: d("13905"), SoldToCover: dp2("6000")},
		{PersonID: a.UserID, PayslipID: uuid.New(), DocumentID: uuid.New(), Employer: "Muster GmbH", Period: eqpDay("2026-06-01"),
			Kind: payrollport.EquityRSU, Label: "GWV RSU", Amount: d("18000"), SoldToCover: dp2("8000")},
	}})
	if _, err := f.svc.ImportEquatePlusCSV(ctx, b, ImportFile{Filename: "transactions.csv", Data: readFixture(t, "eqp/history.json"),
		ISIN: eqpISIN, Name: "Muster Inc."}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.ImportUpcomingVests(ctx, a, ImportFile{Filename: "UPCOMING.csv", Data: []byte(upcomingCSV)}); err != nil {
		t.Fatal(err)
	}
	pdf := []byte("%PDF-1.4 Wertpapierabrechnung Kauf (invented)")
	if _, err := f.svc.ImportPDF(ctx, a, ImportFile{Filename: "abrechnung.pdf", Data: pdf}); err != nil {
		t.Fatal(err)
	}

	srv := NewServer(f.svc, f.clock.Now, "06:05")
	srv.uploads = NewUploadStore(f.db, f.sealer, f.clock.Now)
	c := newContract(t, srv, a)
	plain := rpctest.Shape{Ignore: vocabKeys}
	everyone := []struct {
		name string
		sc   scope.Scope
	}{{"Anna", a}, {"Boris", b}}
	scopes := []struct {
		rest string
		ls   commonv1.ListScope
	}{{"", 0}, {"mine", commonv1.ListScope_LIST_SCOPE_MINE}, {"household", commonv1.ListScope_LIST_SCOPE_HOUSEHOLD},
		{"all", commonv1.ListScope_LIST_SCOPE_ALL}}
	q := func(path, s string, more ...string) string {
		params := more
		if s != "" {
			params = append([]string{"scope=" + s}, more...)
		}
		if len(params) == 0 {
			return path
		}
		return path + "?" + strings.Join(params, "&")
	}

	// ---- reads, as each of them in every scope ----
	for _, as := range everyone {
		c.who = as.sc
		for _, s := range scopes {
			name := fmt.Sprintf(" %s as %s", s.rest, as.name)
			rpctest.Same(t, c.h, "GetInvestSummary"+name, op("GET", q("/api/invest/summary", s.rest), "",
				investv1connect.InvestServiceGetInvestSummaryProcedure, &investv1.GetInvestSummaryRequest{Scope: s.ls},
				&investv1.GetInvestSummaryResponse{}), plain)
			rpctest.Same(t, c.h, "GetInvestSummary 2025"+name, op("GET", q("/api/invest/summary", s.rest, "year=2025"), "",
				investv1connect.InvestServiceGetInvestSummaryProcedure, &investv1.GetInvestSummaryRequest{Scope: s.ls, Year: proto.Int32(2025)},
				&investv1.GetInvestSummaryResponse{}), plain)
			rpctest.Same(t, c.h, "GetInvestYears"+name, op("GET", q("/api/invest/years", s.rest), "",
				investv1connect.InvestServiceGetInvestYearsProcedure, &investv1.GetInvestYearsRequest{Scope: s.ls},
				&investv1.GetInvestYearsResponse{}), plain)
			accts := rpctest.Same(t, c.h, "ListBrokerAccounts"+name, op("GET", q("/api/invest/accounts", s.rest), "",
				investv1connect.InvestServiceListBrokerAccountsProcedure, &investv1.ListBrokerAccountsRequest{Scope: s.ls},
				&investv1.ListBrokerAccountsResponse{}), plain)
			if as.name == "Boris" && strings.Contains(asJSON(t, accts), "U1234567") {
				t.Errorf("Boris sees Anna's private IBKR account: %v", accts)
			}
			rpctest.Same(t, c.h, "ListPositions"+name, op("GET", q("/api/invest/positions", s.rest), "",
				investv1connect.InvestServiceListPositionsProcedure, &investv1.ListPositionsRequest{Scope: s.ls},
				&investv1.ListPositionsResponse{}), plain)
			rpctest.Same(t, c.h, "GetCapitalIncome"+name, op("GET", q("/api/invest/income", s.rest), "",
				investv1connect.InvestServiceGetCapitalIncomeProcedure, &investv1.GetCapitalIncomeRequest{Scope: s.ls},
				&investv1.GetCapitalIncomeResponse{}), plain)
			rpctest.Same(t, c.h, "GetCapitalIncome 2025"+name, op("GET", q("/api/invest/income", s.rest, "year=2025"), "",
				investv1connect.InvestServiceGetCapitalIncomeProcedure, &investv1.GetCapitalIncomeRequest{Scope: s.ls, Year: proto.Int32(2025)},
				&investv1.GetCapitalIncomeResponse{}), plain)
			rpctest.Same(t, c.h, "ListImports"+name, op("GET", q("/api/invest/imports", s.rest), "",
				investv1connect.InvestServiceListImportsProcedure, &investv1.ListImportsRequest{Scope: s.ls},
				&investv1.ListImportsResponse{}), plain)
		}
		// The events a page of three at a time, the second page by the first one's token.
		paged := rpctest.Shape{Rest: func(v any) any {
			m := v.(map[string]any)
			next, _ := m["next_cursor"].(string)
			m["page"] = map[string]any{"next_page_token": next, "total_size": 0.0, "truncated": false}
			delete(m, "next_cursor")
			return m
		}, Ignore: vocabKeys}
		first := rpctest.Same(t, c.h, "ListBrokerEvents page 1 as "+as.name, op("GET", "/api/invest/events?limit=3", "",
			investv1connect.InvestServiceListBrokerEventsProcedure, &investv1.ListBrokerEventsRequest{PageSize: 3},
			&investv1.ListBrokerEventsResponse{}), paged).(map[string]any)
		next, _ := first["next_cursor"].(string)
		if next == "" {
			t.Fatalf("one page of events as %s: %v", as.name, first)
		}
		rpctest.Same(t, c.h, "ListBrokerEvents page 2 as "+as.name, op("GET", "/api/invest/events?limit=3&cursor="+next, "",
			investv1connect.InvestServiceListBrokerEventsProcedure, &investv1.ListBrokerEventsRequest{PageSize: 3, PageToken: next},
			&investv1.ListBrokerEventsResponse{}), paged)
		rpctest.Same(t, c.h, "ListBrokerEvents dividends 2025 in the household as "+as.name,
			op("GET", "/api/invest/events?scope=household&kind=dividend&year=2025", "", investv1connect.InvestServiceListBrokerEventsProcedure,
				&investv1.ListBrokerEventsRequest{Scope: commonv1.ListScope_LIST_SCOPE_HOUSEHOLD, Kind: investv1.EventKind_EVENT_KIND_DIVIDEND.Enum(),
					Year: proto.Int32(2025)}, &investv1.ListBrokerEventsResponse{}), paged)
		rpctest.Same(t, c.h, "ListPositions of the shared depot as "+as.name, op("GET", "/api/invest/positions?account_id="+tr.AccountID.String(), "",
			investv1connect.InvestServiceListPositionsProcedure, &investv1.ListPositionsRequest{AccountId: proto.String(tr.AccountID.String())},
			&investv1.ListPositionsResponse{}), plain)
		rpctest.Same(t, c.h, "GetUpcomingVests as "+as.name, op("GET", "/api/invest/upcoming-vests", "",
			investv1connect.InvestServiceGetUpcomingVestsProcedure, &investv1.GetUpcomingVestsRequest{}, &investv1.GetUpcomingVestsResponse{}),
			rpctest.Shape{Wrap: "schedule", Ignore: vocabKeys})
		rpctest.Same(t, c.h, "GetIbkrConnections as "+as.name, op("GET", "/api/invest/ibkr", "",
			investv1connect.InvestServiceGetIbkrConnectionsProcedure, &investv1.GetIbkrConnectionsRequest{}, &investv1.GetIbkrConnectionsResponse{}),
			plain)
		// The spouse sees the shared transfer without the owner's say over it.
		got := rpctest.Same(t, c.h, "GetTransfer as "+as.name, op("GET", "/api/invest/transfers/"+manual.ID.String(), "",
			investv1connect.InvestServiceGetTransferProcedure, &investv1.GetTransferRequest{Id: manual.ID.String()},
			&investv1.GetTransferResponse{}), rpctest.Shape{Wrap: "transfer", Ignore: vocabKeys})
		if editable := got.(map[string]any)["editable"]; editable != (as.name == "Anna") {
			t.Errorf("transfer editable %v as %s", editable, as.name)
		}
	}
	c.who = a
	rpctest.Same(t, c.h, "SuggestTransferLots", op("GET", "/api/invest/transfers/"+manual.ID.String()+"/lot-suggestions", "",
		investv1connect.InvestServiceSuggestTransferLotsProcedure, &investv1.SuggestTransferLotsRequest{Id: manual.ID.String()},
		&investv1.SuggestTransferLotsResponse{}), plain)

	// ---- the spouse's refusals ----
	c.who = b
	lotsBody := `{"lots":[{"acquired_on":"2024-05-10","quantity":"12.5","total":"1300","currency":"EUR"}]}`
	lotsReq := []*investv1.LotInput{{AcquiredOn: "2024-05-10", Quantity: "12.5", Total: proto.String("1300"), Currency: proto.String("EUR")}}
	c.refused("SetTransferLots of Anna's transfer", op("PUT", "/api/invest/transfers/"+manual.ID.String()+"/lots", lotsBody,
		investv1connect.InvestServiceSetTransferLotsProcedure, &investv1.SetTransferLotsRequest{Id: manual.ID.String(), Lots: lotsReq},
		&investv1.SetTransferLotsResponse{}))
	c.refused("SuggestTransferLots of Anna's transfer", op("GET", "/api/invest/transfers/"+manual.ID.String()+"/lot-suggestions", "",
		investv1connect.InvestServiceSuggestTransferLotsProcedure, &investv1.SuggestTransferLotsRequest{Id: manual.ID.String()},
		&investv1.SuggestTransferLotsResponse{}))
	c.refused("UpdateBrokerAccount of Anna's depot", op("PATCH", "/api/invest/accounts/"+tr.AccountID.String(), `{"label":"Meins"}`,
		investv1connect.InvestServiceUpdateBrokerAccountProcedure, &investv1.UpdateBrokerAccountRequest{Id: tr.AccountID.String(),
			Label: proto.String("Meins")}, &investv1.UpdateBrokerAccountResponse{}))
	c.refused("SetExemptionOrder on Anna's depot", op("PUT", "/api/invest/accounts/"+tr.AccountID.String()+"/exemptions/2026",
		`{"amount":"1000"}`, investv1connect.InvestServiceSetExemptionOrderProcedure, &investv1.SetExemptionOrderRequest{
			AccountId: tr.AccountID.String(), Year: 2026, Amount: "1000"}, &investv1.SetExemptionOrderResponse{}))
	rpctest.Fails(t, c.h, "SyncIbkrConnection of Anna's login", "ibkr_not_connected", op("POST", "/api/invest/ibkr/connections/"+conn.ID.String()+"/sync",
		"", investv1connect.InvestServiceSyncIbkrConnectionProcedure, &investv1.SyncIbkrConnectionRequest{Id: conn.ID.String()},
		&investv1.SyncIbkrConnectionResponse{}))
	rpctest.Fails(t, c.h, "SyncIbkr without a login", "ibkr_not_connected", op("POST", "/api/invest/ibkr/sync", "",
		investv1connect.InvestServiceSyncIbkrProcedure, &investv1.SyncIbkrRequest{}, &investv1.SyncIbkrResponse{}))
	rpctest.Fails(t, c.h, "ConfirmTaxStatement unknown", "not_found", op("POST", "/api/invest/tax-statements/"+uuid.NewString()+"/confirm", "",
		investv1connect.InvestServiceConfirmTaxStatementProcedure, &investv1.ConfirmTaxStatementRequest{Id: uuid.NewString()},
		&investv1.ConfirmTaxStatementResponse{}))

	// ---- changes, each twice: through REST, then the same through the RPC ----
	c.who = a
	rpctest.Same(t, c.h, "UpdateBrokerAccount", op("PATCH", "/api/invest/accounts/"+tr.AccountID.String(), `{"label":"Depot Anna"}`,
		investv1connect.InvestServiceUpdateBrokerAccountProcedure, &investv1.UpdateBrokerAccountRequest{Id: tr.AccountID.String(),
			Label: proto.String("Depot Anna")}, &investv1.UpdateBrokerAccountResponse{}), rpctest.Shape{Wrap: "account", Ignore: vocabKeys})
	rpctest.Same(t, c.h, "SetExemptionOrder", op("PUT", "/api/invest/accounts/"+tr.AccountID.String()+"/exemptions/2026",
		`{"amount":"801","joint":true}`, investv1connect.InvestServiceSetExemptionOrderProcedure, &investv1.SetExemptionOrderRequest{
			AccountId: tr.AccountID.String(), Year: 2026, Amount: "801", Joint: proto.Bool(true)}, &investv1.SetExemptionOrderResponse{}), plain)
	instrument := manual.Instrument.ID.String()
	rpctest.Same(t, c.h, "ClassifyInstrument", op("PATCH", "/api/invest/instruments/"+instrument, `{"kind":"etf","fund_category":"aktienfonds"}`,
		investv1connect.InvestServiceClassifyInstrumentProcedure, &investv1.ClassifyInstrumentRequest{Id: instrument,
			Kind: investv1.InstrumentKind_INSTRUMENT_KIND_ETF, FundCategory: investv1.FundCategory_FUND_CATEGORY_AKTIENFONDS.Enum()},
		&investv1.ClassifyInstrumentResponse{}), rpctest.Shape{Wrap: "instrument", Ignore: vocabKeys})
	rpctest.Same(t, c.h, "SetInstrumentPrice", op("PUT", "/api/invest/instruments/"+instrument+"/prices/2026-11-19", `{"price_eur":"112.40"}`,
		investv1connect.InvestServiceSetInstrumentPriceProcedure, &investv1.SetInstrumentPriceRequest{Id: instrument, Date: "2026-11-19",
			PriceEur: "112.40"}, &investv1.SetInstrumentPriceResponse{}), plain)
	rpctest.Same(t, c.h, "SetTransferLots", op("PUT", "/api/invest/transfers/"+manual.ID.String()+"/lots", lotsBody,
		investv1connect.InvestServiceSetTransferLotsProcedure, &investv1.SetTransferLotsRequest{Id: manual.ID.String(), Lots: lotsReq},
		&investv1.SetTransferLotsResponse{}), rpctest.Shape{Wrap: "transfer", Ignore: append([]string{"id"}, vocabKeys...)})
	c.refused("SetTransferLots without lots", op("PUT", "/api/invest/transfers/"+manual.ID.String()+"/lots", `{"lots":[]}`,
		investv1connect.InvestServiceSetTransferLotsProcedure, &investv1.SetTransferLotsRequest{Id: manual.ID.String()},
		&investv1.SetTransferLotsResponse{}))
	rpctest.Same(t, c.h, "UpdateIbkrConnection", op("PATCH", "/api/invest/ibkr/connections/"+conn.ID.String(), `{"label":"IBKR Anna"}`,
		investv1connect.InvestServiceUpdateIbkrConnectionProcedure, &investv1.UpdateIbkrConnectionRequest{Id: conn.ID.String(),
			Label: proto.String("IBKR Anna")}, &investv1.UpdateIbkrConnectionResponse{}), rpctest.Shape{Wrap: "connection", Ignore: vocabKeys})
	rpctest.Same(t, c.h, "SyncIbkrConnection", op("POST", "/api/invest/ibkr/connections/"+conn.ID.String()+"/sync", "",
		investv1connect.InvestServiceSyncIbkrConnectionProcedure, &investv1.SyncIbkrConnectionRequest{Id: conn.ID.String()},
		&investv1.SyncIbkrConnectionResponse{}), rpctest.Shape{Wrap: "import", Ignore: append(fresh, vocabKeys...)})
	rpctest.Same(t, c.h, "BackfillIbkrConnection", op("POST", "/api/invest/ibkr/connections/"+conn.ID.String()+"/backfill", "",
		investv1connect.InvestServiceBackfillIbkrConnectionProcedure, &investv1.BackfillIbkrConnectionRequest{Id: conn.ID.String()},
		&investv1.BackfillIbkrConnectionResponse{}), rpctest.Shape{Wrap: "import", Ignore: append(fresh, vocabKeys...)})
	rpctest.Same(t, c.h, "SyncIbkr", op("POST", "/api/invest/ibkr/sync", "", investv1connect.InvestServiceSyncIbkrProcedure,
		&investv1.SyncIbkrRequest{}, &investv1.SyncIbkrResponse{}), rpctest.Shape{Ignore: append(fresh, vocabKeys...)})
	rpctest.Same(t, c.h, "BackfillIbkr", op("POST", "/api/invest/ibkr/backfill", "", investv1connect.InvestServiceBackfillIbkrProcedure,
		&investv1.BackfillIbkrRequest{}, &investv1.BackfillIbkrResponse{}), rpctest.Shape{Ignore: append(fresh, vocabKeys...)})
	// A hand-made account: REST creates it, then both find it.
	acctBody := `{"broker":"other","account_ref":"DE-4711","label":"Muster Depot","domestic":true}`
	if code, body := rpctest.Do(t, c.h, "POST", "/api/invest/accounts", acctBody); code != http.StatusCreated {
		t.Fatalf("create account: %d %s", code, body)
	}
	rpctest.Same(t, c.h, "CreateBrokerAccount again", op("POST", "/api/invest/accounts", acctBody,
		investv1connect.InvestServiceCreateBrokerAccountProcedure, &investv1.CreateBrokerAccountRequest{Broker: investv1.Broker_BROKER_OTHER,
			AccountRef: proto.String("DE-4711"), Label: proto.String("Muster Depot"), Domestic: proto.Bool(true)},
		&investv1.CreateBrokerAccountResponse{}), rpctest.Shape{Rest: func(v any) any { return map[string]any{"account": v, "created": false} }, Ignore: vocabKeys})

	// Creating and deleting: a transfer and a login through each API, the answers alike but for ids.
	transferBody := `{"account_id":"` + tr.AccountID.String() + `","isin":"IE00BK5BQT80","name":"Beispiel AG","received_on":"2026-06-01",
		"from":"Muster Bank","lots":[{"acquired_on":"2023-02-01","quantity":"4","total":"400"}]}`
	code, body := rpctest.Do(t, c.h, "POST", "/api/invest/transfers", transferBody)
	if code != http.StatusCreated {
		t.Fatalf("create transfer: %d %s", code, body)
	}
	restTransfer := rpctest.REST(t, body).(map[string]any)
	restID := restTransfer["event"].(map[string]any)["id"].(string)
	var created investv1.CreateTransferResponse
	if rc, reason := rpctest.Call(t, c.h, investv1connect.InvestServiceCreateTransferProcedure, &investv1.CreateTransferRequest{
		AccountId: tr.AccountID.String(), Isin: "IE00BK5BQT80", Name: proto.String("Beispiel AG"), ReceivedOn: "2026-06-01",
		From: proto.String("Muster Bank"), Lots: []*investv1.LotInput{{AcquiredOn: "2023-02-01", Quantity: "4", Total: proto.String("400")}}},
		&created); rc != http.StatusOK {
		t.Fatalf("CreateTransfer: %d %q", rc, reason)
	}
	ignoreIDs := []string{"id"}
	rpctest.Equal(t, "CreateTransfer", rpctest.Normalize(map[string]any{"transfer": restTransfer}, append(ignoreIDs, vocabKeys...)),
		rpctest.Normalize(rpctest.RESTShape(t, &created), append(ignoreIDs, vocabKeys...)))
	rpctest.Same(t, c.h, "DeleteTransferLots of the REST transfer", op("DELETE", "/api/invest/transfers/"+restID+"/lots", "",
		investv1connect.InvestServiceDeleteTransferLotsProcedure, &investv1.DeleteTransferLotsRequest{Id: created.GetTransfer().GetEvent().GetId()},
		&investv1.DeleteTransferLotsResponse{}), plain)
	var added investv1.AddIbkrConnectionResponse
	if rc, reason := rpctest.Call(t, c.h, investv1connect.InvestServiceAddIbkrConnectionProcedure, &investv1.AddIbkrConnectionRequest{
		Label: proto.String("Zweites Login"), Token: "223456789012345678901234", QueryId: "123456"}, &added); rc != http.StatusOK ||
		added.GetConnection().GetLabel() != "Zweites Login" || added.GetConnection().GetStatus() != investv1.IbkrStatus_IBKR_STATUS_ACTIVE {
		t.Fatalf("AddIbkrConnection: %d %q %v", rc, reason, &added)
	}
	code, body = rpctest.Do(t, c.h, "POST", "/api/invest/ibkr/connections", `{"label":"Drittes Login","token":"323456789012345678901234","query_id":"223456"}`)
	if code != http.StatusCreated {
		t.Fatalf("add connection: %d %s", code, body)
	}
	third := rpctest.REST(t, body).(map[string]any)["id"].(string)
	rpctest.Same(t, c.h, "GetIbkrConnections with three", op("GET", "/api/invest/ibkr", "", investv1connect.InvestServiceGetIbkrConnectionsProcedure,
		&investv1.GetIbkrConnectionsRequest{}, &investv1.GetIbkrConnectionsResponse{}), plain)
	if code, body := rpctest.Do(t, c.h, "DELETE", "/api/invest/ibkr/connections/"+third, ""); code != http.StatusNoContent {
		t.Fatalf("delete connection: %d %s", code, body)
	}
	if rc, reason := rpctest.Call(t, c.h, investv1connect.InvestServiceDeleteIbkrConnectionProcedure,
		&investv1.DeleteIbkrConnectionRequest{Id: added.GetConnection().GetId()}, &investv1.DeleteIbkrConnectionResponse{}); rc != http.StatusOK {
		t.Fatalf("DeleteIbkrConnection: %d %q", rc, reason)
	}
	rpctest.Fails(t, c.h, "DeleteIbkrConnection again", "ibkr_not_connected", op("DELETE", "/api/invest/ibkr/connections/"+third, "",
		investv1connect.InvestServiceDeleteIbkrConnectionProcedure, &investv1.DeleteIbkrConnectionRequest{Id: added.GetConnection().GetId()},
		&investv1.DeleteIbkrConnectionResponse{}))

	// ---- broker files: the REST form against an upload of the same file ----
	c.who = b
	trCSV := readFixture(t, "tr_export.batch.json")
	c.mustUpload("PreviewImport Trade Republic", "/api/invest/imports/tr-csv/preview", "boris.csv", trCSV, nil,
		investv1connect.InvestServicePreviewImportProcedure, &investv1.PreviewImportRequest{UploadId: c.upload("boris.csv", trCSV),
			Format: investv1.ImportFormat_IMPORT_FORMAT_TRADE_REPUBLIC_CSV}, &investv1.PreviewImportResponse{},
		rpctest.Shape{Wrap: "trade_republic", Ignore: vocabKeys})
	up := c.upload("boris.csv", trCSV)
	c.mustUpload("CommitImport Trade Republic again, two rows left out", "/api/invest/imports/tr-csv", "boris.csv", trCSV,
		map[string]string{"skip_rows": "0,1"}, investv1connect.InvestServiceCommitImportProcedure, &investv1.CommitImportRequest{UploadId: up,
			Format: investv1.ImportFormat_IMPORT_FORMAT_TRADE_REPUBLIC_CSV, Options: &investv1.ImportOptions{SkipRows: []int32{0, 1}}},
		&investv1.CommitImportResponse{}, rpctest.Shape{Wrap: "import", Ignore: append(fresh, vocabKeys...)})
	if rc, reason := rpctest.Call(t, c.h, investv1connect.InvestServiceCommitImportProcedure, &investv1.CommitImportRequest{UploadId: up,
		Format: investv1.ImportFormat_IMPORT_FORMAT_TRADE_REPUBLIC_CSV}, &investv1.CommitImportResponse{}); rc != http.StatusNotFound || reason != "not_found" {
		t.Errorf("CommitImport of a used upload: %d %q", rc, reason)
	}
	c.who = a
	annas := c.upload("anna.csv", trCSV)
	c.who = b
	if rc, reason := rpctest.Call(t, c.h, investv1connect.InvestServicePreviewImportProcedure, &investv1.PreviewImportRequest{UploadId: annas,
		Format: investv1.ImportFormat_IMPORT_FORMAT_TRADE_REPUBLIC_CSV}, &investv1.PreviewImportResponse{}); rc != http.StatusNotFound || reason != "not_found" {
		t.Errorf("Boris previews Anna's upload: %d %q", rc, reason)
	}
	c.who = a
	// EquatePlus: an «Allocations» download of the February vest previewed, then the May one with
	// its day; the transaction history is not previewed.
	february := allocVest("66.0000", "US$ 6,600.00", "135", "90")
	got := c.mustUpload("PreviewImport EquatePlus February", "/api/invest/imports/equateplus-csv/preview", "Allocations.csv", february, nil,
		investv1connect.InvestServicePreviewImportProcedure, &investv1.PreviewImportRequest{UploadId: c.upload("Allocations.csv", february),
			Format: investv1.ImportFormat_IMPORT_FORMAT_EQUATEPLUS_CSV}, &investv1.PreviewImportResponse{}, rpctest.Shape{Wrap: "equateplus", Ignore: vocabKeys})
	if !strings.Contains(asJSON(t, got), `"match"`) {
		t.Errorf("February matched no payslip vest: %v", got)
	}
	may := allocVest("120.0000", "US$ 9,600.00", "180")
	may31 := map[string]string{"date": "2026-05-31", "tax_paid": "sold"}
	mayOpts := &investv1.ImportOptions{Date: proto.String("2026-05-31"), TaxPaid: investv1.TaxPaid_TAX_PAID_SOLD.Enum()}
	c.mustUpload("PreviewImport EquatePlus May with its day", "/api/invest/imports/equateplus-csv/preview", "Allocations.csv", may, may31,
		investv1connect.InvestServicePreviewImportProcedure, &investv1.PreviewImportRequest{UploadId: c.upload("Allocations.csv", may),
			Format: investv1.ImportFormat_IMPORT_FORMAT_EQUATEPLUS_CSV, Options: mayOpts}, &investv1.PreviewImportResponse{},
		rpctest.Shape{Wrap: "equateplus", Ignore: vocabKeys})
	history := readFixture(t, "eqp/history.json")
	c.uploadFails("PreviewImport EquatePlus history", "bad_broker_file", "/api/invest/imports/equateplus-csv/preview", "transactions.csv",
		history, nil, investv1connect.InvestServicePreviewImportProcedure, &investv1.PreviewImportRequest{
			UploadId: c.upload("transactions.csv", history), Format: investv1.ImportFormat_IMPORT_FORMAT_EQUATEPLUS_CSV},
		&investv1.PreviewImportResponse{})
	c.uploadFails("CommitImport EquatePlus May without its day", "vest_date_required", "/api/invest/imports/equateplus-csv",
		"Allocations.csv", may, nil, investv1connect.InvestServiceCommitImportProcedure, &investv1.CommitImportRequest{
			UploadId: c.upload("Allocations.csv", may), Format: investv1.ImportFormat_IMPORT_FORMAT_EQUATEPLUS_CSV},
		&investv1.CommitImportResponse{})
	c.mustUpload("CommitImport EquatePlus May with its day", "/api/invest/imports/equateplus-csv", "Allocations.csv", may, may31,
		investv1connect.InvestServiceCommitImportProcedure, &investv1.CommitImportRequest{UploadId: c.upload("Allocations.csv", may),
			Format: investv1.ImportFormat_IMPORT_FORMAT_EQUATEPLUS_CSV, Options: mayOpts}, &investv1.CommitImportResponse{},
		rpctest.Shape{Wrap: "import", Ignore: append(fresh, vocabKeys...), Rest: func(v any) any {
			// REST booked the vest; the same file again through the RPC finds it booked.
			m := v.(map[string]any)
			m["duplicates"], m["added"] = m["added"], 0.0
			return m
		}})
	c.mustUpload("CommitImport broker PDF", "/api/invest/imports/pdf", "abrechnung.pdf", pdf, nil,
		investv1connect.InvestServiceCommitImportProcedure, &investv1.CommitImportRequest{UploadId: c.upload("abrechnung.pdf", pdf),
			Format: investv1.ImportFormat_IMPORT_FORMAT_BROKER_PDF}, &investv1.CommitImportResponse{}, rpctest.Shape{Wrap: "import", Ignore: append(fresh, vocabKeys...)})
	c.mustUpload("ImportUpcomingVests", "/api/invest/upcoming-vests", "UPCOMING.csv", []byte(upcomingCSV), nil,
		investv1connect.InvestServiceImportUpcomingVestsProcedure, &investv1.ImportUpcomingVestsRequest{
			UploadId: c.upload("UPCOMING.csv", []byte(upcomingCSV))}, &investv1.ImportUpcomingVestsResponse{},
		rpctest.Shape{Wrap: "schedule", Ignore: append([]string{"imported_at"}, vocabKeys...)})
	c.uploadFails("ImportUpcomingVests of another file", "bad_broker_file", "/api/invest/upcoming-vests", "transactions.csv", history, nil,
		investv1connect.InvestServiceImportUpcomingVestsProcedure, &investv1.ImportUpcomingVestsRequest{
			UploadId: c.upload("transactions.csv", history)}, &investv1.ImportUpcomingVestsResponse{})
	// After all that, the lists read alike again.
	for _, as := range everyone {
		c.who = as.sc
		rpctest.Same(t, c.h, "ListImports at the end as "+as.name, op("GET", "/api/invest/imports", "", investv1connect.InvestServiceListImportsProcedure,
			&investv1.ListImportsRequest{}, &investv1.ListImportsResponse{}), plain)
		rpctest.Same(t, c.h, "ListPositions at the end as "+as.name, op("GET", "/api/invest/positions", "", investv1connect.InvestServiceListPositionsProcedure,
			&investv1.ListPositionsRequest{}, &investv1.ListPositionsResponse{}), plain)
	}
}
