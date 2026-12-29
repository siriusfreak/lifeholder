package rent

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"google.golang.org/protobuf/proto"

	rentv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/rent/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/rent/v1/rentv1connect"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The contract between /api/rent and lifeholder.rent.v1.RentService (ARCH-V2 §7.2): the household
// of the service tests (the shared Berlin flat whose start rent is over the Mietpreisbremse, its
// history with Boris's §558 step and Anna's request; the tenancy the run proposes from the rent
// contract and the bank; the Betriebskostenabrechnung read from Anna's private document and
// Boris's manual one; Anna's private garage) through both APIs, as each spouse, the answers in the
// REST shape (Money as its amount) and refusals by their code.

func op(method, target, body, procedure string, req, resp proto.Message) rpctest.Op {
	return rpctest.Op{Method: method, Target: target, Body: body, Procedure: procedure, Req: req, Resp: resp}
}

// overview is GET /api/rent as the current caller.
func overview(t *testing.T, h http.Handler) map[string]any {
	t.Helper()
	code, body := rpctest.Do(t, h, "GET", "/api/rent", "")
	if code != http.StatusOK {
		t.Fatalf("overview %d %s", code, body)
	}
	return rpctest.REST(t, body).(map[string]any)
}

// find is the object with this id among REST's leases, their steps and requests, and the
// statements; nil when there is none.
func find(t *testing.T, h http.Handler, id string) any {
	t.Helper()
	o := overview(t, h)
	var walk func(l []any) any
	walk = func(l []any) any {
		for _, it := range l {
			m := it.(map[string]any)
			if m["id"] == id {
				return m
			}
			for _, k := range []string{"steps", "requests"} {
				if sub, _ := m[k].([]any); sub != nil {
					if x := walk(sub); x != nil {
						return x
					}
				}
			}
		}
		return nil
	}
	ls, _ := o["leases"].([]any)
	if x := walk(ls); x != nil {
		return x
	}
	ss, _ := o["statements"].([]any)
	return walk(ss)
}

// sameAsListed compares an RPC answer's field with the row REST lists after it, without the keys
// only the overview fills in.
func sameAsListed(t *testing.T, h http.Handler, name string, resp proto.Message, field, id string, ignore ...string) {
	t.Helper()
	got := rpctest.RESTShape(t, resp).(map[string]any)[field]
	rpctest.Equal(t, name, rpctest.Normalize(find(t, h, id), ignore), rpctest.Normalize(got, ignore))
}

