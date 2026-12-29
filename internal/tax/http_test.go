package tax

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/tax/api"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type fakeUseCases struct {
	err      error
	snap     Snapshot
	findings []Finding
	fresh    Freshness // what FindingsFreshness returns (list_tax_findings)
	items    []Item
	yearP    YearPatch
	personP  PersonPatch
	itemP    ItemPatch
	newItem  NewItem
	status   FindingStatus
	calls    []string
	// backfillStarted records a confirmed backfill request.
	backfillStarted bool
	linePatch       LinePatch
	bulk            BulkInput
	purchaseF       PurchaseFilter
	lineView        PurchaseLineView
	insRows         []InsuranceRow
	newIns          NewInsurance
	insPatch        InsurancePatch
	insYear         int
	insYearIn       InsuranceYearInput
}

func (f *fakeUseCases) ListYears(context.Context, scope.Scope) ([]Year, error) {
	return []Year{{Year: 2026, Status: StatusOpen, Assessment: ChoiceAuto}, f.snap.Year}, f.err
}
func (f *fakeUseCases) UpdateYear(_ context.Context, _ scope.Scope, _ int, p YearPatch) (Year, error) {
	f.yearP = p
	return f.snap.Year, f.err
}
func (f *fakeUseCases) UpdatePerson(_ context.Context, _ scope.Scope, _ int, _ uuid.UUID, p PersonPatch) (Person, error) {
	f.personP = p
	return f.snap.Persons[0], f.err
}
func (f *fakeUseCases) Overview(context.Context, scope.Scope, int) (Overview, error) {
	rc := NewRuleContext(f.snap)
	return Overview{Snapshot: f.snap, Result: rc.Result, Chosen: rc.Result.Best(), Deadlines: Deadlines(f.snap.Year.Year),
		Sheet: BuildSheet(rc, nil), Findings: f.findings}, f.err
}
func (f *fakeUseCases) Evaluate(context.Context, scope.Scope, int, string) (EvalResult, error) {
	f.calls = append(f.calls, "evaluate")
	return EvalResult{Created: 2, Updated: 1}, f.err
}
func (f *fakeUseCases) Findings(context.Context, scope.Scope, int, bool) ([]Finding, Locale, error) {
	return f.findings, LocaleEN, f.err
}
func (f *fakeUseCases) SetFindingStatus(_ context.Context, _ scope.Scope, _ uuid.UUID, st FindingStatus) (Finding, Locale, error) {
	f.status = st
	return f.findings[0], LocaleRU, f.err
}
func (f *fakeUseCases) Items(context.Context, scope.Scope, int) ([]Item, error) {
	return f.items, f.err
}
func (f *fakeUseCases) CreateItem(_ context.Context, _ scope.Scope, _ int, in NewItem) (Item, error) {
	f.newItem = in
	return f.items[0], f.err
}
func (f *fakeUseCases) UpdateItem(_ context.Context, _ scope.Scope, _ uuid.UUID, p ItemPatch) (Item, error) {
	f.itemP = p
	return f.items[0], f.err
}
func (f *fakeUseCases) Sheet(context.Context, scope.Scope, int) (Sheet, []Person, error) {
	return BuildSheet(NewRuleContext(f.snap), nil), f.snap.Persons, f.err
}
func (f *fakeUseCases) PurchaseBackfillEstimate(_ context.Context, _ scope.Scope, year int) (BackfillEstimate, error) {
	return BackfillEstimate{Year: year, LinesNeedingLLM: 12, LLMCalls: 1, EstUSD: 0.01}, f.err
}
func (f *fakeUseCases) StartPurchaseBackfill(_ context.Context, _ scope.Scope, _ int, confirm bool) error {
	if !confirm {
		return ErrInvalid
	}
	f.backfillStarted = true
	return f.err
}

