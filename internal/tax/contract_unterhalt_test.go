package tax

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	uv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxunterhalt/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxunterhalt/v1/taxunterhaltv1connect"
)

// lifeholder.taxunterhalt.v1.UnterhaltService against /api/tax/years/{year}/unterhalt and
// /api/tax/years/{year}/donations (contract_test.go has the fixture). The register is private but
// for what its owner moves into the joint return; the shared account's donation both see.
func TestContractUnterhaltService(t *testing.T) {
	f := newContractFixture(t)
	f.seed()
	a, b := f.a, f.b
	// Anna's monthly transfers to a relative abroad, Boris's one transfer, and donations: one
	// from the shared account, one private.
	for m := time.January; m <= time.December; m++ {
		f.reg.out = append(f.reg.out, Outflow{ID: uuid.New(), OwnerID: a.UserID, BookingDate: day(2025, m, 5), Amount: dec("-400"),
			Currency: "EUR", Name: "Vater Muster", CounterpartyIBAN: "PL61 1090 1014 0000 0712 1981 2874", Purpose: "Unterhalt"})
	}
	f.reg.out = append(f.reg.out,
		Outflow{ID: uuid.New(), OwnerID: b.UserID, BookingDate: day(2025, 2, 1), Amount: dec("-900"), Currency: "EUR",
			Name: "Olena Muster", CounterpartyIBAN: "UA22 3052 9900 0002 6001 2345 6789 0"},
		Outflow{ID: uuid.New(), OwnerID: a.UserID, BookingDate: day(2025, 4, 2), Amount: dec("-50"), Currency: "EUR",
			Name: "Muster Kinderhilfe e.V.", Purpose: "Spende", Shared: true},
		Outflow{ID: uuid.New(), OwnerID: a.UserID, BookingDate: day(2025, 5, 2), Amount: dec("-500"), Currency: "EUR",
			Name: "Tierheim Muster e.V.", Purpose: "Spende"})
	get := func(y int) rpcOp {
		return f.op("GET", "/api/tax/years/"+itoa(y)+"/unterhalt", "", taxunterhaltv1connect.UnterhaltServiceGetTaxUnterhaltProcedure,
			&uv1.GetTaxUnterhaltRequest{}, &uv1.GetTaxUnterhaltResponse{}, map[string]any{"year": y})
	}
	refresh := f.op("POST", "/api/tax/years/2025/unterhalt/refresh", "", taxunterhaltv1connect.UnterhaltServiceRefreshTaxUnterhaltProcedure,
		&uv1.RefreshTaxUnterhaltRequest{}, &uv1.RefreshTaxUnterhaltResponse{}, map[string]any{"year": 2025})
	var annas, borisRec, father, privateDonation, sharedDonation string
	for _, as := range f.spouses() {
		f.as(as.sc)
		f.same("RefreshTaxUnterhalt", refresh, "overview")
		for _, y := range []int{2025, 2026} {
			ov := obj(f.same("GetTaxUnterhalt "+itoa(y), get(y), "overview"))
			if y != 2025 {
				continue
			}
			for _, r := range list(ov["recipients"]) {
				switch m := obj(r); {
				case as.sc == a && m["label"] == "Mutter":
					annas = m["id"].(string)
				case as.sc == a && m["iban_country"] == "PL":
					father = m["id"].(string)
				case as.sc == b:
					borisRec = m["id"].(string)
				}
			}
			for _, d := range list(ov["donations"]) {
				m := obj(d)
				switch {
				case as.sc == a && m["visibility"] == "private":
					privateDonation = m["id"].(string)
				case as.sc == b && m["visibility"] == "household":
					sharedDonation = m["id"].(string)
				case as.sc == b:
					t.Errorf("Boris sees Anna's private donation %v", m)
				}
			}
		}
	}
	if annas == "" || father == "" || borisRec == "" || privateDonation == "" || sharedDonation == "" {
		t.Fatalf("register: %q %q %q, donations %q %q", annas, father, borisRec, privateDonation, sharedDonation)
	}

	f.as(a)
	f.same("SetTaxUnterhaltSettings", f.op("PUT", "/api/tax/years/2025/unterhalt/settings", `{"net_income":"41000","children":1}`,
		taxunterhaltv1connect.UnterhaltServiceSetTaxUnterhaltSettingsProcedure, &uv1.SetTaxUnterhaltSettingsRequest{},
		&uv1.SetTaxUnterhaltSettingsResponse{}, map[string]any{"year": 2025}), "overview")
	rec := func(id, body string) rpcOp {
		return f.op("PATCH", "/api/tax/years/2025/unterhalt/recipients/"+id, body, taxunterhaltv1connect.UnterhaltServiceUpdateTaxUnterhaltRecipientProcedure,
			&uv1.UpdateTaxUnterhaltRecipientRequest{}, &uv1.UpdateTaxUnterhaltRecipientResponse{}, map[string]any{"year": 2025, "id": id})
	}
	year := func(id, body string) rpcOp {
		return f.op("PUT", "/api/tax/years/2025/unterhalt/recipients/"+id+"/year", body, taxunterhaltv1connect.UnterhaltServiceSetTaxUnterhaltYearProcedure,
			&uv1.SetTaxUnterhaltYearRequest{}, &uv1.SetTaxUnterhaltYearResponse{}, map[string]any{"year": 2025, "id": id})
	}
	f.same("UpdateTaxUnterhaltRecipient", rec(father, `{"label":"Vater","status":"confirmed","relation":"parent","country":"PL",
		"birth_year":1955,"assets_ok":true,"household_group":"eltern","household_size":2}`), "overview")
	f.same("UpdateTaxUnterhaltRecipient clear", rec(father, `{"clear_assets":true,"exemption":""}`), "overview")
	f.same("UpdateTaxUnterhaltRecipient assets", rec(father, `{"assets_ok":true}`), "overview")
	f.same("SetTaxUnterhaltYear", year(father, `{"income":"1800","income_kind":"pension","kv_pv":"240","co_payers":"0",
		"erklaerung":true,"proof":true,"beduerftig":true}`), "overview")
	// A malformed amount: REST's parser refuses it, protovalidate the RPC's request already.
	f.refused("SetTaxUnterhaltYear bad income", "bad_request", "invalid_argument", year(father, `{"income":"x1"}`))
	accept := func(id string) rpcOp {
		return f.op("POST", "/api/tax/years/2025/unterhalt/recipients/"+id+"/accept", "", taxunterhaltv1connect.UnterhaltServiceAcceptTaxUnterhaltProcedure,
			&uv1.AcceptTaxUnterhaltRequest{}, &uv1.AcceptTaxUnterhaltResponse{}, map[string]any{"year": 2025, "id": id})
	}
	withdraw := func(id string) rpcOp {
		return f.op("DELETE", "/api/tax/years/2025/unterhalt/recipients/"+id+"/accept", "", taxunterhaltv1connect.UnterhaltServiceWithdrawTaxUnterhaltProcedure,
			&uv1.WithdrawTaxUnterhaltRequest{}, &uv1.WithdrawTaxUnterhaltResponse{}, map[string]any{"year": 2025, "id": id})
	}
	f.fails("AcceptTaxUnterhalt without a payment", "not_found", accept(annas))
	f.same("AcceptTaxUnterhalt", accept(father), "overview")
	f.as(b)
	f.same("GetTaxUnterhalt with Anna's accepted amount", get(2025), "overview")
	// A withdrawal through REST, the acceptance again, and one through the RPC.
	f.as(a)
	f.rest("DELETE", "/api/tax/years/2025/unterhalt/recipients/"+father+"/accept", "")
	f.rest("POST", "/api/tax/years/2025/unterhalt/recipients/"+father+"/accept", "")
	f.rpcThenREST("WithdrawTaxUnterhalt", withdraw(father), "/api/tax/years/2025/unterhalt", "overview")
	f.fails("WithdrawTaxUnterhalt again", "not_found", withdraw(father))

	// Payments: one added through each API, an update twice alike, the twins deleted one each way.
	pay := f.op("POST", "/api/tax/years/2025/unterhalt/payments", `{"recipient_id":"`+father+`","booking_date":"2025-12-20",
		"amount":"250.00","channel":"cash"}`, taxunterhaltv1connect.UnterhaltServiceCreateTaxUnterhaltPaymentProcedure,
		&uv1.CreateTaxUnterhaltPaymentRequest{}, &uv1.CreateTaxUnterhaltPaymentResponse{}, map[string]any{"year": 2025})
	ov := obj(obj(f.both("CreateTaxUnterhaltPayment", pay, "/api/tax/years/2025/unterhalt", "overview"))["overview"])
	var cash []string
	for _, p := range list(ov["payments"]) {
		if m := obj(p); m["channel"] == "cash" {
			cash = append(cash, m["id"].(string))
		}
	}
	if len(cash) != 2 {
		t.Fatalf("cash payments %v", cash)
	}
	f.twinsAlike("CreateTaxUnterhaltPayment", ov["payments"], []string{"recipient_id", "booking_date", "amount", "channel"}, cash...)
	payment := func(method, id, body string, req, resp proto.Message) rpcOp {
		return f.op(method, "/api/tax/years/2025/unterhalt/payments/"+id, body, map[string]string{
			"PATCH":  taxunterhaltv1connect.UnterhaltServiceUpdateTaxUnterhaltPaymentProcedure,
			"DELETE": taxunterhaltv1connect.UnterhaltServiceDeleteTaxUnterhaltPaymentProcedure}[method], req, resp,
			map[string]any{"year": 2025, "id": id})
	}
	f.same("UpdateTaxUnterhaltPayment", payment("PATCH", cash[0], `{"channel":"remittance","excluded":false}`,
		&uv1.UpdateTaxUnterhaltPaymentRequest{}, &uv1.UpdateTaxUnterhaltPaymentResponse{}), "overview")
	ov = obj(obj(f.both("DeleteTaxUnterhaltPayment", f.twin(payment("DELETE", cash[0], "", &uv1.DeleteTaxUnterhaltPaymentRequest{},
		&uv1.DeleteTaxUnterhaltPaymentResponse{}), "", map[string]any{"year": 2025, "id": cash[1]}), "/api/tax/years/2025/unterhalt", "overview"))["overview"])
	f.gone("DeleteTaxUnterhaltPayment", ov["payments"], cash...)

	// Recipients: one created through each API, the twins deleted one each way.
	create := f.op("POST", "/api/tax/years/2025/unterhalt/recipients", `{"label":"Tante","relation":"other","country":"UA"}`,
		taxunterhaltv1connect.UnterhaltServiceCreateTaxUnterhaltRecipientProcedure, &uv1.CreateTaxUnterhaltRecipientRequest{},
		&uv1.CreateTaxUnterhaltRecipientResponse{}, map[string]any{"year": 2025})
	ov = obj(obj(f.both("CreateTaxUnterhaltRecipient", create, "/api/tax/years/2025/unterhalt", "overview"))["overview"])
	var aunts []string
	for _, r := range list(ov["recipients"]) {
		if m := obj(r); m["label"] == "Tante" {
			aunts = append(aunts, m["id"].(string))
		}
	}
	if len(aunts) != 2 {
		t.Fatalf("aunts %v", aunts)
	}
	f.twinsAlike("CreateTaxUnterhaltRecipient", ov["recipients"], []string{"label", "relation", "country"}, aunts...)
	del := func(id string) rpcOp {
		return f.op("DELETE", "/api/tax/years/2025/unterhalt/recipients/"+id, "", taxunterhaltv1connect.UnterhaltServiceDeleteTaxUnterhaltRecipientProcedure,
			&uv1.DeleteTaxUnterhaltRecipientRequest{}, &uv1.DeleteTaxUnterhaltRecipientResponse{}, map[string]any{"year": 2025, "id": id})
	}
	f.both("DeleteTaxUnterhaltRecipient", f.twin(del(aunts[0]), "", map[string]any{"year": 2025, "id": aunts[1]}),
		"/api/tax/years/2025/unterhalt", "overview")

	// Donations: Anna dismisses and restores her private one; Boris the shared one.
	donation := func(id, status string) rpcOp {
		return f.op("PATCH", "/api/tax/years/2025/donations/"+id, `{"status":"`+status+`"}`, taxunterhaltv1connect.UnterhaltServiceUpdateTaxDonationProcedure,
			&uv1.UpdateTaxDonationRequest{}, &uv1.UpdateTaxDonationResponse{}, map[string]any{"year": 2025, "id": id})
	}
	f.same("UpdateTaxDonation", donation(privateDonation, "dismissed"), "overview")
	f.same("UpdateTaxDonation back", donation(privateDonation, "detected"), "overview")

	// Boris reaches nothing of Anna's register.
	f.as(b)
	f.fails("UpdateTaxDonation of Anna's shared", "not_found", donation(sharedDonation, "dismissed"))
	f.fails("UpdateTaxDonation of Anna's private", "not_found", donation(privateDonation, "dismissed"))
	f.fails("UpdateTaxUnterhaltRecipient of Anna's", "not_found", rec(father, `{"label":"x"}`))
	f.fails("SetTaxUnterhaltYear of Anna's", "not_found", year(father, `{"proof":false}`))
	f.fails("AcceptTaxUnterhalt of Anna's", "not_found", accept(father))
	f.fails("DeleteTaxUnterhaltRecipient of Anna's", "not_found", del(father))
	f.fails("UpdateTaxUnterhaltPayment of Anna's", "not_found", payment("PATCH", cash[1], `{"excluded":true}`,
		&uv1.UpdateTaxUnterhaltPaymentRequest{}, &uv1.UpdateTaxUnterhaltPaymentResponse{}))
	f.same("UpdateTaxUnterhaltRecipient own", rec(borisRec, `{"status":"dismissed"}`), "overview")
	for _, as := range f.spouses() {
		f.as(as.sc)
		f.same("GetTaxUnterhalt after", get(2025), "overview")
	}
}
