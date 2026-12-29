package finance

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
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

// fakeUseCases records calls and answers with fixed data or err.
type fakeUseCases struct {
	err      error
	filter   TxFilter
	change   CategoryChange
	imported ImportInput
	psu      *PSU
	callback [3]string
	summary  [2]time.Time
	// summaryFilter is the filter of the last Summary call.
	summaryFilter SummaryFilter
	override      *PairOverride
	creds         map[string]string
}

func sampleTx() Transaction {
	conf := 0.9
	return Transaction{ID: uuid.New(), OwnerID: me.UserID, HouseholdID: me.HouseholdID, Visibility: scope.Household,
		AccountID: uuid.New(), AccountName: "Musterbank общий", BookingDate: day("2026-11-18"), Amount: decimal.RequireFromString("-860"),
		Currency: "EUR", Counterparty: "Malermeister Krüger", Purpose: "RE 2026-311", MerchantName: "Malermeister Krüger",
		CategoryKey: "housing.repairs", CategorySource: SourceLLM, CategoryConfidence: &conf, TaxTag: TagHandwerker35a,
		Source: TxCSV}
}

func (f *fakeUseCases) ListAccounts(context.Context, scope.Scope, ListScope) ([]Account, error) {
	bal := decimal.RequireFromString("1180.44")
	return []Account{{ID: uuid.New(), OwnerID: me.UserID, Visibility: scope.Private, Name: "Giro", Currency: "EUR",
		Source: AccountEnableBanking, Balance: &bal, ConnectionStatus: ConnActive}}, f.err
}
func (f *fakeUseCases) UpdateAccount(context.Context, scope.Scope, uuid.UUID, AccountPatch) (Account, error) {
	return Account{}, f.err
}
func (f *fakeUseCases) DeleteAccount(context.Context, scope.Scope, uuid.UUID) error { return f.err }
func (f *fakeUseCases) ListTransactions(_ context.Context, _ scope.Scope, fl TxFilter) (TxPage, error) {
	f.filter = fl
	return TxPage{Items: []Transaction{sampleTx()}, NextCursor: "next"}, f.err
}
func (f *fakeUseCases) GetTransaction(context.Context, scope.Scope, uuid.UUID) (Transaction, error) {
	return sampleTx(), f.err
}
func (f *fakeUseCases) SetPairOverride(_ context.Context, _ scope.Scope, _ uuid.UUID, o PairOverride) (Transaction, error) {
	f.override = &o
	t := sampleTx()
	t.PairOverride = o
	return t, f.err
}
func (f *fakeUseCases) Categorize(_ context.Context, _ scope.Scope, _ uuid.UUID, ch CategoryChange) (Transaction, *Rule, error) {
	f.change = ch
	return sampleTx(), &Rule{ID: uuid.New(), OwnerID: me.UserID, Field: FieldMerchant, Op: OpEquals, Value: "x",
		CategoryKey: ch.Category, Status: RuleSuggested, Visibility: scope.Private}, f.err
}
func (f *fakeUseCases) ListRules(context.Context, scope.Scope) ([]Rule, error) { return nil, f.err }
func (f *fakeUseCases) CreateRule(_ context.Context, _ scope.Scope, r Rule) (Rule, error) {
	r.ID, r.Status = uuid.New(), RuleActive
	return r, f.err
}
func (f *fakeUseCases) SetRuleStatus(context.Context, scope.Scope, uuid.UUID, RuleStatus) (Rule, error) {
	return Rule{}, f.err
}
func (f *fakeUseCases) DeleteRule(context.Context, scope.Scope, uuid.UUID) error { return f.err }
func (f *fakeUseCases) Import(_ context.Context, _ scope.Scope, in ImportInput) (Import, bool, error) {
	f.imported = in
	return Import{ID: uuid.New(), AccountID: uuid.New(), Format: "camt053", Filename: in.Filename, Imported: 3}, true, f.err
}
func (f *fakeUseCases) ListImports(context.Context, scope.Scope) ([]Import, error) { return nil, f.err }
func (f *fakeUseCases) Summary(_ context.Context, _ scope.Scope, _ ListScope, from, to time.Time, sf SummaryFilter) (Summary, error) {
	f.summary = [2]time.Time{from, to}
	f.summaryFilter = sf
	return Summary{From: from, To: to, Income: decimal.RequireFromString("4120"), Expenses: decimal.RequireFromString("-914.12"),
		ByCategory: []CategorySum{{Category: "housing", Amount: decimal.RequireFromString("-860"), Count: 1}}}, f.err
}
func (f *fakeUseCases) MaxUploadBytes() int64 { return 1 << 20 }
func (f *fakeUseCases) Banks(context.Context, scope.Scope, string) ([]ASPSP, error) {
	return []ASPSP{{Name: "Musterbank", Country: "DE", MaxConsent: 180 * 24 * time.Hour}}, f.err
}
func (f *fakeUseCases) StartLink(_ context.Context, _ scope.Scope, _, _ string, _ *uuid.UUID, creds map[string]string) (LinkStart, error) {
	f.creds = creds
	return LinkStart{AttemptID: uuid.New(), URL: "https://bank.example/auth"}, f.err
}
func (f *fakeUseCases) Callback(_ context.Context, _ scope.Scope, state, code, bankErr string) (string, error) {
	f.callback = [3]string{state, code, bankErr}
	return AccountsPage + "?link=x", f.err
}
func (f *fakeUseCases) Sync(_ context.Context, _ scope.Scope, _ uuid.UUID, psu *PSU, _ bool) (ingestResult, error) {
	f.psu = psu
	return ingestResult{Imported: 2, Duplicates: 1}, f.err
}
func (f *fakeUseCases) Status(context.Context, scope.Scope) (Status, error) {
	return Status{Configured: true, Connections: []Connection{{ID: uuid.New(), BankName: "Musterbank", Country: "DE",
		Status: ConnActive, ValidUntil: t0}}}, f.err
}
func (f *fakeUseCases) Revoke(context.Context, scope.Scope, uuid.UUID) error { return f.err }