func (f *fakeUseCases) PurchasesOverview(_ context.Context, _ scope.Scope, year int, pf PurchaseFilter) (PurchaseOverview, error) {
	f.purchaseF = pf
	return PurchaseOverview{Year: year, Lines: []PurchaseLineView{f.lineView}, Persons: NewRuleContext(f.snap).Pauschbetrag(),
		Backfill: BackfillState{State: "ready"}}, f.err
}
func (f *fakeUseCases) UpdatePurchaseLine(_ context.Context, _ scope.Scope, _ uuid.UUID, p LinePatch) (PurchaseLineView, error) {
	f.linePatch = p
	if p.Decision != nil && *p.Decision == DecisionAccepted && p.WorkShare == nil {
		return PurchaseLineView{}, &DuplicateError{ItemID: ownerID}
	}
	return f.lineView, f.err
}
func (f *fakeUseCases) ReclassifyLine(context.Context, scope.Scope, uuid.UUID) (PurchaseLineView, error) {
	return f.lineView, f.err
}
func (f *fakeUseCases) BulkPurchases(_ context.Context, _ scope.Scope, _ int, b BulkInput) (BulkResult, error) {
	f.bulk = b
	return BulkResult{Changed: 2, Skipped: []uuid.UUID{spouseID}}, f.err
}
func (f *fakeUseCases) PurchasePrefs(context.Context, scope.Scope) ([]PurchasePref, error) {
	return []PurchasePref{{ID: uuid.New(), MerchantNorm: "hetzner", Action: "classify", Category: LineArbeitsmittel,
		WorkShare: ptr(dec("1")), AutoAccept: true}}, f.err
}
func (f *fakeUseCases) DeletePurchasePref(context.Context, scope.Scope, uuid.UUID) error {
	return f.err
}
func (f *fakeUseCases) InsurancesOverview(_ context.Context, _ scope.Scope, year int) (InsuranceOverview, error) {
	return InsuranceOverview{Year: year, Rows: f.insRows, Assessment: AssessJoint,
		Vorsorge: VorsorgeBreakdown{Basis: dec("4900"), Cap: dec("3800"), Deductible: dec("4900"), Absorbed: true}}, f.err
}
func (f *fakeUseCases) CreateInsurance(_ context.Context, _ scope.Scope, n NewInsurance) (InsuranceRow, error) {
	f.newIns = n
	return f.insRows[0], f.err
}
func (f *fakeUseCases) UpdateInsurance(_ context.Context, _ scope.Scope, _ uuid.UUID, year int, p InsurancePatch) (InsuranceRow, error) {
	f.insPatch, f.insYear = p, year
	return f.insRows[0], f.err
}
func (f *fakeUseCases) SetInsuranceYear(_ context.Context, _ scope.Scope, _ uuid.UUID, year int, in InsuranceYearInput) (InsuranceRow, error) {
	f.insYearIn, f.insYear = in, year
	return f.insRows[0], f.err
}
func (f *fakeUseCases) DeleteInsurance(context.Context, scope.Scope, uuid.UUID) error {
	f.calls = append(f.calls, "delete_insurance")
	return f.err
}

// testLineView is a hidden-receipt line: a private extraction of the spouse and a visible booking.
func testLineView() PurchaseLineView {
	p := Purchase{ID: uuid.New(), OwnerID: ownerID, Merchant: "Apple", MerchantNorm: "apple", PaidOn: day(2025, 3, 1),
		Currency: "EUR", PaymentChannel: "card", Status: PurchasePaid}
	l := PurchaseLine{ID: uuid.New(), OwnerID: ownerID, PurchaseID: p.ID, Description: "MacBook", AmountEUR: ptr(dec("2499")),
		Visibility: scope.Private, Decision: DecisionPending,
		Class: LineClass{Category: LineArbeitsmittel, Subcategory: "computer", Confidence: conf("0.8"), Classifier: "llm:x"}}
	lc := calcLine(p, l, false, paramsNear(2025))
	return PurchaseLineView{Purchase: p, Line: l, Calc: lc, Evidence: []EvidenceLink{
		{Kind: memberExtraction, ToID: uuid.New(), Role: roleReceipt, Hidden: true, OwnerName: "Oleg"},
		{Kind: memberTransaction, ToID: uuid.New(), Role: rolePayment, Title: "Apple · 2499", URL: "/money?tx=x"}}}
}

