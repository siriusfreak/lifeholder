package pension

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	pensionv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/pension/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/pension/v1/pensionv1connect"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The contract between /api/pension and lifeholder.pension.v1.PensionService (ARCH-V2 §7.2): the
// person of the service tests (Anna's Renteninformation and Versicherungsverlauf read from her
// documents, her payroll's RV contributions and wage summary that disagree with the DRV, a Riester
// contract from the register, a bAV from payroll, Polish periods not yet reported) and Boris's own
// statement and product entered by hand, through both APIs, as the owner and as the spouse, the
// answers in the REST shape (Money as its amount) and refusals by their code.

func op(method, target, body, procedure string, req, resp proto.Message) rpctest.Op {
	return rpctest.Op{Method: method, Target: target, Body: body, Procedure: procedure, Req: req, Resp: resp}
}

func TestContractPension(t *testing.T) {
	f := newFixture(t, dt("2026-11-21"))
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	seedA(f, a)
	verlaufOn := dt("2026-03-02")
	f.docs.by[a.UserID] = append(f.docs.by[a.UserID], Document{ID: uuid.New(), Title: "Versicherungsverlauf", Date: &verlaufOn,
		CreatedAt: verlaufOn, Text: sampleVerlauf})
	birth := dt("1987-03-22")
	if _, err := f.svc.SaveProfile(ctx, a, Profile{BirthDate: &birth, TargetMode: "share", TargetShare: dec("0.8"), FutureMode: FutureAuto,
		ForeignCountries: []string{"PL", "GB"}, InfoReminder: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Check(ctx, a); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AddStatement(ctx, b, StatementValues{Kind: KindInfo, IssuedOn: dt("2025-09-01"), Entitlement: ptr(dec("812.30")),
		Projected: ptr(dec("1650.00")), Entgeltpunkte: ptr(dec("19.1234"))}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AddProduct(ctx, b, ProductValues{Kind: ProductPrivate, Name: "ETF-Sparplan", Provider: "Muster Bank",
		MonthlyContribution: ptr(dec("150")), Capital: ptr(dec("12000"))}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Check(ctx, b); err != nil {
		t.Fatal(err)
	}

	who := a
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, NewServer(f.svc), discard) },
		func(s *rpc.Servers) { NewRPCServer(f.svc).Register(s.Public) })
	plain := rpctest.Shape{}
	overview := func() rpctest.Op {
		return op("GET", "/api/pension/overview", "", pensionv1connect.PensionServiceGetPensionOverviewProcedure,
			&pensionv1.GetPensionOverviewRequest{}, &pensionv1.GetPensionOverviewResponse{})
	}
	for _, as := range []struct {
		name string
		sc   scope.Scope
	}{{"Anna", a}, {"Boris", b}} {
		who = as.sc
		ov := rpctest.Same(t, h, "GetPensionOverview as "+as.name, overview(), plain).(map[string]any)
		if len(ov["statements"].([]any)) == 0 || len(ov["products"].([]any)) == 0 {
			t.Fatalf("%s: a thin overview %v", as.name, ov)
		}
		rpctest.Same(t, h, "CheckPension as "+as.name, op("POST", "/api/pension/check", "", pensionv1connect.PensionServiceCheckPensionProcedure,
			&pensionv1.CheckPensionRequest{}, &pensionv1.CheckPensionResponse{}), plain)
	}
	who = a
	ov := rpctest.REST(t, mustGet(t, h, "/api/pension/overview")).(map[string]any)
	if len(ov["gaps"].(map[string]any)["findings"].([]any)) == 0 || len(ov["periods"].([]any)) == 0 {
		t.Fatalf("Anna's overview has no gaps or periods: %v", ov)
	}
	var annasStatement, annasProduct string
	for _, s := range ov["statements"].([]any) {
		if m := s.(map[string]any); m["from_document"] == true {
			annasStatement = m["id"].(string)
		}
	}
	for _, p := range ov["products"].([]any) {
		if m := p.(map[string]any); m["source"] == "register" {
			annasProduct = m["id"].(string)
		}
	}

	// The spouse reaches none of Anna's records.
	who = b
	rpctest.Fails(t, h, "UpdatePensionStatement of Anna's", "not_found", op("PATCH", "/api/pension/statements/"+annasStatement,
		`{"dismissed":true}`, pensionv1connect.PensionServiceUpdatePensionStatementProcedure,
		&pensionv1.UpdatePensionStatementRequest{Id: annasStatement, Dismissed: proto.Bool(true)}, &pensionv1.UpdatePensionStatementResponse{}))
	rpctest.Fails(t, h, "DeletePensionStatement of Anna's", "not_found", op("DELETE", "/api/pension/statements/"+annasStatement, "",
		pensionv1connect.PensionServiceDeletePensionStatementProcedure, &pensionv1.DeletePensionStatementRequest{Id: annasStatement},
		&pensionv1.DeletePensionStatementResponse{}))
	rpctest.Fails(t, h, "UpdatePensionProduct of Anna's", "not_found", op("PATCH", "/api/pension/products/"+annasProduct,
		`{"name":"x"}`, pensionv1connect.PensionServiceUpdatePensionProductProcedure,
		&pensionv1.UpdatePensionProductRequest{Id: annasProduct, Name: proto.String("x")}, &pensionv1.UpdatePensionProductResponse{}))
	rpctest.Fails(t, h, "DeletePensionProduct of Anna's", "not_found", op("DELETE", "/api/pension/products/"+annasProduct, "",
		pensionv1connect.PensionServiceDeletePensionProductProcedure, &pensionv1.DeletePensionProductRequest{Id: annasProduct},
		&pensionv1.DeletePensionProductResponse{}))

	// The profile, twice alike through each API.
	who = a
	rpctest.Same(t, h, "SavePensionProfile", op("PUT", "/api/pension/profile", `{"birth_date":"1987-03-22","retirement_on":"2054-04-01",
		"target_mode":"amount","target_share":"0.75","target_amount":"3000","future_mode":"manual","future_ep":"1.25",
		"foreign_countries":["PL","GB"],"foreign_reported":true,"info_reminder":false}`, pensionv1connect.PensionServiceSavePensionProfileProcedure,
		&pensionv1.SavePensionProfileRequest{BirthDate: proto.String("1987-03-22"), RetirementOn: proto.String("2054-04-01"),
			TargetMode: pensionv1.TargetMode_TARGET_MODE_AMOUNT, TargetShare: "0.75", TargetAmount: proto.String("3000"),
			FutureMode: pensionv1.FutureMode_FUTURE_MODE_MANUAL, FutureEp: proto.String("1.25"), ForeignCountries: []string{"PL", "GB"},
			ForeignReported: true}, &pensionv1.SavePensionProfileResponse{}), rpctest.Shape{Wrap: "profile"})
	rpctest.Fails(t, h, "SavePensionProfile bad mode values", "bad_request", op("PUT", "/api/pension/profile", `{"target_mode":"share",
		"target_share":"7","future_mode":"auto","foreign_countries":[],"foreign_reported":false,"info_reminder":true}`,
		pensionv1connect.PensionServiceSavePensionProfileProcedure, &pensionv1.SavePensionProfileRequest{TargetMode: pensionv1.TargetMode_TARGET_MODE_SHARE,
			TargetShare: "7", FutureMode: pensionv1.FutureMode_FUTURE_MODE_AUTO}, &pensionv1.SavePensionProfileResponse{}))
	rpctest.Same(t, h, "GetPensionOverview after the profile", overview(), plain)

	// A correction of Anna's statement and product, the same patch twice through each API.
	rpctest.Same(t, h, "UpdatePensionStatement", op("PATCH", "/api/pension/statements/"+annasStatement, `{"entgeltpunkte":"15.5","projected":""}`,
		pensionv1connect.PensionServiceUpdatePensionStatementProcedure, &pensionv1.UpdatePensionStatementRequest{Id: annasStatement,
			Entgeltpunkte: proto.String("15.5"), Projected: proto.String("")}, &pensionv1.UpdatePensionStatementResponse{}),
		rpctest.Shape{Wrap: "statement"})
	rpctest.Same(t, h, "UpdatePensionProduct", op("PATCH", "/api/pension/products/"+annasProduct, `{"expected_monthly":"85.40","as_of":"2026-01-01"}`,
		pensionv1connect.PensionServiceUpdatePensionProductProcedure, &pensionv1.UpdatePensionProductRequest{Id: annasProduct,
			ExpectedMonthly: proto.String("85.40"), AsOf: proto.String("2026-01-01")}, &pensionv1.UpdatePensionProductResponse{}),
		rpctest.Shape{Wrap: "product"})
	rpctest.Same(t, h, "UpdatePensionProduct dismissed", op("PATCH", "/api/pension/products/"+annasProduct, `{"dismissed":true,"kind":"bav"}`,
		pensionv1connect.PensionServiceUpdatePensionProductProcedure, &pensionv1.UpdatePensionProductRequest{Id: annasProduct,
			Dismissed: proto.Bool(true), Kind: pensionv1.ProductKind_PRODUCT_KIND_BAV.Enum()}, &pensionv1.UpdatePensionProductResponse{}),
		rpctest.Shape{Wrap: "product"})
	rpctest.Fails(t, h, "UpdatePensionStatement missing", "not_found", op("PATCH", "/api/pension/statements/"+uuid.NewString(), `{"projected":""}`,
		pensionv1connect.PensionServiceUpdatePensionStatementProcedure, &pensionv1.UpdatePensionStatementRequest{Id: uuid.NewString(),
			Projected: proto.String("")}, &pensionv1.UpdatePensionStatementResponse{}))

	// Creating and deleting: one record through each API, the RPC's answer as REST lists it.
	who = b
	code, body := rpctest.Do(t, h, "POST", "/api/pension/statements", `{"kind":"rentenauskunft","issued_on":"2026-02-01","entitlement":"830"}`)
	if code != http.StatusCreated {
		t.Fatalf("statement REST %d %s", code, body)
	}
	restStatement := rpctest.REST(t, body).(map[string]any)["id"].(string)
	st := &pensionv1.AddPensionStatementResponse{}
	if rc, reason := rpctest.Call(t, h, pensionv1connect.PensionServiceAddPensionStatementProcedure, &pensionv1.AddPensionStatementRequest{
		Kind: pensionv1.StatementKind_STATEMENT_KIND_RENTENINFORMATION, IssuedOn: "2026-09-01", Entitlement: proto.String("845.10"),
		Projected: proto.String("1702"), Disability: proto.String("1100"), Entgeltpunkte: proto.String("20.0123"),
		RetirementOn: proto.String("2056-02-01")}, st); rc != http.StatusOK {
		t.Fatalf("statement RPC %d %q", rc, reason)
	}
	code, body = rpctest.Do(t, h, "POST", "/api/pension/products", `{"kind":"bav","name":"Direktversicherung","provider":"Muster Leben","expected_monthly":"120"}`)
	if code != http.StatusCreated {
		t.Fatalf("product REST %d %s", code, body)
	}
	restProduct := rpctest.REST(t, body).(map[string]any)["id"].(string)
	pr := &pensionv1.AddPensionProductResponse{}
	if rc, reason := rpctest.Call(t, h, pensionv1connect.PensionServiceAddPensionProductProcedure, &pensionv1.AddPensionProductRequest{
		Kind: pensionv1.ProductKind_PRODUCT_KIND_RUERUP, Name: "Basisrente", Provider: proto.String("Muster Versicherung AG"),
		MonthlyContribution: proto.String("200"), Capital: proto.String("8000"), AsOf: proto.String("2026-06-30")}, pr); rc != http.StatusOK {
		t.Fatalf("product RPC %d %q", rc, reason)
	}
	ovB := rpctest.REST(t, mustGet(t, h, "/api/pension/overview")).(map[string]any)
	rpctest.Equal(t, "AddPensionStatement", rpctest.Normalize(withID(t, ovB["statements"], st.GetStatement().GetId(), "ep_delta"), nil),
		rpctest.Normalize(rpctest.RESTShape(t, st).(map[string]any)["statement"], nil))
	rpctest.Equal(t, "AddPensionProduct", rpctest.Normalize(withID(t, ovB["products"], pr.GetProduct().GetId()), nil),
		rpctest.Normalize(rpctest.RESTShape(t, pr).(map[string]any)["product"], nil))
	rpctest.Same(t, h, "GetPensionOverview with Boris's new records", overview(), plain)
	rpctest.Fails(t, h, "AddPensionStatement in the future", "bad_request", op("POST", "/api/pension/statements",
		`{"kind":"renteninformation","issued_on":"2027-06-01"}`, pensionv1connect.PensionServiceAddPensionStatementProcedure,
		&pensionv1.AddPensionStatementRequest{Kind: pensionv1.StatementKind_STATEMENT_KIND_RENTENINFORMATION, IssuedOn: "2027-06-01"},
		&pensionv1.AddPensionStatementResponse{}))
	for _, c := range []struct{ kind, rest, rpcID string }{
		{"statements", restStatement, st.GetStatement().GetId()}, {"products", restProduct, pr.GetProduct().GetId()},
	} {
		if code, body := rpctest.Do(t, h, "DELETE", "/api/pension/"+c.kind+"/"+c.rest, ""); code != http.StatusNoContent {
			t.Fatalf("delete %s REST %d %s", c.kind, code, body)
		}
		var rc int
		var reason string
		if c.kind == "statements" {
			rc, reason = rpctest.Call(t, h, pensionv1connect.PensionServiceDeletePensionStatementProcedure,
				&pensionv1.DeletePensionStatementRequest{Id: c.rpcID}, &pensionv1.DeletePensionStatementResponse{})
		} else {
			rc, reason = rpctest.Call(t, h, pensionv1connect.PensionServiceDeletePensionProductProcedure,
				&pensionv1.DeletePensionProductRequest{Id: c.rpcID}, &pensionv1.DeletePensionProductResponse{})
		}
		if rc != http.StatusOK {
			t.Fatalf("delete %s RPC %d %q", c.kind, rc, reason)
		}
	}
	rpctest.Fails(t, h, "DeletePensionProduct again", "not_found", op("DELETE", "/api/pension/products/"+restProduct, "",
		pensionv1connect.PensionServiceDeletePensionProductProcedure, &pensionv1.DeletePensionProductRequest{Id: pr.GetProduct().GetId()},
		&pensionv1.DeletePensionProductResponse{}))
	rpctest.Same(t, h, "GetPensionOverview after", overview(), plain)

	// protovalidate refuses a malformed request first.
	for name, c := range map[string]struct {
		procedure string
		req       proto.Message
	}{
		"modes":   {pensionv1connect.PensionServiceSavePensionProfileProcedure, &pensionv1.SavePensionProfileRequest{TargetShare: "0.8"}},
		"country": {pensionv1connect.PensionServiceSavePensionProfileProcedure, &pensionv1.SavePensionProfileRequest{TargetMode: pensionv1.TargetMode_TARGET_MODE_SHARE, TargetShare: "0.8", FutureMode: pensionv1.FutureMode_FUTURE_MODE_AUTO, ForeignCountries: []string{"pl"}}},
		"issued":  {pensionv1connect.PensionServiceAddPensionStatementProcedure, &pensionv1.AddPensionStatementRequest{Kind: pensionv1.StatementKind_STATEMENT_KIND_RENTENAUSKUNFT}},
		"patch":   {pensionv1connect.PensionServiceUpdatePensionStatementProcedure, &pensionv1.UpdatePensionStatementRequest{Id: annasStatement, Projected: proto.String("-1")}},
		"name":    {pensionv1connect.PensionServiceAddPensionProductProcedure, &pensionv1.AddPensionProductRequest{Kind: pensionv1.ProductKind_PRODUCT_KIND_BAV}},
	} {
		if rc, reason := rpctest.Call(t, h, c.procedure, c.req, &pensionv1.GetPensionOverviewResponse{}); rc != http.StatusBadRequest || reason != "invalid_argument" {
			t.Errorf("%s: RPC %d %q, want invalid_argument", name, rc, reason)
		}
	}
}

func mustGet(t *testing.T, h http.Handler, target string) []byte {
	t.Helper()
	code, body := rpctest.Do(t, h, "GET", target, "")
	if code != http.StatusOK {
		t.Fatalf("GET %s %d %s", target, code, body)
	}
	return body
}

// withID is the item of a REST list with that id, without the keys only the list carries.
func withID(t *testing.T, list any, id string, drop ...string) any {
	t.Helper()
	for _, it := range list.([]any) {
		if m := it.(map[string]any); m["id"] == id {
			for _, k := range drop {
				delete(m, k)
			}
			return m
		}
	}
	t.Fatalf("%s not listed", id)
	return nil
}
