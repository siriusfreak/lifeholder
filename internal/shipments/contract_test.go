package shipments

import (
	"context"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	shipv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/shipments/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/shipments/v1/shipmentsv1connect"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/internal/shipments/port"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// vocabKeys are the RPC's vocabulary keys next to the carrier enums (ADR 0002 §4), which the REST
// twin does not have; vocab_test.go checks them.
var vocabKeys = []string{"carrier_key", "id_key", "carrier_keys"}

// The contract between /api/shipments and lifeholder.shipments.v1.ShipmentService (ARCH-V2
// §7.2): Anna's parcels (a private DHL one with its order and history, a shared UPS one) and
// Boris's own, and the orders and returns of the service tests (the Amazon order with the lamp
// returned and refunded, the Zalando return still waiting, the train ticket hidden, an Otto order
// to return by hand) through both APIs, as each spouse, the answers in the REST shape (Money as
// its amount, REST's limit, cursor and total as the PageInfo) and refusals by their code. A
// refresh asks only the parcel's own carrier, through either API.

func op(method, target, body, procedure string, req, resp proto.Message) rpctest.Op {
	return rpctest.Op{Method: method, Target: target, Body: body, Procedure: procedure, Req: req, Resp: resp}
}

// paged moves REST's next_cursor and total into the PageInfo.
func paged(v any) any {
	m := v.(map[string]any)
	pg := map[string]any{"next_page_token": "", "total_size": m["total"], "truncated": false}
	if n, ok := m["next_cursor"].(string); ok {
		pg["next_page_token"] = n
	}
	delete(m, "next_cursor")
	delete(m, "total")
	m["page"] = pg
	return m
}

func TestContractShipments(t *testing.T) {
	f := newPurchaseFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	// The orders and returns: Amazon (lamp returned and refunded), Zalando (waiting), the train
	// ticket (hidden), Otto (to return by hand).
	ship, refundMail := uuid.New(), uuid.New()
	at := day("2026-10-02").Add(14 * time.Hour)
	if _, err := f.svc.RecordFromMail(ctx, a, port.MailShipment{TrackingNumber: "TBA123456789012", Carrier: "amazon_logistics",
		Status: "delivered", At: &at, EmailID: ship}); err != nil {
		t.Fatal(err)
	}
	f.mail.orders[a.UserID] = []mailport.MailOrder{
		{ExtractionID: uuid.New(), EmailID: uuid.New(), Merchant: "Amazon.de", OrderRef: "302-1234567-7654321", Total: dec("64.90"),
			Currency: "EUR", OrderedOn: day("2026-09-28"), GuaranteeMonths: 36,
			Items: []mailport.PayableItem{{Desc: "Kopfhörer Sony WH-1000", Amount: dec("40.00")}, {Desc: "Plant Lamp Angseen", Amount: dec("24.90")}}},
		{ExtractionID: uuid.New(), EmailID: ship, Merchant: "Amazon.de", OrderRef: "302-1234567-7654321", OrderedOn: day("2026-09-30")},
		{ExtractionID: uuid.New(), EmailID: uuid.New(), Merchant: "Zalando", OrderRef: "10203040506", Total: dec("89.00"),
			Currency: "EUR", OrderedOn: day("2026-10-10"), Items: []mailport.PayableItem{{Desc: "Sneaker Nike Air", Amount: dec("89.00")}}},
		{ExtractionID: uuid.New(), EmailID: uuid.New(), Merchant: "Deutsche Bahn", OrderRef: "ABC123456", Total: dec("49.00"),
			Currency: "EUR", OrderedOn: day("2026-10-12")},
		{ExtractionID: uuid.New(), EmailID: uuid.New(), Merchant: "Otto", OrderRef: "OT-998877", Total: dec("120.00"), Currency: "EUR",
			OrderedOn: day("2026-11-01"), Items: []mailport.PayableItem{{Desc: "Staubsauger", Amount: dec("120.00")}}},
		{ExtractionID: uuid.New(), EmailID: uuid.New(), Merchant: "MediaMarkt", OrderRef: "MM-4711", Total: dec("299.00"), Currency: "EUR",
			OrderedOn: day("2026-11-03"), Items: []mailport.PayableItem{{Desc: "Kaffeemaschine", Amount: dec("299.00")}}},
	}
	f.mail.signals[a.UserID] = []mailport.ReturnSignal{
		{EmailID: uuid.New(), Kind: mailport.ReturnStarted, Merchant: "Amazon.de", OrderRef: "302-1234567-7654321", Item: "Plant Lamp Angseen",
			ReceivedAt: day("2026-10-05").Add(9 * time.Hour)},
		{EmailID: refundMail, Kind: mailport.RefundIssued, Merchant: "Amazon.de", OrderRef: "302-1234567-7654321", Amount: dec("24.90"),
			ReceivedAt: day("2026-10-12").Add(9 * time.Hour)},
		{EmailID: uuid.New(), Kind: mailport.ReturnStarted, Merchant: "Zalando", OrderRef: "10203040506", ReceivedAt: day("2026-10-20").Add(9 * time.Hour)},
	}
	credit := finport.Booking{ID: uuid.New(), BookingDate: day("2026-11-19"), Amount: *dec("88.00"), Currency: "EUR", Name: "Kundengutschrift",
		AccountName: "Girokonto"}
	f.books.rows[a.UserID] = []finport.Booking{
		{ID: uuid.New(), BookingDate: day("2026-10-14"), Amount: *dec("24.90"), Currency: "EUR", Name: "AMAZON PAYMENTS EUROPE",
			Purpose: "Erstattung 302-1234567-7654321"}, credit}
	f.clock.Set(day("2026-11-20").Add(9 * time.Hour))
	f.sync(t, a)
	// The parcels: Anna's private DHL one with its order and history, her shared UPS one, Boris's own.
	dhl := f.add(t, a, AddInput{TrackingNumber: "00340434161094000501", Label: "Schuhe", Shop: "Zalando", OrderRef: "10203040"})
	f.db.MustExec(t, a, `INSERT INTO shipment_events (owner_id, household_id, shipment_id, occurred_at, status, description, location, source)
		VALUES ($1, $2, $3, now() - interval '1 day', 'in_transit', 'Die Sendung wurde abgeholt', 'Berlin', 'api'),
		       ($1, $2, $3, now(), 'out_for_delivery', 'In Zustellung', NULL, 'api')`, a.UserID, f.hh.ID, dhl.ID)
	f.clock.Advance(time.Second)
	ups := f.add(t, a, AddInput{TrackingNumber: "1Z999AA10123456784", Visibility: scope.Household, Label: "Lampe"})
	f.clock.Advance(time.Second)
	boris := f.add(t, b, AddInput{TrackingNumber: "ABC123456789", Carrier: OtherCarrier, Label: "Buch"})

	who := a
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, NewServer(f.svc), discard) },
		func(s *rpc.Servers) { NewRPCServer(f.svc).Register(s.Public) })
	plain := rpctest.Shape{Ignore: vocabKeys}
	items := rpctest.Shape{Wrap: "items", Ignore: vocabKeys}
	list := rpctest.Shape{Rest: paged, Ignore: vocabKeys}
	shipment := rpctest.Shape{Wrap: "shipment", Ignore: vocabKeys}
	d, u, bo := dhl.ID.String(), ups.ID.String(), boris.ID.String()

	for _, as := range []struct {
		name string
		sc   scope.Scope
	}{{"Anna", a}, {"Boris", b}} {
		who = as.sc
		n := func(s string) string { return s + " as " + as.name }
		for _, q := range []struct {
			query string
			req   *shipv1.ListShipmentsRequest
		}{
			{"", &shipv1.ListShipmentsRequest{}},
			{"?scope=mine", &shipv1.ListShipmentsRequest{Scope: commonv1.ListScope_LIST_SCOPE_MINE}},
			{"?scope=household&active=true", &shipv1.ListShipmentsRequest{Scope: commonv1.ListScope_LIST_SCOPE_HOUSEHOLD, Active: true}},
			{"?scope=all&active=false", &shipv1.ListShipmentsRequest{Scope: commonv1.ListScope_LIST_SCOPE_ALL}},
			{"?limit=1", &shipv1.ListShipmentsRequest{PageSize: 1}},
		} {
			got := rpctest.Same(t, h, n("ListShipments"+q.query), op("GET", "/api/shipments"+q.query, "",
				shipmentsv1connect.ShipmentServiceListShipmentsProcedure, q.req, &shipv1.ListShipmentsResponse{}), list)
			// The next page through both: Same held REST's cursor equal to the RPC's token.
			if next, ok := got.(map[string]any)["next_cursor"].(string); ok && next != "" {
				rpctest.Same(t, h, n("ListShipments next page"), op("GET", "/api/shipments?limit=1&cursor="+url.QueryEscape(next), "",
					shipmentsv1connect.ShipmentServiceListShipmentsProcedure, &shipv1.ListShipmentsRequest{PageSize: 1, PageToken: next},
					&shipv1.ListShipmentsResponse{}), list)
			} else if q.query == "?limit=1" {
				t.Errorf("%s: no second page", n("ListShipments?limit=1"))
			}
		}
		rpctest.Same(t, h, n("ListCarriers"), op("GET", "/api/shipments/carriers", "", shipmentsv1connect.ShipmentServiceListCarriersProcedure,
			&shipv1.ListCarriersRequest{}, &shipv1.ListCarriersResponse{}), items)
		for _, number := range []string{"00340434161094000501", "1z 999 aa1 0123 4567 84", "x"} {
			rpctest.Same(t, h, n("DetectCarrier "+number), op("GET", "/api/shipments/detect?number="+url.QueryEscape(number), "",
				shipmentsv1connect.ShipmentServiceDetectCarrierProcedure, &shipv1.DetectCarrierRequest{Number: number},
				&shipv1.DetectCarrierResponse{}), plain)
		}
		for _, fl := range []struct {
			query string
			f     *shipv1.PurchaseFilter
		}{{"", nil}, {"?filter=active", shipv1.PurchaseFilter_PURCHASE_FILTER_ACTIVE.Enum()}, {"?filter=all", shipv1.PurchaseFilter_PURCHASE_FILTER_ALL.Enum()},
			{"?filter=hidden", shipv1.PurchaseFilter_PURCHASE_FILTER_HIDDEN.Enum()}} {
			rpctest.Same(t, h, n("ListPurchases"+fl.query), op("GET", "/api/shipments/purchases"+fl.query, "",
				shipmentsv1connect.ShipmentServiceListPurchasesProcedure, &shipv1.ListPurchasesRequest{Filter: fl.f}, &shipv1.ListPurchasesResponse{}), plain)
		}
		for _, fl := range []struct {
			query string
			f     *shipv1.ReturnFilter
		}{{"", nil}, {"?filter=all", shipv1.ReturnFilter_RETURN_FILTER_ALL.Enum()}} {
			rpctest.Same(t, h, n("ListReturns"+fl.query), op("GET", "/api/shipments/returns"+fl.query, "",
				shipmentsv1connect.ShipmentServiceListReturnsProcedure, &shipv1.ListReturnsRequest{Filter: fl.f}, &shipv1.ListReturnsResponse{}), plain)
		}
		rpctest.Same(t, h, n("GetPurchaseSummary"), op("GET", "/api/shipments/purchases/summary", "",
			shipmentsv1connect.ShipmentServiceGetPurchaseSummaryProcedure, &shipv1.GetPurchaseSummaryRequest{}, &shipv1.GetPurchaseSummaryResponse{}), plain)
		rpctest.Same(t, h, n("CheckPurchases"), op("POST", "/api/shipments/purchases/check", "",
			shipmentsv1connect.ShipmentServiceCheckPurchasesProcedure, &shipv1.CheckPurchasesRequest{}, &shipv1.CheckPurchasesResponse{}), plain)
		rpctest.Same(t, h, n("GetShipment the shared one"), op("GET", "/api/shipments/"+u, "", shipmentsv1connect.ShipmentServiceGetShipmentProcedure,
			&shipv1.GetShipmentRequest{Id: u}, &shipv1.GetShipmentResponse{}), shipment)
	}

	// Anna's orders and returns, and the spouse's refusals.
	who = a
	code, body := rpctest.Do(t, h, "GET", "/api/shipments/purchases?filter=all", "")
	if code != http.StatusOK {
		t.Fatalf("purchases %d %s", code, body)
	}
	orders := map[string]string{}
	for _, it := range rpctest.REST(t, body).(map[string]any)["items"].([]any) {
		m := it.(map[string]any)
		orders[m["shop_name"].(string)+" "+m["order_ref"].(string)] = m["id"].(string)
	}
	code, body = rpctest.Do(t, h, "GET", "/api/shipments/returns?filter=all", "")
	if code != http.StatusOK {
		t.Fatalf("returns %d %s", code, body)
	}
	var zalando string
	for _, it := range rpctest.REST(t, body).(map[string]any)["items"].([]any) {
		if m := it.(map[string]any); m["merchant"] == "Zalando" {
			zalando = m["id"].(string)
		}
	}
	amazon, otto, media := orders["Amazon.de 302-1234567-7654321"], orders["Otto OT-998877"], orders["MediaMarkt MM-4711"]
	if amazon == "" || otto == "" || media == "" || zalando == "" {
		t.Fatalf("orders %v, Zalando's return %q", orders, zalando)
	}
	who = b
	rpctest.Fails(t, h, "GetShipment Anna's private one as Boris", "not_found", op("GET", "/api/shipments/"+d, "",
		shipmentsv1connect.ShipmentServiceGetShipmentProcedure, &shipv1.GetShipmentRequest{Id: d}, &shipv1.GetShipmentResponse{}))
	rpctest.Fails(t, h, "UpdateShipment the shared one as Boris", "not_owner", op("PATCH", "/api/shipments/"+u, `{"label":"x"}`,
		shipmentsv1connect.ShipmentServiceUpdateShipmentProcedure, &shipv1.UpdateShipmentRequest{Id: u, Label: proto.String("x")},
		&shipv1.UpdateShipmentResponse{}))
	rpctest.Fails(t, h, "RefreshShipment the shared one as Boris", "not_owner", op("POST", "/api/shipments/"+u+"/refresh", "",
		shipmentsv1connect.ShipmentServiceRefreshShipmentProcedure, &shipv1.RefreshShipmentRequest{Id: u}, &shipv1.RefreshShipmentResponse{}))
	rpctest.Fails(t, h, "UpdatePurchase Anna's as Boris", "not_found", op("PATCH", "/api/shipments/purchases/"+amazon, `{"hidden":true}`,
		shipmentsv1connect.ShipmentServiceUpdatePurchaseProcedure, &shipv1.UpdatePurchaseRequest{Id: amazon, Hidden: proto.Bool(true)},
		&shipv1.UpdatePurchaseResponse{}))
	rpctest.Fails(t, h, "DecideReturn Anna's as Boris", "not_found", op("POST", "/api/shipments/returns/"+zalando+"/decide", `{"action":"dismiss"}`,
		shipmentsv1connect.ShipmentServiceDecideReturnProcedure, &shipv1.DecideReturnRequest{Id: zalando, Action: shipv1.ReturnAction_RETURN_ACTION_DISMISS},
		&shipv1.DecideReturnResponse{}))
	rpctest.Same(t, h, "GetShipment own as Boris", op("GET", "/api/shipments/"+bo, "", shipmentsv1connect.ShipmentServiceGetShipmentProcedure,
		&shipv1.GetShipmentRequest{Id: bo}, &shipv1.GetShipmentResponse{}), shipment)
	who = a
	rpctest.Same(t, h, "GetShipment with its history", op("GET", "/api/shipments/"+d, "", shipmentsv1connect.ShipmentServiceGetShipmentProcedure,
		&shipv1.GetShipmentRequest{Id: d}, &shipv1.GetShipmentResponse{}), shipment)
	rpctest.Fails(t, h, "DeleteShipment Boris's", "not_found", op("DELETE", "/api/shipments/"+bo, "",
		shipmentsv1connect.ShipmentServiceDeleteShipmentProcedure, &shipv1.DeleteShipmentRequest{Id: bo}, &shipv1.DeleteShipmentResponse{}))

	// The owner's writes that may run twice.
	rpctest.Same(t, h, "UpdateShipment", op("PATCH", "/api/shipments/"+u, `{"label":"Stehlampe","carrier":"ups","visibility":"household"}`,
		shipmentsv1connect.ShipmentServiceUpdateShipmentProcedure, &shipv1.UpdateShipmentRequest{Id: u, Label: proto.String("Stehlampe"),
			Carrier: shipv1.Carrier_CARRIER_UPS.Enum(), Visibility: commonv1.Visibility_VISIBILITY_HOUSEHOLD.Enum()}, &shipv1.UpdateShipmentResponse{}), shipment)
	f.jobs.reset()
	for _, id := range []string{d, u} {
		rpctest.Same(t, h, "RefreshShipment "+id, op("POST", "/api/shipments/"+id+"/refresh", "", shipmentsv1connect.ShipmentServiceRefreshShipmentProcedure,
			&shipv1.RefreshShipmentRequest{Id: id}, &shipv1.RefreshShipmentResponse{}), shipment)
	}
	// Only the API-tracked parcel is queued for its carrier, once per API.
	for _, j := range f.jobs.trackJobs() {
		if j.ShipmentID != dhl.ID {
			t.Errorf("a refresh queued %v", j.ShipmentID)
		}
	}
	if n := len(f.jobs.trackJobs()); n != 2 {
		t.Errorf("%d track jobs, want one per API", n)
	}
	rpctest.Same(t, h, "UpdatePurchase", op("PATCH", "/api/shipments/purchases/"+amazon, `{"garantie_months":60,"delivered_on":"2026-10-03"}`,
		shipmentsv1connect.ShipmentServiceUpdatePurchaseProcedure, &shipv1.UpdatePurchaseRequest{Id: amazon, GarantieMonths: proto.Int32(60),
			DeliveredOn: proto.String("2026-10-03")}, &shipv1.UpdatePurchaseResponse{}), rpctest.Shape{Wrap: "purchase"})
	rpctest.Same(t, h, "UpdatePurchase reset", op("PATCH", "/api/shipments/purchases/"+amazon, `{"hidden":false,"reset_delivered_on":true}`,
		shipmentsv1connect.ShipmentServiceUpdatePurchaseProcedure, &shipv1.UpdatePurchaseRequest{Id: amazon, Hidden: proto.Bool(false),
			ResetDeliveredOn: true}, &shipv1.UpdatePurchaseResponse{}), rpctest.Shape{Wrap: "purchase"})
	rpctest.Fails(t, h, "UpdatePurchase both days", "bad_request", op("PATCH", "/api/shipments/purchases/"+amazon,
		`{"delivered_on":"2026-10-03","reset_delivered_on":true}`, shipmentsv1connect.ShipmentServiceUpdatePurchaseProcedure,
		&shipv1.UpdatePurchaseRequest{Id: amazon, DeliveredOn: proto.String("2026-10-03"), ResetDeliveredOn: true}, &shipv1.UpdatePurchaseResponse{}))
	rpctest.Same(t, h, "ListRefundCandidates", op("GET", "/api/shipments/returns/"+zalando+"/candidates", "",
		shipmentsv1connect.ShipmentServiceListRefundCandidatesProcedure, &shipv1.ListRefundCandidatesRequest{Id: zalando},
		&shipv1.ListRefundCandidatesResponse{}), items)
	rpctest.Fails(t, h, "DecideReturn with a debit", "not_a_credit", op("POST", "/api/shipments/returns/"+zalando+"/decide",
		`{"action":"refunded","transaction_id":"`+uuid.NewString()+`"}`, shipmentsv1connect.ShipmentServiceDecideReturnProcedure,
		&shipv1.DecideReturnRequest{Id: zalando, Action: shipv1.ReturnAction_RETURN_ACTION_REFUNDED, TransactionId: proto.String(uuid.NewString())},
		&shipv1.DecideReturnResponse{}))

	// The writes that cannot run twice: one through each API, the RPC's answer as REST reads it.
	rpcCall := func(what, procedure string, req, resp proto.Message) {
		t.Helper()
		if rc, reason := rpctest.Call(t, h, procedure, req, resp); rc != http.StatusOK {
			t.Fatalf("%s RPC %d %q", what, rc, reason)
		}
	}
	returnOf := func(id string) any {
		t.Helper()
		code, body := rpctest.Do(t, h, "GET", "/api/shipments/returns?filter=all", "")
		if code != http.StatusOK {
			t.Fatalf("returns %d %s", code, body)
		}
		for _, it := range rpctest.REST(t, body).(map[string]any)["items"].([]any) {
			if m := it.(map[string]any); m["id"] == id {
				return m
			}
		}
		return nil
	}
	sameReturn := func(name string, resp proto.Message, id string) {
		t.Helper()
		rpctest.Equal(t, name, rpctest.Normalize(returnOf(id), nil), rpctest.Normalize(rpctest.RESTShape(t, resp).(map[string]any)["return"], nil))
	}
	decided := &shipv1.DecideReturnResponse{}
	rpcCall("DecideReturn refunded", shipmentsv1connect.ShipmentServiceDecideReturnProcedure, &shipv1.DecideReturnRequest{Id: zalando,
		Action: shipv1.ReturnAction_RETURN_ACTION_REFUNDED, TransactionId: proto.String(credit.ID.String())}, decided)
	sameReturn("DecideReturn refunded", decided, zalando)
	if code, body := rpctest.Do(t, h, "POST", "/api/shipments/returns/"+zalando+"/decide", `{"action":"reopen"}`); code != http.StatusOK {
		t.Fatalf("reopen REST %d %s", code, body)
	}
	decided = &shipv1.DecideReturnResponse{}
	rpcCall("DecideReturn dismiss", shipmentsv1connect.ShipmentServiceDecideReturnProcedure, &shipv1.DecideReturnRequest{Id: zalando,
		Action: shipv1.ReturnAction_RETURN_ACTION_DISMISS}, decided)
	sameReturn("DecideReturn dismiss", decided, zalando)

	if code, body := rpctest.Do(t, h, "POST", "/api/shipments/returns", `{"order_id":"`+otto+`","expected_amount":"120.00"}`); code != http.StatusCreated {
		t.Fatalf("start REST %d %s", code, body)
	}
	started := &shipv1.StartReturnResponse{}
	rpcCall("StartReturn", shipmentsv1connect.ShipmentServiceStartReturnProcedure, &shipv1.StartReturnRequest{OrderId: media,
		Item: proto.String("Kaffeemaschine"), ExpectedAmount: proto.String("299")}, started)
	sameReturn("StartReturn", started, started.GetReturn().GetId())
	rpctest.Same(t, h, "GetPurchaseSummary after", op("GET", "/api/shipments/purchases/summary", "",
		shipmentsv1connect.ShipmentServiceGetPurchaseSummaryProcedure, &shipv1.GetPurchaseSummaryRequest{}, &shipv1.GetPurchaseSummaryResponse{}), plain)

	code, body = rpctest.Do(t, h, "POST", "/api/shipments", `{"tracking_number":"00340434161094000502","label":"Jacke","shop":"Otto","order_ref":"OT-998877"}`)
	if code != http.StatusCreated {
		t.Fatalf("add REST %d %s", code, body)
	}
	restAdded := rpctest.REST(t, body).(map[string]any)["id"].(string)
	added := &shipv1.AddShipmentResponse{}
	rpcCall("AddShipment", shipmentsv1connect.ShipmentServiceAddShipmentProcedure, &shipv1.AddShipmentRequest{TrackingNumber: "1Z999AA10123456791",
		Carrier: shipv1.Carrier_CARRIER_UPS.Enum(), Label: proto.String("Regal"), Visibility: commonv1.Visibility_VISIBILITY_HOUSEHOLD.Enum()}, added)
	if !added.GetCreated() {
		t.Error("AddShipment: created false")
	}
	rpcAdded := added.GetShipment().GetId()
	code, body = rpctest.Do(t, h, "GET", "/api/shipments/"+rpcAdded, "")
	if code != http.StatusOK {
		t.Fatalf("get %d %s", code, body)
	}
	rpctest.Equal(t, "AddShipment", rpctest.Normalize(rpctest.REST(t, body), vocabKeys),
		rpctest.Normalize(rpctest.RESTShape(t, added).(map[string]any)["shipment"], vocabKeys))
	// The same number again answers with the tracked parcel (REST 200, created false).
	again := rpctest.Shape{Rest: func(v any) any { return map[string]any{"shipment": v, "created": false} }, Ignore: vocabKeys}
	rpctest.Same(t, h, "AddShipment again", op("POST", "/api/shipments", `{"tracking_number":"0034 0434 1610 9404 2558"}`,
		shipmentsv1connect.ShipmentServiceAddShipmentProcedure, &shipv1.AddShipmentRequest{TrackingNumber: "0034 0434 1610 9404 2558"},
		&shipv1.AddShipmentResponse{}), again)
	rpctest.Fails(t, h, "AddShipment not a number", "bad_tracking_number", op("POST", "/api/shipments", `{"tracking_number":"??????"}`,
		shipmentsv1connect.ShipmentServiceAddShipmentProcedure, &shipv1.AddShipmentRequest{TrackingNumber: "??????"}, &shipv1.AddShipmentResponse{}))
	rpctest.Fails(t, h, "AddShipment no carrier known", "unknown_carrier", op("POST", "/api/shipments", `{"tracking_number":"ABCDEFGHIJKLMNOPQRST"}`,
		shipmentsv1connect.ShipmentServiceAddShipmentProcedure, &shipv1.AddShipmentRequest{TrackingNumber: "ABCDEFGHIJKLMNOPQRST"}, &shipv1.AddShipmentResponse{}))

	if code, body := rpctest.Do(t, h, "DELETE", "/api/shipments/"+restAdded, ""); code != http.StatusNoContent {
		t.Fatalf("delete REST %d %s", code, body)
	}
	rpcCall("DeleteShipment", shipmentsv1connect.ShipmentServiceDeleteShipmentProcedure, &shipv1.DeleteShipmentRequest{Id: rpcAdded},
		&shipv1.DeleteShipmentResponse{})
	for _, id := range []string{restAdded, rpcAdded} {
		rpctest.Fails(t, h, "DeleteShipment again", "not_found", op("DELETE", "/api/shipments/"+id, "",
			shipmentsv1connect.ShipmentServiceDeleteShipmentProcedure, &shipv1.DeleteShipmentRequest{Id: id}, &shipv1.DeleteShipmentResponse{}))
	}
	rpctest.Same(t, h, "ListShipments after", op("GET", "/api/shipments", "", shipmentsv1connect.ShipmentServiceListShipmentsProcedure,
		&shipv1.ListShipmentsRequest{}, &shipv1.ListShipmentsResponse{}), list)

	// Without the orders and returns use cases both answer purchases_off.
	off := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, NewServer(&fakeUseCases{}), discard) },
		func(s *rpc.Servers) { NewRPCServer(&fakeUseCases{}).Register(s.Public) })
	rpctest.Fails(t, off, "ListPurchases off", "purchases_off", op("GET", "/api/shipments/purchases", "",
		shipmentsv1connect.ShipmentServiceListPurchasesProcedure, &shipv1.ListPurchasesRequest{}, &shipv1.ListPurchasesResponse{}))

	// protovalidate refuses a malformed request first.
	for name, c := range map[string]struct {
		procedure string
		req       proto.Message
	}{
		"number": {shipmentsv1connect.ShipmentServiceAddShipmentProcedure, &shipv1.AddShipmentRequest{TrackingNumber: "12"}},
		"page":   {shipmentsv1connect.ShipmentServiceListShipmentsProcedure, &shipv1.ListShipmentsRequest{PageSize: 501}},
		"action": {shipmentsv1connect.ShipmentServiceDecideReturnProcedure, &shipv1.DecideReturnRequest{Id: zalando}},
		"amount": {shipmentsv1connect.ShipmentServiceStartReturnProcedure, &shipv1.StartReturnRequest{OrderId: otto, ExpectedAmount: proto.String("1,5")}},
		"months": {shipmentsv1connect.ShipmentServiceUpdatePurchaseProcedure, &shipv1.UpdatePurchaseRequest{Id: amazon, GarantieMonths: proto.Int32(241)}},
		"id":     {shipmentsv1connect.ShipmentServiceGetShipmentProcedure, &shipv1.GetShipmentRequest{Id: "nope"}},
	} {
		if rc, reason := rpctest.Call(t, h, c.procedure, c.req, &shipv1.ListShipmentsResponse{}); rc != http.StatusBadRequest || reason != "invalid_argument" {
			t.Errorf("%s: RPC %d %q, want invalid_argument", name, rc, reason)
		}
	}
}