const origin = "https://lh.example.test"

var me = scope.Scope{UserID: ownerID, HouseholdID: uuid.New()}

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

func newHTTP(uc UseCases, s scope.Scope) http.Handler {
	mux := http.NewServeMux()
	mountViewsJSON(mux, httpx.Chain{withScope(s), httpx.CSRF(origin)}, uc, discard)
	return mux
}

func fakeUC() *fakeUseCases {
	s := sheetSnapshot()
	s.Year.Year = 2025
	s.Year.ID = uuid.New()
	eff := dec("300")
	deadline := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	return &fakeUseCases{snap: s,
		findings: []Finding{{ID: uuid.New(), OwnerID: ownerID, Visibility: scope.Household, RuleID: "R021", Severity: SevAction,
			Form: FormKAP, Effect: &eff, Deadline: &deadline, Status: FindingOpen,
			Params:    map[string]string{"person": "Vera", "loss_broker": "TR", "gain_broker": "IBKR", "loss_eur": "1140", "deadline": "2026-12-15"},
			Citations: []Citation{lawCite(srcEStG43a)}}},
		items: s.Items, lineView: testLineView()}
}

func do(t *testing.T, h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Origin", origin)
	req.Header.Set("X-Lifeholder-CSRF", "1")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestHTTPRoutes(t *testing.T) {
	uc := fakeUC()
	h := newHTTP(uc, me)
	cases := []struct {
		method, path, body string
		status             int
		contains           []string
	}{
		{"GET", "/api/tax/years", "", 200, []string{`"year":2026`, `"stored":false`, `"stored":true`}},
		{"PATCH", "/api/tax/years/2025", `{"assessment":"joint","with_advisor":true}`, 200, []string{`"year":2025`}},
		{"GET", "/api/tax/years/2025/overview", "", 200, []string{`"recommended":"joint"`, `"params_version"`, `"forms":[`,
			`"urgent":1`, `"effect_total":"300.00"`, `"suggested":1`}},
		{"PATCH", "/api/tax/years/2025/persons/" + ownerID.String(), `{"tax_class":"III","commute_km":11,"state":"","commute_mode":"pauschale"}`, 200, []string{`"is_me":true`, `"commute_mode":"auto"`}},
		{"POST", "/api/tax/years/2025/evaluate", "", 200, []string{`"created":2`}},
		{"GET", "/api/tax/years/2025/findings", "", 200, []string{`"title":"Vera: Verlustbescheinigung from TR by 15 Dec 2026"`, `"effect":"300.00"`, `"deadline":"2026-12-15"`, `"is_mine":true`}},
		{"PATCH", "/api/tax/findings/" + uuid.NewString(), `{"status":"dismissed"}`, 200, []string{`"rule_id":"de:R021"`}},
		{"GET", "/api/tax/years/2025/items", "", 200, []string{`"category":"wk.arbeitsmittel"`, `"form":"N"`, `"deductible":"49.50"`}},
		{"POST", "/api/tax/years/2025/items", `{"category":"35a.handwerker","description":"Maler","amount":"620","labour_amount":"400","paid_on":"2025-05-02"}`, 201, nil},
		{"PATCH", "/api/tax/items/" + uuid.NewString(), `{"status":"confirmed","deductible_share":"0.5"}`, 200, nil},
		{"GET", "/api/tax/years/2025/sheet", "", 200, []string{`"kz":"110"`, `"label":"Bruttoarbeitslohn (LStB Zeile 3)"`}},
		{"GET", "/api/tax/years/2025/params", "", 200, []string{`"key":"grundfreibetrag"`, `"value":"12096"`, `"kind":"advisor"`}},
		{"GET", "/api/tax/years/2019/params", "", 404, []string{`"code":"tax_year_unsupported"`}},
		{"POST", "/api/tax/years/2025/items", `{"category":"35a.handwerker","description":"x","amount":"abc"}`, 400, nil},
		{"PATCH", "/api/tax/findings/" + uuid.NewString(), `{"status":"resolved"}`, 400, nil},
		{"GET", "/api/tax/years/2025/purchases/backfill", "", 200, []string{`"lines_needing_llm":12`, `"llm_calls":1`,
			`"budget_left_today_usd":null`, `"sources":{`}},
		{"POST", "/api/tax/years/2025/purchases/backfill", `{"confirm":false}`, 400, nil},
		{"POST", "/api/tax/years/2025/purchases/backfill", `{"confirm":true}`, 202, []string{`"queued":true`, `"year":2025`}},
		{"GET", "/api/tax/years/2025/purchases?decision=pending&include_none=true&q=mac", "", 200, []string{
			`"category":"wk.arbeitsmittel"`, `"deductible_this_year_eur":"1249.50"`, `"method":"one_year"`, `"hidden":true`,
			`"owner_name":"Oleg"`, `"pauschbetrag_eur":"1230.00"`, `"state":"ready"`, `"work_share":"0.5000"`}},
		{"PATCH", "/api/tax/purchase-lines/" + uuid.NewString(), `{"decision":"accepted"}`, 409,
			[]string{`"code":"already_in_return"`, ownerID.String()}},
		{"PATCH", "/api/tax/purchase-lines/" + uuid.NewString(), `{"decision":"accepted","work_share":"0.5","share_to_household":true,"useful_life_months":60}`, 200,
			[]string{`"merchant":"Apple"`}},
		{"PATCH", "/api/tax/purchase-lines/" + uuid.NewString(), `{"work_share":"x"}`, 400, nil},
		{"POST", "/api/tax/purchase-lines/" + uuid.NewString() + "/reclassify", "", 200, nil},
		{"POST", "/api/tax/years/2025/purchases/bulk", `{"merchant_norm":"hetzner","action":"accept","remember":true,"work_share":"1"}`, 200,
			[]string{`"changed":2`, spouseID.String()}},
		{"POST", "/api/tax/years/2025/purchases/bulk", `{"merchant_norm":"x","action":"accept","work_share":"y"}`, 400, nil},
		{"GET", "/api/tax/purchase-prefs", "", 200, []string{`"merchant_norm":"hetzner"`, `"auto_accept":true`}},
		{"DELETE", "/api/tax/purchase-prefs/" + uuid.NewString(), "", 204, nil},
	}
	for _, c := range cases {
		rec := do(t, h, c.method, c.path, c.body)
		if rec.Code != c.status {
			t.Errorf("%s %s: %d %s", c.method, c.path, rec.Code, rec.Body)
			continue
		}
		for _, want := range c.contains {
			if !strings.Contains(rec.Body.String(), want) {
				t.Errorf("%s %s: body lacks %s:\n%s", c.method, c.path, want, rec.Body)
			}
		}
	}
	if uc.yearP.Assessment == nil || *uc.yearP.Assessment != ChoiceJoint || uc.yearP.WithAdvisor == nil || !*uc.yearP.WithAdvisor {
		t.Errorf("year patch %+v", uc.yearP)
	}
	if *uc.personP.TaxClass != "III" || !uc.personP.CommuteKm.Equal(dec("11")) || *uc.personP.State != "" ||
		uc.personP.CommuteMode == nil || *uc.personP.CommuteMode != CommutePauschale {
		t.Errorf("person patch %+v", uc.personP)
	}
	if uc.newItem.Category != CatHandwerker || !uc.newItem.LabourAmount.Equal(dec("400")) || uc.newItem.PaidOn == nil {
		t.Errorf("new item %+v", uc.newItem)
	}
	if !uc.purchaseF.IncludeNone || uc.purchaseF.Decision != "pending" || uc.purchaseF.Query != "mac" {
		t.Errorf("purchase filter %+v", uc.purchaseF)
	}
	if uc.linePatch.ShareToHousehold == nil || !*uc.linePatch.ShareToHousehold || *uc.linePatch.UsefulLifeMonths != 60 {
		t.Errorf("line patch %+v", uc.linePatch)
	}
	if !uc.bulk.Remember || uc.bulk.Action != "accept" || !uc.bulk.WorkShare.Equal(dec("1")) {
		t.Errorf("bulk %+v", uc.bulk)
	}
	if !uc.backfillStarted {
		t.Error("confirmed backfill was not started")
	}
	if *uc.itemP.Status != ItemConfirmed || !uc.itemP.DeductibleShare.Equal(dec("0.5")) || uc.status != FindingDismissed {
		t.Errorf("item patch %+v status %s", uc.itemP, uc.status)
	}
}

func TestHTTPExports(t *testing.T) {
	mux := http.NewServeMux()
	Mount(mux, httpx.Chain{withScope(me), httpx.CSRF(origin)}, fakeUC(), discard)
	h := http.Handler(mux)
	rec := do(t, h, "GET", "/api/tax/years/2025/sheet.csv", "")
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "text/csv; charset=utf-8" ||
		!strings.Contains(rec.Header().Get("Content-Disposition"), `filename="lifeholder-est-2025.csv"`) ||
		!strings.Contains(rec.Body.String(), "Anlage N;Vera;110") {
		t.Errorf("csv %d %v %s", rec.Code, rec.Header(), rec.Body)
	}
	rec = do(t, h, "GET", "/api/tax/years/2025/sheet.html", "")
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "text/html; charset=utf-8" ||
		!strings.Contains(rec.Body.String(), "Ausfüllhilfe Einkommensteuererklärung 2025") {
		t.Errorf("html %d %v", rec.Code, rec.Header())
	}
}

// The REST twin is retired (ADR 0006 §6): Mount serves the two sheet downloads and no other
// operation of api/tax.yaml, the registers' as little as the core's, so a register disabled with
// LIFEHOLDER_DISABLE has no REST path left either.
func TestMountServesOnlyTheDownloads(t *testing.T) {
	mux := http.NewServeMux()
	Mount(mux, httpx.Chain{withScope(me), httpx.CSRF(origin)}, fakeUC(), discard)
	spec, err := api.GetSwagger()
	if err != nil {
		t.Fatal(err)
	}
	args := strings.NewReplacer("{year}", "2025", "{id}", uuid.NewString(), "{userId}", ownerID.String(), "{kind}", "interview")
	ops := 0
	for path, item := range spec.Paths.Map() {
		for method := range item.Operations() {
			ops++
			rec := do(t, mux, method, "/api"+args.Replace(path), "")
			download := slices.Contains(SheetPaths, method+" /api"+path)
			switch {
			case download && rec.Code != http.StatusOK:
				t.Errorf("%s %s: %d, want the download", method, path, rec.Code)
			case !download && rec.Code != http.StatusNotFound:
				t.Errorf("%s %s: %d, want 404 (the REST twin is retired)", method, path, rec.Code)
			}
		}
	}
	if ops < 60 {
		t.Errorf("api/tax.yaml has %d operations, want the 65 it had", ops)
	}
}

func TestHTTPErrorsAndAuth(t *testing.T) {
	uc := fakeUC()
	uc.err = ErrForbidden
	rec := do(t, newHTTP(uc, me), "PATCH", "/api/tax/items/"+uuid.NewString(), `{"visibility":"private"}`)
	if rec.Code != 403 || !strings.Contains(rec.Body.String(), `"code":"not_owner"`) {
		t.Errorf("forbidden: %d %s", rec.Code, rec.Body)
	}
	uc.err = ErrNotAMember
	if rec = do(t, newHTTP(uc, me), "PATCH", "/api/tax/years/2025/persons/"+uuid.NewString(), `{}`); rec.Code != 422 {
		t.Errorf("not a member: %d", rec.Code)
	}
	if rec = do(t, newHTTP(fakeUC(), scope.Scope{}), "GET", "/api/tax/years", ""); rec.Code != 401 {
		t.Errorf("no scope: %d", rec.Code)
	}
	// Unsafe methods need the CSRF header.
	req := httptest.NewRequest("POST", "/api/tax/years/2025/evaluate", nil)
	req.Header.Set("Origin", origin)
	rec = httptest.NewRecorder()
	newHTTP(fakeUC(), me).ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("csrf: %d", rec.Code)
	}
	var p map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Errorf("problem body: %v", err)
	}
}

