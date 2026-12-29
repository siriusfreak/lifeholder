package budget

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	budgetv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/budget/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/budget/v1/budgetv1connect"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The contract between /api/budget and lifeholder.budget.v1.BudgetService (ARCH-V2 §7.2): the
// household of the service tests (the joint and own accounts with groceries, dining and leisure
// bookings of both, the household groceries envelope with rollover and each member's private one,
// Anna's savings pot linked to her account, the household Weihnachten pot with moves of both, Anna's
// allowance with its total shared) through both APIs, as the owner and as the spouse, the answers
// in the REST shape (Money as its amount) and refusals by their code.

func op(method, target, body, procedure string, req, resp proto.Message) rpctest.Op {
	return rpctest.Op{Method: method, Target: target, Body: body, Procedure: procedure, Req: req, Resp: resp}
}

func TestContractBudget(t *testing.T) {
	f := newFixture(t, at("2026-11-21"))
	a, b := f.hh.A, f.hh.B
	joint := f.fin.account(a.UserID, true, "checking", "1000")
	aOwn := f.fin.account(a.UserID, false, "checking", "500")
	bOwn := f.fin.account(b.UserID, false, "card", "")
	savings := f.fin.account(a.UserID, false, "savings", "600")
	f.fin.account(a.UserID, true, "savings", "1000")
	for _, bk := range []struct {
		owner, account     uuid.UUID
		shared             bool
		day, amount, categ string
	}{
		{b.UserID, joint, true, "2026-10-20", "-120", "groceries"},
		{b.UserID, joint, true, "2026-11-03", "-150", "groceries.supermarket"},
		{a.UserID, joint, true, "2026-11-10", "-200", "groceries"},
		{a.UserID, aOwn, false, "2026-11-11", "-70", "groceries"},
		{a.UserID, aOwn, false, "2026-11-05", "-45.50", "dining.restaurant"},
		{a.UserID, aOwn, false, "2026-11-06", "-30", "shopping.clothing"},
		{b.UserID, bOwn, false, "2026-11-08", "-64.90", "dining"},
	} {
		f.fin.book(bk.owner, bk.account, bk.shared, bk.day, bk.amount, bk.categ)
	}
	household, err := f.svc.CreateEnvelope(bg, a, EnvelopeInput{CategoryKey: "groceries", Amount: dec("400"), Rollover: true,
		Source: SourceShared, Shared: true})
	if err != nil {
		t.Fatal(err)
	}
	annas, err := f.svc.CreateEnvelope(bg, a, EnvelopeInput{CategoryKey: "groceries", Amount: dec("100"), Source: SourceMine})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.CreateEnvelope(bg, b, EnvelopeInput{CategoryKey: "dining", Amount: dec("80"), Source: SourceMine}); err != nil {
		t.Fatal(err)
	}
	td := at("2027-06-30")
	annasPot, err := f.svc.CreatePot(bg, a, PotInput{Name: "Urlaub", Target: dec("2000"), TargetDate: &td, AccountID: &savings})
	if err != nil {
		t.Fatal(err)
	}
	xmas, err := f.svc.CreatePot(bg, a, PotInput{Name: "Weihnachten", Target: dec("500"), Shared: true})
	if err != nil {
		t.Fatal(err)
	}
	annasMove, err := f.svc.AddMove(bg, a, xmas.ID, MoveInput{Amount: dec("100"), Note: "Nov"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AddMove(bg, b, xmas.ID, MoveInput{Amount: dec("50")}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SaveAllowance(bg, a, Allowance{Amount: dec("100"), AccountIDs: []uuid.UUID{aOwn}, ShareTotal: true}); err != nil {
		t.Fatal(err)
	}
	f.check(t, a)
	f.check(t, b)

	who := a
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, NewServer(f.svc), discard) },
		func(s *rpc.Servers) { NewRPCServer(f.svc).Register(s.Public) })
	plain := rpctest.Shape{}
	overview := func(date string) rpctest.Op {
		target, req := "/api/budget/overview", &budgetv1.GetBudgetOverviewRequest{}
		if date != "" {
			target, req.Date = target+"?date="+date, proto.String(date)
		}
		return op("GET", target, "", budgetv1connect.BudgetServiceGetBudgetOverviewProcedure, req, &budgetv1.GetBudgetOverviewResponse{})
	}
	everyone := []struct {
		name string
		sc   scope.Scope
	}{{"Anna", a}, {"Boris", b}}
	for _, as := range everyone {
		who = as.sc
		n := func(s string) string { return s + " as " + as.name }
		ov := rpctest.Same(t, h, n("GetBudgetOverview"), overview(""), plain).(map[string]any)
		if len(ov["envelopes"].([]any)) != 2 || len(ov["pots"].([]any)) == 0 || len(ov["accounts"].([]any)) == 0 {
			t.Fatalf("%s: a thin overview %v", as.name, ov)
		}
		if (as.name == "Boris") != (ov["partner_allowance"] != nil) || (as.name == "Anna") != (ov["allowance"] != nil) {
			t.Errorf("%s: allowance %v, partner's %v", as.name, ov["allowance"], ov["partner_allowance"])
		}
		rpctest.Same(t, h, n("GetBudgetOverview October"), overview("2026-10-15"), plain)
		rpctest.Same(t, h, n("GetBudgetOverview December"), overview("2026-12-15"), plain)
		rpctest.Same(t, h, n("CheckBudget"), op("POST", "/api/budget/check", "", budgetv1connect.BudgetServiceCheckBudgetProcedure,
			&budgetv1.CheckBudgetRequest{}, &budgetv1.CheckBudgetResponse{}), plain)
	}

	// The spouse reaches none of Anna's private records.
	who = b
	rpctest.Fails(t, h, "UpdateBudgetEnvelope of Anna's", "not_found", op("PUT", "/api/budget/envelopes/"+annas.ID.String(),
		`{"amount":"1","rollover":false,"source":"mine"}`, budgetv1connect.BudgetServiceUpdateBudgetEnvelopeProcedure,
		&budgetv1.UpdateBudgetEnvelopeRequest{Id: annas.ID.String(), Amount: "1", Source: budgetv1.EnvelopeSource_ENVELOPE_SOURCE_MINE},
		&budgetv1.UpdateBudgetEnvelopeResponse{}))
	rpctest.Fails(t, h, "DeleteBudgetEnvelope of Anna's", "not_found", op("DELETE", "/api/budget/envelopes/"+annas.ID.String(), "",
		budgetv1connect.BudgetServiceDeleteBudgetEnvelopeProcedure, &budgetv1.DeleteBudgetEnvelopeRequest{Id: annas.ID.String()},
		&budgetv1.DeleteBudgetEnvelopeResponse{}))
	rpctest.Fails(t, h, "DeleteBudgetPot of Anna's", "not_found", op("DELETE", "/api/budget/pots/"+annasPot.ID.String(), "",
		budgetv1connect.BudgetServiceDeleteBudgetPotProcedure, &budgetv1.DeleteBudgetPotRequest{Id: annasPot.ID.String()},
		&budgetv1.DeleteBudgetPotResponse{}))
	rpctest.Fails(t, h, "AddBudgetPotMove into Anna's", "not_found", op("POST", "/api/budget/pots/"+annasPot.ID.String()+"/moves",
		`{"amount":"10"}`, budgetv1connect.BudgetServiceAddBudgetPotMoveProcedure,
		&budgetv1.AddBudgetPotMoveRequest{Id: annasPot.ID.String(), Amount: "10"}, &budgetv1.AddBudgetPotMoveResponse{}))
	rpctest.Fails(t, h, "DeleteBudgetPotMove of Anna's", "not_found", op("DELETE", "/api/budget/pots/"+xmas.ID.String()+"/moves/"+annasMove.ID.String(),
		"", budgetv1connect.BudgetServiceDeleteBudgetPotMoveProcedure, &budgetv1.DeleteBudgetPotMoveRequest{Id: xmas.ID.String(),
			MoveId: annasMove.ID.String()}, &budgetv1.DeleteBudgetPotMoveResponse{}))
	rpctest.Fails(t, h, "SaveBudgetAllowance on Anna's account", "bad_request", op("PUT", "/api/budget/allowance",
		`{"amount":"50","account_ids":["`+aOwn.String()+`"],"share_total":false}`, budgetv1connect.BudgetServiceSaveBudgetAllowanceProcedure,
		&budgetv1.SaveBudgetAllowanceRequest{Amount: "50", AccountIds: []string{aOwn.String()}}, &budgetv1.SaveBudgetAllowanceResponse{}))

	// Co-owned household records and the settings: the same change twice through each API (Boris).
	rpctest.Same(t, h, "UpdateBudgetEnvelope household", op("PUT", "/api/budget/envelopes/"+household.ID.String(),
		`{"amount":"500","rollover":true,"source":"shared"}`, budgetv1connect.BudgetServiceUpdateBudgetEnvelopeProcedure,
		&budgetv1.UpdateBudgetEnvelopeRequest{Id: household.ID.String(), Amount: "500", Rollover: true,
			Source: budgetv1.EnvelopeSource_ENVELOPE_SOURCE_SHARED}, &budgetv1.UpdateBudgetEnvelopeResponse{}), rpctest.Shape{Wrap: "envelope"})
	rpctest.Same(t, h, "UpdateBudgetPot household", op("PUT", "/api/budget/pots/"+xmas.ID.String(),
		`{"name":"Weihnachten 2026","target":"600","target_date":"2026-12-20","monthly":"","archived":false}`,
		budgetv1connect.BudgetServiceUpdateBudgetPotProcedure, &budgetv1.UpdateBudgetPotRequest{Id: xmas.ID.String(), Name: "Weihnachten 2026",
			Target: "600", TargetDate: proto.String("2026-12-20"), Monthly: proto.String("")}, &budgetv1.UpdateBudgetPotResponse{}),
		rpctest.Shape{Wrap: "pot"})
	for _, st := range []struct {
		body string
		req  *budgetv1.SaveBudgetSettingsRequest
	}{
		{`{"period_mode":"day","anchor_day":25}`, &budgetv1.SaveBudgetSettingsRequest{PeriodMode: budgetv1.PeriodMode_PERIOD_MODE_DAY, AnchorDay: 25}},
		{`{"period_mode":"payday","anchor_day":1,"payday_person":"partner"}`, &budgetv1.SaveBudgetSettingsRequest{
			PeriodMode: budgetv1.PeriodMode_PERIOD_MODE_PAYDAY, AnchorDay: 1, PaydayPerson: budgetv1.Person_PERSON_PARTNER.Enum()}},
	} {
		rpctest.Same(t, h, "SaveBudgetSettings "+st.body, op("PUT", "/api/budget/settings", st.body,
			budgetv1connect.BudgetServiceSaveBudgetSettingsProcedure, st.req, &budgetv1.SaveBudgetSettingsResponse{}), rpctest.Shape{Wrap: "settings"})
	}
	for _, as := range everyone {
		who = as.sc
		rpctest.Same(t, h, "GetBudgetOverview on the pay day as "+as.name, overview(""), plain)
	}
	who = a
	rpctest.Same(t, h, "SaveBudgetSettings back to the month", op("PUT", "/api/budget/settings", `{"period_mode":"month","anchor_day":1}`,
		budgetv1connect.BudgetServiceSaveBudgetSettingsProcedure, &budgetv1.SaveBudgetSettingsRequest{PeriodMode: budgetv1.PeriodMode_PERIOD_MODE_MONTH,
			AnchorDay: 1}, &budgetv1.SaveBudgetSettingsResponse{}), rpctest.Shape{Wrap: "settings"})
	rpctest.Same(t, h, "SaveBudgetAllowance", op("PUT", "/api/budget/allowance",
		`{"amount":"150","account_ids":["`+aOwn.String()+`"],"share_total":true}`, budgetv1connect.BudgetServiceSaveBudgetAllowanceProcedure,
		&budgetv1.SaveBudgetAllowanceRequest{Amount: "150", AccountIds: []string{aOwn.String()}, ShareTotal: true},
		&budgetv1.SaveBudgetAllowanceResponse{}), rpctest.Shape{Wrap: "allowance"})
	rpctest.Fails(t, h, "CreateBudgetEnvelope household twice", "conflict", op("POST", "/api/budget/envelopes",
		`{"category_key":"groceries","amount":"1","rollover":false,"source":"shared","is_shared":true}`,
		budgetv1connect.BudgetServiceCreateBudgetEnvelopeProcedure, &budgetv1.CreateBudgetEnvelopeRequest{CategoryKey: "groceries", Amount: "1",
			Source: budgetv1.EnvelopeSource_ENVELOPE_SOURCE_SHARED, IsShared: true}, &budgetv1.CreateBudgetEnvelopeResponse{}))

	// Creating and deleting: one record of each kind through each API, the RPC's answer as REST lists it.
	listed := func(kind, id string) any {
		t.Helper()
		ov := rpctest.REST(t, mustGet(t, h, "/api/budget/overview")).(map[string]any)
		for _, it := range ov[kind].([]any) {
			if it.(map[string]any)["id"] == id {
				return it
			}
		}
		for _, p := range ov["pots"].([]any) {
			for _, m := range p.(map[string]any)["moves"].([]any) {
				if m.(map[string]any)["id"] == id {
					return m
				}
			}
		}
		t.Fatalf("%s %s not listed", kind, id)
		return nil
	}
	restCreate := func(target, body string) string {
		t.Helper()
		code, out := rpctest.Do(t, h, "POST", target, body)
		if code != http.StatusCreated {
			t.Fatalf("POST %s %d %s", target, code, out)
		}
		return rpctest.REST(t, out).(map[string]any)["id"].(string)
	}
	rpcCall := func(name, procedure string, req, resp proto.Message) {
		t.Helper()
		if rc, reason := rpctest.Call(t, h, procedure, req, resp); rc != http.StatusOK {
			t.Fatalf("%s RPC %d %q", name, rc, reason)
		}
	}
	restEnv := restCreate("/api/budget/envelopes", `{"category_key":"leisure","amount":"60","rollover":false,"source":"all","is_shared":false}`)
	env := &budgetv1.CreateBudgetEnvelopeResponse{}
	rpcCall("CreateBudgetEnvelope", budgetv1connect.BudgetServiceCreateBudgetEnvelopeProcedure, &budgetv1.CreateBudgetEnvelopeRequest{
		CategoryKey: "shopping.clothing", Amount: "75.50", Rollover: true, Source: budgetv1.EnvelopeSource_ENVELOPE_SOURCE_MINE}, env)
	rpctest.Equal(t, "CreateBudgetEnvelope", rpctest.Normalize(listed("envelopes", env.GetEnvelope().GetId()), nil),
		rpctest.Normalize(rpctest.RESTShape(t, env).(map[string]any)["envelope"], nil))
	restPot := restCreate("/api/budget/pots", `{"name":"Fahrrad","target":"900","monthly":"75","is_shared":false}`)
	pot := &budgetv1.CreateBudgetPotResponse{}
	rpcCall("CreateBudgetPot", budgetv1connect.BudgetServiceCreateBudgetPotProcedure, &budgetv1.CreateBudgetPotRequest{Name: "Sofa",
		Target: "1200", TargetDate: proto.String("2027-03-31"), IsShared: true}, pot)
	rpctest.Equal(t, "CreateBudgetPot", rpctest.Normalize(listed("pots", pot.GetPot().GetId()), nil),
		rpctest.Normalize(rpctest.RESTShape(t, pot).(map[string]any)["pot"], nil))
	restMove := restCreate("/api/budget/pots/"+pot.GetPot().GetId()+"/moves", `{"amount":"200","note":"Anzahlung","day":"2026-11-15"}`)
	move := &budgetv1.AddBudgetPotMoveResponse{}
	rpcCall("AddBudgetPotMove", budgetv1connect.BudgetServiceAddBudgetPotMoveProcedure, &budgetv1.AddBudgetPotMoveRequest{
		Id: pot.GetPot().GetId(), Amount: "-25.40", Note: proto.String("zurück")}, move)
	rpctest.Equal(t, "AddBudgetPotMove", rpctest.Normalize(listed("pots", move.GetMove().GetId()), nil),
		rpctest.Normalize(rpctest.RESTShape(t, move).(map[string]any)["move"], nil))
	rpctest.Fails(t, h, "AddBudgetPotMove into a linked pot", "bad_request", op("POST", "/api/budget/pots/"+annasPot.ID.String()+"/moves",
		`{"amount":"10"}`, budgetv1connect.BudgetServiceAddBudgetPotMoveProcedure,
		&budgetv1.AddBudgetPotMoveRequest{Id: annasPot.ID.String(), Amount: "10"}, &budgetv1.AddBudgetPotMoveResponse{}))
	for _, as := range everyone {
		who = as.sc
		rpctest.Same(t, h, "GetBudgetOverview with the new records as "+as.name, overview(""), plain)
	}
	who = a
	for _, d := range []struct {
		name, rest, procedure string
		req                   proto.Message
	}{
		{"DeleteBudgetPotMove", "/api/budget/pots/" + pot.GetPot().GetId() + "/moves/" + restMove, budgetv1connect.BudgetServiceDeleteBudgetPotMoveProcedure,
			&budgetv1.DeleteBudgetPotMoveRequest{Id: pot.GetPot().GetId(), MoveId: move.GetMove().GetId()}},
		{"DeleteBudgetEnvelope", "/api/budget/envelopes/" + restEnv, budgetv1connect.BudgetServiceDeleteBudgetEnvelopeProcedure,
			&budgetv1.DeleteBudgetEnvelopeRequest{Id: env.GetEnvelope().GetId()}},
		{"DeleteBudgetPot", "/api/budget/pots/" + restPot, budgetv1connect.BudgetServiceDeleteBudgetPotProcedure,
			&budgetv1.DeleteBudgetPotRequest{Id: pot.GetPot().GetId()}},
	} {
		if code, body := rpctest.Do(t, h, "DELETE", d.rest, ""); code != http.StatusNoContent {
			t.Fatalf("%s REST %d %s", d.name, code, body)
		}
		rpcCall(d.name, d.procedure, d.req, &budgetv1.DeleteBudgetPotResponse{})
	}
	rpctest.Fails(t, h, "DeleteBudgetPot again", "not_found", op("DELETE", "/api/budget/pots/"+restPot, "",
		budgetv1connect.BudgetServiceDeleteBudgetPotProcedure, &budgetv1.DeleteBudgetPotRequest{Id: pot.GetPot().GetId()},
		&budgetv1.DeleteBudgetPotResponse{}))
	rpctest.Either(t, h, "DeleteBudgetAllowance", op("DELETE", "/api/budget/allowance", "", budgetv1connect.BudgetServiceDeleteBudgetAllowanceProcedure,
		&budgetv1.DeleteBudgetAllowanceRequest{}, &budgetv1.DeleteBudgetAllowanceResponse{}), plain)
	for _, as := range everyone {
		who = as.sc
		ov := rpctest.Same(t, h, "GetBudgetOverview after as "+as.name, overview(""), plain).(map[string]any)
		if ov["allowance"] != nil || ov["partner_allowance"] != nil {
			t.Errorf("%s: the allowance stays %v", as.name, ov)
		}
	}

	// protovalidate refuses a malformed request first.
	for name, c := range map[string]struct {
		procedure string
		req       proto.Message
	}{
		"date":     {budgetv1connect.BudgetServiceGetBudgetOverviewProcedure, &budgetv1.GetBudgetOverviewRequest{Date: proto.String("2026-11")}},
		"anchor":   {budgetv1connect.BudgetServiceSaveBudgetSettingsProcedure, &budgetv1.SaveBudgetSettingsRequest{PeriodMode: budgetv1.PeriodMode_PERIOD_MODE_DAY, AnchorDay: 32}},
		"category": {budgetv1connect.BudgetServiceCreateBudgetEnvelopeProcedure, &budgetv1.CreateBudgetEnvelopeRequest{CategoryKey: "Groceries", Amount: "1", Source: budgetv1.EnvelopeSource_ENVELOPE_SOURCE_ALL}},
		"source":   {budgetv1connect.BudgetServiceCreateBudgetEnvelopeProcedure, &budgetv1.CreateBudgetEnvelopeRequest{CategoryKey: "groceries", Amount: "1"}},
		"name":     {budgetv1connect.BudgetServiceCreateBudgetPotProcedure, &budgetv1.CreateBudgetPotRequest{Target: "1"}},
		"amount":   {budgetv1connect.BudgetServiceAddBudgetPotMoveProcedure, &budgetv1.AddBudgetPotMoveRequest{Id: xmas.ID.String(), Amount: "1,5"}},
		"accounts": {budgetv1connect.BudgetServiceSaveBudgetAllowanceProcedure, &budgetv1.SaveBudgetAllowanceRequest{Amount: "1", AccountIds: []string{"x"}}},
	} {
		if rc, reason := rpctest.Call(t, h, c.procedure, c.req, &budgetv1.GetBudgetOverviewResponse{}); rc != http.StatusBadRequest || reason != "invalid_argument" {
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
