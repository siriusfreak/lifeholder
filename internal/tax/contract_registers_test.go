package tax

import (
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	bv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxbescheid/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxbescheid/v1/taxbescheidv1connect"
	ev1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxextras/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxextras/v1/taxextrasv1connect"
	iv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxinsurance/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxinsurance/v1/taxinsurancev1connect"
	wv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxworkroom/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxworkroom/v1/taxworkroomv1connect"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
)

// The smaller registers' services (contract_test.go has the fixture): taxinsurance.v1
// InsuranceService, taxextras.v1 NebenkostenService and MedicalService, taxbescheid.v1
// NoticeService and taxworkroom.v1 ArbeitszimmerService.

func TestContractInsuranceService(t *testing.T) {
	f := newContractFixture(t)
	f.seed()
	a, b := f.a, f.b
	overview := func(y int) rpcOp {
		return f.op("GET", "/api/tax/years/"+itoa(y)+"/insurances", "", taxinsurancev1connect.InsuranceServiceListTaxInsurancesProcedure,
			&iv1.ListTaxInsurancesRequest{}, &iv1.ListTaxInsurancesResponse{}, map[string]any{"year": y})
	}
	ids := map[string]string{}
	for _, as := range f.spouses() {
		f.as(as.sc)
		for _, y := range []int{2025, 2026} {
			ov := obj(f.same("ListTaxInsurances "+itoa(y), overview(y), "overview"))
			for _, x := range list(ov["insurances"]) {
				ids[as.name+"|"+obj(x)["name"].(string)] = obj(x)["id"].(string)
			}
		}
	}
	annas, boris := ids["Anna|Privathaftpflicht"], ids["Boris|Unfallversicherung"]
	if annas == "" || boris == "" || ids["Boris|Privathaftpflicht"] != "" || ids["Anna|Unfallversicherung"] == "" {
		t.Fatalf("policies %v", ids)
	}
	// Twins created through each API, alike but for their ids.
	for _, as := range f.spouses() {
		f.as(as.sc)
		f.same("CreateTaxInsurance", f.op("POST", "/api/tax/insurances", `{"name":"Rechtsschutz","insurer":"Muster Rechtsschutz AG",
			"ins_type":"rechtsschutz","contract_start":"2024-01-01","year":2025,"manual_eur":"240.00","splits":{"rechtsschutz_work_share":"0.4"},
			"visibility":"private"}`, taxinsurancev1connect.InsuranceServiceCreateTaxInsuranceProcedure, &iv1.CreateTaxInsuranceRequest{},
			&iv1.CreateTaxInsuranceResponse{}, nil), "insurance", "id", "item_id", "effect_eur")
	}
	f.as(a)
	f.same("UpdateTaxInsurance", f.op("PATCH", "/api/tax/insurances/"+annas+"?year=2025", `{"name":"Privathaftpflicht Familie",
		"status":"confirmed","visibility":"household"}`, taxinsurancev1connect.InsuranceServiceUpdateTaxInsuranceProcedure,
		&iv1.UpdateTaxInsuranceRequest{}, &iv1.UpdateTaxInsuranceResponse{}, map[string]any{"id": annas, "year": 2025}), "insurance")
	f.same("SetTaxInsuranceYear", f.op("PUT", "/api/tax/insurances/"+annas+"/years/2025", `{"manual_eur":"91.20","certified_eur":"88.00"}`,
		taxinsurancev1connect.InsuranceServiceSetTaxInsuranceYearProcedure, &iv1.SetTaxInsuranceYearRequest{},
		&iv1.SetTaxInsuranceYearResponse{}, map[string]any{"id": annas, "year": 2025}), "insurance")
	// Boris sees the policy Anna shared, may not change who sees it, and reaches none of her
	// private ones.
	f.as(b)
	f.same("ListTaxInsurances shared", overview(2025), "overview")
	f.fails("UpdateTaxInsurance visibility of Anna's", "not_owner", f.op("PATCH", "/api/tax/insurances/"+annas+"?year=2025",
		`{"visibility":"private"}`, taxinsurancev1connect.InsuranceServiceUpdateTaxInsuranceProcedure, &iv1.UpdateTaxInsuranceRequest{},
		&iv1.UpdateTaxInsuranceResponse{}, map[string]any{"id": annas, "year": 2025}))
	var twins []string
	for _, x := range list(obj(f.rest("GET", "/api/tax/years/2025/insurances", ""))["insurances"]) {
		if obj(x)["name"] == "Rechtsschutz" {
			twins = append(twins, obj(x)["id"].(string))
		}
	}
	if len(twins) != 2 {
		t.Fatalf("Boris's Rechtsschutz twins %v", twins)
	}
	del := func(id string) rpcOp {
		return f.op("DELETE", "/api/tax/insurances/"+id, "", taxinsurancev1connect.InsuranceServiceDeleteTaxInsuranceProcedure,
			&iv1.DeleteTaxInsuranceRequest{}, &iv1.DeleteTaxInsuranceResponse{}, map[string]any{"id": id})
	}
	f.as(a)
	f.fails("SetTaxInsuranceYear of Boris's private", "not_found", f.op("PUT", "/api/tax/insurances/"+twins[0]+"/years/2025",
		`{"manual_eur":"1"}`, taxinsurancev1connect.InsuranceServiceSetTaxInsuranceYearProcedure, &iv1.SetTaxInsuranceYearRequest{},
		&iv1.SetTaxInsuranceYearResponse{}, map[string]any{"id": twins[0], "year": 2025}))
	f.fails("DeleteTaxInsurance of Boris's private", "not_found", del(twins[0]))
	// Boris deletes his twins, one through each API.
	f.as(b)
	f.same("DeleteTaxInsurance", f.twin(del(twins[0]), "", map[string]any{"id": twins[1]}), "")
	f.fails("DeleteTaxInsurance gone", "not_found", del(twins[0]))
	_ = boris
	f.same("ListTaxInsurances after", overview(2025), "overview")
}