// A hidden evidence entry never carries the record's id, title or link (§9.11).
func TestEvidenceHiddenWithoutIDs(t *testing.T) {
	hidden := evidenceToAPI(EvidenceLink{ID: uuid.New(), Kind: memberExtraction, ToID: uuid.New(), Role: roleReceipt,
		Title: "Apple · 2499 EUR", URL: "/inbox/receipts?extraction=x", Hidden: true, OwnerName: "Anna"})
	b, err := json.Marshal(hidden)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"subject_id", `"id"`, "title", "url", "Apple"} {
		if strings.Contains(string(b), leak) {
			t.Errorf("hidden evidence leaks %s: %s", leak, b)
		}
	}
	shown := evidenceToAPI(EvidenceLink{ID: uuid.New(), Kind: "transaction", ToID: uuid.New(), Role: rolePayment, Title: "x", URL: "/money?tx=1"})
	if shown.SubjectId == nil || shown.Url == nil || shown.Hidden {
		t.Errorf("%+v", shown)
	}
}

func TestHTTPInsurances(t *testing.T) {
	uc := fakeUC()
	v := insView(InsKfz, "HUK-COBURG Autoversicherung", "488")
	est := dec("292.80")
	zero := decimal.Zero
	uc.insRows = []InsuranceRow{{InsuranceView: v, Candidates: []string{InsKfz, InsReise}, Pool: PoolSonstige, Kz: "502",
		FormLine: "Vorsorgeaufwand Z.46 · Kz 502", Explain: ExplainKfzPart, Estimate: &est, Effect: &zero,
		Missing: []string{MissingKfzSplit}, Evidence: []EvidenceLink{{Kind: "mail_extraction", Role: roleInvoice, Hidden: true,
			OwnerName: "Oleg", ToID: uuid.New()}}}}
	h := newHTTP(uc, me)
	cases := []struct {
		method, path, body string
		status             int
		contains           []string
	}{
		{"GET", "/api/tax/years/2025/insurances", "", 200, []string{`"ins_type":"kfz"`, `"pool":"sonstige"`, `"effect_eur":"0.00"`,
			`"estimate_eur":"292.80"`, `"missing":["kfz_split"]`, `"absorbed":true`, `"cap_eur":"3800.00"`, `"hidden":true`,
			`"amount_source":"bookings"`, `"form_line":"Vorsorgeaufwand Z.46 · Kz 502"`}},
		{"POST", "/api/tax/insurances", `{"name":"HUK-COBURG","insurer":"HUK-COBURG","ins_type":"kfz","year":2025,"manual_eur":"488","splits":{"kfz_haftpflicht_share":"0.55"}}`,
			201, nil},
		{"POST", "/api/tax/insurances", `{"name":"x","insurer":"y","ins_type":"kfz","manual_eur":"abc"}`, 400, nil},
		{"PATCH", "/api/tax/insurances/" + v.ID.String() + "?year=2025", `{"splits":{"kfz_haftpflicht_share":"0.6"},"status":"confirmed"}`, 200, nil},
		{"PATCH", "/api/tax/insurances/" + v.ID.String(), `{"status":"confirmed"}`, 400, nil},
		{"PUT", "/api/tax/insurances/" + v.ID.String() + "/years/2025", `{"certified_eur":"700.00","manual_eur":null}`, 200, nil},
		{"DELETE", "/api/tax/insurances/" + v.ID.String(), "", 204, nil},
	}
	for _, c := range cases {
		rec := do(t, h, c.method, c.path, c.body)
		if rec.Code != c.status {
			t.Fatalf("%s %s: %d %s", c.method, c.path, rec.Code, rec.Body)
		}
		for _, s := range c.contains {
			if !strings.Contains(rec.Body.String(), s) {
				t.Errorf("%s %s: missing %s in %s", c.method, c.path, s, rec.Body)
			}
		}
	}
	if uc.newIns.Type != InsKfz || uc.newIns.Year != 2025 || !uc.newIns.Splits.KfzHaftpflicht.Equal(dec("0.55")) ||
		!uc.newIns.ManualEUR.Equal(dec("488")) {
		t.Errorf("create %+v", uc.newIns)
	}
	if uc.insPatch.Status == nil || *uc.insPatch.Status != InsuranceConfirmed || !uc.insPatch.Splits.KfzHaftpflicht.Equal(dec("0.6")) {
		t.Errorf("patch %+v", uc.insPatch)
	}
	if uc.insYearIn.ManualEUR != nil || !uc.insYearIn.CertifiedEUR.Equal(dec("700")) {
		t.Errorf("put %+v", uc.insYearIn)
	}
	uc.err = ErrDetectedInsurance
	if rec := do(t, h, "DELETE", "/api/tax/insurances/"+v.ID.String(), ""); rec.Code != 409 ||
		!strings.Contains(rec.Body.String(), "detected_insurance") {
		t.Fatalf("delete detected: %d %s", rec.Code, rec.Body)
	}
}

