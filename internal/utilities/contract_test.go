package utilities

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"google.golang.org/protobuf/proto"

	utilv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/utilities/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/utilities/v1/utilitiesv1connect"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	pmoney "github.com/siriusfreak/lifeholder/sdk/money"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The contract between /api/utilities and lifeholder.utilities.v1.UtilityService (ARCH-V2 §7.2):
// the switch story of the service tests (Anna's old electricity contract with readings, Abschläge
// and its meter; the basic supplier's shared welcome letter with the suggested switch; her private
// portal confirmation; the old supplier's final bill) and her private water contract, through both
// APIs, as each spouse, the answers in the REST shape (Money as its amount) and refusals by their
// code. REST writes a stored euro amount as stored ("90"), the RPC as Money with two decimals
// ("90.00"): euros reads REST's euro amounts the way Money writes them, nothing else changes. The
// meter photo is a REST upload only.

func op(method, target, body, procedure string, req, resp proto.Message) rpctest.Op {
	return rpctest.Op{Method: method, Target: target, Body: body, Procedure: procedure, Req: req, Resp: resp}
}

// euroKeys are the REST fields that hold euros (every other decimal is a quantity or a rate).
var euroKeys = map[string]bool{"abschlag": true, "base_price_year": true, "base_price_month": true, "amount": true, "balance": true,
	"cost": true, "paid_so_far": true, "abschlaege": true, "suggested_abschlag": true, "paid": true, "low": true, "high": true}

// euros rewrites REST's euro amounts as common.v1.Money writes them.
func euros(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, y := range x {
			if s, ok := y.(string); ok && euroKeys[k] {
				if d, err := decimal.NewFromString(s); err == nil {
					x[k] = pmoney.ToProto(pmoney.New(d, "EUR")).GetAmount()
				}
				continue
			}
			x[k] = euros(y)
		}
	case []any:
		for i, y := range x {
			x[i] = euros(y)
		}
	}
	return v
}

func wrapped(key string) rpctest.Shape {
	return rpctest.Shape{Rest: func(v any) any { return map[string]any{key: euros(v)} }}
}

// overview is GET /api/utilities as the current caller.
func overview(t *testing.T, h http.Handler) map[string]any {
	t.Helper()
	code, body := rpctest.Do(t, h, "GET", "/api/utilities", "")
	if code != http.StatusOK {
		t.Fatalf("overview %d %s", code, body)
	}
	return euros(rpctest.REST(t, body)).(map[string]any)
}

// listed is the row with this id under key (contract, meter, switch) in REST's overview, or a
// reading of a contract or meter; nil when there is none.
func listed(t *testing.T, h http.Handler, list, key, id string) any {
	t.Helper()
	for _, it := range overview(t, h)[list].([]any) {
		m := it.(map[string]any)
		if key == "reading" {
			for _, r := range m["readings"].([]any) {
				if r.(map[string]any)["id"] == id {
					return r
				}
			}
			continue
		}
		if row := m[key].(map[string]any); row["id"] == id {
			return row
		}
	}
	return nil
}