func TestContractNebenkostenAndMedical(t *testing.T) {
	f := newContractFixture(t)
	f.seed()
	a, b := f.a, f.b
	nkList := func() rpcOp {
		return f.op("GET", "/api/tax/nebenkosten", "", taxextrasv1connect.NebenkostenServiceListTaxNebenkostenProcedure,
			&ev1.ListTaxNebenkostenRequest{}, &ev1.ListTaxNebenkostenResponse{}, nil)
	}
	var annas, boris string
	for _, as := range f.spouses() {
		f.as(as.sc)
		sts := list(obj(f.same("ListTaxNebenkosten", nkList(), "list"))["statements"])
		f.same("RefreshTaxNebenkosten", f.op("POST", "/api/tax/nebenkosten/refresh", "", taxextrasv1connect.NebenkostenServiceRefreshTaxNebenkostenProcedure,
			&ev1.RefreshTaxNebenkostenRequest{}, &ev1.RefreshTaxNebenkostenResponse{}, nil), "list")
		for _, x := range sts {
			m := obj(x)
			switch {
			case m["is_mine"] == true && as.sc == a:
				annas = m["id"].(string)
			case m["is_mine"] == true && as.sc == b:
				boris = m["id"].(string)
			}
		}
		if as.sc == b && len(sts) != 2 {
			t.Errorf("Boris sees %d statements, want his own and Anna's shared", len(sts))
		}
	}
	if annas == "" || boris == "" {
		t.Fatalf("statements %q %q", annas, boris)
	}
	f.as(a)
	upd := func(id, body string) rpcOp {
		return f.op("PATCH", "/api/tax/nebenkosten/"+id, body, taxextrasv1connect.NebenkostenServiceUpdateTaxNebenkostenProcedure,
			&ev1.UpdateTaxNebenkostenRequest{}, &ev1.UpdateTaxNebenkostenResponse{}, map[string]any{"id": id})
	}
	letter := func(id string) rpcOp {
		return f.op("GET", "/api/tax/nebenkosten/"+id+"/letter", "", taxextrasv1connect.NebenkostenServiceGetTaxNebenkostenLetterProcedure,
			&ev1.GetTaxNebenkostenLetterRequest{}, &ev1.GetTaxNebenkostenLetterResponse{}, map[string]any{"id": id})
	}
	f.same("UpdateTaxNebenkosten", upd(annas, `{"received_on":"2026-03-20"}`), "statement")
	f.same("UpdateTaxNebenkosten clear", upd(annas, `{"clear_received":true,"allocation":"abrechnung"}`), "statement")
	f.same("GetTaxNebenkostenLetter", letter(annas), "letter")
	f.fails("UpdateTaxNebenkosten of Boris's private", "not_found", upd(boris, `{"received_on":"2026-04-03"}`))
	f.fails("GetTaxNebenkostenLetter of Boris's private", "not_found", letter(boris))
	f.as(b)
	f.same("GetTaxNebenkostenLetter", letter(boris), "letter")
	f.same("UpdateTaxNebenkosten", upd(boris, `{"allocation":"vorauszahlung"}`), "statement")

	// Medical: the overview of both, the share of a person's costs, care entries.
	medical := func(y int) rpcOp {
		return f.op("GET", "/api/tax/years/"+itoa(y)+"/medical", "", taxextrasv1connect.MedicalServiceGetTaxMedicalProcedure,
			&ev1.GetTaxMedicalRequest{}, &ev1.GetTaxMedicalResponse{}, map[string]any{"year": y})
	}
	var borisCare string
	for _, as := range f.spouses() {
		f.as(as.sc)
		for _, y := range []int{2025, 2026} {
			ov := obj(f.same("GetTaxMedical "+itoa(y), medical(y), "overview"))
			for _, c := range list(ov["care"]) {
				if as.sc == b && y == 2025 {
					borisCare = obj(c)["id"].(string)
				}
			}
		}
	}
	if borisCare == "" {
		t.Fatal("no care entry of Boris")
	}
	share := func(person string, on bool) rpcOp {
		body := `{"person_user_id":"` + person + `","share":` + map[bool]string{true: "true", false: "false"}[on] + `}`
		return f.op("PUT", "/api/tax/years/2025/medical/share", body, taxextrasv1connect.MedicalServiceShareTaxMedicalProcedure,
			&ev1.ShareTaxMedicalRequest{}, &ev1.ShareTaxMedicalResponse{}, map[string]any{"year": 2025})
	}
	f.as(b)
	f.same("ShareTaxMedical", share(b.UserID.String(), true), "overview")
	f.same("ShareTaxMedical off", share(b.UserID.String(), false), "overview")
	care := `{"cared_name":"Mutter","pflegegrad":4,"helpless":true,"carers":2,"at_home":true,"unpaid":true,"shared":true}`
	for _, as := range f.spouses() {
		f.as(as.sc)
		f.same("CreateTaxCare", f.op("POST", "/api/tax/years/2025/care", care, taxextrasv1connect.MedicalServiceCreateTaxCareProcedure,
			&ev1.CreateTaxCareRequest{}, &ev1.CreateTaxCareResponse{}, map[string]any{"year": 2025}), "entry", "id")
	}
	updCare := func(id string) rpcOp {
		return f.op("PUT", "/api/tax/care/"+id, `{"cared_name":"Vater","pflegegrad":5,"helpless":true,"carers":1,"at_home":true,
			"unpaid":true,"shared":false}`, taxextrasv1connect.MedicalServiceUpdateTaxCareProcedure, &ev1.UpdateTaxCareRequest{},
			&ev1.UpdateTaxCareResponse{}, map[string]any{"id": id})
	}
	delCare := func(id string) rpcOp {
		return f.op("DELETE", "/api/tax/care/"+id, "", taxextrasv1connect.MedicalServiceDeleteTaxCareProcedure,
			&ev1.DeleteTaxCareRequest{}, &ev1.DeleteTaxCareResponse{}, map[string]any{"id": id})
	}
	f.as(a)
	f.fails("UpdateTaxCare of Boris's", "not_found", updCare(borisCare))
	f.fails("DeleteTaxCare of Boris's", "not_found", delCare(borisCare))
	f.as(b)
	f.same("UpdateTaxCare", updCare(borisCare), "entry")
	var twins []string
	for _, c := range list(obj(f.rest("GET", "/api/tax/years/2025/medical", ""))["care"]) {
		if obj(c)["cared_name"] == "Mutter" {
			twins = append(twins, obj(c)["id"].(string))
		}
	}
	if len(twins) < 1 {
		t.Fatalf("care twins %v", twins)
	}
	f.same("DeleteTaxCare", f.twin(delCare(twins[0]), "", map[string]any{"id": borisCare}), "")
	f.fails("DeleteTaxCare gone", "not_found", delCare(twins[0]))
	for _, as := range f.spouses() {
		f.as(as.sc)
		f.same("GetTaxMedical after", medical(2025), "overview")
	}
}

