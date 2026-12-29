package invest

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/invest/port"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var me = scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}

func withScope(s scope.Scope) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.Valid() {
				r = r.WithContext(scope.With(r.Context(), s))
			}
			next.ServeHTTP(w, r)
		})
	}
}

// fakeUseCases answers with canned data and records what it was asked.
type fakeUseCases struct {
	UseCases
	positions []Position
	conns     []IBKRConnection
	err       error
	gotFile   ImportFile
	gotToken  string
	gotScope  ListScope
	gotYear   int
}

func (f *fakeUseCases) Positions(_ context.Context, _ scope.Scope, ls ListScope, _ *uuid.UUID) ([]Position, error) {
	f.gotScope = ls
	return f.positions, f.err
}

func (f *fakeUseCases) IBKRConnections(context.Context, scope.Scope) ([]IBKRConnection, error) {
	return f.conns, f.err
}

func (f *fakeUseCases) AddIBKR(_ context.Context, _ scope.Scope, label, token, queryID string) (IBKRConnection, error) {
	f.gotToken = token
	c := IBKRConnection{ID: uuid.New(), Label: label, QueryID: queryID, Status: IBKRActive}
	f.conns = append(f.conns, c)
	return c, f.err
}

func (f *fakeUseCases) UpdateIBKR(_ context.Context, _ scope.Scope, id uuid.UUID, p IBKRPatch) (IBKRConnection, error) {
	for i, c := range f.conns {
		if c.ID == id {
			if p.Label != nil {
				f.conns[i].Label = *p.Label
			}
			if p.Token != nil {
				f.gotToken = *p.Token
			}
			return f.conns[i], f.err
		}
	}
	return IBKRConnection{}, ErrNoIBKR
}

func (f *fakeUseCases) DeleteIBKR(_ context.Context, _ scope.Scope, id uuid.UUID) error {
	for i, c := range f.conns {
		if c.ID == id {
			f.conns = append(f.conns[:i], f.conns[i+1:]...)
			return nil
		}
	}
	return ErrNoIBKR
}

func (f *fakeUseCases) SyncAllIBKR(context.Context, scope.Scope) ([]Import, error) {
	var out []Import
	for range f.conns {
		out = append(out, Import{ID: uuid.New(), OwnerID: me.UserID, Visibility: scope.Private, Source: SourceIBKR, Status: ImportQueued})
	}
	return out, f.err
}

func (f *fakeUseCases) ImportTRCSV(_ context.Context, _ scope.Scope, file ImportFile) (Import, error) {
	f.gotFile = file
	if f.err != nil {
		return Import{}, f.err
	}
	return Import{ID: uuid.New(), OwnerID: me.UserID, Visibility: scope.Private, Source: SourceTRCSV, Status: ImportDone, Added: 4}, nil
}

func (f *fakeUseCases) Summary(_ context.Context, _ scope.Scope, ls ListScope, year int) (Summary, error) {
	f.gotScope, f.gotYear = ls, year
	return Summary{Year: year, ValueEUR: d("48902.004"), ExemptionAllowance: d("2000")}, f.err
}

func (f *fakeUseCases) Years(_ context.Context, _ scope.Scope, ls ListScope) (YearsReport, error) {
	f.gotScope = ls
	return YearsReport{Withholding: true, Rows: []YearRow{
		{Year: 2026, Current: true, Bought: d("300"), ValueEUR: d("1500"), Positions: 2,
			Transfers: TransferFlow{In: d("1200"), Out: d("40"), InCount: 2, OutCount: 1, AtMarket: 1, Unpriced: 1}},
		{Year: 2025, Sold: d("700"), Realized: d("200"), ValueEUR: d("1000"), CostEUR: d("1000"), Positions: 2, AtCost: 2},
	}}, f.err
}

func (f *fakeUseCases) Income(_ context.Context, _ scope.Scope, _ ListScope, year int) (IncomeReport, error) {
	return IncomeReport{Year: year, Accounts: []AccountReport{{
		Account: Account{ID: uuid.New(), OwnerID: me.UserID, Broker: BrokerIBKR, Label: "IBKR"},
		Income: port.AccountIncome{Lines: port.Lines{Dividends: d("1184"),
			Funds: []port.FundLines{{Category: port.Aktienfonds, Vorabpauschale: d("33.65"), Teilfreistellung: d("0.3")}}}},
	}}}, f.err
}

func newHTTP(uc UseCases, s scope.Scope) http.Handler {
	mux := http.NewServeMux()
	Mount(mux, httpx.Chain{withScope(s)}, NewServer(uc, func() time.Time { return t0 }, "06:05"), discard)
	return mux
}