func TestContractRent(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, at("2025-11-25"))
	a, b := f.hh.A, f.hh.B
	// The shared flat: a Berlin start rent over the cap, Boris's §558 step, Anna's request.
	flat := mustLease(t, f, a, LeaseInput{Title: "Musterstraße 1", Landlord: "Hausverwaltung Muster", City: CityBerlin,
		AreaM2: dp("60"), StartOn: dayPtr(day("2024-06-01")), StartRent: dp("750"), StartRef: dp("10.00"), PrepayOperating: dp("120"),
		PrepayHeating: dp("80"), MS: Mietspiegel{Edition: "Berliner Mietspiegel 2026", Field: "H4", Lower: dp("9.10"), Mid: dp("10.40"),
			Upper: dp("12.85")}})
	if _, err := f.svc.AddStep(ctx, b, flat.ID, StepInput{From: day("2025-07-01"), Net: dp("780"), Kind: Step558}); err != nil {
		t.Fatal(err)
	}
	rv, err := f.svc.AddRequest(ctx, a, flat.ID, RequestInput{Kind: Req558, ReceivedOn: day("2025-11-20"), Basis: "mietspiegel",
		RequestedRent: decimal.RequireFromString("860"), LandlordRef: dp("11.20"), Note: "Mietspiegelfeld H4"})
	if err != nil {
		t.Fatal(err)
	}
	// The tenancy the run proposes from the rent contract and the bank, with its series.
	const iban = "DE89370400440532013000"
	f.contracts.by[a.UserID] = []RentContract{{ID: uuid.New(), Name: "Miete Beispielweg", Merchant: "Muster Immobilien",
		Shared: true, Amount: decimal.RequireFromString("1000"), Start: dayPtr(day("2024-01-01"))}}
	f.contracts.by[b.UserID] = f.contracts.by[a.UserID]
	rentBookings(f, a, iban, true, day("2024-01-01"), 23, func(i int) string {
		if i >= 18 {
			return "1080"
		}
		return "1000"
	}, b)
	// The statement read from Anna's private document.
	doc := f.document(t, a, scope.Private)
	f.statements.by[a.UserID] = []SourceStatement{{DocumentID: doc, Title: "Betriebskostenabrechnung 2024", Text: sampleStatement,
		PeriodFrom: dayPtr(day("2024-01-01")), PeriodTo: dayPtr(day("2024-12-31")), ReceivedOn: dayPtr(day("2025-09-15")),
		Balance: dp("234")}}
	f.check(t, a)
	f.check(t, b)
	// Boris's manual statement and Anna's private garage.
	bst, err := f.svc.CreateStatement(ctx, b, StatementInput{LeaseID: &flat.ID, Title: "BK 2023", AreaM2: dp("60"),
		Lines: []CostLine{{Cat: CatGrundsteuer, Label: "Grundsteuer", Amount: decimal.RequireFromString("500")}}, Advances: dp("1200"), Balance: dp("-80")})
	if err != nil {
		t.Fatal(err)
	}
	garage := mustLease(t, f, a, LeaseInput{Title: "Garage", Shared: boolp(false)})

	who := a
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, NewServer(f.svc), discard) },
		func(s *rpc.Servers) { NewRPCServer(f.svc).Register(s.Public) })
	plain := rpctest.Shape{}
	letter := rpctest.Shape{Wrap: "letter"}
	l, g, r, bs := flat.ID.String(), garage.ID.String(), rv.ID.String(), bst.ID.String()

	var proposed, docStatement string
	for _, as := range []struct {
		name string
		sc   scope.Scope
	}{{"Anna", a}, {"Boris", b}} {
		who = as.sc
		all := rpctest.Same(t, h, "GetRent as "+as.name, op("GET", "/api/rent", "", rentv1connect.RentServiceGetRentProcedure,
			&rentv1.GetRentRequest{}, &rentv1.GetRentResponse{}), plain).(map[string]any)
		leases, _ := all["leases"].([]any)
		statements, _ := all["statements"].([]any)
		want := map[string][2]int{"Anna": {3, 2}, "Boris": {2, 1}}[as.name]
		if len(leases) != want[0] || len(statements) != want[1] {
			t.Fatalf("%s sees %d tenancies and %d statements", as.name, len(leases), len(statements))
		}
		for _, it := range leases {
			if m := it.(map[string]any); m["status"] == "proposed" {
				proposed = m["id"].(string)
			}
		}
		for _, it := range statements {
			if m := it.(map[string]any); m["source"] == "document" {
				docStatement = m["id"].(string)
			}
		}
		rpctest.Same(t, h, "CheckRent as "+as.name, op("POST", "/api/rent/check", "", rentv1connect.RentServiceCheckRentProcedure,
			&rentv1.CheckRentRequest{}, &rentv1.CheckRentResponse{}), plain)
		rpctest.Same(t, h, "BuildRuegeLetter as "+as.name, op("GET", "/api/rent/leases/"+l+"/letter", "",
			rentv1connect.RentServiceBuildRuegeLetterProcedure, &rentv1.BuildRuegeLetterRequest{Id: l}, &rentv1.BuildRuegeLetterResponse{}), letter)
		for k, kind := range map[string]rentv1.LetterKind{"reject": rentv1.LetterKind_LETTER_KIND_REJECT,
			"partial": rentv1.LetterKind_LETTER_KIND_PARTIAL, "agree": rentv1.LetterKind_LETTER_KIND_AGREE,
			"index": rentv1.LetterKind_LETTER_KIND_INDEX} {
			rpctest.Either(t, h, "BuildIncreaseRequestLetter "+k+" as "+as.name, op("GET", "/api/rent/requests/"+r+"/letter?kind="+k, "",
				rentv1connect.RentServiceBuildIncreaseRequestLetterProcedure, &rentv1.BuildIncreaseRequestLetterRequest{Id: r, Kind: kind},
				&rentv1.BuildIncreaseRequestLetterResponse{}), letter)
		}
		rpctest.Same(t, h, "BuildStatementLetter as "+as.name, op("GET", "/api/rent/statements/"+bs+"/letter", "",
			rentv1connect.RentServiceBuildStatementLetterProcedure, &rentv1.BuildStatementLetterRequest{Id: bs},
			&rentv1.BuildStatementLetterResponse{}), letter)
	}
	if proposed == "" || docStatement == "" {
		t.Fatalf("proposed tenancy %q, statement from the document %q", proposed, docStatement)
	}
	who = a
	rpctest.Same(t, h, "BuildStatementLetter from the document", op("GET", "/api/rent/statements/"+docStatement+"/letter", "",
		rentv1connect.RentServiceBuildStatementLetterProcedure, &rentv1.BuildStatementLetterRequest{Id: docStatement},
		&rentv1.BuildStatementLetterResponse{}), letter)
	rpctest.Fails(t, h, "BuildRuegeLetter without an excess", "bad_request", op("GET", "/api/rent/leases/"+g+"/letter", "",
		rentv1connect.RentServiceBuildRuegeLetterProcedure, &rentv1.BuildRuegeLetterRequest{Id: g}, &rentv1.BuildRuegeLetterResponse{}))
	rpctest.Fails(t, h, "DeleteStatement Boris's", "forbidden", op("DELETE", "/api/rent/statements/"+bs, "",
		rentv1connect.RentServiceDeleteStatementProcedure, &rentv1.DeleteStatementRequest{Id: bs}, &rentv1.DeleteStatementResponse{}))
	// The spouse may neither delete the shared flat nor see the private garage or document.
	who = b
	rpctest.Fails(t, h, "DeleteLease as Boris", "forbidden", op("DELETE", "/api/rent/leases/"+l, "",
		rentv1connect.RentServiceDeleteLeaseProcedure, &rentv1.DeleteLeaseRequest{Id: l}, &rentv1.DeleteLeaseResponse{}))
	rpctest.Fails(t, h, "UpdateLease the garage as Boris", "not_found", op("PUT", "/api/rent/leases/"+g, `{"title":"x"}`,
		rentv1connect.RentServiceUpdateLeaseProcedure, &rentv1.UpdateLeaseRequest{Id: g, Lease: &rentv1.LeaseFields{Title: proto.String("x")}},
		&rentv1.UpdateLeaseResponse{}))
	rpctest.Fails(t, h, "BuildStatementLetter Anna's private one as Boris", "not_found", op("GET", "/api/rent/statements/"+docStatement+"/letter",
		"", rentv1connect.RentServiceBuildStatementLetterProcedure, &rentv1.BuildStatementLetterRequest{Id: docStatement},
		&rentv1.BuildStatementLetterResponse{}))
	unknown := uuid.NewString()
	rpctest.Fails(t, h, "UpdateStep unknown", "not_found", op("PUT", "/api/rent/steps/"+unknown, `{"from":"2025-01-01","kind":"558","net":"900"}`,
		rentv1connect.RentServiceUpdateStepProcedure, &rentv1.UpdateStepRequest{Id: unknown, Step: &rentv1.StepFields{From: "2025-01-01",
			Kind: Step558, Net: proto.String("900")}}, &rentv1.UpdateStepResponse{}))

	// Edits by either member of the shared flat.
	rpctest.Same(t, h, "UpdateLease as Boris", op("PUT", "/api/rent/leases/"+l, `{"title":"Musterstraße 1, 3. OG","landlord":"Hausverwaltung Muster",
		"landlord_address":"Musterweg 2\n10115 Berlin","tenant_names":"Anna und Boris Muster","property_address":"Musterstraße 1\n10115 Berlin",
		"city":"berlin","start_on":"2024-06-01","area_m2":"60","rent_kind":"standard","prepay_operating":"125.50","prepay_heating":"80",
		"mietspiegel":{"edition":"Berliner Mietspiegel 2026","field":"H4","lower":"9.10","mid":"10.40","upper":"12.85","own":"10.90"},
		"start_ref":"10.00","note":"Balkon"}`, rentv1connect.RentServiceUpdateLeaseProcedure, &rentv1.UpdateLeaseRequest{Id: l,
		Lease: &rentv1.LeaseFields{Title: proto.String("Musterstraße 1, 3. OG"), Landlord: proto.String("Hausverwaltung Muster"),
			LandlordAddress: proto.String("Musterweg 2\n10115 Berlin"), TenantNames: proto.String("Anna und Boris Muster"),
			PropertyAddress: proto.String("Musterstraße 1\n10115 Berlin"), City: rentv1.City_CITY_BERLIN.Enum(), StartOn: proto.String("2024-06-01"),
			AreaM2: proto.String("60"), RentKind: rentv1.RentKind_RENT_KIND_STANDARD.Enum(), PrepayOperating: proto.String("125.50"),
			PrepayHeating: proto.String("80"), Mietspiegel: &rentv1.Mietspiegel{Edition: "Berliner Mietspiegel 2026", Field: "H4",
				Lower: proto.String("9.10"), Mid: proto.String("10.40"), Upper: proto.String("12.85"), Own: proto.String("10.90")},
			StartRef: proto.String("10.00"), Note: proto.String("Balkon")}}, &rentv1.UpdateLeaseResponse{}), rpctest.Shape{Wrap: "lease"})
	rpctest.Same(t, h, "UpdateIncreaseRequest partial as Boris", op("PUT", "/api/rent/requests/"+r, `{"kind":"558","received_on":"2025-11-20",
		"letter_date":"2025-11-15","requested_rent":"860","requested_from":"2026-02-01","basis":"mietspiegel","landlord_ref":"11.20",
		"decision":"partial","decided_on":"2025-11-24","agreed_rent":"840","note":"Teilzustimmung"}`,
		rentv1connect.RentServiceUpdateIncreaseRequestProcedure, &rentv1.UpdateIncreaseRequestRequest{Id: r, Request: &rentv1.RequestFields{
			Kind: Req558, ReceivedOn: "2025-11-20", LetterDate: proto.String("2025-11-15"), RequestedRent: "860",
			RequestedFrom: proto.String("2026-02-01"), Basis: rentv1.Basis_BASIS_MIETSPIEGEL.Enum(), LandlordRef: proto.String("11.20"),
			Decision: rentv1.Decision_DECISION_PARTIAL.Enum(), DecidedOn: proto.String("2025-11-24"), AgreedRent: proto.String("840"),
			Note: proto.String("Teilzustimmung")}}, &rentv1.UpdateIncreaseRequestResponse{}), rpctest.Shape{Wrap: "request"})
	rpctest.Same(t, h, "GetRent after the decision as Boris", op("GET", "/api/rent", "", rentv1connect.RentServiceGetRentProcedure,
		&rentv1.GetRentRequest{}, &rentv1.GetRentResponse{}), plain)
	who = a
	var start string
	for _, s := range find(t, h, l).(map[string]any)["steps"].([]any) {
		if m := s.(map[string]any); m["kind"] == StepStart {
			start = m["id"].(string)
		}
	}
	rpctest.Same(t, h, "UpdateStep", op("PUT", "/api/rent/steps/"+start, `{"from":"2024-06-01","net":"750","gross":"950","kind":"start",
		"note":"laut Vertrag"}`, rentv1connect.RentServiceUpdateStepProcedure, &rentv1.UpdateStepRequest{Id: start, Step: &rentv1.StepFields{
		From: "2024-06-01", Net: proto.String("750"), Gross: proto.String("950"), Kind: StepStart, Note: proto.String("laut Vertrag")}},
		&rentv1.UpdateStepResponse{}), rpctest.Shape{Wrap: "step"})
	rpctest.Same(t, h, "UpdateStatement", op("PUT", "/api/rent/statements/"+docStatement, `{"lease_id":"`+l+`","title":"BK 2024",
		"period_from":"2024-01-01","period_to":"2024-12-31","received_on":"2025-09-15","area_m2":"60","heating_mode":"consumption",
		"remote_readable":"no","monthly_info":"yes","balance":"234","advances":"1440"}`, rentv1connect.RentServiceUpdateStatementProcedure,
		&rentv1.UpdateStatementRequest{Id: docStatement, Statement: &rentv1.StatementFields{LeaseId: proto.String(l), Title: proto.String("BK 2024"),
			PeriodFrom: proto.String("2024-01-01"), PeriodTo: proto.String("2024-12-31"), ReceivedOn: proto.String("2025-09-15"),
			AreaM2: proto.String("60"), HeatingMode: rentv1.HeatingMode_HEATING_MODE_CONSUMPTION.Enum(),
			RemoteReadable: rentv1.TriState_TRI_STATE_NO.Enum(), MonthlyInfo: rentv1.TriState_TRI_STATE_YES.Enum(), Balance: proto.String("234"),
			Advances: proto.String("1440")}}, &rentv1.UpdateStatementResponse{}), rpctest.Shape{Wrap: "statement"})
	// Lines sent as an empty list clear them through either API; no lines keep them.
	rpctest.Same(t, h, "UpdateStatement lines", op("PUT", "/api/rent/statements/"+bs, `{"lease_id":"`+l+`","title":"BK 2023","lines":[
		{"cat":"grundsteuer","label":"Grundsteuer","amount":"510"},{"cat":"verwaltung","label":"Verwaltung","amount":"120.40"}]}`,
		rentv1connect.RentServiceUpdateStatementProcedure, &rentv1.UpdateStatementRequest{Id: bs, Statement: &rentv1.StatementFields{
			LeaseId: proto.String(l), Title: proto.String("BK 2023"), Lines: []*rentv1.LineInput{
				{Cat: rentv1.Category_CATEGORY_GRUNDSTEUER, Label: "Grundsteuer", Amount: "510"},
				{Cat: rentv1.Category_CATEGORY_VERWALTUNG, Label: "Verwaltung", Amount: "120.40"}}}}, &rentv1.UpdateStatementResponse{}),
		rpctest.Shape{Wrap: "statement"})
	rpctest.Same(t, h, "UpdateStatement keeps the lines", op("PUT", "/api/rent/statements/"+bs, `{"lease_id":"`+l+`","title":"BK 2023"}`,
		rentv1connect.RentServiceUpdateStatementProcedure, &rentv1.UpdateStatementRequest{Id: bs, Statement: &rentv1.StatementFields{
			LeaseId: proto.String(l), Title: proto.String("BK 2023")}}, &rentv1.UpdateStatementResponse{}), rpctest.Shape{Wrap: "statement"})
	rpctest.Same(t, h, "UpdateStatement clears the lines", op("PUT", "/api/rent/statements/"+bs, `{"lease_id":"`+l+`","title":"BK 2023","lines":[]}`,
		rentv1connect.RentServiceUpdateStatementProcedure, &rentv1.UpdateStatementRequest{Id: bs, Statement: &rentv1.StatementFields{
			LeaseId: proto.String(l), Title: proto.String("BK 2023"), LinesSet: true}}, &rentv1.UpdateStatementResponse{}),
		rpctest.Shape{Wrap: "statement"})

	// A status change cannot run twice: the RPC confirms the proposal, REST ends it, the RPC reopens.
	confirmed := &rentv1.SetLeaseStatusResponse{}
	if rc, reason := rpctest.Call(t, h, rentv1connect.RentServiceSetLeaseStatusProcedure, &rentv1.SetLeaseStatusRequest{Id: proposed,
		Action: rentv1.LeaseAction_LEASE_ACTION_CONFIRM}, confirmed); rc != http.StatusOK {
		t.Fatalf("confirm RPC %d %q", rc, reason)
	}
	// A status answer carries no bank series and contract (REST's neither); the overview does.
	sameAsListed(t, h, "SetLeaseStatus confirm", confirmed, "lease", proposed, "series", "contract")
	if code, body := rpctest.Do(t, h, "POST", "/api/rent/leases/"+proposed+"/status", `{"action":"end"}`); code != http.StatusOK {
		t.Fatalf("end REST %d %s", code, body)
	}
	reopened := &rentv1.SetLeaseStatusResponse{}
	if rc, reason := rpctest.Call(t, h, rentv1connect.RentServiceSetLeaseStatusProcedure, &rentv1.SetLeaseStatusRequest{Id: proposed,
		Action: rentv1.LeaseAction_LEASE_ACTION_REOPEN}, reopened); rc != http.StatusOK {
		t.Fatalf("reopen RPC %d %q", rc, reason)
	}
	sameAsListed(t, h, "SetLeaseStatus reopen", reopened, "lease", proposed, "series", "contract")

	// Creating and deleting: one row of each kind through each API, the RPC's answer as REST lists it.
	created := map[string][2]string{} // kind -> REST id, RPC id
	restID := func(code int, body []byte, what string) string {
		t.Helper()
		if code != http.StatusCreated {
			t.Fatalf("%s REST %d %s", what, code, body)
		}
		return rpctest.REST(t, body).(map[string]any)["id"].(string)
	}
	rpcCall := func(what, procedure string, req, resp proto.Message) {
		t.Helper()
		if rc, reason := rpctest.Call(t, h, procedure, req, resp); rc != http.StatusOK {
			t.Fatalf("%s RPC %d %q", what, rc, reason)
		}
	}
	code, body := rpctest.Do(t, h, "POST", "/api/rent/leases", `{"title":"Stellplatz","landlord":"Muster GmbH","start_on":"2025-01-01",
		"start_rent":"60","is_shared":false}`)
	lease := &rentv1.CreateLeaseResponse{}
	rpcCall("CreateLease", rentv1connect.RentServiceCreateLeaseProcedure, &rentv1.CreateLeaseRequest{Lease: &rentv1.LeaseFields{
		Title: proto.String("Keller"), Landlord: proto.String("Muster GmbH"), City: rentv1.City_CITY_OTHER.Enum(), StartOn: proto.String("2025-02-01"),
		StartRent: proto.String("45.50"), RentKind: rentv1.RentKind_RENT_KIND_STAFFEL.Enum(), NewBuild: true, IsShared: proto.Bool(true)}}, lease)
	created["lease"] = [2]string{restID(code, body, "CreateLease"), lease.GetLease().GetId()}
	sameAsListed(t, h, "CreateLease", lease, "lease", lease.GetLease().GetId())

	code, body = rpctest.Do(t, h, "POST", "/api/rent/leases/"+l+"/steps", `{"from":"2026-08-01","net":"900","kind":"agreement"}`)
	step := &rentv1.AddStepResponse{}
	rpcCall("AddStep", rentv1connect.RentServiceAddStepProcedure, &rentv1.AddStepRequest{Id: l, Step: &rentv1.StepFields{From: "2026-09-01",
		Net: proto.String("910"), Gross: proto.String("1110"), Kind: StepOther, Note: proto.String("Stellplatz dazu")}}, step)
	created["step"] = [2]string{restID(code, body, "AddStep"), step.GetStep().GetId()}
	sameAsListed(t, h, "AddStep", step, "step", step.GetStep().GetId())

	code, body = rpctest.Do(t, h, "POST", "/api/rent/leases/"+l+"/requests", `{"kind":"558","received_on":"2025-11-21","requested_rent":"870"}`)
	request := &rentv1.AddIncreaseRequestResponse{}
	rpcCall("AddIncreaseRequest", rentv1connect.RentServiceAddIncreaseRequestProcedure, &rentv1.AddIncreaseRequestRequest{Id: l,
		Request: &rentv1.RequestFields{Kind: Req557b, ReceivedOn: "2025-11-22", RequestedRent: "880", IndexOld: proto.String("117.8"),
			IndexNew: proto.String("121.4"), Basis: rentv1.Basis_BASIS_INDEX.Enum()}}, request)
	created["request"] = [2]string{restID(code, body, "AddIncreaseRequest"), request.GetRequest().GetId()}
	sameAsListed(t, h, "AddIncreaseRequest", request, "request", request.GetRequest().GetId())

	code, body = rpctest.Do(t, h, "POST", "/api/rent/statements", `{"title":"HK 2024","lines":[{"cat":"heizung","label":"Heizung","amount":"700"}]}`)
	statement := &rentv1.CreateStatementResponse{}
	rpcCall("CreateStatement", rentv1connect.RentServiceCreateStatementProcedure, &rentv1.CreateStatementRequest{Statement: &rentv1.StatementFields{
		LeaseId: proto.String(l), Title: proto.String("BK 2022"), PeriodFrom: proto.String("2022-01-01"), PeriodTo: proto.String("2022-12-31"),
		ReceivedOn: proto.String("2023-10-01"), AreaM2: proto.String("60"), Lines: []*rentv1.LineInput{
			{Cat: rentv1.Category_CATEGORY_MUELL, Label: "Müllabfuhr", Amount: "180"},
			{Cat: rentv1.Category_CATEGORY_INSTANDHALTUNG, Label: "Reparaturen", Amount: "95.10"}},
		HeatingMode: rentv1.HeatingMode_HEATING_MODE_FLAT.Enum(), Advances: proto.String("900"), Balance: proto.String("12.30"),
		IsShared: proto.Bool(false)}}, statement)
	created["statement"] = [2]string{restID(code, body, "CreateStatement"), statement.GetStatement().GetId()}
	sameAsListed(t, h, "CreateStatement", statement, "statement", statement.GetStatement().GetId())
	rpctest.Same(t, h, "GetRent with the new rows", op("GET", "/api/rent", "", rentv1connect.RentServiceGetRentProcedure,
		&rentv1.GetRentRequest{}, &rentv1.GetRentResponse{}), plain)

	for _, d := range []struct {
		kind, path, procedure string
		req                   func(id string) proto.Message
		resp                  proto.Message
	}{
		{"step", "/api/rent/steps/", rentv1connect.RentServiceDeleteStepProcedure,
			func(id string) proto.Message { return &rentv1.DeleteStepRequest{Id: id} }, &rentv1.DeleteStepResponse{}},
		{"request", "/api/rent/requests/", rentv1connect.RentServiceDeleteIncreaseRequestProcedure,
			func(id string) proto.Message { return &rentv1.DeleteIncreaseRequestRequest{Id: id} }, &rentv1.DeleteIncreaseRequestResponse{}},
		{"statement", "/api/rent/statements/", rentv1connect.RentServiceDeleteStatementProcedure,
			func(id string) proto.Message { return &rentv1.DeleteStatementRequest{Id: id} }, &rentv1.DeleteStatementResponse{}},
		{"lease", "/api/rent/leases/", rentv1connect.RentServiceDeleteLeaseProcedure,
			func(id string) proto.Message { return &rentv1.DeleteLeaseRequest{Id: id} }, &rentv1.DeleteLeaseResponse{}},
	} {
		ids := created[d.kind]
		if code, body := rpctest.Do(t, h, "DELETE", d.path+ids[0], ""); code != http.StatusNoContent {
			t.Fatalf("delete %s REST %d %s", d.kind, code, body)
		}
		rpcCall("delete "+d.kind, d.procedure, d.req(ids[1]), d.resp)
		for _, id := range ids {
			if find(t, h, id) != nil {
				t.Errorf("%s %s still listed", d.kind, id)
			}
			rpctest.Fails(t, h, "delete "+d.kind+" again", "not_found", op("DELETE", d.path+id, "", d.procedure, d.req(id), d.resp))
		}
	}
	rpctest.Same(t, h, "GetRent after", op("GET", "/api/rent", "", rentv1connect.RentServiceGetRentProcedure,
		&rentv1.GetRentRequest{}, &rentv1.GetRentResponse{}), plain)

	// protovalidate refuses a malformed request first.
	for name, c := range map[string]struct {
		procedure string
		req       proto.Message
	}{
		"lease":  {rentv1connect.RentServiceCreateLeaseProcedure, &rentv1.CreateLeaseRequest{}},
		"amount": {rentv1connect.RentServiceCreateLeaseProcedure, &rentv1.CreateLeaseRequest{Lease: &rentv1.LeaseFields{StartRent: proto.String("1,5")}}},
		"kind": {rentv1connect.RentServiceAddStepProcedure, &rentv1.AddStepRequest{Id: l, Step: &rentv1.StepFields{From: "2025-01-01",
			Kind: "556"}}},
		"from":   {rentv1connect.RentServiceAddStepProcedure, &rentv1.AddStepRequest{Id: l, Step: &rentv1.StepFields{Kind: StepOther}}},
		"letter": {rentv1connect.RentServiceBuildIncreaseRequestLetterProcedure, &rentv1.BuildIncreaseRequestLetterRequest{Id: r}},
		"action": {rentv1connect.RentServiceSetLeaseStatusProcedure, &rentv1.SetLeaseStatusRequest{Id: l}},
	} {
		if rc, reason := rpctest.Call(t, h, c.procedure, c.req, &rentv1.GetRentResponse{}); rc != http.StatusBadRequest || reason != "invalid_argument" {
			t.Errorf("%s: RPC %d %q, want invalid_argument", name, rc, reason)
		}
	}
}