func TestContractNoticeService(t *testing.T) {
	f := newContractFixture(t)
	f.seed()
	a, b := f.a, f.b
	notices := func(y int) rpcOp {
		return f.op("GET", "/api/tax/years/"+itoa(y)+"/notices", "", taxbescheidv1connect.NoticeServiceListTaxNoticesProcedure,
			&bv1.ListTaxNoticesRequest{}, &bv1.ListTaxNoticesResponse{}, map[string]any{"year": y})
	}
	var annas string
	for _, as := range f.spouses() {
		f.as(as.sc)
		for _, y := range []int{2025, 2026} {
			ns := list(obj(f.same("ListTaxNotices "+itoa(y), notices(y), "list"))["notices"])
			if as.sc == a && y == 2025 && len(ns) == 1 {
				annas = obj(ns[0])["id"].(string)
			}
			if as.sc == b && len(ns) != 0 {
				t.Errorf("Boris sees Anna's private notice: %v", ns)
			}
		}
		f.same("RefreshTaxNotices", f.op("POST", "/api/tax/notices/refresh", "", taxbescheidv1connect.NoticeServiceRefreshTaxNoticesProcedure,
			&bv1.RefreshTaxNoticesRequest{}, &bv1.RefreshTaxNoticesResponse{}, nil), "refresh")
	}
	if annas == "" {
		t.Fatal("no notice of Anna")
	}
	draft := func() rpcOp {
		return f.op("GET", "/api/tax/notices/"+annas+"/einspruch", "", taxbescheidv1connect.NoticeServiceGetTaxEinspruchDraftProcedure,
			&bv1.GetTaxEinspruchDraftRequest{}, &bv1.GetTaxEinspruchDraftResponse{}, map[string]any{"id": annas})
	}
	f.as(a)
	f.same("GetTaxEinspruchDraft", draft(), "draft")
	f.as(b)
	f.fails("GetTaxEinspruchDraft of Anna's private", "not_found", draft())
	f.fails("GetTaxEinspruchDraft missing", "not_found", f.op("GET", "/api/tax/notices/"+uuid.NewString()+"/einspruch", "",
		taxbescheidv1connect.NoticeServiceGetTaxEinspruchDraftProcedure, &bv1.GetTaxEinspruchDraftRequest{},
		&bv1.GetTaxEinspruchDraftResponse{}, map[string]any{"id": uuid.NewString()}))
}