// Resolver titles carry an ISO date and a two-decimal amount; the API sends them apart for the UI
// to format («699,00 €»), and leaves a title without them as it is.
func TestSplitRefTitle(t *testing.T) {
	for in, want := range map[string]refTitle{
		"Shop · 699.00 EUR":               {Name: "Shop", Amount: "699.00", Currency: "EUR"},
		"2025-03-01 · Payee · -74.95 EUR": {Name: "Payee", Date: ptr(time.Date(2025, 3, 1, 0, 0, 0, 0, time.UTC)), Amount: "-74.95", Currency: "EUR"},
		"14149.20 USD":                    {Amount: "14149.20", Currency: "USD"},
		"Rechnung Nr. 12":                 {Name: "Rechnung Nr. 12"},
		"Shop · 12 Monate":                {Name: "Shop · 12 Monate"},
		"Rechnung · 2024 ABC":             {Name: "Rechnung · 2024 ABC"},
		"Version · 2.0 ABC":               {Name: "Version · 2.0 ABC"},
	} {
		got := splitRefTitle(in)
		if got.Name != want.Name || got.Amount != want.Amount || got.Currency != want.Currency ||
			(got.Date == nil) != (want.Date == nil) || (got.Date != nil && !got.Date.Equal(*want.Date)) {
			t.Errorf("splitRefTitle(%q) = %+v, want %+v", in, got, want)
		}
	}
}

