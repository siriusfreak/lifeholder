package networth

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	networthv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/networth/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/networth/v1/networthv1connect"
	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
	investport "github.com/siriusfreak/lifeholder/internal/invest/port"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The contract between /api/networth and lifeholder.networth.v1.NetWorthService (ARCH-V2 §7.2): the
// household of the service tests (the joint account at 70/30, each member's private account, Anna's
// Tagesgeld with its teaser rate, Boris's opted-in savings and his private depot, the shared car
// depreciating, Anna's watch, the Klarna sofa paid twice from the joint account, a shared Kaution)
// through both APIs and both views, as the owner and as the spouse, the answers in the REST shape
// (Money as its amount) and refusals by their code.

func op(method, target, body, procedure string, req, resp proto.Message) rpctest.Op {
	return rpctest.Op{Method: method, Target: target, Body: body, Procedure: procedure, Req: req, Resp: resp}
}

func TestContractNetWorth(t *testing.T) {
	f := newFixture(t, today)
	ctx := context.Background()
	joint, privA, privB := household(f)
	a, b := f.hh.A, f.hh.B
	tg := f.fin.add(finport.AccountBalance{OwnerID: a.UserID, Name: "Tagesgeld", Kind: "savings", Currency: "EUR", Balance: mp("20000"),
		BalanceAt: balAt("2026-11-20")})
	bSavings := f.fin.add(finport.AccountBalance{OwnerID: b.UserID, Name: "B Tagesgeld", Kind: "savings", Currency: "EUR",
		Balance: mp("5000.00"), BalanceAt: balAt("2026-11-20")})
	if err := f.svc.SetOptIn(ctx, b, ItemKey{ItemBank, bSavings.ID}, true); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.SetShares(ctx, a, ItemKey{ItemBank, joint.ID}, []Share{{a.UserID, m("70")}, {b.UserID, m("30")}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SaveTerm(ctx, a, SavingsTerm{AccountID: tg.ID, Rate: m("3.50"), PromoUntil: dp("2027-01-31"), FollowRate: mp("1.50")}); err != nil {
		t.Fatal(err)
	}
	car, err := f.svc.CreateAsset(ctx, a, Asset{Kind: AssetCar, Name: "VW Golf", Value: m("0"), Shared: true, Linear: true,
		PurchasePrice: mp("24000"), AcquiredOn: dp("2024-11-21"), DepreciationYrs: 8, ResidualValue: m("4000")})
	if err != nil {
		t.Fatal(err)
	}
	watch, err := f.svc.CreateAsset(ctx, a, Asset{Kind: AssetValuables, Name: "Uhr", Value: m("3000"), Note: "Erbstück"})
	if err != nil {
		t.Fatal(err)
	}
	sofa, err := f.svc.CreateLiability(ctx, a, Liability{Kind: LiabilityInstallment, Name: "Sofa", Creditor: "Klarna", MatchText: "Klarna",
		Principal: m("900"), AnnualRate: mp("0"), Installments: 3, FirstDue: d("2026-10-01"), Shared: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, on := range []string{"2026-10-01", "2026-11-02"} {
		f.fin.bookings = append(f.fin.bookings, finport.Booking{ID: uuid.New(), AccountID: joint.ID, Shared: true, BookingDate: d(on),
			Amount: m("-300.00"), Name: "Klarna", Purpose: "Ratenkauf"})
	}
	f.claims.claims = []Claim{{ID: uuid.New(), OwnerID: a.UserID, Shared: true, Kind: "deposit", Name: "Kaution", Amount: m("2400")}}
	f.vals.accounts = []investport.Valuation{{AccountID: uuid.New(), OwnerID: b.UserID, Visibility: scope.Private, Broker: "Muster Broker",
		Securities: m("9999")}}
	// Boris's dollar account at the ECB fixing, so the items carry a native value and a rate.
	f.fin.add(finport.AccountBalance{OwnerID: b.UserID, Name: "B Dollar", Currency: "USD", Balance: mp("1050.00"),
		BalanceAt: balAt("2026-11-20")})
	f.mod.UseFX(fixedFX{fxport.NewTable(map[string][]fxport.Quote{"USD": {{Day: d("2026-10-30"), PerEUR: m("1.1000")},
		{Day: d("2026-11-20"), PerEUR: m("1.0500")}}})})
	f.snapshot(t, a)
	f.snapshot(t, b)

	who := a
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, NewServer(f.svc), discard) },
		func(s *rpc.Servers) { NewRPCServer(f.svc).Register(s.Public) })
	plain := rpctest.Shape{}
	get := func(view string, v networthv1.View) rpctest.Op {
		target := "/api/networth"
		if view != "" {
			target += "?view=" + view
		}
		return op("GET", target, "", networthv1connect.NetWorthServiceGetNetWorthProcedure, &networthv1.GetNetWorthRequest{View: v},
			&networthv1.GetNetWorthResponse{})
	}
	views := []struct {
		rest string
		v    networthv1.View
	}{{"", networthv1.View_VIEW_UNSPECIFIED}, {"mine", networthv1.View_VIEW_MINE}, {"household", networthv1.View_VIEW_HOUSEHOLD}}
	everyone := []struct {
		name string
		sc   scope.Scope
	}{{"Anna", a}, {"Boris", b}}
	liability := func(id string) rpctest.Op {
		return op("GET", "/api/networth/liabilities/"+id, "", networthv1connect.NetWorthServiceGetNetWorthLiabilityProcedure,
			&networthv1.GetNetWorthLiabilityRequest{Id: id}, &networthv1.GetNetWorthLiabilityResponse{})
	}
	for _, as := range everyone {
		who = as.sc
		for _, v := range views {
			// excluded_names is the RPC's own (the REST answer has the count only).
			ov := rpctest.Same(t, h, "GetNetWorth "+v.rest+" as "+as.name, get(v.rest, v.v),
				rpctest.Shape{Ignore: []string{"excluded_names"}}).(map[string]any)
			if len(ov["items"].([]any)) < 4 || len(ov["history"].([]any)) == 0 {
				t.Fatalf("%s %s: a thin overview %v", as.name, v.rest, ov)
			}
			if as.name == "Boris" && v.rest != "household" && !strings.Contains(asJSON(t, ov), `"fx_rate":"1.05"`) {
				t.Errorf("Boris's dollar account has no rate: %v", ov["items"])
			}
		}
		rpctest.Same(t, h, "GetNetWorthLiability as "+as.name, liability(sofa.ID.String()), plain)
		rpctest.Same(t, h, "RebuildNetWorth as "+as.name, op("POST", "/api/networth/rebuild", "", networthv1connect.NetWorthServiceRebuildNetWorthProcedure,
			&networthv1.RebuildNetWorthRequest{}, &networthv1.RebuildNetWorthResponse{}), plain)
	}

	// The spouse reaches none of Anna's private items.
	who = b
	rpctest.Fails(t, h, "SetNetWorthOptIn of Anna's account", "not_found", op("PUT", "/api/networth/opt-in/bank/"+privA.ID.String(),
		`{"include_household":true}`, networthv1connect.NetWorthServiceSetNetWorthOptInProcedure, &networthv1.SetNetWorthOptInRequest{
			Kind: networthv1.ShareKind_SHARE_KIND_BANK, Id: privA.ID.String(), IncludeHousehold: true}, &networthv1.SetNetWorthOptInResponse{}))
	rpctest.Fails(t, h, "ResetNetWorthShares of Anna's account", "not_found", op("DELETE", "/api/networth/shares/bank/"+privA.ID.String(), "",
		networthv1connect.NetWorthServiceResetNetWorthSharesProcedure, &networthv1.ResetNetWorthSharesRequest{Kind: networthv1.ShareKind_SHARE_KIND_BANK,
			Id: privA.ID.String()}, &networthv1.ResetNetWorthSharesResponse{}))
	watchBody := `{"kind":"valuables","name":"Uhr","value":"3000","shared":false}`
	rpctest.Fails(t, h, "UpdateNetWorthAsset of Anna's watch", "not_found", op("PUT", "/api/networth/assets/"+watch.ID.String(), watchBody,
		networthv1connect.NetWorthServiceUpdateNetWorthAssetProcedure, &networthv1.UpdateNetWorthAssetRequest{Id: watch.ID.String(),
			Asset: &networthv1.AssetInput{Kind: networthv1.AssetKind_ASSET_KIND_VALUABLES, Name: "Uhr", Value: "3000"}},
		&networthv1.UpdateNetWorthAssetResponse{}))
	rpctest.Fails(t, h, "DeleteNetWorthAsset of the household car", "not_found", op("DELETE", "/api/networth/assets/"+car.ID.String(), "",
		networthv1connect.NetWorthServiceDeleteNetWorthAssetProcedure, &networthv1.DeleteNetWorthAssetRequest{Id: car.ID.String()},
		&networthv1.DeleteNetWorthAssetResponse{}))
	rpctest.Fails(t, h, "SaveNetWorthSavingsTerm on Anna's Tagesgeld", "not_found", op("PUT", "/api/networth/savings-terms/"+tg.ID.String(),
		`{"rate":"1"}`, networthv1connect.NetWorthServiceSaveNetWorthSavingsTermProcedure, &networthv1.SaveNetWorthSavingsTermRequest{
			AccountId: tg.ID.String(), Rate: "1"}, &networthv1.SaveNetWorthSavingsTermResponse{}))
	rpctest.Fails(t, h, "SaveNetWorthSavingsTerm with a follow rate and no promo end", "bad_request", op("PUT",
		"/api/networth/savings-terms/"+privB.ID.String(), `{"rate":"1","follow_rate":"1"}`, networthv1connect.NetWorthServiceSaveNetWorthSavingsTermProcedure,
		&networthv1.SaveNetWorthSavingsTermRequest{AccountId: privB.ID.String(), Rate: "1", FollowRate: proto.String("1")},
		&networthv1.SaveNetWorthSavingsTermResponse{}))

	// Co-owned and own changes: the same change twice through each API.
	sharesBody := `{"shares":[{"user_id":"` + a.UserID.String() + `","pct":"40"},{"user_id":"` + b.UserID.String() + `","pct":"60"}]}`
	rpctest.Same(t, h, "SetNetWorthShares", op("PUT", "/api/networth/shares/bank/"+joint.ID.String(), sharesBody,
		networthv1connect.NetWorthServiceSetNetWorthSharesProcedure, &networthv1.SetNetWorthSharesRequest{Kind: networthv1.ShareKind_SHARE_KIND_BANK,
			Id: joint.ID.String(), Shares: []*networthv1.ShareInput{{UserId: a.UserID.String(), Pct: "40"}, {UserId: b.UserID.String(), Pct: "60"}}},
		&networthv1.SetNetWorthSharesResponse{}), plain)
	rpctest.Fails(t, h, "SetNetWorthShares not adding up", "bad_request", op("PUT", "/api/networth/shares/bank/"+joint.ID.String(),
		`{"shares":[{"user_id":"`+a.UserID.String()+`","pct":"40"}]}`, networthv1connect.NetWorthServiceSetNetWorthSharesProcedure,
		&networthv1.SetNetWorthSharesRequest{Kind: networthv1.ShareKind_SHARE_KIND_BANK, Id: joint.ID.String(),
			Shares: []*networthv1.ShareInput{{UserId: a.UserID.String(), Pct: "40"}}}, &networthv1.SetNetWorthSharesResponse{}))
	carBody := `{"kind":"car","name":"VW Golf Variant","value":"0","shared":true,"acquired_on":"2024-11-21","depreciation":"linear",
		"purchase_price":"24000","depreciation_years":8,"residual_value":"4000","note":"Leasingrückläufer"}`
	rpctest.Same(t, h, "UpdateNetWorthAsset household car", op("PUT", "/api/networth/assets/"+car.ID.String(), carBody,
		networthv1connect.NetWorthServiceUpdateNetWorthAssetProcedure, &networthv1.UpdateNetWorthAssetRequest{Id: car.ID.String(),
			Asset: &networthv1.AssetInput{Kind: networthv1.AssetKind_ASSET_KIND_CAR, Name: "VW Golf Variant", Value: "0", Shared: true,
				AcquiredOn: proto.String("2024-11-21"), Depreciation: networthv1.Depreciation_DEPRECIATION_LINEAR.Enum(),
				PurchasePrice: proto.String("24000"), DepreciationYears: proto.Int32(8), ResidualValue: proto.String("4000"),
				Note: proto.String("Leasingrückläufer")}}, &networthv1.UpdateNetWorthAssetResponse{}), rpctest.Shape{Wrap: "asset"})
	rpctest.Same(t, h, "SetNetWorthOptIn off", op("PUT", "/api/networth/opt-in/bank/"+bSavings.ID.String(), `{"include_household":false}`,
		networthv1connect.NetWorthServiceSetNetWorthOptInProcedure, &networthv1.SetNetWorthOptInRequest{Kind: networthv1.ShareKind_SHARE_KIND_BANK,
			Id: bSavings.ID.String()}, &networthv1.SetNetWorthOptInResponse{}), plain)
	f.snapshot(t, b)
	who = a
	sofaBody := `{"kind":"installment","name":"Sofa","creditor":"Klarna","match_text":"Klarna","principal":"900","annual_rate":"0",
		"installments":3,"first_due":"2026-10-01","shared":true,"note":"0 %"}`
	rpctest.Same(t, h, "UpdateNetWorthLiability", op("PUT", "/api/networth/liabilities/"+sofa.ID.String(), sofaBody,
		networthv1connect.NetWorthServiceUpdateNetWorthLiabilityProcedure, &networthv1.UpdateNetWorthLiabilityRequest{Id: sofa.ID.String(),
			Liability: &networthv1.LiabilityInput{Kind: networthv1.LiabilityKind_LIABILITY_KIND_INSTALLMENT, Name: "Sofa", Creditor: proto.String("Klarna"),
				MatchText: proto.String("Klarna"), Principal: "900", AnnualRate: proto.String("0"), Installments: 3, FirstDue: "2026-10-01",
				Shared: true, Note: proto.String("0 %")}}, &networthv1.UpdateNetWorthLiabilityResponse{}), rpctest.Shape{Wrap: "liability"})
	rpctest.Same(t, h, "SaveNetWorthSavingsTerm", op("PUT", "/api/networth/savings-terms/"+tg.ID.String(),
		`{"rate":"3.25","promo_until":"2027-03-31","follow_rate":"1.75","note":"Neukunde"}`, networthv1connect.NetWorthServiceSaveNetWorthSavingsTermProcedure,
		&networthv1.SaveNetWorthSavingsTermRequest{AccountId: tg.ID.String(), Rate: "3.25", PromoUntil: proto.String("2027-03-31"),
			FollowRate: proto.String("1.75"), Note: proto.String("Neukunde")}, &networthv1.SaveNetWorthSavingsTermResponse{}), rpctest.Shape{Wrap: "term"})
	f.snapshot(t, a)
	for _, as := range everyone {
		who = as.sc
		for _, v := range views[1:] {
			rpctest.Same(t, h, "GetNetWorth "+v.rest+" after the changes as "+as.name, get(v.rest, v.v), plain)
		}
	}
	who = a

	// Creating and deleting: one record of each kind through each API, the RPC's answer as REST reads it.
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
	restAsset := restCreate("/api/networth/assets", `{"kind":"deposit","name":"Kaution Garage","value":"300.00","shared":false}`)
	asset := &networthv1.CreateNetWorthAssetResponse{}
	rpcCall("CreateNetWorthAsset", networthv1connect.NetWorthServiceCreateNetWorthAssetProcedure, &networthv1.CreateNetWorthAssetRequest{
		Asset: &networthv1.AssetInput{Kind: networthv1.AssetKind_ASSET_KIND_BAUSPAR, Name: "Bausparvertrag", Value: "8150.40", Shared: true,
			AcquiredOn: proto.String("2020-01-01"), IncludeHousehold: true}}, asset)
	restLiab := restCreate("/api/networth/liabilities", `{"kind":"installment","name":"TV","creditor":"Klarna","match_text":"klarna",
		"principal":"600","installment_amount":"100","installments":6,"first_due":"2026-12-01","shared":false}`)
	liab := &networthv1.CreateNetWorthLiabilityResponse{}
	rpcCall("CreateNetWorthLiability", networthv1connect.NetWorthServiceCreateNetWorthLiabilityProcedure, &networthv1.CreateNetWorthLiabilityRequest{
		Liability: &networthv1.LiabilityInput{Kind: networthv1.LiabilityKind_LIABILITY_KIND_LOAN, Name: "Autokredit", Creditor: proto.String("Muster Bank"),
			Principal: "12000", AnnualRate: proto.String("4.9"), Installments: 48, FirstDue: "2026-12-15", OpenedOn: proto.String("2026-11-15"),
			AccountId: proto.String(privA.ID.String())}}, liab)
	code, body := rpctest.Do(t, h, "GET", "/api/networth/liabilities/"+liab.GetLiability().GetId(), "")
	if code != http.StatusOK {
		t.Fatalf("liability %d %s", code, body)
	}
	rpctest.Equal(t, "CreateNetWorthLiability", rpctest.Normalize(rpctest.REST(t, body).(map[string]any)["liability"], nil),
		rpctest.Normalize(rpctest.RESTShape(t, liab).(map[string]any)["liability"], nil))
	rpctest.Same(t, h, "GetNetWorthLiability of the new loan", liability(liab.GetLiability().GetId()), plain)
	rpctest.Same(t, h, "UpdateNetWorthAsset of the new asset", op("PUT", "/api/networth/assets/"+asset.GetAsset().GetId(),
		`{"kind":"bauspar","name":"Bausparvertrag","value":"8150.40","shared":true,"acquired_on":"2020-01-01","include_household":true}`,
		networthv1connect.NetWorthServiceUpdateNetWorthAssetProcedure, &networthv1.UpdateNetWorthAssetRequest{Id: asset.GetAsset().GetId(),
			Asset: &networthv1.AssetInput{Kind: networthv1.AssetKind_ASSET_KIND_BAUSPAR, Name: "Bausparvertrag", Value: "8150.40", Shared: true,
				AcquiredOn: proto.String("2020-01-01"), IncludeHousehold: true}}, &networthv1.UpdateNetWorthAssetResponse{}), rpctest.Shape{Wrap: "asset"})
	rpctest.Same(t, h, "GetNetWorth with the new records", get("mine", networthv1.View_VIEW_MINE), plain)
	for _, del := range []struct {
		name, rest, procedure string
		req                   proto.Message
	}{
		{"DeleteNetWorthAsset", "/api/networth/assets/" + restAsset, networthv1connect.NetWorthServiceDeleteNetWorthAssetProcedure,
			&networthv1.DeleteNetWorthAssetRequest{Id: asset.GetAsset().GetId()}},
		{"DeleteNetWorthLiability", "/api/networth/liabilities/" + restLiab, networthv1connect.NetWorthServiceDeleteNetWorthLiabilityProcedure,
			&networthv1.DeleteNetWorthLiabilityRequest{Id: liab.GetLiability().GetId()}},
	} {
		if code, body := rpctest.Do(t, h, "DELETE", del.rest, ""); code != http.StatusNoContent {
			t.Fatalf("%s REST %d %s", del.name, code, body)
		}
		rpcCall(del.name, del.procedure, del.req, &networthv1.DeleteNetWorthAssetResponse{})
	}
	rpctest.Fails(t, h, "GetNetWorthLiability deleted", "not_found", liability(liab.GetLiability().GetId()))
	rpctest.Fails(t, h, "DeleteNetWorthLiability again", "not_found", op("DELETE", "/api/networth/liabilities/"+restLiab, "",
		networthv1connect.NetWorthServiceDeleteNetWorthLiabilityProcedure, &networthv1.DeleteNetWorthLiabilityRequest{Id: liab.GetLiability().GetId()},
		&networthv1.DeleteNetWorthLiabilityResponse{}))
	// Resetting shares runs twice alike; a term is removed through the RPC, then neither API finds it.
	rpctest.Same(t, h, "ResetNetWorthShares", op("DELETE", "/api/networth/shares/bank/"+joint.ID.String(), "",
		networthv1connect.NetWorthServiceResetNetWorthSharesProcedure, &networthv1.ResetNetWorthSharesRequest{Kind: networthv1.ShareKind_SHARE_KIND_BANK,
			Id: joint.ID.String()}, &networthv1.ResetNetWorthSharesResponse{}), plain)
	rpcCall("DeleteNetWorthSavingsTerm", networthv1connect.NetWorthServiceDeleteNetWorthSavingsTermProcedure,
		&networthv1.DeleteNetWorthSavingsTermRequest{AccountId: tg.ID.String()}, &networthv1.DeleteNetWorthSavingsTermResponse{})
	rpctest.Fails(t, h, "DeleteNetWorthSavingsTerm again", "not_found", op("DELETE", "/api/networth/savings-terms/"+tg.ID.String(), "",
		networthv1connect.NetWorthServiceDeleteNetWorthSavingsTermProcedure, &networthv1.DeleteNetWorthSavingsTermRequest{AccountId: tg.ID.String()},
		&networthv1.DeleteNetWorthSavingsTermResponse{}))
	f.snapshot(t, a)
	for _, as := range everyone {
		who = as.sc
		for _, v := range views[1:] {
			rpctest.Same(t, h, "GetNetWorth "+v.rest+" after as "+as.name, get(v.rest, v.v), plain)
		}
	}

	// protovalidate refuses a malformed request first.
	for name, c := range map[string]struct {
		procedure string
		req       proto.Message
	}{
		"view":   {networthv1connect.NetWorthServiceGetNetWorthProcedure, &networthv1.GetNetWorthRequest{View: 7}},
		"kind":   {networthv1connect.NetWorthServiceSetNetWorthOptInProcedure, &networthv1.SetNetWorthOptInRequest{Id: joint.ID.String()}},
		"asset":  {networthv1connect.NetWorthServiceCreateNetWorthAssetProcedure, &networthv1.CreateNetWorthAssetRequest{}},
		"value":  {networthv1connect.NetWorthServiceCreateNetWorthAssetProcedure, &networthv1.CreateNetWorthAssetRequest{Asset: &networthv1.AssetInput{Kind: networthv1.AssetKind_ASSET_KIND_CAR, Name: "x", Value: "1,5"}}},
		"months": {networthv1connect.NetWorthServiceCreateNetWorthLiabilityProcedure, &networthv1.CreateNetWorthLiabilityRequest{Liability: &networthv1.LiabilityInput{Kind: networthv1.LiabilityKind_LIABILITY_KIND_LOAN, Name: "x", Principal: "1", FirstDue: "2026-12-01"}}},
		"due":    {networthv1connect.NetWorthServiceCreateNetWorthLiabilityProcedure, &networthv1.CreateNetWorthLiabilityRequest{Liability: &networthv1.LiabilityInput{Kind: networthv1.LiabilityKind_LIABILITY_KIND_LOAN, Name: "x", Principal: "1", Installments: 1}}},
		"rate":   {networthv1connect.NetWorthServiceSaveNetWorthSavingsTermProcedure, &networthv1.SaveNetWorthSavingsTermRequest{AccountId: tg.ID.String()}},
	} {
		if rc, reason := rpctest.Call(t, h, c.procedure, c.req, &networthv1.GetNetWorthResponse{}); rc != http.StatusBadRequest || reason != "invalid_argument" {
			t.Errorf("%s: RPC %d %q, want invalid_argument", name, rc, reason)
		}
	}
}

func asJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// fixedFX answers every read with the same ECB table.
type fixedFX struct{ t fxport.Table }

func (f fixedFX) Table(context.Context, scope.Scope, []string, time.Time, time.Time) (fxport.Table, error) {
	return f.t, nil
}