func TestContractArbeitszimmerService(t *testing.T) {
	f := newContractFixture(t)
	f.seed()
	a, b := f.a, f.b
	status := func(y int) rpcOp {
		return f.op("GET", "/api/tax/years/"+itoa(y)+"/arbeitszimmer", "", taxworkroomv1connect.ArbeitszimmerServiceGetTaxArbeitszimmerProcedure,
			&wv1.GetTaxArbeitszimmerRequest{}, &wv1.GetTaxArbeitszimmerResponse{}, map[string]any{"year": y})
	}
	for _, as := range f.spouses() {
		f.as(as.sc)
		for _, y := range []int{2025, 2026} {
			st := obj(f.same("GetTaxArbeitszimmer "+itoa(y), status(y), "status"))
			if y == 2025 && (st["setup"] != nil) != (as.sc == a) {
				t.Errorf("%s: setup %v", as.name, st["setup"])
			}
		}
	}
	setup := `{"periods":[{"from_month":1,"to_month":6,"room_m2":"10","flat_m2":"64","label":"Alt"},{"from_month":7,"to_month":12,
		"room_m2":"14","flat_m2":"82","label":"Neu"}],"exclusive_use":true,"not_passage":true,"same_work":true,"mittelpunkt":"no",
		"shared_pct":50,"costs":[{"id":"schreibtisch","kind":"furnishing","description":"Schreibtisch","amount":"420.00",
		"paid_on":"2026-02-01","room":true}],"overrides":[{"key":"transaction:` + uuid.NewString() + `","include":false}]}`
	put := func(y int) rpcOp {
		return f.op("PUT", "/api/tax/years/"+itoa(y)+"/arbeitszimmer", setup, taxworkroomv1connect.ArbeitszimmerServicePutTaxArbeitszimmerProcedure,
			&wv1.PutTaxArbeitszimmerRequest{}, &wv1.PutTaxArbeitszimmerResponse{}, map[string]any{"year": y})
	}
	del := func(y int) rpcOp {
		return f.op("DELETE", "/api/tax/years/"+itoa(y)+"/arbeitszimmer", "", taxworkroomv1connect.ArbeitszimmerServiceDeleteTaxArbeitszimmerProcedure,
			&wv1.DeleteTaxArbeitszimmerRequest{}, &wv1.DeleteTaxArbeitszimmerResponse{}, map[string]any{"year": y})
	}
	for _, as := range f.spouses() {
		f.as(as.sc)
		f.same("PutTaxArbeitszimmer", put(2026), "status")
		if as.sc == b {
			f.rest("PUT", "/api/tax/years/2025/arbeitszimmer", strings.Replace(setup, "2026-02-01", "2025-02-01", 1))
		}
		// The setups of two years, one deleted through each API.
		f.same("DeleteTaxArbeitszimmer", f.twin(del(2026), "", map[string]any{"year": 2025}), "")
		f.fails("DeleteTaxArbeitszimmer gone", "not_found", del(2026))
		f.same("GetTaxArbeitszimmer after", status(2026), "status")
	}
	// The RPC refuses what REST could not say: a cost in another currency (REST's amount is euros).
	usd := put(2026).Req.(*wv1.PutTaxArbeitszimmerRequest)
	usd.Costs[0].Amount.Currency = "USD"
	if code, reason := rpctest.Call(t, f.h, taxworkroomv1connect.ArbeitszimmerServicePutTaxArbeitszimmerProcedure, usd,
		&wv1.PutTaxArbeitszimmerResponse{}); code == http.StatusOK || reason != "invalid_argument" {
		t.Errorf("PutTaxArbeitszimmer in USD: %d %q", code, reason)
	}
	f.as(b)
	f.same("GetTaxArbeitszimmer of 2025 without Anna's setup", status(2025), "status")
	f.fails("PutTaxArbeitszimmer bad period", "bad_request", f.op("PUT", "/api/tax/years/2025/arbeitszimmer",
		`{"periods":[{"from_month":5,"to_month":2,"room_m2":"10","flat_m2":"60"}],"mittelpunkt":"","shared_pct":100,"costs":[],
		"overrides":[]}`, taxworkroomv1connect.ArbeitszimmerServicePutTaxArbeitszimmerProcedure, &wv1.PutTaxArbeitszimmerRequest{},
		&wv1.PutTaxArbeitszimmerResponse{}, map[string]any{"year": 2025}))
}
