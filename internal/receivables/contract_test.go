package receivables

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	recv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/receivables/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/receivables/v1/receivablesv1connect"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/internal/receivables/port"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The contract between /api/receivables and lifeholder.receivables.v1.ReceivableService (ARCH-V2
// §7.2): the household of the service tests (the joint Kaution proposed from the bookings and the
// rent contract, Anna's loan settled by the money coming back, a shared insurance payout with a
// credit to settle it by hand, bonus proposals, Boris's own claim) through both APIs, as the owner
// and as the spouse, the answers in the REST shape (Money as its amount) and refusals by their
// code.

func op(method, target, body, procedure string, req, resp proto.Message) rpctest.Op {
	return rpctest.Op{Method: method, Target: target, Body: body, Procedure: procedure, Req: req, Resp: resp}
}

// listed is the item id of REST's full list, as REST answers it (REST reads no single receivable).
func listed(t *testing.T, h http.Handler, id string) any {
	t.Helper()
	code, body := rpctest.Do(t, h, "GET", "/api/receivables?status=all", "")
	if code != http.StatusOK {
		t.Fatalf("list %d %s", code, body)
	}
	for _, it := range rpctest.REST(t, body).(map[string]any)["items"].([]any) {
		if it.(map[string]any)["id"] == id {
			return it
		}
	}
	t.Fatalf("%s not listed: %s", id, body)
	return nil
}

func TestContractReceivables(t *testing.T) {
	f := newFixture(t, at("2026-10-20"))
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	// The joint Kaution: proposed from the transfer to the landlord, dated by the rent contract.
	f.bookings.add(a, finport.Booking{BookingDate: day("2024-01-10"), Amount: dec("-2700"), Name: "Muster Hausverwaltung GmbH",
		CounterpartyIBAN: landlordIBAN, Shared: true, AccountName: "Gemeinschaftskonto"}, b)
	for _, rb := range rentBookings(a.UserID, day("2024-02-01"), 26, "900") {
		rb.ID, rb.Shared = uuid.Nil, true
		f.bookings.add(a, rb, b)
	}
	f.contracts.list = []RentContract{{ID: uuid.New(), Name: "Wohnung", Merchant: "Muster Hausverwaltung GmbH", Shared: true,
		Ends: dayp("2026-03-31")}}
	// Anna's loan to Boris's sister, back in full.
	iban := "DE44500105175407324931"
	out := f.bookings.add(a, finport.Booking{BookingDate: day("2026-10-01"), Amount: dec("-300"), Name: "Anna Muster",
		CounterpartyIBAN: iban, Purpose: "Leihe", AccountName: "Girokonto"})
	exp := day("2026-11-30")
	if _, err := f.svc.Create(ctx, a, Input{Kind: port.KindLoanToPerson, OriginTx: &out.ID, ExpectedBy: &exp}); err != nil {
		t.Fatal(err)
	}
	f.bookings.add(a, finport.Booking{BookingDate: day("2026-10-19"), Amount: dec("300"), Name: "ANNA MUSTER", CounterpartyIBAN: iban,
		Purpose: "zurück, danke", AccountName: "Girokonto"})
	// The shared insurance payout and a shared credit that pays most of it.
	amt := dec("500")
	payout, err := f.svc.Create(ctx, a, Input{Kind: port.KindInsurancePayout, Counterparty: "Muster Versicherung AG", Amount: &amt, Shared: true})
	if err != nil {
		t.Fatal(err)
	}
	credit := f.bookings.add(a, finport.Booking{BookingDate: day("2026-10-05"), Amount: dec("450"), Name: "Muster Versicherung AG",
		Purpose: "Schaden 123", Shared: true, AccountName: "Gemeinschaftskonto"}, b)
	// Two bonus proposals (one for each API) and Boris's own claim.
	var bonuses []string
	for _, key := range []string{"promo:a", "promo:b"} {
		bonus := dec("100")
		id, _, err := f.svc.ProposeReceivable(ctx, a, port.NewReceivable{Kind: port.KindBonus, Title: "Neukundenbonus",
			Counterparty: "Muster GmbH", Amount: &bonus, SourceKind: "subscription", SourceKey: key})
		if err != nil {
			t.Fatal(err)
		}
		bonuses = append(bonuses, id.String())
	}
	borisAmt := dec("60")
	boris, err := f.svc.Create(ctx, b, Input{Kind: port.KindRailComp, Title: "ICE 123", Counterparty: "DB", Amount: &borisAmt})
	if err != nil {
		t.Fatal(err)
	}
	f.check(t, a)
	f.check(t, b)

	who := a
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, NewServer(f.svc), discard) },
		func(s *rpc.Servers) { NewRPCServer(f.svc).Register(s.Public) })
	plain := rpctest.Shape{}
	one := rpctest.Shape{Wrap: "receivable", Ignore: []string{"updated_at"}}
	items := rpctest.Shape{Wrap: "items"}
	p, bs := payout.ID.String(), boris.ID.String()

	for _, as := range []struct {
		name string
		sc   scope.Scope
	}{{"Anna", a}, {"Boris", b}} {
		who = as.sc
		n := func(s string) string { return s + " as " + as.name }
		all := rpctest.Same(t, h, n("ListReceivables all"), op("GET", "/api/receivables?status=all", "",
			receivablesv1connect.ReceivableServiceListReceivablesProcedure, &recv1.ListReceivablesRequest{
				Status: recv1.StatusGroup_STATUS_GROUP_ALL.Enum()}, &recv1.ListReceivablesResponse{}), plain)
		if l, _ := all.(map[string]any)["items"].([]any); len(l) < 3 {
			t.Errorf("%s: %d items", n("ListReceivables"), len(l))
		}
		rpctest.Same(t, h, n("ListReceivables"), op("GET", "/api/receivables", "",
			receivablesv1connect.ReceivableServiceListReceivablesProcedure, &recv1.ListReceivablesRequest{}, &recv1.ListReceivablesResponse{}), plain)
		rpctest.Same(t, h, n("ListReceivables closed mine"), op("GET", "/api/receivables?scope=mine&status=closed", "",
			receivablesv1connect.ReceivableServiceListReceivablesProcedure, &recv1.ListReceivablesRequest{Scope: commonv1.ListScope_LIST_SCOPE_MINE,
				Status: recv1.StatusGroup_STATUS_GROUP_CLOSED.Enum()}, &recv1.ListReceivablesResponse{}), plain)
		rpctest.Same(t, h, n("ListReceivables household"), op("GET", "/api/receivables?scope=household", "",
			receivablesv1connect.ReceivableServiceListReceivablesProcedure, &recv1.ListReceivablesRequest{
				Scope: commonv1.ListScope_LIST_SCOPE_HOUSEHOLD}, &recv1.ListReceivablesResponse{}), plain)
		rpctest.Same(t, h, n("ListReceivableOrigins"), op("GET", "/api/receivables/origin-candidates", "",
			receivablesv1connect.ReceivableServiceListReceivableOriginsProcedure, &recv1.ListReceivableOriginsRequest{},
			&recv1.ListReceivableOriginsResponse{}), items)
		rpctest.Same(t, h, n("CheckReceivables"), op("POST", "/api/receivables/check", "",
			receivablesv1connect.ReceivableServiceCheckReceivablesProcedure, &recv1.CheckReceivablesRequest{},
			&recv1.CheckReceivablesResponse{}), plain)
	}
	// The spouse sees the shared payout but may change nothing of it, and not the owner's private
	// records at all.
	who = b
	rpctest.Fails(t, h, "ListReceivableCandidates as Boris", "forbidden", op("GET", "/api/receivables/"+p+"/candidates", "",
		receivablesv1connect.ReceivableServiceListReceivableCandidatesProcedure, &recv1.ListReceivableCandidatesRequest{Id: p},
		&recv1.ListReceivableCandidatesResponse{}))
	rpctest.Fails(t, h, "SetReceivableStatus as Boris", "forbidden", op("POST", "/api/receivables/"+p+"/status", `{"action":"claim"}`,
		receivablesv1connect.ReceivableServiceSetReceivableStatusProcedure, &recv1.SetReceivableStatusRequest{Id: p,
			Action: recv1.StatusAction_STATUS_ACTION_CLAIM}, &recv1.SetReceivableStatusResponse{}))
	rpctest.Fails(t, h, "UpdateReceivable Anna's proposal as Boris", "not_found", op("PUT", "/api/receivables/"+bonuses[0],
		`{"kind":"bonus"}`, receivablesv1connect.ReceivableServiceUpdateReceivableProcedure, &recv1.UpdateReceivableRequest{Id: bonuses[0],
			Kind: recv1.ReceivableKind_RECEIVABLE_KIND_BONUS}, &recv1.UpdateReceivableResponse{}))
	who = a
	rpctest.Fails(t, h, "DeleteReceivable Boris's", "not_found", op("DELETE", "/api/receivables/"+bs, "",
		receivablesv1connect.ReceivableServiceDeleteReceivableProcedure, &recv1.DeleteReceivableRequest{Id: bs},
		&recv1.DeleteReceivableResponse{}))

	// The owner's writes.
	cands := rpctest.Same(t, h, "ListReceivableCandidates", op("GET", "/api/receivables/"+p+"/candidates", "",
		receivablesv1connect.ReceivableServiceListReceivableCandidatesProcedure, &recv1.ListReceivableCandidatesRequest{Id: p},
		&recv1.ListReceivableCandidatesResponse{}), items)
	if l, _ := cands.([]any); len(l) != 1 {
		t.Fatalf("candidates %v", cands)
	}
	rpctest.Same(t, h, "SettleReceivable", op("PUT", "/api/receivables/"+p+"/settle", `{"transaction_ids":["`+credit.ID.String()+`"]}`,
		receivablesv1connect.ReceivableServiceSettleReceivableProcedure, &recv1.SettleReceivableRequest{Id: p,
			TransactionIds: []string{credit.ID.String()}}, &recv1.SettleReceivableResponse{}), one)
	who = b
	rpctest.Same(t, h, "ListReceivables settled as Boris", op("GET", "/api/receivables?status=all", "",
		receivablesv1connect.ReceivableServiceListReceivablesProcedure, &recv1.ListReceivablesRequest{
			Status: recv1.StatusGroup_STATUS_GROUP_ALL.Enum()}, &recv1.ListReceivablesResponse{}), plain)
	who = a
	rpctest.Same(t, h, "UnsettleReceivable", op("DELETE", "/api/receivables/"+p+"/settle", "",
		receivablesv1connect.ReceivableServiceUnsettleReceivableProcedure, &recv1.UnsettleReceivableRequest{Id: p},
		&recv1.UnsettleReceivableResponse{}), one)
	rpctest.Same(t, h, "UpdateReceivable", op("PUT", "/api/receivables/"+p, `{"kind":"insurance_payout","title":"Wasserschaden",
		"counterparty":"Muster Versicherung AG","reference":"Schaden 123","note":"Gutachten liegt vor","amount":"480","origin_on":"2026-09-01",
		"expected_by":"2026-11-15","claim_deadline":"2029-12-31","is_shared":true}`,
		receivablesv1connect.ReceivableServiceUpdateReceivableProcedure, &recv1.UpdateReceivableRequest{Id: p,
			Kind: recv1.ReceivableKind_RECEIVABLE_KIND_INSURANCE_PAYOUT, Title: proto.String("Wasserschaden"),
			Counterparty: proto.String("Muster Versicherung AG"), Reference: proto.String("Schaden 123"), Note: proto.String("Gutachten liegt vor"),
			Amount: proto.String("480"), OriginOn: proto.String("2026-09-01"), ExpectedBy: proto.String("2026-11-15"),
			ClaimDeadline: proto.String("2029-12-31"), IsShared: true}, &recv1.UpdateReceivableResponse{}), one)
	// A status change cannot run twice: the RPC claims, both refuse to claim again, REST takes it back.
	claimed := &recv1.SetReceivableStatusResponse{}
	if rc, reason := rpctest.Call(t, h, receivablesv1connect.ReceivableServiceSetReceivableStatusProcedure, &recv1.SetReceivableStatusRequest{
		Id: p, Action: recv1.StatusAction_STATUS_ACTION_CLAIM, On: proto.String("2026-10-10")}, claimed); rc != http.StatusOK {
		t.Fatalf("claim RPC %d %q", rc, reason)
	}
	rpctest.Equal(t, "SetReceivableStatus claim", rpctest.Normalize(listed(t, h, p), []string{"updated_at"}),
		rpctest.Normalize(rpctest.RESTShape(t, claimed).(map[string]any)["receivable"], []string{"updated_at"}))
	rpctest.Fails(t, h, "SetReceivableStatus claim again", "bad_request", op("POST", "/api/receivables/"+p+"/status", `{"action":"claim"}`,
		receivablesv1connect.ReceivableServiceSetReceivableStatusProcedure, &recv1.SetReceivableStatusRequest{Id: p,
			Action: recv1.StatusAction_STATUS_ACTION_CLAIM}, &recv1.SetReceivableStatusResponse{}))
	if code, body := rpctest.Do(t, h, "POST", "/api/receivables/"+p+"/status", `{"action":"unclaim"}`); code != http.StatusOK {
		t.Fatalf("unclaim REST %d %s", code, body)
	}
	// Confirming a proposal cannot run twice: REST confirms one, the RPC the other.
	confirmed := &recv1.SetReceivableStatusResponse{}
	if code, body := rpctest.Do(t, h, "POST", "/api/receivables/"+bonuses[0]+"/status", `{"action":"confirm"}`); code != http.StatusOK {
		t.Fatalf("confirm REST %d %s", code, body)
	}
	if rc, reason := rpctest.Call(t, h, receivablesv1connect.ReceivableServiceSetReceivableStatusProcedure,
		&recv1.SetReceivableStatusRequest{Id: bonuses[1], Action: recv1.StatusAction_STATUS_ACTION_CONFIRM}, confirmed); rc != http.StatusOK {
		t.Fatalf("confirm RPC %d %q", rc, reason)
	}
	rpctest.Equal(t, "SetReceivableStatus confirm", rpctest.Normalize(listed(t, h, bonuses[1]), nil),
		rpctest.Normalize(rpctest.RESTShape(t, confirmed).(map[string]any)["receivable"], nil))
	rpctest.Fails(t, h, "SetReceivableStatus confirm again", "bad_request", op("POST", "/api/receivables/"+bonuses[0]+"/status",
		`{"action":"confirm"}`, receivablesv1connect.ReceivableServiceSetReceivableStatusProcedure,
		&recv1.SetReceivableStatusRequest{Id: bonuses[1], Action: recv1.StatusAction_STATUS_ACTION_CONFIRM}, &recv1.SetReceivableStatusResponse{}))
	// Creating and deleting: one record through each API, the RPC's answer as REST lists it.
	if code, body := rpctest.Do(t, h, "POST", "/api/receivables", `{"kind":"flight_comp","title":"EW 123 BER-PMI","counterparty":"Eurowings",
		"amount":"400","origin_on":"2026-08-01"}`); code != http.StatusCreated {
		t.Fatalf("create REST %d %s", code, body)
	}
	created := &recv1.CreateReceivableResponse{}
	if rc, reason := rpctest.Call(t, h, receivablesv1connect.ReceivableServiceCreateReceivableProcedure, &recv1.CreateReceivableRequest{
		Kind: recv1.ReceivableKind_RECEIVABLE_KIND_REIMBURSEMENT, Title: proto.String("Dienstreise"), Counterparty: proto.String("Muster GmbH"),
		Amount: proto.String("123.40"), OriginTxId: proto.String(out.ID.String()), IsShared: true, Note: proto.String("Hotel")}, created); rc != http.StatusOK {
		t.Fatalf("create RPC %d %q", rc, reason)
	}
	rpcCreated := created.GetReceivable().GetId()
	rpctest.Equal(t, "CreateReceivable", rpctest.Normalize(listed(t, h, rpcCreated), nil),
		rpctest.Normalize(rpctest.RESTShape(t, created).(map[string]any)["receivable"], nil))
	var restCreated string
	code, body := rpctest.Do(t, h, "GET", "/api/receivables?status=all", "")
	if code != http.StatusOK {
		t.Fatal(code)
	}
	for _, it := range rpctest.REST(t, body).(map[string]any)["items"].([]any) {
		if m := it.(map[string]any); m["title"] == "EW 123 BER-PMI" {
			restCreated = m["id"].(string)
		}
	}
	if code, body := rpctest.Do(t, h, "DELETE", "/api/receivables/"+restCreated, ""); code != http.StatusNoContent {
		t.Fatalf("delete REST %d %s", code, body)
	}
	if rc, reason := rpctest.Call(t, h, receivablesv1connect.ReceivableServiceDeleteReceivableProcedure, &recv1.DeleteReceivableRequest{Id: rpcCreated},
		&recv1.DeleteReceivableResponse{}); rc != http.StatusOK {
		t.Fatalf("delete RPC %d %q", rc, reason)
	}
	for _, id := range []string{restCreated, rpcCreated} {
		rpctest.Fails(t, h, "DeleteReceivable again", "not_found", op("DELETE", "/api/receivables/"+id, "",
			receivablesv1connect.ReceivableServiceDeleteReceivableProcedure, &recv1.DeleteReceivableRequest{Id: id},
			&recv1.DeleteReceivableResponse{}))
	}
	rpctest.Same(t, h, "ListReceivables after", op("GET", "/api/receivables?status=all", "",
		receivablesv1connect.ReceivableServiceListReceivablesProcedure, &recv1.ListReceivablesRequest{
			Status: recv1.StatusGroup_STATUS_GROUP_ALL.Enum()}, &recv1.ListReceivablesResponse{}), plain)

	// protovalidate refuses a malformed request first.
	for name, c := range map[string]struct {
		procedure string
		req       proto.Message
	}{
		"kind":   {receivablesv1connect.ReceivableServiceCreateReceivableProcedure, &recv1.CreateReceivableRequest{}},
		"amount": {receivablesv1connect.ReceivableServiceCreateReceivableProcedure, &recv1.CreateReceivableRequest{Kind: recv1.ReceivableKind_RECEIVABLE_KIND_OTHER, Amount: proto.String("1,5")}},
		"settle": {receivablesv1connect.ReceivableServiceSettleReceivableProcedure, &recv1.SettleReceivableRequest{Id: p}},
		"action": {receivablesv1connect.ReceivableServiceSetReceivableStatusProcedure, &recv1.SetReceivableStatusRequest{Id: p}},
	} {
		if rc, reason := rpctest.Call(t, h, c.procedure, c.req, &recv1.ListReceivablesResponse{}); rc != http.StatusBadRequest || reason != "invalid_argument" {
			t.Errorf("%s: RPC %d %q, want invalid_argument", name, rc, reason)
		}
	}
}
