package identity

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	identityv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/identity/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/identity/v1/identityv1connect"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
)

// The contract between /api/identity and lifeholder.identity.v1.IdentityService (ARCH-V2 §7.2):
// Anna and Boris of one household, through both APIs as each of them, the answers in the REST shape
// and refusals by their code. A person's profile and shell preferences are their own (the spouse's
// change neither); the household's history start is shared by both.

func op(method, target, body, procedure string, req, resp proto.Message) rpctest.Op {
	return rpctest.Op{Method: method, Target: target, Body: body, Procedure: procedure, Req: req, Resp: resp}
}

func TestContractIdentity(t *testing.T) {
	d := dbtest.New(t)
	hh := d.SeedHousehold(t)
	ctx := context.Background()
	svc := newHouseholdService(t, d, time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC))
	anna, boris := "Anna Muster", "Boris Muster"
	if _, err := svc.Update(ctx, hh.A, Patch{DisplayName: &anna}); err != nil {
		t.Fatal(err)
	}
	en := Locale("en")
	if _, err := svc.Update(ctx, hh.B, Patch{DisplayName: &boris, Locale: &en}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SaveShellPrefs(ctx, hh.A, ShellPrefs{Pinned: []string{"tasks", "money"}, Hidden: []string{"annas_hidden_mod"}}); err != nil {
		t.Fatal(err)
	}

	who := hh.A
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, NewServer(svc), discard) },
		func(s *rpc.Servers) { NewRPCServer(NewServer(svc)).Register(s.Public) })
	me := op("GET", "/api/identity/me", "", identityv1connect.IdentityServiceGetMeProcedure, &identityv1.GetMeRequest{},
		&identityv1.GetMeResponse{})
	prefs := op("GET", "/api/identity/prefs", "", identityv1connect.IdentityServiceGetShellPrefsProcedure,
		&identityv1.GetShellPrefsRequest{}, &identityv1.GetShellPrefsResponse{})
	meShape, prefsShape := rpctest.Shape{Wrap: "me"}, rpctest.Shape{Wrap: "shell_prefs"}

	for _, as := range []struct {
		name, display string
		saved         bool
	}{{"Anna", anna, true}, {"Boris", boris, false}} {
		if as.name == "Boris" {
			who = hh.B
		}
		got := rpctest.Same(t, h, "GetMe as "+as.name, me, meShape).(map[string]any)
		if got["display_name"] != as.display || len(got["household"].(map[string]any)["members"].([]any)) != 2 {
			t.Errorf("%s: me %v", as.name, got)
		}
		p := rpctest.Same(t, h, "GetShellPrefs as "+as.name, prefs, prefsShape).(map[string]any)
		if p["saved"] != as.saved {
			t.Errorf("%s: prefs %v", as.name, p)
		}
	}
	// Boris's prefs are the defaults: nothing of what Anna pinned or hid.
	rpctest.Hidden(t, h, "GetShellPrefs as Boris", prefs, "annas_hidden_mod")

	// Boris changes his own profile, RPC first; Anna's stays.
	update := op("PATCH", "/api/identity/me", `{"locale":"ru","display_name":"Boris M.","llm_fallback_private":true}`,
		identityv1connect.IdentityServiceUpdateMeProcedure, &identityv1.UpdateMeRequest{Locale: identityv1.Locale_LOCALE_RU.Enum(),
			DisplayName: proto.String("Boris M."), LlmFallbackPrivate: proto.Bool(true)}, &identityv1.UpdateMeResponse{})
	rpctest.Same(t, h, "UpdateMe as Boris", update, rpctest.Shape{Wrap: "me", RPCFirst: true})
	if m, err := svc.Me(ctx, hh.B); err != nil || m.DisplayName != "Boris M." || m.Locale != "ru" || !m.LLMFallbackPrivate {
		t.Errorf("Boris after update: %+v %v", m, err)
	}
	if m, err := svc.Me(ctx, hh.A); err != nil || m.DisplayName != anna || m.LLMFallbackPrivate {
		t.Errorf("Anna changed: %+v %v", m, err)
	}
	rpctest.Fails(t, h, "UpdateMe blank name", "invalid", op("PATCH", "/api/identity/me", `{"display_name":"   "}`,
		identityv1connect.IdentityServiceUpdateMeProcedure, &identityv1.UpdateMeRequest{DisplayName: proto.String("   ")},
		&identityv1.UpdateMeResponse{}))

	// Boris saves his shell prefs, RPC first; Anna's stay hers.
	save := op("PUT", "/api/identity/prefs", `{"pinned":["tax"],"hidden":["invest","pension"]}`,
		identityv1connect.IdentityServiceSaveShellPrefsProcedure, &identityv1.SaveShellPrefsRequest{Pinned: []string{"tax"},
			Hidden: []string{"invest", "pension"}}, &identityv1.SaveShellPrefsResponse{})
	rpctest.Same(t, h, "SaveShellPrefs as Boris", save, rpctest.Shape{Wrap: "shell_prefs", RPCFirst: true})
	if p, err := svc.ShellPrefs(ctx, hh.B); err != nil || !p.Saved || len(p.Pinned) != 1 || p.Pinned[0] != "tax" || len(p.Hidden) != 2 {
		t.Errorf("Boris's prefs: %+v %v", p, err)
	}
	if p, err := svc.ShellPrefs(ctx, hh.A); err != nil || len(p.Hidden) != 1 || p.Hidden[0] != "annas_hidden_mod" {
		t.Errorf("Anna's prefs changed: %+v %v", p, err)
	}

	// The household's history start: Boris (a member) moves it, RPC first; Anna sees it too.
	household := op("PATCH", "/api/identity/household", `{"history_start":"2024-03-01"}`,
		identityv1connect.IdentityServiceUpdateHouseholdProcedure, &identityv1.UpdateHouseholdRequest{HistoryStart: proto.String("2024-03-01")},
		&identityv1.UpdateHouseholdResponse{})
	rpctest.Same(t, h, "UpdateHousehold as Boris", household, rpctest.Shape{Wrap: "me", RPCFirst: true})
	who = hh.A
	got := rpctest.Same(t, h, "GetMe as Anna after", me, meShape).(map[string]any)
	if got["household"].(map[string]any)["history_start"] != "2024-03-01" {
		t.Errorf("Anna's household: %v", got["household"])
	}
	rpctest.Fails(t, h, "UpdateHousehold too early", "invalid", op("PATCH", "/api/identity/household", `{"history_start":"1999-12-31"}`,
		identityv1connect.IdentityServiceUpdateHouseholdProcedure, &identityv1.UpdateHouseholdRequest{HistoryStart: proto.String("1999-12-31")},
		&identityv1.UpdateHouseholdResponse{}))

	// Where the household lives: the defaults until someone sets them, the same for both members.
	hhOf := func(v any) map[string]any { return v.(map[string]any)["household"].(map[string]any) }
	if got := hhOf(got); got["country"] != "DE" || got["region"] != "DE-BE" || got["timezone"] != "Europe/Berlin" ||
		got["currency"] != "EUR" || got["locale_default"] != "en" {
		t.Errorf("default settings: %v", got)
	}
	// Anna (the owner) moves the household, RPC first; Boris sees it.
	settings := op("PATCH", "/api/identity/household",
		`{"country":"NL","region":"NL","timezone":"Europe/Amsterdam","locale_default":"ru","address":{"street":"Teststraat 1","postal_code":"1234 AB","locality":"Teststad"}}`,
		identityv1connect.IdentityServiceUpdateHouseholdProcedure, &identityv1.UpdateHouseholdRequest{Country: proto.String("NL"),
			Region: proto.String("NL"), Timezone: proto.String("Europe/Amsterdam"), LocaleDefault: proto.String("ru"),
			Address: &identityv1.Address{Street: "Teststraat 1", PostalCode: "1234 AB", Locality: "Teststad"}},
		&identityv1.UpdateHouseholdResponse{})
	rpctest.Same(t, h, "UpdateHousehold settings as Anna", settings, rpctest.Shape{Wrap: "me", RPCFirst: true})
	who = hh.B
	after := rpctest.Same(t, h, "GetMe as Boris after the move", me, meShape)
	if got := hhOf(after); got["country"] != "NL" || got["timezone"] != "Europe/Amsterdam" ||
		got["address"].(map[string]any)["postal_code"] != "1234 AB" {
		t.Errorf("Boris's household: %v", got)
	}
	// Boris (a member) may not change them, through either API; a country that is none is invalid.
	rpctest.Fails(t, h, "UpdateHousehold settings as Boris", "forbidden", op("PATCH", "/api/identity/household", `{"currency":"CHF"}`,
		identityv1connect.IdentityServiceUpdateHouseholdProcedure, &identityv1.UpdateHouseholdRequest{Currency: proto.String("CHF")},
		&identityv1.UpdateHouseholdResponse{}))
	who = hh.A
	rpctest.Fails(t, h, "UpdateHousehold no country", "invalid", op("PATCH", "/api/identity/household", `{"country":"EU","region":"EU"}`,
		identityv1connect.IdentityServiceUpdateHouseholdProcedure, &identityv1.UpdateHouseholdRequest{Country: proto.String("EU"),
			Region: proto.String("EU")}, &identityv1.UpdateHouseholdResponse{}))
	if h, err := svc.Settings(ctx, hh.A); err != nil || h.Currency != "EUR" || h.Country != "NL" {
		t.Errorf("settings after the refusals: %+v %v", h, err)
	}

	// Locales as tags (ADR 0009): Boris picks his language by tag, RPC first; the enum follows.
	who = hh.B
	tag := op("PATCH", "/api/identity/me", `{"locale_tag":"en"}`, identityv1connect.IdentityServiceUpdateMeProcedure,
		&identityv1.UpdateMeRequest{LocaleTag: proto.String("en")}, &identityv1.UpdateMeResponse{})
	if got := rpctest.Same(t, h, "UpdateMe locale_tag as Boris", tag, rpctest.Shape{Wrap: "me", RPCFirst: true}).(map[string]any); got["locale_tag"] != "en" || got["locale"] != "en" {
		t.Errorf("Boris's locale: %v %v", got["locale_tag"], got["locale"])
	}
	rpctest.Fails(t, h, "UpdateMe locale_tag not offered", "invalid", op("PATCH", "/api/identity/me", `{"locale_tag":"nl"}`,
		identityv1connect.IdentityServiceUpdateMeProcedure, &identityv1.UpdateMeRequest{LocaleTag: proto.String("nl")},
		&identityv1.UpdateMeResponse{}))
	rpctest.Fails(t, h, "UpdateMe locale and locale_tag disagree", "invalid", op("PATCH", "/api/identity/me",
		`{"locale":"ru","locale_tag":"en"}`, identityv1connect.IdentityServiceUpdateMeProcedure,
		&identityv1.UpdateMeRequest{Locale: identityv1.Locale_LOCALE_RU.Enum(), LocaleTag: proto.String("en")},
		&identityv1.UpdateMeResponse{}))
	// Content languages: the default (the pack's de, the members' ru and en, en), then Boris (a
	// member) sets them, RPC first; Anna sees the same.
	if got := hhOf(rpctest.Same(t, h, "GetMe as Boris, default languages", me, meShape)); fmtList(got["content_languages"]) != "de,ru,en" {
		t.Errorf("default content languages: %v", got["content_languages"])
	}
	langs := op("PATCH", "/api/identity/household", `{"content_languages":["ru","de","uk"]}`,
		identityv1connect.IdentityServiceUpdateHouseholdProcedure, &identityv1.UpdateHouseholdRequest{ContentLanguages: []string{"ru", "de", "uk"}},
		&identityv1.UpdateHouseholdResponse{})
	rpctest.Same(t, h, "UpdateHousehold content_languages as Boris", langs, rpctest.Shape{Wrap: "me", RPCFirst: true})
	who = hh.A
	if got := hhOf(rpctest.Same(t, h, "GetMe as Anna, set languages", me, meShape)); fmtList(got["content_languages"]) != "ru,de,uk" {
		t.Errorf("Anna's content languages: %v", got["content_languages"])
	}
	rpctest.Fails(t, h, "UpdateHousehold content_languages not a language", "invalid", op("PATCH", "/api/identity/household",
		`{"content_languages":["zz"]}`, identityv1connect.IdentityServiceUpdateHouseholdProcedure,
		&identityv1.UpdateHouseholdRequest{ContentLanguages: []string{"zz"}}, &identityv1.UpdateHouseholdResponse{}))
}

