package tax

import (
	"testing"

	"github.com/google/uuid"

	pv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxpurchases/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxpurchases/v1/taxpurchasesv1connect"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// lifeholder.taxpurchases.v1.PurchaseService against /api/tax/years/{year}/purchases and
// /api/tax/purchase-lines|purchase-prefs (contract_test.go has the fixture).
func TestContractPurchaseService(t *testing.T) {
	f := newContractFixture(t)
	f.seed()
	a, b := f.a, f.b
	// Twin cables of two merchants for the bulk changes.
	for _, m := range []string{"Kabelwerk Muster A", "Kabelwerk Muster B"} {
		seedPurchase(t, f.db, a, purchaseSpec{vis: scope.Private, merchant: m, paid: day(2025, 7, 1),
			members: []PurchaseMember{{SubjectKind: memberTransaction, SubjectID: uuid.New(), Role: rolePayment}},
			lines:   []lineSpec{{desc: "HDMI Kabel", amount: "12.90", cat: LineArbeitsmittel, sub: "peripheral", conf: "0.9"}}})
	}
	lines := func(v any) map[string]map[string]any {
		out := map[string]map[string]any{}
		for _, g := range list(obj(v)["groups"]) {
			for _, l := range list(obj(g)["lines"]) {
				out[obj(l)["description"].(string)+"|"+obj(l)["merchant"].(string)] = obj(l)
			}
		}
		return out
	}
	purchases := func(target string, fields map[string]any) any {
		return f.same("ListTaxPurchases "+target, f.op("GET", target, "", taxpurchasesv1connect.PurchaseServiceListTaxPurchasesProcedure,
			&pv1.ListTaxPurchasesRequest{}, &pv1.ListTaxPurchasesResponse{}, fields), "overview")
	}
	var annas map[string]map[string]any
	for _, as := range f.spouses() {
		f.as(as.sc)
		for _, y := range []int{2025, 2026} {
			all := purchases("/api/tax/years/"+itoa(y)+"/purchases?decision=all&include_none=true",
				map[string]any{"year": y, "decision": "all", "include_none": true})
			purchases("/api/tax/years/"+itoa(y)+"/purchases", map[string]any{"year": y})
			if y == 2025 {
				ls := lines(all)
				if as.sc == a {
					annas = ls
					if ls["Apple MacBook Air 13 M4|Amazon"] == nil || ls["Fachbuch Steuerrecht|Buchhandlung Muster"] != nil {
						t.Fatalf("Anna's register %v", ls)
					}
				} else if ls["Apple MacBook Air 13 M4|Amazon"] != nil || ls["Fachbuch Steuerrecht|Buchhandlung Muster"] == nil {
					t.Fatalf("Boris's register %v", ls)
				}
			}
			f.same("GetTaxPurchaseBackfill", f.op("GET", "/api/tax/years/"+itoa(y)+"/purchases/backfill", "",
				taxpurchasesv1connect.PurchaseServiceGetTaxPurchaseBackfillProcedure, &pv1.GetTaxPurchaseBackfillRequest{},
				&pv1.GetTaxPurchaseBackfillResponse{}, map[string]any{"year": y}), "estimate")
		}
		// Filters: a category, a merchant, a search, the person, a confidence.
		purchases("/api/tax/years/2025/purchases?decision=pending&category=wk.arbeitsmittel",
			map[string]any{"year": 2025, "decision": "pending", "category": "wk.arbeitsmittel"})
		purchases("/api/tax/years/2025/purchases?decision=all&merchant=amazon&q=mac",
			map[string]any{"year": 2025, "decision": "all", "merchant": "amazon", "q": "mac"})
		purchases("/api/tax/years/2025/purchases?decision=all&person="+as.sc.UserID.String()+"&min_confidence=0.7",
			map[string]any{"year": 2025, "decision": "all", "person": as.sc.UserID.String(), "min_confidence": 0.7})
		f.same("StartTaxPurchaseBackfill", f.op("POST", "/api/tax/years/2025/purchases/backfill", `{"confirm":true}`,
			taxpurchasesv1connect.PurchaseServiceStartTaxPurchaseBackfillProcedure, &pv1.StartTaxPurchaseBackfillRequest{},
			&pv1.StartTaxPurchaseBackfillResponse{}, map[string]any{"year": 2025}), "started")
		f.fails("StartTaxPurchaseBackfill unconfirmed", "bad_request", f.op("POST", "/api/tax/years/2025/purchases/backfill",
			`{"confirm":false}`, taxpurchasesv1connect.PurchaseServiceStartTaxPurchaseBackfillProcedure,
			&pv1.StartTaxPurchaseBackfillRequest{}, &pv1.StartTaxPurchaseBackfillResponse{}, map[string]any{"year": 2025}))
	}
	mac := annas["Apple MacBook Air 13 M4|Amazon"]["id"].(string)
	cable := annas["USB-C Kabel|Amazon"]["id"].(string)
	monitor := annas["Monitor 27 Zoll|Muster Elektronik GmbH"]["id"].(string)
	normA := annas["HDMI Kabel|Kabelwerk Muster A"]["merchant_norm"].(string)
	normB := annas["HDMI Kabel|Kabelwerk Muster B"]["merchant_norm"].(string)

	// A line decision and a reclassification, each twice alike.
	f.as(a)
	line := func(id, body string) rpcOp {
		return f.op("PATCH", "/api/tax/purchase-lines/"+id, body, taxpurchasesv1connect.PurchaseServiceUpdateTaxPurchaseLineProcedure,
			&pv1.UpdateTaxPurchaseLineRequest{}, &pv1.UpdateTaxPurchaseLineResponse{}, map[string]any{"id": id})
	}
	f.same("UpdateTaxPurchaseLine", line(mac, `{"decision":"accepted","subcategory":"computer","work_share":"0.5"}`), "line")
	f.same("UpdateTaxPurchaseLine depreciation", line(mac, `{"depreciation":"linear","useful_life_months":36}`), "line")
	f.same("ReclassifyTaxPurchaseLine", f.op("POST", "/api/tax/purchase-lines/"+cable+"/reclassify", "",
		taxpurchasesv1connect.PurchaseServiceReclassifyTaxPurchaseLineProcedure, &pv1.ReclassifyTaxPurchaseLineRequest{},
		&pv1.ReclassifyTaxPurchaseLineResponse{}, map[string]any{"id": cable}), "line")
	f.fails("UpdateTaxPurchaseLine bad share", "bad_request", line(monitor, `{"work_share":"3"}`))
	// Boris: Anna's private lines are not there for him; the household monitor is.
	f.as(b)
	f.fails("UpdateTaxPurchaseLine of Anna's private", "not_found", line(mac, `{"decision":"rejected"}`))
	f.fails("ReclassifyTaxPurchaseLine of Anna's private", "not_found", f.op("POST", "/api/tax/purchase-lines/"+mac+"/reclassify", "",
		taxpurchasesv1connect.PurchaseServiceReclassifyTaxPurchaseLineProcedure, &pv1.ReclassifyTaxPurchaseLineRequest{},
		&pv1.ReclassifyTaxPurchaseLineResponse{}, map[string]any{"id": mac}))
	f.same("UpdateTaxPurchaseLine household", line(monitor, `{"decision":"rejected"}`), "line")

	// Bulk: the same change on twin merchants, one through each API; remembering them makes
	// merchant preferences.
	f.as(a)
	bulk := f.op("POST", "/api/tax/years/2025/purchases/bulk", `{"merchant_norm":"`+normA+`","action":"ignore_merchant","remember":true}`,
		taxpurchasesv1connect.PurchaseServiceBulkTaxPurchasesProcedure, &pv1.BulkTaxPurchasesRequest{}, &pv1.BulkTaxPurchasesResponse{}, nil)
	res := obj(f.same("BulkTaxPurchases", f.twin(bulk, `{"merchant_norm":"`+normB+`","action":"ignore_merchant","remember":true}`,
		map[string]any{"year": 2025}), "result"))
	if res["changed"] != float64(1) {
		t.Errorf("bulk changed %v", res)
	}
	f.fails("BulkTaxPurchases bad action", "bad_request", f.op("POST", "/api/tax/years/2025/purchases/bulk",
		`{"merchant_norm":"`+normA+`","action":"accept","work_share":"2"}`, taxpurchasesv1connect.PurchaseServiceBulkTaxPurchasesProcedure,
		&pv1.BulkTaxPurchasesRequest{}, &pv1.BulkTaxPurchasesResponse{}, map[string]any{"year": 2025}))
	prefs := list(f.same("ListTaxPurchasePrefs", f.op("GET", "/api/tax/purchase-prefs", "", taxpurchasesv1connect.PurchaseServiceListTaxPurchasePrefsProcedure,
		&pv1.ListTaxPurchasePrefsRequest{}, &pv1.ListTaxPurchasePrefsResponse{}, nil), "prefs"))
	if len(prefs) != 2 {
		t.Fatalf("prefs %v", prefs)
	}
	f.as(b)
	f.same("ListTaxPurchasePrefs", f.op("GET", "/api/tax/purchase-prefs", "", taxpurchasesv1connect.PurchaseServiceListTaxPurchasePrefsProcedure,
		&pv1.ListTaxPurchasePrefsRequest{}, &pv1.ListTaxPurchasePrefsResponse{}, nil), "prefs")
	p1, p2 := obj(prefs[0])["id"].(string), obj(prefs[1])["id"].(string)
	del := func(id string) rpcOp {
		return f.op("DELETE", "/api/tax/purchase-prefs/"+id, "", taxpurchasesv1connect.PurchaseServiceDeleteTaxPurchasePrefProcedure,
			&pv1.DeleteTaxPurchasePrefRequest{}, &pv1.DeleteTaxPurchasePrefResponse{}, map[string]any{"id": id})
	}
	f.fails("DeleteTaxPurchasePref of Anna's", "not_found", del(p1))
	f.as(a)
	f.same("DeleteTaxPurchasePref", f.twin(del(p1), "", map[string]any{"id": p2}), "")
	f.fails("DeleteTaxPurchasePref gone", "not_found", del(p1))
}
