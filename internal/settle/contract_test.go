package settle

import (
	"net/http"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	settlev1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/settle/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/settle/v1/settlev1connect"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The contract between /api/settle and lifeholder.settle.v1.SettleService (ARCH-V2 §7.2): the
// household of the service tests (the 60/40 split Boris set, Anna's costs on her private account and
// the joint account, Boris's transfer that settles part of it, a manual adjustment) through both
// APIs, as the owner and as the spouse, the answers in the REST shape (Money as its amount) and
// refusals by their code.

func op(method, target, body, procedure string, req, resp proto.Message) rpctest.Op {
	return rpctest.Op{Method: method, Target: target, Body: body, Procedure: procedure, Req: req, Resp: resp}
}

func TestContractSettle(t *testing.T) {
	now := time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)
	f := newFixture(t, now)
	a, b := f.hh.A, f.hh.B
	privA, privB, joint := f.household()
	f.setFixed(t, b, a.UserID, "60")
	secret := f.fin.add(finport.Outflow{OwnerID: a.UserID, AccountID: privA, BookingDate: day(2026, 10, 7), Amount: d("-123.45"),
		Name: "Apotheke am Markt", CategoryKey: "groceries"})
	f.fin.add(finport.Outflow{OwnerID: a.UserID, AccountID: privA, BookingDate: day(2026, 11, 3), Amount: d("-650"),
		Name: "REWE Markt", MerchantName: "REWE", CategoryKey: "groceries.supermarket"})
	f.fin.add(finport.Outflow{OwnerID: a.UserID, AccountID: privA, BookingDate: day(2026, 11, 10), Amount: d("-350"),
		Name: "IKEA Tempelhof", CategoryKey: "shopping.home"})
	f.fin.add(finport.Outflow{OwnerID: a.UserID, AccountID: privA, BookingDate: day(2026, 11, 11), Amount: d("-99"),
		Name: "Kino", CategoryKey: "leisure.culture"})
	f.fin.add(finport.Outflow{OwnerID: a.UserID, AccountID: joint, Shared: true, BookingDate: day(2026, 11, 4), Amount: d("-80"),
		Name: "Stadtwerke", CategoryKey: "housing.utilities"})
	f.fin.add(finport.Outflow{OwnerID: b.UserID, AccountID: privB, BookingDate: day(2026, 11, 12), Amount: d("-200"),
		Name: "Anna", CounterpartyIBAN: ibanA, CategoryKey: "transfers.other"})
	f.fin.add(finport.Outflow{OwnerID: b.UserID, AccountID: privB, BookingDate: day(2026, 11, 14), Amount: d("-41.20"),
		Name: "dm Drogerie", CategoryKey: "groceries"})
	f.fin.incomes[a.UserID], f.fin.incomes[b.UserID] = d("3100"), d("2400")
	for _, s := range []scope.Scope{a, b, a, b} {
		f.run(t, s)
	}
	if _, err := f.svc.AddEntry(t.Context(), a, EntryInput{Kind: EntryAdjustment, PayerID: a.UserID, PayeeID: b.UserID,
		Amount: d("25"), Day: day(2026, 11, 15), Note: "Geschenk für Oma"}); err != nil {
		t.Fatal(err)
	}

	who := a
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, NewServer(f.svc), discard) },
		func(s *rpc.Servers) { NewRPCServer(f.svc).Register(s.Public) })
	plain := rpctest.Shape{}
	// The N-way figures (each member's net balance, the transfer plan) are the RPC API's alone: REST
	// keeps the two-member shape (gate.go).
	overview := rpctest.Shape{Ignore: []string{"net", "transfers"}}
	month := "/api/settle/bookings?month=2026-11-01"
	getSettle := func() rpctest.Op {
		return op("GET", "/api/settle", "", settlev1connect.SettleServiceGetSettleProcedure, &settlev1.GetSettleRequest{},
			&settlev1.GetSettleResponse{})
	}
	bookings := func(m string) rpctest.Op {
		return op("GET", "/api/settle/bookings?month="+m, "", settlev1connect.SettleServiceListSettleBookingsProcedure,
			&settlev1.ListSettleBookingsRequest{Month: m}, &settlev1.ListSettleBookingsResponse{})
	}

	for _, as := range []struct {
		name string
		sc   scope.Scope
	}{{"Anna", a}, {"Boris", b}} {
		who = as.sc
		n := func(s string) string { return s + " as " + as.name }
		ov := rpctest.Same(t, h, n("GetSettle"), getSettle(), overview).(map[string]any)
		if len(ov["months"].([]any)) == 0 || len(ov["entries"].([]any)) < 2 || ov["proposal"] == nil {
			t.Fatalf("%s: a thin overview: %v", as.name, ov)
		}
		rpctest.Same(t, h, n("ListSettleBookings"), bookings("2026-11-01"), plain)
		rpctest.Same(t, h, n("ListSettleBookings October"), bookings("2026-10-15"), plain)
		rpctest.Same(t, h, n("CheckSettle"), op("POST", "/api/settle/check", "", settlev1connect.SettleServiceCheckSettleProcedure,
			&settlev1.CheckSettleRequest{}, &settlev1.CheckSettleResponse{}), plain)
	}
	// Anna's list holds her bookings, Boris's his own only.
	who = a
	if code, body := rpctest.Do(t, h, "GET", month, ""); code != http.StatusOK || len(rpctest.REST(t, body).(map[string]any)["items"].([]any)) != 4 {
		t.Fatalf("Anna's bookings %d %s", code, body)
	}

	// The spouse's refusals: Anna's private booking, her shared account, her private account, her entry.
	who = b
	var annasEntry string
	for _, e := range rpctest.REST(t, mustGet(t, h, "/api/settle")).(map[string]any)["entries"].([]any) {
		if m := e.(map[string]any); m["kind"] == "adjustment" {
			annasEntry = m["id"].(string)
		}
	}
	rpctest.Fails(t, h, "SetSettleOverride on Anna's booking", "not_found", op("PUT", "/api/settle/bookings/"+secret.String()+"/override",
		`{"mode":"exclude"}`, settlev1connect.SettleServiceSetSettleOverrideProcedure,
		&settlev1.SetSettleOverrideRequest{Id: secret.String(), Mode: settlev1.OverrideMode_OVERRIDE_MODE_EXCLUDE}, &settlev1.SetSettleOverrideResponse{}))
	rpctest.Fails(t, h, "SetSettleAccountMode on Anna's joint account", "forbidden", op("PUT", "/api/settle/accounts/"+joint.String(),
		`{"mode":"payer"}`, settlev1connect.SettleServiceSetSettleAccountModeProcedure,
		&settlev1.SetSettleAccountModeRequest{Id: joint.String(), Mode: settlev1.AccountMode_ACCOUNT_MODE_PAYER}, &settlev1.SetSettleAccountModeResponse{}))
	rpctest.Fails(t, h, "SetSettleAccountMode on Anna's private account", "not_found", op("PUT", "/api/settle/accounts/"+privA.String(),
		`{"mode":"payer"}`, settlev1connect.SettleServiceSetSettleAccountModeProcedure,
		&settlev1.SetSettleAccountModeRequest{Id: privA.String(), Mode: settlev1.AccountMode_ACCOUNT_MODE_PAYER}, &settlev1.SetSettleAccountModeResponse{}))
	rpctest.Fails(t, h, "DeleteSettleEntry of Anna's entry", "forbidden", op("DELETE", "/api/settle/entries/"+annasEntry, "",
		settlev1connect.SettleServiceDeleteSettleEntryProcedure, &settlev1.DeleteSettleEntryRequest{Id: annasEntry}, &settlev1.DeleteSettleEntryResponse{}))

	// Settings: the same change through each API answers alike; categories kept, set and cleared.
	for _, c := range []struct {
		name, body string
		req        *settlev1.UpdateSettleSettingsRequest
	}{
		{"income", `{"mode":"income","threshold":"15"}`, &settlev1.UpdateSettleSettingsRequest{Mode: settlev1.SplitMode_SPLIT_MODE_INCOME,
			Threshold: proto.String("15")}},
		{"fixed with categories", `{"mode":"fixed","fixed_user_id":"` + a.UserID.String() + `","fixed_pct":"55.5","categories":["groceries","housing"],"start_month":"2026-10-01"}`,
			&settlev1.UpdateSettleSettingsRequest{Mode: settlev1.SplitMode_SPLIT_MODE_FIXED, FixedUserId: proto.String(a.UserID.String()),
				FixedPct: proto.String("55.5"), Categories: []string{"groceries", "housing"}, StartMonth: proto.String("2026-10-01")}},
		{"categories cleared", `{"mode":"equal","categories":[]}`, &settlev1.UpdateSettleSettingsRequest{Mode: settlev1.SplitMode_SPLIT_MODE_EQUAL,
			CategoriesSet: true}},
		{"back to fixed", `{"mode":"fixed","fixed_user_id":"` + a.UserID.String() + `","fixed_pct":"60","categories":["groceries","housing","shopping.home"]}`,
			&settlev1.UpdateSettleSettingsRequest{Mode: settlev1.SplitMode_SPLIT_MODE_FIXED, FixedUserId: proto.String(a.UserID.String()),
				FixedPct: proto.String("60"), Categories: []string{"groceries", "housing", "shopping.home"}}},
	} {
		for _, as := range []scope.Scope{b, a} {
			who = as
			// The stored split forgets a fixed member outside the fixed mode, so the change is made once
			// first and both APIs then make it again on the same state.
			if code, body := rpctest.Do(t, h, "PUT", "/api/settle/settings", c.body); code != http.StatusOK {
				t.Fatalf("settings %s: %d %s", c.name, code, body)
			}
			rpctest.Same(t, h, "UpdateSettleSettings "+c.name, op("PUT", "/api/settle/settings", c.body,
				settlev1connect.SettleServiceUpdateSettleSettingsProcedure, c.req, &settlev1.UpdateSettleSettingsResponse{}),
				rpctest.Shape{Wrap: "settings"})
		}
	}
	rpctest.Fails(t, h, "UpdateSettleSettings fixed over 100", "bad_request", op("PUT", "/api/settle/settings",
		`{"mode":"fixed","fixed_user_id":"`+a.UserID.String()+`","fixed_pct":"120"}`, settlev1connect.SettleServiceUpdateSettleSettingsProcedure,
		&settlev1.UpdateSettleSettingsRequest{Mode: settlev1.SplitMode_SPLIT_MODE_FIXED, FixedUserId: proto.String(a.UserID.String()),
			FixedPct: proto.String("120")}, &settlev1.UpdateSettleSettingsResponse{}))

	// Anna's own account and booking: both APIs set the same mode twice.
	who = a
	for _, mode := range []settlev1.AccountMode{settlev1.AccountMode_ACCOUNT_MODE_PAYER, settlev1.AccountMode_ACCOUNT_MODE_JOINT} {
		short := map[settlev1.AccountMode]string{settlev1.AccountMode_ACCOUNT_MODE_PAYER: "payer", settlev1.AccountMode_ACCOUNT_MODE_JOINT: "joint"}[mode]
		rpctest.Same(t, h, "SetSettleAccountMode "+short, op("PUT", "/api/settle/accounts/"+joint.String(), `{"mode":"`+short+`"}`,
			settlev1connect.SettleServiceSetSettleAccountModeProcedure, &settlev1.SetSettleAccountModeRequest{Id: joint.String(), Mode: mode},
			&settlev1.SetSettleAccountModeResponse{}), plain)
	}
	rpctest.Same(t, h, "SetSettleOverride exclude", op("PUT", "/api/settle/bookings/"+secret.String()+"/override", `{"mode":"exclude"}`,
		settlev1connect.SettleServiceSetSettleOverrideProcedure, &settlev1.SetSettleOverrideRequest{Id: secret.String(),
			Mode: settlev1.OverrideMode_OVERRIDE_MODE_EXCLUDE}, &settlev1.SetSettleOverrideResponse{}), plain)
	f.run(t, a)
	rpctest.Same(t, h, "ListSettleBookings October after the override", bookings("2026-10-01"), plain)

	// Entries: one through each API, the RPC's answer as REST lists it; deleting twice fails alike.
	code, body := rpctest.Do(t, h, "POST", "/api/settle/entries", `{"kind":"transfer","payer_id":"`+b.UserID.String()+`","payee_id":"`+
		a.UserID.String()+`","amount":"100","day":"2026-11-18","note":"bar"}`)
	if code != http.StatusCreated {
		t.Fatalf("create REST %d %s", code, body)
	}
	restEntry := rpctest.REST(t, body).(map[string]any)["id"].(string)
	created := &settlev1.CreateSettleEntryResponse{}
	if rc, reason := rpctest.Call(t, h, settlev1connect.SettleServiceCreateSettleEntryProcedure, &settlev1.CreateSettleEntryRequest{
		Kind: settlev1.EntryKind_ENTRY_KIND_ADJUSTMENT, PayerId: a.UserID.String(), PayeeId: b.UserID.String(), Amount: "12.50",
		Day: "2026-11-19", Note: proto.String("Pfand")}, created); rc != http.StatusOK {
		t.Fatalf("create RPC %d %q", rc, reason)
	}
	rpcEntry := created.GetEntry().GetId()
	var listed any
	for _, e := range rpctest.REST(t, mustGet(t, h, "/api/settle")).(map[string]any)["entries"].([]any) {
		if e.(map[string]any)["id"] == rpcEntry {
			listed = e
		}
	}
	rpctest.Equal(t, "CreateSettleEntry", rpctest.Normalize(listed, nil),
		rpctest.Normalize(rpctest.RESTShape(t, created).(map[string]any)["entry"], nil))
	rpctest.Same(t, h, "GetSettle with both entries", getSettle(), overview)
	rpctest.Fails(t, h, "CreateSettleEntry to oneself", "bad_request", op("POST", "/api/settle/entries", `{"kind":"transfer","payer_id":"`+
		a.UserID.String()+`","payee_id":"`+a.UserID.String()+`","amount":"1","day":"2026-11-18"}`,
		settlev1connect.SettleServiceCreateSettleEntryProcedure, &settlev1.CreateSettleEntryRequest{Kind: settlev1.EntryKind_ENTRY_KIND_TRANSFER,
			PayerId: a.UserID.String(), PayeeId: a.UserID.String(), Amount: "1", Day: "2026-11-18"}, &settlev1.CreateSettleEntryResponse{}))
	if code, body := rpctest.Do(t, h, "DELETE", "/api/settle/entries/"+restEntry, ""); code != http.StatusNoContent {
		t.Fatalf("delete REST %d %s", code, body)
	}
	if rc, reason := rpctest.Call(t, h, settlev1connect.SettleServiceDeleteSettleEntryProcedure, &settlev1.DeleteSettleEntryRequest{Id: rpcEntry},
		&settlev1.DeleteSettleEntryResponse{}); rc != http.StatusOK {
		t.Fatalf("delete RPC %d %q", rc, reason)
	}
	for _, as := range []scope.Scope{a, b} {
		who = as
		rpctest.Same(t, h, "GetSettle after", getSettle(), overview)
	}

	// protovalidate refuses a malformed request first.
	for name, c := range map[string]struct {
		procedure string
		req       proto.Message
	}{
		"mode":   {settlev1connect.SettleServiceUpdateSettleSettingsProcedure, &settlev1.UpdateSettleSettingsRequest{}},
		"pct":    {settlev1connect.SettleServiceUpdateSettleSettingsProcedure, &settlev1.UpdateSettleSettingsRequest{Mode: settlev1.SplitMode_SPLIT_MODE_FIXED, FixedPct: proto.String("1,5")}},
		"amount": {settlev1connect.SettleServiceCreateSettleEntryProcedure, &settlev1.CreateSettleEntryRequest{Kind: settlev1.EntryKind_ENTRY_KIND_TRANSFER, PayerId: a.UserID.String(), PayeeId: b.UserID.String(), Day: "2026-11-01"}},
		"day":    {settlev1connect.SettleServiceCreateSettleEntryProcedure, &settlev1.CreateSettleEntryRequest{Kind: settlev1.EntryKind_ENTRY_KIND_TRANSFER, PayerId: a.UserID.String(), PayeeId: b.UserID.String(), Amount: "1"}},
		"month":  {settlev1connect.SettleServiceListSettleBookingsProcedure, &settlev1.ListSettleBookingsRequest{Month: "2026-11"}},
		"id":     {settlev1connect.SettleServiceSetSettleOverrideProcedure, &settlev1.SetSettleOverrideRequest{Id: "x", Mode: settlev1.OverrideMode_OVERRIDE_MODE_AUTO}},
	} {
		if rc, reason := rpctest.Call(t, h, c.procedure, c.req, &settlev1.GetSettleResponse{}); rc != http.StatusBadRequest || reason != "invalid_argument" {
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