func TestContractUtilities(t *testing.T) {
	f := newStoryFixture(t, "2027-04-12")
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	old, err := f.svc.Create(ctx, a, Input{Kind: KindElectricity, Provider: "Stromdiscount Beispiel GmbH", CustomerNumber: "4000001",
		MeterNumber: "ZN-0000123456", SupplyFrom: ptr(day("2026-01-01")), Abschlag: dec("90"), UnitPriceCt: dec("25"),
		BasePriceYear: dec("120"), Reminders: true, PeriodStart: ptr(day("2026-01-01"))})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []struct{ day, v string }{{"2026-01-01", "10000"}, {"2026-07-01", "11050"}, {"2027-01-02", "12080"}} {
		if _, err := f.svc.AddReading(ctx, a, old.ID, ReadingInput{ReadOn: day(r.day), Value: decimal.RequireFromString(r.v)}); err != nil {
			t.Fatal(err)
		}
	}
	f.bk.bs = []finport.Booking{
		{ID: uuid.New(), OwnerID: a.UserID, BookingDate: day("2027-02-15"), Amount: decimal.NewFromInt(-90), Currency: "EUR", Name: "Stromdiscount Beispiel GmbH"},
		{ID: uuid.New(), OwnerID: a.UserID, BookingDate: day("2027-03-15"), Amount: decimal.NewFromInt(-90), Currency: "EUR", Name: "Stromdiscount Beispiel GmbH"},
	}
	welcome := f.doc(t, a, scope.Household, "basic_welcome")
	f.read(t, a, welcome)
	portal := f.doc(t, a, scope.Private, "portal_confirmation")
	f.read(t, a, portal)
	bill := f.doc(t, a, scope.Household, "final_bill_refund")
	f.read(t, a, bill)
	water, err := f.svc.Create(ctx, a, Input{Kind: KindWater, Provider: "Berliner Wasserbetriebe", Abschlag: dec("35.50"),
		Shared: ptr(false), Reminders: true})
	if err != nil {
		t.Fatal(err)
	}
	f.run(t, a)
	f.run(t, b)

	who := a
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, NewServer(f.svc), discard) },
		func(s *rpc.Servers) { NewRPCServer(f.svc).Register(s.Public) })
	plain := rpctest.Shape{Rest: euros}
	get := func(name string) any {
		t.Helper()
		return rpctest.Same(t, h, name, op("GET", "/api/utilities", "", utilitiesv1connect.UtilityServiceGetUtilitiesProcedure,
			&utilv1.GetUtilitiesRequest{}, &utilv1.GetUtilitiesResponse{}), plain)
	}
	o, m, w := old.ID.String(), old.MeterID.String(), water.ID.String()

	for _, as := range []struct {
		name string
		sc   scope.Scope
	}{{"Anna", a}, {"Boris", b}} {
		who = as.sc
		all := get("GetUtilities as " + as.name).(map[string]any)
		if n := len(all["letters"].([]any)); n != map[string]int{"Anna": 3, "Boris": 2}[as.name] {
			t.Errorf("%s sees %d letters", as.name, n)
		}
		rpctest.Same(t, h, "CheckUtilities as "+as.name, op("POST", "/api/utilities/check", "", utilitiesv1connect.UtilityServiceCheckUtilitiesProcedure,
			&utilv1.CheckUtilitiesRequest{}, &utilv1.CheckUtilitiesResponse{}), plain)
		rpctest.Same(t, h, "BackfillUtilityLetters as "+as.name, op("POST", "/api/utilities/letters/backfill", "",
			utilitiesv1connect.UtilityServiceBackfillUtilityLettersProcedure, &utilv1.BackfillUtilityLettersRequest{},
			&utilv1.BackfillUtilityLettersResponse{}), plain)
		rpctest.Same(t, h, "ScanUtilityLetter as "+as.name, op("POST", "/api/utilities/letters/scan", `{"document_id":"`+welcome.String()+`"}`,
			utilitiesv1connect.UtilityServiceScanUtilityLetterProcedure, &utilv1.ScanUtilityLetterRequest{DocumentId: welcome.String()},
			&utilv1.ScanUtilityLetterResponse{}), plain)
	}

	// Letters: the welcome letter applied as a new contract (REST), then applied again through both;
	// the portal confirmation ignored through REST, the final bill through the RPC.
	who = a
	letterID := func(doc uuid.UUID) string {
		for _, it := range overview(t, h)["letters"].([]any) {
			l := it.(map[string]any)["letter"].(map[string]any)
			if l["document_id"] == doc.String() {
				return l["id"].(string)
			}
		}
		t.Fatalf("no letter for %s", doc)
		return ""
	}
	wl, pl, bl := letterID(welcome), letterID(portal), letterID(bill)
	if code, body := rpctest.Do(t, h, "POST", "/api/utilities/letters/"+wl+"/apply", `{"fields":["supplier","supply_type","customer_number",
		"supply_from","previous_supply_to","prices","notice"],"target":"new"}`); code != http.StatusOK {
		t.Fatalf("apply REST %d %s", code, body)
	}
	rpctest.Same(t, h, "ApplyUtilityLetter again", op("POST", "/api/utilities/letters/"+wl+"/apply", `{"fields":["supplier","prices"]}`,
		utilitiesv1connect.UtilityServiceApplyUtilityLetterProcedure, &utilv1.ApplyUtilityLetterRequest{Id: wl,
			Fields: []utilv1.ApplyField{utilv1.ApplyField_APPLY_FIELD_SUPPLIER, utilv1.ApplyField_APPLY_FIELD_PRICES}},
		&utilv1.ApplyUtilityLetterResponse{}), wrapped("letter"))
	if code, body := rpctest.Do(t, h, "POST", "/api/utilities/letters/"+pl+"/ignore", ""); code != http.StatusNoContent {
		t.Fatalf("ignore REST %d %s", code, body)
	}
	if rc, reason := rpctest.Call(t, h, utilitiesv1connect.UtilityServiceIgnoreUtilityLetterProcedure, &utilv1.IgnoreUtilityLetterRequest{Id: bl},
		&utilv1.IgnoreUtilityLetterResponse{}); rc != http.StatusOK {
		t.Fatalf("ignore RPC %d %q", rc, reason)
	}
	after := get("GetUtilities after the letters").(map[string]any)
	for _, it := range after["letters"].([]any) {
		if id := it.(map[string]any)["letter"].(map[string]any)["id"]; id == pl || id == bl {
			t.Errorf("ignored letter %v still waiting", id)
		}
	}
	sws, _ := after["switches"].([]any)
	if len(sws) != 1 {
		t.Fatalf("switches %v", sws)
	}
	sw := sws[0].(map[string]any)
	swID := sw["switch"].(map[string]any)["id"].(string)
	step := sw["steps"].([]any)[0].(map[string]any)["name"].(string)

	// The spouse's refusals and the private water contract.
	who = b
	rpctest.Fails(t, h, "DeleteUtilityContract as Boris", "not_owner", op("DELETE", "/api/utilities/contracts/"+o, "",
		utilitiesv1connect.UtilityServiceDeleteUtilityContractProcedure, &utilv1.DeleteUtilityContractRequest{Id: o},
		&utilv1.DeleteUtilityContractResponse{}))
	rpctest.Fails(t, h, "UpdateUtilityContract the private one as Boris", "not_found", op("PUT", "/api/utilities/contracts/"+w,
		`{"kind":"water","provider":"x"}`, utilitiesv1connect.UtilityServiceUpdateUtilityContractProcedure, &utilv1.UpdateUtilityContractRequest{Id: w,
			Contract: &utilv1.ContractFields{Kind: utilv1.Kind_KIND_WATER, Provider: "x"}}, &utilv1.UpdateUtilityContractResponse{}))
	rpctest.Fails(t, h, "DeleteUtilityMeter as Boris", "not_owner", op("DELETE", "/api/utilities/meters/"+m, "",
		utilitiesv1connect.UtilityServiceDeleteUtilityMeterProcedure, &utilv1.DeleteUtilityMeterRequest{Id: m}, &utilv1.DeleteUtilityMeterResponse{}))
	// Boris edits the shared contract and its meter, and adds a reading (the same day replaces it).
	rpctest.Same(t, h, "UpdateUtilityContract as Boris", op("PUT", "/api/utilities/contracts/"+o, `{"kind":"electricity",
		"provider":"Stromdiscount Beispiel GmbH","payee":"Stromdiscount","customer_number":"4000001","meter_number":"ZN-0000123456",
		"unit":"kwh","unit_price_ct":"25.5","base_price_year":"120","abschlag":"95","period_start":"2026-01-01",
		"price_guarantee_until":"2026-12-31","reminders":false,"notes":"Zählerschrank im Keller","meter_id":"`+m+`","supply_type":"normal",
		"supply_from":"2026-01-01","supply_to":"2027-03-31","confirmed_on":"2025-12-01","contract_number":"V-77","min_term_until":"2026-12-31",
		"notice":{"value":4,"unit":"week","month_end":false,"anytime":false},"price_guarantee_scope":"excluding_levies",
		"bonus":{"amount":"50","kind":"new_customer","condition_months":12,"due_on":"2027-01-31"},
		"final_bill":{"on":"2027-04-20","balance":"-120"}}`, utilitiesv1connect.UtilityServiceUpdateUtilityContractProcedure,
		&utilv1.UpdateUtilityContractRequest{Id: o, Contract: &utilv1.ContractFields{Kind: utilv1.Kind_KIND_ELECTRICITY,
			Provider: "Stromdiscount Beispiel GmbH", Payee: proto.String("Stromdiscount"), CustomerNumber: proto.String("4000001"),
			MeterNumber: proto.String("ZN-0000123456"), Unit: utilv1.Unit_UNIT_KWH.Enum(), UnitPriceCt: proto.String("25.5"),
			BasePriceYear: proto.String("120"), Abschlag: proto.String("95"), PeriodStart: proto.String("2026-01-01"),
			PriceGuaranteeUntil: proto.String("2026-12-31"), Reminders: proto.Bool(false), Notes: proto.String("Zählerschrank im Keller"),
			MeterId: proto.String(m), SupplyType: utilv1.SupplyType_SUPPLY_TYPE_NORMAL.Enum(), SupplyFrom: proto.String("2026-01-01"),
			SupplyTo: proto.String("2027-03-31"), ConfirmedOn: proto.String("2025-12-01"), ContractNumber: proto.String("V-77"),
			MinTermUntil: proto.String("2026-12-31"), Notice: &utilv1.Notice{Value: proto.Int32(4), Unit: utilv1.NoticeUnit_NOTICE_UNIT_WEEK.Enum()},
			PriceGuaranteeScope: utilv1.GuaranteeScope_GUARANTEE_SCOPE_EXCLUDING_LEVIES.Enum(),
			Bonus: &utilv1.BonusInput{Amount: proto.String("50"), Kind: utilv1.BonusKind_BONUS_KIND_NEW_CUSTOMER.Enum(),
				ConditionMonths: proto.Int32(12), DueOn: proto.String("2027-01-31")},
			FinalBill: &utilv1.FinalBillInput{On: proto.String("2027-04-20"), Balance: proto.String("-120")}}},
		&utilv1.UpdateUtilityContractResponse{}), wrapped("contract"))
	rpctest.Same(t, h, "UpdateUtilityMeter as Boris", op("PUT", "/api/utilities/meters/"+m, `{"kind":"electricity","meter_number":"ZN-0000123456",
		"malo_id":"50123456789","unit":"kwh","label":"Wohnung"}`, utilitiesv1connect.UtilityServiceUpdateUtilityMeterProcedure,
		&utilv1.UpdateUtilityMeterRequest{Id: m, Meter: &utilv1.MeterFields{Kind: utilv1.Kind_KIND_ELECTRICITY, MeterNumber: proto.String("ZN-0000123456"),
			MaloId: proto.String("50123456789"), Unit: utilv1.Unit_UNIT_KWH.Enum(), Label: proto.String("Wohnung")}},
		&utilv1.UpdateUtilityMeterResponse{}), wrapped("meter"))
	rpctest.Same(t, h, "GetUtilities after Boris's edits", op("GET", "/api/utilities", "", utilitiesv1connect.UtilityServiceGetUtilitiesProcedure,
		&utilv1.GetUtilitiesRequest{}, &utilv1.GetUtilitiesResponse{}), plain)

	// The owner's writes that may run twice.
	who = a
	rpctest.Same(t, h, "AddUtilityPrice", op("POST", "/api/utilities/contracts/"+o+"/prices", `{"valid_from":"2026-07-01","unit_price_ct":"27.9",
		"base_price_month":"11.5","gross":true,"cause":"adjustment","notified_on":"2026-05-20"}`, utilitiesv1connect.UtilityServiceAddUtilityPriceProcedure,
		&utilv1.AddUtilityPriceRequest{Id: o, ValidFrom: "2026-07-01", UnitPriceCt: proto.String("27.9"), BasePriceMonth: proto.String("11.5"),
			Gross: proto.Bool(true), Cause: utilv1.PriceCause_PRICE_CAUSE_ADJUSTMENT.Enum(), NotifiedOn: proto.String("2026-05-20")},
		&utilv1.AddUtilityPriceResponse{}), wrapped("price"))
	rpctest.Same(t, h, "ConfirmUtilitySwitch", op("POST", "/api/utilities/switches/"+swID+"/confirm", "",
		utilitiesv1connect.UtilityServiceConfirmUtilitySwitchProcedure, &utilv1.ConfirmUtilitySwitchRequest{Id: swID},
		&utilv1.ConfirmUtilitySwitchResponse{}), wrapped("switch"))
	rpctest.Same(t, h, "UpdateUtilitySwitch", op("PUT", "/api/utilities/switches/"+swID, `{"meter_id":"`+m+`","from_contract_id":"`+o+`",
		"requested_on":"2027-03-20","channel":"portal","expected_start":"2027-05-01"}`, utilitiesv1connect.UtilityServiceUpdateUtilitySwitchProcedure,
		&utilv1.UpdateUtilitySwitchRequest{Id: swID, Switch: &utilv1.SwitchFields{MeterId: proto.String(m), FromContractId: proto.String(o),
			RequestedOn: proto.String("2027-03-20"), Channel: utilv1.SwitchChannel_SWITCH_CHANNEL_PORTAL.Enum(), ExpectedStart: proto.String("2027-05-01")}},
		&utilv1.UpdateUtilitySwitchResponse{}), wrapped("switch"))
	rpctest.Same(t, h, "MarkUtilitySwitchStep", op("PUT", "/api/utilities/switches/"+swID+"/steps/"+step, `{"done_on":"2027-04-10","note":"erledigt"}`,
		utilitiesv1connect.UtilityServiceMarkUtilitySwitchStepProcedure, &utilv1.MarkUtilitySwitchStepRequest{Id: swID, Step: step,
			DoneOn: proto.String("2027-04-10"), Note: proto.String("erledigt")}, &utilv1.MarkUtilitySwitchStepResponse{}), plain)
	get("GetUtilities with the step marked")
	rpctest.Same(t, h, "UnmarkUtilitySwitchStep", op("DELETE", "/api/utilities/switches/"+swID+"/steps/"+step, "",
		utilitiesv1connect.UtilityServiceUnmarkUtilitySwitchStepProcedure, &utilv1.UnmarkUtilitySwitchStepRequest{Id: swID, Step: step},
		&utilv1.UnmarkUtilitySwitchStepResponse{}), plain)
	rpctest.Fails(t, h, "CreateUtilityContract overlapping", "overlapping_supply", op("POST", "/api/utilities/contracts",
		`{"kind":"electricity","provider":"Doppelt","meter_id":"`+m+`","supply_from":"2026-03-01","supply_to":"2026-03-20"}`,
		utilitiesv1connect.UtilityServiceCreateUtilityContractProcedure, &utilv1.CreateUtilityContractRequest{Contract: &utilv1.ContractFields{
			Kind: utilv1.Kind_KIND_ELECTRICITY, Provider: "Doppelt", MeterId: proto.String(m), SupplyFrom: proto.String("2026-03-01"),
			SupplyTo: proto.String("2026-03-20")}}, &utilv1.CreateUtilityContractResponse{}))

	// The writes that cannot run twice: one row through each API, the RPC's answer as REST lists it.
	rpcCall := func(what, procedure string, req, resp proto.Message) {
		t.Helper()
		if rc, reason := rpctest.Call(t, h, procedure, req, resp); rc != http.StatusOK {
			t.Fatalf("%s RPC %d %q", what, rc, reason)
		}
	}
	// A contract's answer has its status on the server's wall-clock day, as REST's has; the overview
	// the household's day (the fake clock here), so status is left out of that comparison.
	sameAsListed := func(name string, resp proto.Message, field, list, key, id string) {
		t.Helper()
		got := euros(rpctest.RESTShape(t, resp)).(map[string]any)[field]
		ignore := []string{}
		if key == "contract" {
			ignore = append(ignore, "status")
		}
		rpctest.Equal(t, name, rpctest.Normalize(listed(t, h, list, key, id), ignore), rpctest.Normalize(got, ignore))
	}
	restID := func(what string, code int, body []byte) string {
		t.Helper()
		if code != http.StatusCreated {
			t.Fatalf("%s REST %d %s", what, code, body)
		}
		return rpctest.REST(t, body).(map[string]any)["id"].(string)
	}
	code, body := rpctest.Do(t, h, "POST", "/api/utilities/meters", `{"kind":"gas","meter_number":"G-1","label":"Therme"}`)
	restMeter := restID("CreateUtilityMeter", code, body)
	meter := &utilv1.CreateUtilityMeterResponse{}
	rpcCall("CreateUtilityMeter", utilitiesv1connect.UtilityServiceCreateUtilityMeterProcedure, &utilv1.CreateUtilityMeterRequest{
		Meter: &utilv1.MeterFields{Kind: utilv1.Kind_KIND_HEAT, MeterNumber: proto.String("W-2"), Label: proto.String("Fernwärme"),
			Conversion: proto.String("1"), Shared: proto.Bool(false)}}, meter)
	rpcMeter := meter.GetMeter().GetId()
	sameAsListed("CreateUtilityMeter", meter, "meter", "meters", "meter", rpcMeter)

	code, body = rpctest.Do(t, h, "POST", "/api/utilities/contracts", `{"kind":"gas","provider":"Gas Beispiel GmbH","meter_id":"`+restMeter+`",
		"abschlag":"60","unit":"m3","conversion":"10.2"}`)
	restContract := restID("CreateUtilityContract", code, body)
	contract := &utilv1.CreateUtilityContractResponse{}
	rpcCall("CreateUtilityContract", utilitiesv1connect.UtilityServiceCreateUtilityContractProcedure, &utilv1.CreateUtilityContractRequest{
		Contract: &utilv1.ContractFields{Kind: utilv1.Kind_KIND_HEAT, Provider: "Fernwärme Beispiel AG", MeterId: proto.String(rpcMeter),
			Abschlag: proto.String("70.25"), BasePriceYear: proto.String("240"), SupplyFrom: proto.String("2027-01-01"), Shared: proto.Bool(false),
			Notice: &utilv1.Notice{Value: proto.Int32(1), Unit: utilv1.NoticeUnit_NOTICE_UNIT_MONTH.Enum(), MonthEnd: true}}}, contract)
	rpcContract := contract.GetContract().GetId()
	sameAsListed("CreateUtilityContract", contract, "contract", "contracts", "contract", rpcContract)

	code, body = rpctest.Do(t, h, "POST", "/api/utilities/contracts/"+restContract+"/readings", `{"read_on":"2027-04-01","value":"4321.5"}`)
	restReading := restID("AddUtilityReading", code, body)
	reading := &utilv1.AddUtilityReadingResponse{}
	rpcCall("AddUtilityReading", utilitiesv1connect.UtilityServiceAddUtilityReadingProcedure, &utilv1.AddUtilityReadingRequest{Id: rpcContract,
		Reading: &utilv1.ReadingFields{ReadOn: "2027-04-02", Value: "812", Source: utilv1.Source_SOURCE_PHOTO.Enum()}}, reading)
	sameAsListed("AddUtilityReading", reading, "reading", "contracts", "reading", reading.GetReading().GetId())
	code, body = rpctest.Do(t, h, "POST", "/api/utilities/meters/"+restMeter+"/readings", `{"read_on":"2027-04-05","value":"4330","kind":"estimated"}`)
	restMeterReading := restID("AddUtilityMeterReading", code, body)
	meterReading := &utilv1.AddUtilityMeterReadingResponse{}
	rpcCall("AddUtilityMeterReading", utilitiesv1connect.UtilityServiceAddUtilityMeterReadingProcedure, &utilv1.AddUtilityMeterReadingRequest{
		Id: rpcMeter, Reading: &utilv1.ReadingFields{ReadOn: "2027-04-06", Value: "815.25", Kind: utilv1.ReadingKind_READING_KIND_SUPPLIER_ESTIMATE.Enum()}},
		meterReading)
	sameAsListed("AddUtilityMeterReading", meterReading, "reading", "meters", "reading", meterReading.GetReading().GetId())

	code, body = rpctest.Do(t, h, "POST", "/api/utilities/contracts/"+restContract+"/prices", `{"valid_from":"2027-01-01","unit_price_ct":"11"}`)
	restPrice := restID("AddUtilityPrice", code, body)
	price := &utilv1.AddUtilityPriceResponse{}
	rpcCall("AddUtilityPrice", utilitiesv1connect.UtilityServiceAddUtilityPriceProcedure, &utilv1.AddUtilityPriceRequest{Id: rpcContract,
		ValidFrom: "2027-01-01", UnitPriceCt: proto.String("12.5"), BasePriceMonth: proto.String("20"), Gross: proto.Bool(false),
		Cause: utilv1.PriceCause_PRICE_CAUSE_INITIAL.Enum(), SpecialUntil: proto.String("2027-12-31")}, price)

	code, body = rpctest.Do(t, h, "POST", "/api/utilities/switches", `{"meter_id":"`+restMeter+`","from_contract_id":"`+restContract+`","channel":"direct"}`)
	restSwitch := restID("CreateUtilitySwitch", code, body)
	created := &utilv1.CreateUtilitySwitchResponse{}
	rpcCall("CreateUtilitySwitch", utilitiesv1connect.UtilityServiceCreateUtilitySwitchProcedure, &utilv1.CreateUtilitySwitchRequest{
		Switch: &utilv1.SwitchFields{MeterId: proto.String(rpcMeter), FromContractId: proto.String(rpcContract), RequestedOn: proto.String("2027-04-01"),
			Channel: utilv1.SwitchChannel_SWITCH_CHANNEL_UNKNOWN.Enum()}}, created)
	sameAsListed("CreateUtilitySwitch", created, "switch", "switches", "switch", created.GetSwitch().GetId())
	all := get("GetUtilities with the new rows").(map[string]any)
	var prices int
	for _, it := range all["contracts"].([]any) {
		if c := it.(map[string]any); c["contract"].(map[string]any)["id"] == rpcContract {
			prices = len(c["prices"].([]any))
		}
	}
	if prices == 0 {
		t.Error("the RPC's price is not listed")
	}

	type del struct {
		what, path, procedure string
		rest, rpc             string
		req                   func(id string) proto.Message
		resp                  proto.Message
	}
	for _, d := range []del{
		{"switch", "/api/utilities/switches/", utilitiesv1connect.UtilityServiceDeleteUtilitySwitchProcedure, restSwitch, created.GetSwitch().GetId(),
			func(id string) proto.Message { return &utilv1.DeleteUtilitySwitchRequest{Id: id} }, &utilv1.DeleteUtilitySwitchResponse{}},
		{"reading", "/api/utilities/readings/", utilitiesv1connect.UtilityServiceDeleteUtilityReadingProcedure, restReading, reading.GetReading().GetId(),
			func(id string) proto.Message { return &utilv1.DeleteUtilityReadingRequest{Id: id} }, &utilv1.DeleteUtilityReadingResponse{}},
		{"meter reading", "/api/utilities/readings/", utilitiesv1connect.UtilityServiceDeleteUtilityReadingProcedure, restMeterReading,
			meterReading.GetReading().GetId(), func(id string) proto.Message { return &utilv1.DeleteUtilityReadingRequest{Id: id} },
			&utilv1.DeleteUtilityReadingResponse{}},
	} {
		if code, body := rpctest.Do(t, h, "DELETE", d.path+d.rest, ""); code != http.StatusNoContent {
			t.Fatalf("delete %s REST %d %s", d.what, code, body)
		}
		rpcCall("delete "+d.what, d.procedure, d.req(d.rpc), d.resp)
		for _, id := range []string{d.rest, d.rpc} {
			rpctest.Fails(t, h, "delete "+d.what+" again", "not_found", op("DELETE", d.path+id, "", d.procedure, d.req(id), d.resp))
		}
	}
	if code, body := rpctest.Do(t, h, "DELETE", "/api/utilities/contracts/"+restContract+"/prices/"+restPrice, ""); code != http.StatusNoContent {
		t.Fatalf("delete price REST %d %s", code, body)
	}
	rpcCall("DeleteUtilityPrice", utilitiesv1connect.UtilityServiceDeleteUtilityPriceProcedure, &utilv1.DeleteUtilityPriceRequest{Id: rpcContract,
		PriceId: price.GetPrice().GetId()}, &utilv1.DeleteUtilityPriceResponse{})
	for _, p := range [][2]string{{restContract, restPrice}, {rpcContract, price.GetPrice().GetId()}} {
		rpctest.Fails(t, h, "DeleteUtilityPrice again", "not_found", op("DELETE", "/api/utilities/contracts/"+p[0]+"/prices/"+p[1], "",
			utilitiesv1connect.UtilityServiceDeleteUtilityPriceProcedure, &utilv1.DeleteUtilityPriceRequest{Id: p[0], PriceId: p[1]},
			&utilv1.DeleteUtilityPriceResponse{}))
	}
	for _, d := range []del{
		{"contract", "/api/utilities/contracts/", utilitiesv1connect.UtilityServiceDeleteUtilityContractProcedure, restContract, rpcContract,
			func(id string) proto.Message { return &utilv1.DeleteUtilityContractRequest{Id: id} }, &utilv1.DeleteUtilityContractResponse{}},
		{"meter", "/api/utilities/meters/", utilitiesv1connect.UtilityServiceDeleteUtilityMeterProcedure, restMeter, rpcMeter,
			func(id string) proto.Message { return &utilv1.DeleteUtilityMeterRequest{Id: id} }, &utilv1.DeleteUtilityMeterResponse{}},
	} {
		if code, body := rpctest.Do(t, h, "DELETE", d.path+d.rest, ""); code != http.StatusNoContent {
			t.Fatalf("delete %s REST %d %s", d.what, code, body)
		}
		rpcCall("delete "+d.what, d.procedure, d.req(d.rpc), d.resp)
		for _, id := range []string{d.rest, d.rpc} {
			rpctest.Fails(t, h, "delete "+d.what+" again", "not_found", op("DELETE", d.path+id, "", d.procedure, d.req(id), d.resp))
		}
	}
	get("GetUtilities after")

	// protovalidate refuses a malformed request first.
	for name, c := range map[string]struct {
		procedure string
		req       proto.Message
	}{
		"contract": {utilitiesv1connect.UtilityServiceCreateUtilityContractProcedure, &utilv1.CreateUtilityContractRequest{}},
		"kind":     {utilitiesv1connect.UtilityServiceCreateUtilityContractProcedure, &utilv1.CreateUtilityContractRequest{Contract: &utilv1.ContractFields{Provider: "x"}}},
		"value": {utilitiesv1connect.UtilityServiceAddUtilityReadingProcedure, &utilv1.AddUtilityReadingRequest{Id: o,
			Reading: &utilv1.ReadingFields{ReadOn: "2027-04-01", Value: "1,5"}}},
		"read_on": {utilitiesv1connect.UtilityServiceAddUtilityMeterReadingProcedure, &utilv1.AddUtilityMeterReadingRequest{Id: m,
			Reading: &utilv1.ReadingFields{Value: "1"}}},
		"step":   {utilitiesv1connect.UtilityServiceMarkUtilitySwitchStepProcedure, &utilv1.MarkUtilitySwitchStepRequest{Id: swID, Step: "Step 1"}},
		"fields": {utilitiesv1connect.UtilityServiceApplyUtilityLetterProcedure, &utilv1.ApplyUtilityLetterRequest{Id: wl}},
		"notice": {utilitiesv1connect.UtilityServiceCreateUtilityContractProcedure, &utilv1.CreateUtilityContractRequest{Contract: &utilv1.ContractFields{
			Kind: utilv1.Kind_KIND_GAS, Provider: "x", Notice: &utilv1.Notice{Value: proto.Int32(401)}}}},
	} {
		if rc, reason := rpctest.Call(t, h, c.procedure, c.req, &utilv1.GetUtilitiesResponse{}); rc != http.StatusBadRequest || reason != "invalid_argument" {
			t.Errorf("%s: RPC %d %q, want invalid_argument", name, rc, reason)
		}
	}
}