func newHandler(uc *fakeUseCases, s scope.Scope) http.Handler {
	mux := http.NewServeMux()
	Mount(mux, httpx.Chain{withScope(s)}, NewServer(uc, uc, func() time.Time { return t0 }), discard)
	return mux
}

func newLinkHandler(uc *fakeLinkUseCases, s scope.Scope) http.Handler {
	mux := http.NewServeMux()
	Mount(mux, httpx.Chain{withScope(s)}, NewServer(uc, uc, func() time.Time { return t0 }), discard)
	return mux
}

func do(t *testing.T, h http.Handler, method, target, contentType string, body []byte, hdr ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, bytes.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestHTTP(t *testing.T) {
	uc := &fakeUseCases{}
	h := newHandler(uc, me)
	rec := do(t, h, "GET", "/api/finance/transactions?scope=household&category=housing&review=true&q=maler&limit=50&from=2026-11-01", "", nil)
	if rec.Code != 200 {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}
	if uc.filter.Scope != ListHousehold || uc.filter.Category != "housing" || !uc.filter.Review || uc.filter.Query != "maler" ||
		uc.filter.Limit != 50 || uc.filter.From == nil || !uc.filter.From.Equal(day("2026-11-01")) {
		t.Errorf("filter = %+v", uc.filter)
	}
	var list struct {
		Items []map[string]any `json:"items"`
		Next  string           `json:"next_cursor"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	it := list.Items[0]
	if it["amount"].(map[string]any)["amount"] != "-860.00" || it["tax_tag"] != "handwerker_35a" || it["is_mine"] != true ||
		it["booking_date"] != "2026-11-18" || list.Next != "next" {
		t.Errorf("item = %v", it)
	}
	if rec := do(t, h, "GET", "/api/finance/transactions?scope=everyone", "", nil); rec.Code != 400 {
		t.Errorf("bad scope: %d", rec.Code)
	}

	rec = do(t, h, "PATCH", "/api/finance/transactions/"+uuid.NewString(), "application/json",
		[]byte(`{"category":"housing.repairs","tax_tag":"handwerker_35a"}`))
	if rec.Code != 200 || uc.change.Category != "housing.repairs" || *uc.change.TaxTag != TagHandwerker35a ||
		!strings.Contains(rec.Body.String(), `"suggested_rule"`) {
		t.Errorf("categorise: %d %s %+v", rec.Code, rec.Body, uc.change)
	}

	rec = do(t, h, "GET", "/api/finance/summary", "", nil)
	if rec.Code != 200 || !uc.summary[0].Equal(day("2026-11-01")) || !uc.summary[1].Equal(day("2026-11-30")) ||
		!strings.Contains(rec.Body.String(), `"net":{"amount":"3205.88"`) {
		t.Errorf("summary (default: this month): %d %s %v", rec.Code, rec.Body, uc.summary)
	}

	acct := uuid.New()
	rec = do(t, h, "GET", "/api/finance/summary?account_id="+acct.String()+"&category=housing&tax_tag=handwerker_35a&q=Kr%C3%BCger", "", nil)
	if sf := uc.summaryFilter; rec.Code != 200 || sf.AccountID == nil || *sf.AccountID != acct || sf.Category != "housing" ||
		sf.TaxTag != TagHandwerker35a || sf.Query != "Krüger" {
		t.Errorf("summary filters: %d %s %+v", rec.Code, rec.Body, uc.summaryFilter)
	}

	rec = do(t, h, "GET", "/api/finance/categories", "", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"key":"housing.repairs"`) {
		t.Errorf("categories: %d", rec.Code)
	}

	// Manual sync forwards the person's address (the hop the trusted proxy appended, httpx.ClientAddr)
	// and browser.
	behindProxy := httpx.ClientAddr(httpx.MustTrustedProxies("192.0.2.0/24"), nil)(h) // httptest's peer is 192.0.2.1
	rec = do(t, behindProxy, "POST", "/api/finance/accounts/"+uuid.NewString()+"/sync", "", nil,
		"X-Forwarded-For", "203.0.113.9, 198.51.100.7", "User-Agent", "Firefox/140")
	if rec.Code != 200 || uc.psu == nil || uc.psu.IP != "198.51.100.7" || uc.psu.UserAgent != "Firefox/140" {
		t.Errorf("sync: %d %+v", rec.Code, uc.psu)
	}
	// From a peer that is no trusted proxy the header is not believed.
	rec = do(t, httpx.ClientAddr(httpx.MustTrustedProxies("10.0.0.0/8"), nil)(h), "POST", "/api/finance/accounts/"+uuid.NewString()+"/sync", "", nil,
		"X-Forwarded-For", "198.51.100.7")
	if rec.Code != 200 || uc.psu == nil || uc.psu.IP != "192.0.2.1" {
		t.Errorf("sync from an untrusted peer: %d %+v", rec.Code, uc.psu)
	}

	// The callback is mounted at the exact §9.6 path and always redirects.
	rec = do(t, h, "GET", "/api/bank/callback?state=s1&code=c1", "", nil)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/money/accounts?link=x" || uc.callback != [3]string{"s1", "c1", ""} {
		t.Errorf("callback: %d %v %v", rec.Code, rec.Header(), uc.callback)
	}

	rec = do(t, h, "GET", "/api/finance/bank/status", "", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"configured":true`) || strings.Contains(rec.Body.String(), "sess") {
		t.Errorf("status: %d %s", rec.Code, rec.Body)
	}
	rec = do(t, h, "GET", "/api/finance/bank/aspsps", "", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"max_consent_days":180`) {
		t.Errorf("banks: %d %s", rec.Code, rec.Body)
	}
	rec = do(t, h, "POST", "/api/finance/bank/links", "application/json", []byte(`{"bank_name":"Musterbank"}`))
	if rec.Code != 201 || !strings.Contains(rec.Body.String(), "https://bank.example/auth") {
		t.Errorf("start link: %d %s", rec.Code, rec.Body)
	}
	rec = do(t, h, "POST", "/api/finance/rules", "application/json",
		[]byte(`{"field":"merchant","op":"equals","value":"REWE","category":"groceries.supermarket","visibility":"household"}`))
	if rec.Code != 201 || !strings.Contains(rec.Body.String(), `"visibility":"household"`) {
		t.Errorf("create rule: %d %s", rec.Code, rec.Body)
	}
}

func TestHTTPPairingAndCredentials(t *testing.T) {
	uc := &fakeUseCases{}
	h := newHandler(uc, me)
	rec := do(t, h, "POST", "/api/finance/bank/links", "application/json",
		[]byte(`{"bank_name":"Beispielbank Direkt","country":"DE","credentials":{"userId":"max.m"}}`))
	if rec.Code != 201 || uc.creds["userId"] != "max.m" {
		t.Errorf("start link with credentials: %d %s %v", rec.Code, rec.Body, uc.creds)
	}
	for mode, want := range map[string]PairOverride{"internal": OverrideInternal, "spending": OverrideSpending, "auto": ""} {
		rec = do(t, h, "PUT", "/api/finance/transactions/"+uuid.NewString()+"/transfer", "application/json",
			[]byte(`{"mode":"`+mode+`"}`))
		if rec.Code != 200 || uc.override == nil || *uc.override != want {
			t.Errorf("transfer %s: %d %s", mode, rec.Code, rec.Body)
		}
	}
	if rec := do(t, h, "PUT", "/api/finance/transactions/"+uuid.NewString()+"/transfer", "application/json",
		[]byte(`{"mode":"maybe"}`)); rec.Code != 400 {
		t.Errorf("bad mode: %d", rec.Code)
	}
	uc.err = ErrForbidden
	if rec := do(t, h, "PUT", "/api/finance/transactions/"+uuid.NewString()+"/transfer", "application/json",
		[]byte(`{"mode":"internal"}`)); rec.Code != 403 {
		t.Errorf("not owner: %d", rec.Code)
	}
	uc.err = fmt.Errorf("%w: %w", ErrNotWhitelisted, &ProviderError{Status: 403, Code: "ACCESS_DENIED"})
	rec = do(t, h, "POST", "/api/finance/bank/links", "application/json", []byte(`{"bank_name":"American Express","country":"FR"}`))
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), "bank_not_whitelisted") {
		t.Errorf("restricted: %d %s", rec.Code, rec.Body)
	}

	// The pair and the account kind travel to the UI.
	tx := sampleTx()
	tx.Pair = &TxPair{ID: uuid.New(), Kind: PairWalletPurchase, Role: "a", OtherID: uuid.New(), OtherAccountID: uuid.New(),
		OtherAccountName: "PayPal", OtherAccountKind: KindWallet, OtherBankName: "PayPal", OtherDate: day("2026-11-18"),
		OtherAmount: decimal.RequireFromString("-860"), OtherCurrency: "EUR", OtherName: "REWE"}
	tx.PairHint = HintCardNotConnected
	b, _ := json.Marshal(txToAPI(tx, me))
	if !strings.Contains(string(b), `"pair":{"account_id"`) || !strings.Contains(string(b), `"kind":"wallet_purchase"`) ||
		!strings.Contains(string(b), `"name":"REWE"`) || !strings.Contains(string(b), `"pair_hint":"card_not_connected"`) {
		t.Errorf("tx json = %s", b)
	}
	b, _ = json.Marshal(accountToAPI(Account{ID: uuid.New(), OwnerID: me.UserID, Name: "Amex", Kind: KindCard, LinkedCount: 3}, me))
	if !strings.Contains(string(b), `"kind":"card"`) || !strings.Contains(string(b), `"linked_count":3`) {
		t.Errorf("account json = %s", b)
	}
}

