package tax

import (
	"testing"

	tv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxtrips/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/taxtrips/v1/taxtripsv1connect"
)

// lifeholder.taxtrips.v1.TripService against /api/tax/years/{year}/trips, /api/tax/trips,
// /api/tax/trip-costs, work-claims and trip-applications (contract_test.go has the fixture). The
// register is private: each spouse sees only their own trips.
func TestContractTripService(t *testing.T) {
	f := newContractFixture(t)
	f.seed()
	a, b := f.a, f.b
	trips := func(y int) rpcOp {
		return f.op("GET", "/api/tax/years/"+itoa(y)+"/trips", "", taxtripsv1connect.TripServiceListTaxTripsProcedure,
			&tv1.ListTaxTripsRequest{}, &tv1.ListTaxTripsResponse{}, map[string]any{"year": y})
	}
	byTitle := func(ov any) map[string]map[string]any {
		out := map[string]map[string]any{}
		for _, x := range list(obj(ov)["trips"]) {
			out[obj(x)["title"].(string)] = obj(x)
		}
		return out
	}
	var annas map[string]map[string]any
	var mails []any
	for _, as := range f.spouses() {
		f.as(as.sc)
		for _, y := range []int{2025, 2026} {
			ov := f.same("ListTaxTrips "+itoa(y), trips(y), "overview")
			if y != 2025 {
				continue
			}
			ts := byTitle(ov)
			if as.sc == a {
				annas = ts
				mails = list(obj(obj(ov)["applications"])["mails"])
				if ts["Messe"] == nil || ts["Schulung"] != nil || len(mails) != 3 {
					t.Fatalf("Anna's register %v, mails %v", ts, mails)
				}
			} else if ts["Schulung"] == nil || ts["Messe"] != nil {
				t.Fatalf("Boris's register %v", ts)
			}
		}
		f.same("RefreshTaxTrips", f.op("POST", "/api/tax/years/2025/trips/refresh", "", taxtripsv1connect.TripServiceRefreshTaxTripsProcedure,
			&tv1.RefreshTaxTripsRequest{}, &tv1.RefreshTaxTripsResponse{}, map[string]any{"year": 2025}), "overview")
	}
	messe := annas["Messe"]["id"].(string)
	interview := annas["Vorstellungsgespräch"]["id"].(string)
	f.as(a)
	upd := func(id, body string) rpcOp {
		return f.op("PATCH", "/api/tax/trips/"+id, body, taxtripsv1connect.TripServiceUpdateTaxTripProcedure,
			&tv1.UpdateTaxTripRequest{}, &tv1.UpdateTaxTripResponse{}, map[string]any{"id": id})
	}
	f.same("UpdateTaxTrip", upd(messe, `{"breakfasts":1,"lunches":1,"reimbursed_travel":"120.00","reimbursement_known":true,
		"note":"Standdienst"}`), "overview")
	f.same("UpdateTaxTrip status", upd(interview, `{"status":"accepted"}`), "overview")
	f.fails("UpdateTaxTrip bad km", "bad_request", upd(messe, `{"car_km":"-5"}`))

	// A trip created through each API: REST's first, then the RPC's answer against the list.
	create := f.op("POST", "/api/tax/years/2025/trips", `{"kind":"business","start_on":"2025-09-15","end_on":"2025-09-16",
		"title":"Kundentermin","destination":"Köln","car_km":"450"}`, taxtripsv1connect.TripServiceCreateTaxTripProcedure,
		&tv1.CreateTaxTripRequest{}, &tv1.CreateTaxTripResponse{}, map[string]any{"year": 2025})
	ov := f.both("CreateTaxTrip", create, "/api/tax/years/2025/trips", "overview")
	var twins []string
	for _, x := range list(obj(obj(ov)["overview"])["trips"]) {
		if obj(x)["title"] == "Kundentermin" {
			twins = append(twins, obj(x)["id"].(string))
		}
	}
	if len(twins) != 2 {
		t.Fatalf("Kundentermin twins %v", twins)
	}
	f.twinsAlike("CreateTaxTrip", obj(obj(ov)["overview"])["trips"],
		[]string{"kind", "start_on", "end_on", "title", "destination", "car_km"}, twins...)

	// Costs: one added through each API, an update twice alike, the twins deleted one each way.
	cost := f.op("POST", "/api/tax/trip-costs", `{"trip_id":"`+messe+`","kind":"lodging","label":"Hotel Muster","on":"2025-04-07",
		"amount":"238.00","breakfast":true}`, taxtripsv1connect.TripServiceAddTaxTripCostProcedure, &tv1.AddTaxTripCostRequest{},
		&tv1.AddTaxTripCostResponse{}, nil)
	ov = f.both("AddTaxTripCost", cost, "/api/tax/years/2025/trips", "overview")
	var costs []string
	for _, x := range list(obj(obj(ov)["overview"])["trips"]) {
		if obj(x)["id"] == messe {
			for _, c := range list(obj(x)["costs"]) {
				if obj(c)["label"] == "Hotel Muster" {
					costs = append(costs, obj(c)["id"].(string))
				}
			}
		}
	}
	if len(costs) != 2 {
		t.Fatalf("hotel costs %v", costs)
	}
	updCost := func(id, body string) rpcOp {
		return f.op("PATCH", "/api/tax/trip-costs/"+id, body, taxtripsv1connect.TripServiceUpdateTaxTripCostProcedure,
			&tv1.UpdateTaxTripCostRequest{}, &tv1.UpdateTaxTripCostResponse{}, map[string]any{"id": id})
	}
	delCost := func(id string) rpcOp {
		return f.op("DELETE", "/api/tax/trip-costs/"+id, "", taxtripsv1connect.TripServiceDeleteTaxTripCostProcedure,
			&tv1.DeleteTaxTripCostRequest{}, &tv1.DeleteTaxTripCostResponse{}, map[string]any{"id": id})
	}
	f.same("UpdateTaxTripCost", updCost(costs[0], `{"amount":"218.00","label":"Hotel Muster (ohne Frühstück)","breakfast":false}`), "overview")
	ov = f.both("DeleteTaxTripCost", f.twin(delCost(costs[0]), "", map[string]any{"id": costs[1]}), "/api/tax/years/2025/trips", "overview")
	for _, x := range list(obj(obj(ov)["overview"])["trips"]) {
		f.gone("DeleteTaxTripCost", obj(x)["costs"], costs...)
	}
	delTrip := func(id string) rpcOp {
		return f.op("DELETE", "/api/tax/trips/"+id, "", taxtripsv1connect.TripServiceDeleteTaxTripProcedure,
			&tv1.DeleteTaxTripRequest{}, &tv1.DeleteTaxTripResponse{}, map[string]any{"id": id})
	}
	f.both("DeleteTaxTrip", f.twin(delTrip(twins[0]), "", map[string]any{"id": twins[1]}), "/api/tax/years/2025/trips", "overview")
	f.fails("DeleteTaxTrip gone", "not_found", delTrip(twins[0]))

	// Work claims: the year's trips into the joint return, the Bewerbungskosten with a corrected
	// count, an application mail left out; each twice alike.
	claim := func(kind, body string) rpcOp {
		return f.op("PUT", "/api/tax/years/2025/work-claims/"+kind, body, taxtripsv1connect.TripServiceSetTaxWorkClaimProcedure,
			&tv1.SetTaxWorkClaimRequest{}, &tv1.SetTaxWorkClaimResponse{}, map[string]any{"year": 2025, "kind": kind})
	}
	f.same("SetTaxWorkClaim trips", claim("trips", `{"status":"accepted","share":true}`), "overview")
	f.same("SetTaxWorkClaim application", claim("application", `{"status":"accepted","count":4,"rate":"8.50","note":"vier Mappen"}`), "overview")
	f.same("SetTaxWorkClaim application detected", claim("application", `{"count_detected":true}`), "overview")
	mail := obj(mails[0])["id"].(string)
	app := func(id string, excluded bool) rpcOp {
		body := map[bool]string{true: `{"excluded":true}`, false: `{"excluded":false}`}[excluded]
		return f.op("PATCH", "/api/tax/trip-applications/"+id, body, taxtripsv1connect.TripServiceSetTaxTripApplicationProcedure,
			&tv1.SetTaxTripApplicationRequest{}, &tv1.SetTaxTripApplicationResponse{}, map[string]any{"id": id})
	}
	f.same("SetTaxTripApplication", app(mail, true), "overview")
	f.same("SetTaxTripApplication back", app(mail, false), "overview")
	f.fails("SetTaxWorkClaim move without a day", "bad_request", claim("move", `{"status":"accepted"}`))
	moveDay := map[string]any{"year": 2025, "kind": "move", "key": "2025-08-01"}
	move := f.op("PUT", "/api/tax/years/2025/work-claims/move?key=2025-08-01", `{"status":"accepted","persons":2,"extra":"350.00"}`,
		taxtripsv1connect.TripServiceSetTaxWorkClaimProcedure, &tv1.SetTaxWorkClaimRequest{}, &tv1.SetTaxWorkClaimResponse{}, moveDay)
	f.same("SetTaxWorkClaim move", move, "overview")

	// Boris reaches nothing of Anna's register, and his own answers alike.
	var parking string
	for _, x := range list(obj(f.rest("POST", "/api/tax/trip-costs", `{"trip_id":"`+messe+`","kind":"other","label":"Parken",
		"on":"2025-04-08","amount":"18.00"}`))["trips"]) {
		for _, c := range list(obj(x)["costs"]) {
			if obj(c)["label"] == "Parken" {
				parking = obj(c)["id"].(string)
			}
		}
	}
	f.as(b)
	f.fails("UpdateTaxTrip of Anna's", "not_found", upd(messe, `{"note":"x"}`))
	f.fails("DeleteTaxTrip of Anna's", "not_found", delTrip(messe))
	f.fails("AddTaxTripCost to Anna's trip", "not_found", f.op("POST", "/api/tax/trip-costs", `{"trip_id":"`+messe+`","kind":"other",
		"label":"x","on":"2025-04-07","amount":"1.00"}`, taxtripsv1connect.TripServiceAddTaxTripCostProcedure, &tv1.AddTaxTripCostRequest{},
		&tv1.AddTaxTripCostResponse{}, nil))
	f.fails("UpdateTaxTripCost of Anna's", "not_found", updCost(parking, `{"status":"excluded"}`))
	f.fails("SetTaxTripApplication of Anna's", "not_found", app(mail, true))
	f.same("SetTaxWorkClaim trips", claim("trips", `{"status":"dismissed","note":"keine Erstattung"}`), "overview")
	for _, as := range f.spouses() {
		f.as(as.sc)
		f.same("ListTaxTrips after", trips(2025), "overview")
	}
}