func do(h http.Handler, method, url string, body []byte, contentType string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, url, bytes.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestHTTPPositions(t *testing.T) {
	price := d("140.5")
	asOf := day("2026-11-19")
	uc := &fakeUseCases{positions: []Position{{ID: uuid.New(), OwnerID: me.UserID, AccountID: uuid.New(), Broker: BrokerIBKR,
		AccountName: "IBKR U1", Visibility: scope.Private, Quantity: d("142"), CostEUR: d("15000"), PriceEUR: &price,
		PriceAsOf: &asOf, PriceSource: "mark",
		Instrument: Instrument{ID: uuid.New(), OwnerID: me.UserID, ISIN: "IE00BK5BQT80", Name: "FTSE All-World",
			Kind: InstrumentETF, FundCategory: port.Aktienfonds}}}}
	h := newHTTP(uc, me)
	rec := do(h, "GET", "/api/invest/positions?scope=mine", nil, "")
	if rec.Code != 200 {
		t.Fatalf("status %d %s", rec.Code, rec.Body)
	}
	var out struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	p := out.Items[0]
	inst := p["instrument"].(map[string]any)
	if p["value_eur"] != "19951.00" || p["quantity"] != "142" || p["is_mine"] != true || p["price_as_of"] != "2026-11-19" ||
		inst["teilfreistellung"] != "0.3" || inst["fund_category"] != "aktienfonds" || uc.gotScope != ListMine {
		t.Errorf("position = %v", p)
	}
	if rec := do(h, "GET", "/api/invest/positions?scope=everyone", nil, ""); rec.Code != 400 {
		t.Errorf("bad scope: %d", rec.Code)
	}
}

func TestHTTPSummaryAndIncome(t *testing.T) {
	uc := &fakeUseCases{}
	h := newHTTP(uc, me)
	rec := do(h, "GET", "/api/invest/summary", nil, "")
	if rec.Code != 200 || uc.gotYear != 2026 || uc.gotScope != ListAll || !strings.Contains(rec.Body.String(), `"value_eur":"48902.00"`) {
		t.Fatalf("summary: %d %s", rec.Code, rec.Body)
	}
	if rec := do(h, "GET", "/api/invest/summary?year=1999", nil, ""); rec.Code != 400 {
		t.Errorf("year out of range: %d", rec.Code)
	}
	rec = do(h, "GET", "/api/invest/income?year=2026", nil, "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"vorabpauschale":"33.65"`) ||
		!strings.Contains(rec.Body.String(), `"dividends":"1184.00"`) {
		t.Fatalf("income: %d %s", rec.Code, rec.Body)
	}
}

func TestHTTPYears(t *testing.T) {
	uc := &fakeUseCases{}
	h := newHTTP(uc, me)
	rec := do(h, "GET", "/api/invest/years?scope=household", nil, "")
	if rec.Code != 200 || uc.gotScope != ListHousehold {
		t.Fatalf("years: %d %s", rec.Code, rec.Body)
	}
	for _, want := range []string{`"withholding":true`, `"year":2026`, `"current":true`, `"bought":"300.00"`,
		`"realized":"200.00"`, `"at_cost":2`, `"cost_eur":"1000.00"`,
		`"transfers_in":"1200.00"`, `"transfers_out":"40.00"`, `"transfers_in_count":2`, `"transfers_out_count":1`,
		`"transfers_at_market":1`, `"transfers_unpriced":1`} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("years misses %s: %s", want, rec.Body)
		}
	}
	if rec := do(h, "GET", "/api/invest/years?scope=everyone", nil, ""); rec.Code != 400 {
		t.Errorf("bad scope: %d", rec.Code)
	}
}