func TestHTTPRoutes(t *testing.T) {
	h := newHandler(&fakeUseCases{}, me)
	id := uuid.NewString()
	tests := []struct {
		method, target, body string
		status               int
	}{
		{"GET", "/api/finance/accounts?scope=mine", "", 200},
		{"PATCH", "/api/finance/accounts/" + id, `{"name":"Giro"}`, 200},
		{"DELETE", "/api/finance/accounts/" + id, "", 204},
		{"GET", "/api/finance/transactions/" + id, "", 200},
		{"GET", "/api/finance/rules", "", 200},
		{"PATCH", "/api/finance/rules/" + id, `{"status":"dismissed"}`, 200},
		{"PATCH", "/api/finance/rules/" + id, `{}`, 400},
		{"DELETE", "/api/finance/rules/" + id, "", 204},
		{"GET", "/api/finance/imports", "", 200},
		{"DELETE", "/api/finance/bank/connections/" + id, "", 204},
		{"GET", "/api/finance/summary?from=2026-01-01&to=2026-12-31&scope=household", "", 200},
		{"GET", "/api/finance/summary?scope=x", "", 400},
		{"GET", "/api/finance/summary?tax_tag=x", "", 400},
	}
	for _, tc := range tests {
		ct := ""
		if tc.body != "" {
			ct = "application/json"
		}
		if rec := do(t, h, tc.method, tc.target, ct, []byte(tc.body)); rec.Code != tc.status {
			t.Errorf("%s %s = %d %s", tc.method, tc.target, rec.Code, rec.Body)
		}
	}
	rec := do(t, h, "GET", "/api/finance/accounts", "", nil)
	if !strings.Contains(rec.Body.String(), `"balance":{"amount":"1180.44","currency":"EUR"}`) ||
		!strings.Contains(rec.Body.String(), `"connection_status":"active"`) {
		t.Errorf("account json = %s", rec.Body)
	}
}