// TestFindingMine: is_mine of a household finding follows its person, never which spouse's
// evaluation stored it first, so both spouses get the same answer whatever the timing.
func TestFindingMine(t *testing.T) {
	anna, boris := uuid.New(), uuid.New()
	for _, tc := range []struct {
		name  string
		f     Finding
		anna  bool
		boris bool
	}{
		{"private, Anna's", Finding{OwnerID: anna, Visibility: scope.Private}, true, false},
		{"household about Anna, stored by Boris", Finding{OwnerID: boris, Visibility: scope.Household, PersonUserID: &anna}, true, false},
		{"household about Anna, stored by Anna", Finding{OwnerID: anna, Visibility: scope.Household, PersonUserID: &anna}, true, false},
		{"household about Boris, stored by Anna", Finding{OwnerID: anna, Visibility: scope.Household, PersonUserID: &boris}, false, true},
		{"household joint, stored by Anna", Finding{OwnerID: anna, Visibility: scope.Household}, true, true},
		{"household joint, stored by Boris", Finding{OwnerID: boris, Visibility: scope.Household}, true, true},
	} {
		if got := tc.f.Mine(anna); got != tc.anna {
			t.Errorf("%s: Mine(Anna) = %v", tc.name, got)
		}
		if got := tc.f.Mine(boris); got != tc.boris {
			t.Errorf("%s: Mine(Boris) = %v", tc.name, got)
		}
	}
}