func TestHTTPIBKRNeverReturnsToken(t *testing.T) {
	uc := &fakeUseCases{}
	h := newHTTP(uc, me)
	rec := do(h, "GET", "/api/invest/ibkr", nil, "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"connected":false`) || !strings.Contains(rec.Body.String(), `"schedule":"06:05"`) {
		t.Fatalf("not connected: %d %s", rec.Code, rec.Body)
	}
	const token = "123456789012345678901234"
	rec = do(h, "POST", "/api/invest/ibkr/connections", []byte(`{"token":"`+token+`","query_id":"987654","label":"Main"}`), "application/json")
	if rec.Code != 201 || uc.gotToken != token {
		t.Fatalf("add: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), token) || !strings.Contains(rec.Body.String(), `"query_id":"987654"`) ||
		!strings.Contains(rec.Body.String(), `"label":"Main"`) {
		t.Fatalf("response leaks the token or misses the query: %s", rec.Body)
	}
}

func TestHTTPIBKRSeveralConnections(t *testing.T) {
	synced := time.Date(2026, 11, 20, 6, 5, 0, 0, time.UTC)
	ok := IBKRConnection{ID: uuid.New(), Label: "Main", QueryID: "1", Status: IBKRActive, LastSyncAt: &synced,
		AccountRefs: []string{"U1", "U2"}, Accounts: []Account{{ID: uuid.New(), AccountRef: "U1", Label: "IBKR U1"}},
		CoveredFrom: dayPtr("2025-01-01"), CoveredTo: dayPtr("2026-11-19")}
	stale := IBKRConnection{ID: uuid.New(), Label: "Second", QueryID: "2", Status: IBKRNeedsToken, AccountRefs: []string{"U3"}}
	uc := &fakeUseCases{conns: []IBKRConnection{ok, stale}}
	h := newHTTP(uc, me)
	rec := do(h, "GET", "/api/invest/ibkr", nil, "")
	var out struct {
		Connected   bool    `json:"connected"`
		Status      string  `json:"status"`
		QueryID     string  `json:"query_id"`
		CoveredFrom *string `json:"covered_from"`
		Connections []struct {
			ID       string `json:"id"`
			Label    string `json:"label"`
			Accounts []struct {
				Ref   string  `json:"account_ref"`
				Label *string `json:"label"`
			} `json:"accounts"`
		} `json:"connections"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || rec.Code != 200 {
		t.Fatalf("%d %s %v", rec.Code, rec.Body, err)
	}
	// The overall state is the connection that needs the owner (a token to renew).
	if !out.Connected || out.Status != "needs_token" || out.QueryID != "2" || out.CoveredFrom != nil {
		t.Errorf("overview = %+v", out)
	}
	if len(out.Connections) != 2 || out.Connections[0].Label != "Main" || len(out.Connections[0].Accounts) != 2 ||
		out.Connections[0].Accounts[0].Label == nil || out.Connections[0].Accounts[1].Label != nil {
		t.Errorf("connections = %+v", out.Connections)
	}
	rec = do(h, "PATCH", "/api/invest/ibkr/connections/"+stale.ID.String(), []byte(`{"label":"Spare"}`), "application/json")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"label":"Spare"`) {
		t.Fatalf("rename: %d %s", rec.Code, rec.Body)
	}
	rec = do(h, "POST", "/api/invest/ibkr/sync", nil, "")
	if rec.Code != 202 || strings.Count(rec.Body.String(), `"status":"queued"`) != 2 {
		t.Fatalf("sync all: %d %s", rec.Code, rec.Body)
	}
	rec = do(h, "DELETE", "/api/invest/ibkr/connections/"+stale.ID.String(), nil, "")
	if rec.Code != 204 || len(uc.conns) != 1 {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	rec = do(h, "DELETE", "/api/invest/ibkr/connections/"+stale.ID.String(), nil, "")
	if rec.Code != 404 || !strings.Contains(rec.Body.String(), "ibkr_not_connected") {
		t.Fatalf("delete again: %d %s", rec.Code, rec.Body)
	}
}

func TestHTTPImportCSV(t *testing.T) {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	acct := uuid.New()
	_ = mw.WriteField("account_id", acct.String())
	fw, _ := mw.CreateFormFile("file", "export.csv")
	_, _ = fw.Write([]byte("date,type,amount\n"))
	_ = mw.Close()
	uc := &fakeUseCases{}
	h := newHTTP(uc, me)
	rec := do(h, "POST", "/api/invest/imports/tr-csv", body.Bytes(), mw.FormDataContentType())
	if rec.Code != 201 || uc.gotFile.Filename != "export.csv" || uc.gotFile.AccountID == nil || *uc.gotFile.AccountID != acct {
		t.Fatalf("import: %d %s %+v", rec.Code, rec.Body, uc.gotFile)
	}
	tests := []struct {
		err    error
		status int
		code   string
	}{
		{ErrBadFile, 422, "bad_broker_file"},
		{ErrForbidden, 403, "not_owner"},
		{ErrNotFound, 404, "not_found"},
		{ErrTooLarge, 413, "too_large"},
	}
	for _, tc := range tests {
		uc.err = tc.err
		rec := do(h, "POST", "/api/invest/imports/tr-csv", body.Bytes(), mw.FormDataContentType())
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), `"code":"`+tc.code+`"`) {
			t.Errorf("%v: %d %s", tc.err, rec.Code, rec.Body)
		}
	}
}

func TestHTTPUnauthenticated(t *testing.T) {
	h := newHTTP(&fakeUseCases{}, scope.Scope{})
	if rec := do(h, "GET", "/api/invest/positions", nil, ""); rec.Code != 401 {
		t.Errorf("status %d", rec.Code)
	}
}
