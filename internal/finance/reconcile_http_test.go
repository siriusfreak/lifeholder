package finance

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The new endpoints over the real service: reconcile, a locked booking answers 409 «locked»,
// search with totals, the CSV export, a bulk edit and its undo, saved views.
func TestReconcileViewsHTTP(t *testing.T) {
	f := newFixture(t)
	A := f.hh.A
	a := f.account(t, A, "DE89370400440532013000", scope.Private)
	f.ingest(t, A, a, raw("2026-11-03", "-80.00", "IKEA", "Regal"), raw("2026-11-04", "1314.56", "Gehalt", "Gehalt"))
	srv := NewServer(f.svc, nil, f.clock.Now)
	srv.recon, srv.views, srv.bulk = NewReconcileService(f.svc, nil), f.svc, f.svc
	mux := http.NewServeMux()
	Mount(mux, httpx.Chain{withScope(A)}, srv, discard)
	do := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	rec := do("GET", "/api/finance/accounts/"+a.ID.String()+"/reconcile", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"computed":{"amount":"1234.56"`) {
		t.Fatalf("suggest %d %s", rec.Code, rec.Body)
	}
	rec = do("POST", "/api/finance/reconciliations", `{"account_id":"`+a.ID.String()+`","as_of":"2026-11-05","statement_balance":"1.234,56"}`)
	if rec.Code != 201 || !strings.Contains(rec.Body.String(), `"status":"matched"`) {
		t.Fatalf("reconcile %d %s", rec.Code, rec.Body)
	}
	ikea := f.find(t, A, a.ID, "-80.00")
	rec = do("PATCH", "/api/finance/transactions/"+ikea.ID.String(), `{"category":"housing.furnishing"}`)
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), `"code":"locked"`) {
		t.Fatalf("locked patch %d %s", rec.Code, rec.Body)
	}
	rec = do("GET", "/api/finance/transactions/"+ikea.ID.String()+"/lock", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"locked":true`) {
		t.Fatalf("lock %d %s", rec.Code, rec.Body)
	}
	rec = do("POST", "/api/finance/transactions/"+ikea.ID.String()+"/unlock", `{"reason":"falsche Kategorie"}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"reason":"falsche Kategorie"`) {
		t.Fatalf("unlock %d %s", rec.Code, rec.Body)
	}
	if rec = do("GET", "/api/finance/reconciliations?account_id="+a.ID.String(), ""); rec.Code != 200 {
		t.Fatalf("list %d %s", rec.Code, rec.Body)
	}

	rec = do("POST", "/api/finance/transactions/search", `{"filter":{"direction":"out","counterparty":"ikea"}}`)
	var sr struct {
		Items  []map[string]any `json:"items"`
		Totals map[string]any   `json:"totals"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &sr) != nil || len(sr.Items) != 1 || sr.Totals["sum"] != "-80.00" {
		t.Fatalf("search %d %s", rec.Code, rec.Body)
	}
	if rec = do("POST", "/api/finance/transactions/search", `{"filter":{"direction":"sideways"}}`); rec.Code != 400 {
		t.Fatalf("bad filter %d", rec.Code)
	}
	rec = do("POST", "/api/finance/transactions/export", `{"filter":{"from":"2026-11-01"},"name":"November"}`)
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/csv") ||
		!strings.Contains(rec.Header().Get("Content-Disposition"), "lifeholder-November-") || !strings.Contains(rec.Body.String(), "1314,56") {
		t.Fatalf("export %d %v %s", rec.Code, rec.Header(), rec.Body)
	}

	rec = do("POST", "/api/finance/transactions/bulk", `{"ids":["`+ikea.ID.String()+`"],"op":{"kind":"set_category","category":"housing.furnishing"}}`)
	var br struct {
		RunID   string `json:"run_id"`
		Changed int    `json:"changed"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &br) != nil || br.Changed != 1 {
		t.Fatalf("bulk %d %s", rec.Code, rec.Body)
	}
	if rec = do("POST", "/api/finance/bulk-runs/"+br.RunID+"/undo", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"changed":1`) {
		t.Fatalf("undo %d %s", rec.Code, rec.Body)
	}
	if rec = do("GET", "/api/finance/bulk-runs", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"undone_at"`) {
		t.Fatalf("runs %d %s", rec.Code, rec.Body)
	}

	rec = do("POST", "/api/finance/views", `{"module":"bookings","name":"IKEA","filter":{"counterparty":"ikea"},"pinned":true}`)
	var view struct {
		ID string `json:"id"`
	}
	if rec.Code != 201 || json.Unmarshal(rec.Body.Bytes(), &view) != nil {
		t.Fatalf("create view %d %s", rec.Code, rec.Body)
	}
	if rec = do("GET", "/api/finance/views?pinned=true", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"name":"IKEA"`) {
		t.Fatalf("views %d %s", rec.Code, rec.Body)
	}
	if rec = do("PATCH", "/api/finance/views/"+view.ID, `{"pinned":false}`); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"pinned":false`) {
		t.Fatalf("patch view %d %s", rec.Code, rec.Body)
	}
	if rec = do("DELETE", "/api/finance/views/"+view.ID, ""); rec.Code != 204 {
		t.Fatalf("delete view %d", rec.Code)
	}
}

func TestParseStatementBalance(t *testing.T) {
	for in, want := range map[string]string{"1.234,56": "1234.56", "1,234.56": "1234.56", "1234,5": "1234.5",
		"-12.50": "-12.5", "1 000": "1000", "7": "7"} {
		got, err := parseStatementBalance(in)
		if err != nil || got.String() != want {
			t.Errorf("%q: %s %v", in, got, err)
		}
	}
	if _, err := parseStatementBalance("abc"); err == nil {
		t.Error("abc parsed")
	}
}
