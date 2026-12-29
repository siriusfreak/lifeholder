package emergency

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	emergencyv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/emergency/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/emergency/v1/emergencyv1connect"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The contract between /api/emergency and lifeholder.emergency.v1.EmergencyService (ARCH-V2
// §7.2): Anna marks her current account and adds a doctor by hand, then arms her dead-man switch
// (her items turn private); a second account of hers stays unmarked. Boris (switch off) marks his
// own account and the joint one and adds a contact. Every read through both APIs as Anna and as
// Boris, the answers in the REST shape and refusals by their code. Strict opt-in: neither API
// shows Boris Anna's items while her switch holds them back, nor her unmarked rows, nor lets him
// change or remove her items; once she switches it off he sees exactly the marked ones.

func op(method, target, body, procedure string, req, resp proto.Message) rpctest.Op {
	return rpctest.Op{Method: method, Target: target, Body: body, Procedure: procedure, Req: req, Resp: resp}
}

func TestContractEmergency(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, at("2026-03-01"))
	a, b := f.hh.A, f.hh.B
	f.accounts.set(a.UserID, account(a.UserID, "a1", "Annas Girokonto", false), account(a.UserID, "a2", "Annas Geheimkonto", false),
		account(a.UserID, "h1", "Gemeinschaftskonto", true))
	f.accounts.set(b.UserID, account(b.UserID, "b1", "Boris Konto", false), account(a.UserID, "h1", "Gemeinschaftskonto", true))
	annaAccount, err := f.svc.AddItem(ctx, a, ItemInput{SourceKey: "account:a1", Location: "Ordner blau, Flur", Note: "Online-Banking"})
	if err != nil {
		t.Fatal(err)
	}
	doctor, err := f.svc.AddItem(ctx, a, ItemInput{Manual: &ManualInput{Section: SectionContacts, Title: "Hausärztin Dr. Muster",
		Fields: []Field{{Key: "phone", Value: "+49 30 1234567"}, {Key: "address", Value: "Musterstraße 1, Berlin"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SaveSettings(ctx, a, ptr(30)); err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(time.Hour)
	if err := f.svc.Presence(ctx, a); err != nil {
		t.Fatal(err)
	}
	borisAccount, err := f.svc.AddItem(ctx, b, ItemInput{SourceKey: "account:b1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AddItem(ctx, b, ItemInput{SourceKey: "account:h1", Location: "Schublade"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AddItem(ctx, b, ItemInput{Manual: &ManualInput{Section: SectionContacts, Title: "Notar Muster GmbH",
		Fields: []Field{{Key: "phone", Value: "+49 30 7654321"}}}}); err != nil {
		t.Fatal(err)
	}
	anna := []uuid.UUID{annaAccount.ID, doctor.ID}

	who := a
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, NewServer(f.svc), discard) },
		func(s *rpc.Servers) { NewRPCServer(f.svc).Register(s.Public) })
	overviewOp := func() rpctest.Op {
		return op("GET", "/api/emergency/overview", "", emergencyv1connect.EmergencyServiceGetEmergencyOverviewProcedure,
			&emergencyv1.GetEmergencyOverviewRequest{}, &emergencyv1.GetEmergencyOverviewResponse{})
	}
	candidatesOp := func() rpctest.Op {
		return op("GET", "/api/emergency/candidates", "", emergencyv1connect.EmergencyServiceListEmergencyCandidatesProcedure,
			&emergencyv1.ListEmergencyCandidatesRequest{}, &emergencyv1.ListEmergencyCandidatesResponse{})
	}
	wrap := rpctest.Shape{Wrap: "overview"}
	for _, as := range []struct {
		name  string
		sc    scope.Scope
		items int
	}{{"Anna", a, 2 + 3}, {"Boris", b, 3}} {
		who = as.sc
		got := rpctest.Same(t, h, "GetEmergencyOverview as "+as.name, overviewOp(), wrap).(map[string]any)
		if items, _ := got["items"].([]any); len(items) != as.items {
			t.Errorf("%s sees %d items, want %d", as.name, len(items), as.items)
		}
		rpctest.Same(t, h, "ListEmergencyCandidates as "+as.name, candidatesOp(), rpctest.Shape{})
	}

	// Armed: nothing of Anna's reaches Boris through either API, not even a count.
	who = b
	for _, o := range []rpctest.Op{overviewOp(), candidatesOp()} {
		code, body := rpctest.Do(t, h, o.Method, o.Target, "")
		if rc, reason := rpctest.Call(t, h, o.Procedure, o.Req, o.Resp); code != http.StatusOK || rc != http.StatusOK {
			t.Fatalf("%s: REST %d, RPC %d %q", o.Target, code, rc, reason)
		}
		rpcBody := asJSON(t, o.Resp)
		for _, secret := range []string{"Annas Girokonto", "Annas Geheimkonto", "Hausärztin", "Ordner blau", "1234567",
			annaAccount.ID.String(), doctor.ID.String()} {
			if strings.Contains(string(body), secret) || strings.Contains(rpcBody, secret) {
				t.Errorf("%s: Boris sees Anna's %s", o.Target, secret)
			}
		}
	}
	for _, id := range anna {
		rpctest.Fails(t, h, "UpdateEmergencyItem of Anna's as Boris", "not_found", op("PATCH", "/api/emergency/items/"+id.String(),
			`{"note":"x"}`, emergencyv1connect.EmergencyServiceUpdateEmergencyItemProcedure,
			&emergencyv1.UpdateEmergencyItemRequest{Id: id.String(), Note: proto.String("x")}, &emergencyv1.UpdateEmergencyItemResponse{}))
		rpctest.Fails(t, h, "DeleteEmergencyItem of Anna's as Boris", "not_found", op("DELETE", "/api/emergency/items/"+id.String(), "",
			emergencyv1connect.EmergencyServiceDeleteEmergencyItemProcedure, &emergencyv1.DeleteEmergencyItemRequest{Id: id.String()},
			&emergencyv1.DeleteEmergencyItemResponse{}))
	}
	rpctest.Fails(t, h, "AddEmergencyItem of Anna's private row as Boris", "not_found", op("POST", "/api/emergency/items",
		`{"source_key":"account:a2"}`, emergencyv1connect.EmergencyServiceAddEmergencyItemProcedure,
		&emergencyv1.AddEmergencyItemRequest{SourceKey: "account:a2"}, &emergencyv1.AddEmergencyItemResponse{}))

	// Changes through both APIs, as Anna.
	who = a
	add := func(body string, req *emergencyv1.AddEmergencyItemRequest) rpctest.Op {
		return op("POST", "/api/emergency/items", body, emergencyv1connect.EmergencyServiceAddEmergencyItemProcedure, req,
			&emergencyv1.AddEmergencyItemResponse{})
	}
	// Marking the same row twice answers the one item (REST first, then the RPC).
	rpctest.Same(t, h, "AddEmergencyItem the joint account", add(`{"source_key":"account:h1","note":"gemeinsam"}`,
		&emergencyv1.AddEmergencyItemRequest{SourceKey: "account:h1", Note: "gemeinsam"}), rpctest.Shape{Wrap: "item"})
	// A manual entry through each: the same answer but for the id and time.
	rpctest.Same(t, h, "AddEmergencyItem manual", add(
		`{"manual":{"section":"contacts","title":"Steuerberater Muster","fields":[{"key":"phone","value":"+49 30 111"},`+
			`{"key":"email","value":"kanzlei@example.test"}]},"location":"Ordner rot"}`,
		&emergencyv1.AddEmergencyItemRequest{Manual: &emergencyv1.ManualInput{Section: emergencyv1.Section_SECTION_CONTACTS,
			Title: "Steuerberater Muster", Fields: []*emergencyv1.Field{{Key: "phone", Value: "+49 30 111"},
				{Key: "email", Value: "kanzlei@example.test"}}}, Location: "Ordner rot"}),
		rpctest.Shape{Wrap: "item", Ignore: []string{"id", "source_key", "as_of"}})
	rpctest.Fails(t, h, "AddEmergencyItem a password", "secret_like", add(
		`{"manual":{"section":"accounts","title":"Bank","fields":[{"key":"phone","value":"Passwort: hunter2"}]}}`,
		&emergencyv1.AddEmergencyItemRequest{Manual: &emergencyv1.ManualInput{Section: emergencyv1.Section_SECTION_ACCOUNTS,
			Title: "Bank", Fields: []*emergencyv1.Field{{Key: "phone", Value: "Passwort: hunter2"}}}}))
	rpctest.Fails(t, h, "AddEmergencyItem mail", "bad_request", add(`{"source_key":"email:`+uuid.NewString()+`"}`,
		&emergencyv1.AddEmergencyItemRequest{SourceKey: "email:" + uuid.NewString()}))
	rpctest.Same(t, h, "UpdateEmergencyItem", op("PATCH", "/api/emergency/items/"+doctor.ID.String(),
		`{"title":"Hausärztin Dr. Muster-Beispiel","section":"health","fields":[{"key":"phone","value":"+49 30 999"}]}`,
		emergencyv1connect.EmergencyServiceUpdateEmergencyItemProcedure, &emergencyv1.UpdateEmergencyItemRequest{Id: doctor.ID.String(),
			Title: proto.String("Hausärztin Dr. Muster-Beispiel"), Section: emergencyv1.Section_SECTION_HEALTH.Enum(),
			Fields: &emergencyv1.ManualFields{Items: []*emergencyv1.Field{{Key: "phone", Value: "+49 30 999"}}}},
		&emergencyv1.UpdateEmergencyItemResponse{}), rpctest.Shape{Wrap: "item", Ignore: []string{"as_of"}})
	rpctest.Same(t, h, "UpdateEmergencyItem note", op("PATCH", "/api/emergency/items/"+annaAccount.ID.String(),
		`{"note":"","location":"Ordner grün"}`, emergencyv1connect.EmergencyServiceUpdateEmergencyItemProcedure,
		&emergencyv1.UpdateEmergencyItemRequest{Id: annaAccount.ID.String(), Note: proto.String(""), Location: proto.String("Ordner grün")},
		&emergencyv1.UpdateEmergencyItemResponse{}), rpctest.Shape{Wrap: "item"})
	settings := func(body string, req *emergencyv1.SaveEmergencySettingsRequest) rpctest.Op {
		return op("PUT", "/api/emergency/settings", body, emergencyv1connect.EmergencyServiceSaveEmergencySettingsProcedure, req,
			&emergencyv1.SaveEmergencySettingsResponse{})
	}
	// Out of range: REST's use case refuses it, protovalidate the RPC before it.
	short := settings(`{"deadman_days":3}`, &emergencyv1.SaveEmergencySettingsRequest{DeadmanDays: proto.Int32(3)})
	if code, body := rpctest.Do(t, h, short.Method, short.Target, short.Body); code != http.StatusBadRequest ||
		rpctest.Problem(t, body) != "bad_request" {
		t.Errorf("3 days: REST %d %s", code, body)
	}
	if code, reason := rpctest.Call(t, h, short.Procedure, short.Req, short.Resp); code != http.StatusBadRequest {
		t.Errorf("3 days: RPC %d %q", code, reason)
	}
	rpctest.Same(t, h, "SaveEmergencySettings 60 days", settings(`{"deadman_days":60}`,
		&emergencyv1.SaveEmergencySettingsRequest{DeadmanDays: proto.Int32(60)}), rpctest.Shape{Wrap: "settings"})
	presence := op("POST", "/api/emergency/presence", "", emergencyv1connect.EmergencyServiceEmergencyPresenceProcedure,
		&emergencyv1.EmergencyPresenceRequest{}, &emergencyv1.EmergencyPresenceResponse{})
	rpctest.Same(t, h, "EmergencyPresence", presence, rpctest.Shape{})
	rpctest.Same(t, h, "ReviewEmergencyBinder", op("POST", "/api/emergency/review", "",
		emergencyv1connect.EmergencyServiceReviewEmergencyBinderProcedure, &emergencyv1.ReviewEmergencyBinderRequest{},
		&emergencyv1.ReviewEmergencyBinderResponse{}), rpctest.Shape{Wrap: "settings"})
	f.accounts.set(a.UserID, account(a.UserID, "h1", "Gemeinschaftskonto", true)) // a1 left the register
	// The RPC finds the row gone; REST after it has nothing left to mark.
	refreshed := &emergencyv1.RefreshEmergencyBinderResponse{}
	if code, reason := rpctest.Call(t, h, emergencyv1connect.EmergencyServiceRefreshEmergencyBinderProcedure,
		&emergencyv1.RefreshEmergencyBinderRequest{}, refreshed); code != http.StatusOK || refreshed.GetGone() != 1 {
		t.Errorf("RPC refresh: %d %q %v", code, reason, refreshed)
	}
	if code, body := rpctest.Do(t, h, "POST", "/api/emergency/refresh", ""); code != http.StatusOK ||
		strings.TrimSpace(string(body)) != `{"gone":0,"updated":0}` {
		t.Errorf("REST refresh: %d %s", code, body)
	}
	// Switched off: Anna's marked items are shared at once, and Boris sees them (the unmarked
	// second account still not).
	rpctest.Same(t, h, "SaveEmergencySettings off", settings(`{"deadman_days":null}`, &emergencyv1.SaveEmergencySettingsRequest{}),
		rpctest.Shape{Wrap: "settings"})
	rpctest.Same(t, h, "GetEmergencyOverview after the changes", overviewOp(), wrap)
	who = b
	gotB := rpctest.Same(t, h, "GetEmergencyOverview as Boris, released", overviewOp(), wrap).(map[string]any)
	if items, _ := gotB["items"].([]any); len(items) != 3+5 {
		t.Errorf("Boris sees %d items after the switch is off, want 8", len(items))
	}
	if strings.Contains(asJSON(t, overviewOp().Resp), "Geheimkonto") {
		t.Error("Boris sees the unmarked account")
	}
	rpctest.Fails(t, h, "UpdateEmergencyItem of Anna's shared as Boris", "forbidden", op("PATCH",
		"/api/emergency/items/"+doctor.ID.String(), `{"note":"x"}`, emergencyv1connect.EmergencyServiceUpdateEmergencyItemProcedure,
		&emergencyv1.UpdateEmergencyItemRequest{Id: doctor.ID.String(), Note: proto.String("x")}, &emergencyv1.UpdateEmergencyItemResponse{}))
	// Deleting: Boris's account through REST, Anna's doctor through the RPC.
	if code, body := rpctest.Do(t, h, "DELETE", "/api/emergency/items/"+borisAccount.ID.String(), ""); code != http.StatusNoContent {
		t.Fatalf("REST delete: %d %s", code, body)
	}
	who = a
	if code, reason := rpctest.Call(t, h, emergencyv1connect.EmergencyServiceDeleteEmergencyItemProcedure,
		&emergencyv1.DeleteEmergencyItemRequest{Id: doctor.ID.String()}, &emergencyv1.DeleteEmergencyItemResponse{}); code != http.StatusOK {
		t.Fatalf("RPC delete: %d %s", code, reason)
	}
	for _, id := range []uuid.UUID{borisAccount.ID, doctor.ID} {
		rpctest.Fails(t, h, "DeleteEmergencyItem deleted", "not_found", op("DELETE", "/api/emergency/items/"+id.String(), "",
			emergencyv1connect.EmergencyServiceDeleteEmergencyItemProcedure, &emergencyv1.DeleteEmergencyItemRequest{Id: id.String()},
			&emergencyv1.DeleteEmergencyItemResponse{}))
	}
	rpctest.Same(t, h, "GetEmergencyOverview after the deletes", overviewOp(), wrap)
}

func asJSON(t *testing.T, m proto.Message) string {
	t.Helper()
	b, err := rpc.Codec().MarshalOptions.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