func TestHTTPImport(t *testing.T) {
	uc := &fakeUseCases{}
	h := newHandler(uc, me)
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	acct := uuid.New()
	_ = mw.WriteField("account_id", acct.String())
	_ = mw.WriteField("visibility", "household")
	fw, _ := mw.CreateFormFile("file", "stmt.xml")
	_, _ = fw.Write([]byte(camt02))
	_ = mw.Close()
	rec := do(t, h, "POST", "/api/finance/imports", mw.FormDataContentType(), body.Bytes())
	if rec.Code != 201 || uc.imported.Filename != "stmt.xml" || *uc.imported.AccountID != acct ||
		uc.imported.Visibility != scope.Household || string(uc.imported.Data) != camt02 {
		t.Fatalf("import: %d %s %+v", rec.Code, rec.Body, uc.imported.Filename)
	}
	big := bytes.Repeat([]byte("x"), 3<<20)
	rec = do(t, h, "POST", "/api/finance/imports", "multipart/form-data; boundary=x", big)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("too large: %d", rec.Code)
	}
}

func TestHTTPErrors(t *testing.T) {
	tests := []struct {
		err    error
		status int
		code   string
	}{
		{ErrNotFound, 404, "not_found"},
		{ErrForbidden, 403, "not_owner"},
		{ErrNotConfigured, 503, "bank_not_configured"},
		{ErrConsentExpired, 409, "consent_expired"},
		{ErrNotLinked, 409, "not_linked"},
		{ErrSharedBySpouse, 409, "shared_by_spouse"},
		{ErrUnknownFormat, 415, "unknown_format"},
		{ErrNeedAccount, 422, "need_account"},
		{&jobs.RateLimitError{Service: "enablebanking"}, 429, "rate_limited"},
		{&ProviderError{Status: 500}, 502, "bank_error"},
		{ErrInvalid, 400, "bad_request"},
	}
	for _, tc := range tests {
		uc := &fakeUseCases{err: tc.err}
		rec := do(t, newHandler(uc, me), "POST", "/api/finance/accounts/"+uuid.NewString()+"/sync", "", nil)
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), `"code":"`+tc.code+`"`) {
			t.Errorf("%v: %d %s", tc.err, rec.Code, rec.Body)
		}
	}
	rec := do(t, newHandler(&fakeUseCases{}, scope.Scope{}), "GET", "/api/finance/accounts", "", nil)
	if rec.Code != 401 {
		t.Errorf("no scope: %d", rec.Code)
	}
}