// fmtList joins a JSON list of strings with commas.
func fmtList(v any) string {
	var out []string
	for _, x := range v.([]any) {
		out = append(out, x.(string))
	}
	return strings.Join(out, ",")
}

// Persons and the one-time confirmation through both APIs (ADR 0008 §1): the couple's persons with the
// migrated marriage under the first person, then Boris confirms it as married, RPC first.
func TestContractIdentityPersons(t *testing.T) {
	d := dbtest.New(t, dbtest.WithMigrations(preContract(t))) // households as releases before the contract left them
	hh := d.SeedHousehold(t)
	addTaxYear(t, d, hh.A, 2025)
	ctx := context.Background()
	svc := newHouseholdService(t, d, time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC))
	if err := svc.FillPersons(ctx); err != nil {
		t.Fatal(err)
	}
	who := hh.B
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, NewServer(svc), discard) },
		func(s *rpc.Servers) { NewRPCServer(NewServer(svc)).Register(s.Public) })
	me := op("GET", "/api/identity/me", "", identityv1connect.IdentityServiceGetMeProcedure, &identityv1.GetMeRequest{},
		&identityv1.GetMeResponse{})
	persons := func(v any) []any { return v.(map[string]any)["household"].(map[string]any)["persons"].([]any) }
	got := persons(rpctest.Same(t, h, "GetMe as Boris", me, rpctest.Shape{Wrap: "me"}))
	if len(got) != 2 {
		t.Fatalf("persons: %v", got)
	}
	first, second := got[0].(map[string]any), got[1].(map[string]any)
	rels := first["relationships"].([]any)
	// Member order (users.created_at, id): the seed writes both users at once, so by id.
	users := map[any]bool{hh.A.UserID.String(): true, hh.B.UserID.String(): true}
	if !users[first["user_id"]] || !users[second["user_id"]] || first["user_id"] == second["user_id"] || first["kind"] != "adult" ||
		len(rels) != 1 || len(second["relationships"].([]any)) != 0 {
		t.Fatalf("persons: %v", got)
	}
	rel := rels[0].(map[string]any)
	if rel["kind"] != "married" || rel["source"] != "migrated" || rel["needs_confirmation"] != true ||
		rel["person_id"] != first["id"] || rel["other_person_id"] != second["id"] {
		t.Fatalf("relationship: %v", rel)
	}
	id := rel["id"].(string)
	confirm := op("PATCH", "/api/identity/household", `{"confirm_relationships":[{"id":"`+id+`","kind":"married"}]}`,
		identityv1connect.IdentityServiceUpdateHouseholdProcedure, &identityv1.UpdateHouseholdRequest{
			ConfirmRelationships: []*identityv1.RelationshipConfirmation{{Id: id, Kind: proto.String("married")}}},
		&identityv1.UpdateHouseholdResponse{})
	// The second call (REST) confirms what is confirmed already: the same answer.
	got = persons(rpctest.Same(t, h, "UpdateHousehold confirm as Boris", confirm, rpctest.Shape{Wrap: "me", RPCFirst: true}))
	rel = got[0].(map[string]any)["relationships"].([]any)[0].(map[string]any)
	if rel["needs_confirmation"] != false || rel["confirmed_by"] != hh.B.UserID.String() || rel["confirmed_at"] == nil {
		t.Errorf("after confirming: %v", rel)
	}
	rpctest.Fails(t, h, "UpdateHousehold confirm unknown", "invalid", op("PATCH", "/api/identity/household",
		`{"confirm_relationships":[{"id":"`+hh.A.UserID.String()+`"}]}`, identityv1connect.IdentityServiceUpdateHouseholdProcedure,
		&identityv1.UpdateHouseholdRequest{ConfirmRelationships: []*identityv1.RelationshipConfirmation{{Id: hh.A.UserID.String()}}},
		&identityv1.UpdateHouseholdResponse{}))
}
