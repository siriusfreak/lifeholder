package cases

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	casesv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/cases/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/cases/v1/casesv1connect"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The contract between /api/cases and lifeholder.cases.v1.CasesService (ARCH-V2 §7.2): Anna's
// household accident case with a shared police report, her private doctor's letter, an email of
// hers, a note and a task, plus Boris's private certificate and his shared towing bill in it; her
// private tax case; Boris's private case; a residence suggestion for Anna from a shared and a
// private letter. Every read through both APIs as Anna and as Boris, the answers in the REST shape
// and refusals by their code. An item keeps its record's visibility (§9.11): neither API shows
// either spouse the other's private records or emails in a shared case, nor counts them, nor gives
// the other's private cases, suggestions built from private letters, or cases holding a hidden
// record.

func op(method, target, body, procedure string, req, resp proto.Message) rpctest.Op {
	return rpctest.Op{Method: method, Target: target, Body: body, Procedure: procedure, Req: req, Resp: resp}
}

func TestContractCases(t *testing.T) {
	f := newFixture(t, nil, nil)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	hh := scope.Household
	accident, tax := KindAccident, KindTax
	acc, err := f.svc.Create(ctx, a, Input{Title: strp("Kfz-Unfall 2026"), Kind: &accident, Visibility: &hh, Reference: strp("SN-4711"),
		Notes: strp("Gegner: Muster GmbH"), OpenedOn: dayp("2026-03-01")})
	if err != nil {
		t.Fatal(err)
	}
	report := f.refs.put(ItemDocument, a.UserID, scope.Household, "Polizeibericht")
	letter := f.refs.put(ItemDocument, a.UserID, scope.Private, "Arztbrief Anna")
	email := f.refs.put(ItemEmail, a.UserID, scope.Private, "Mail der Versicherung")
	for _, in := range []ItemInput{
		{Kind: ItemDocument, SubjectID: &report},
		{Kind: ItemDocument, SubjectID: &letter, OccurredOn: dayp("2026-03-05")},
		{Kind: ItemEmail, SubjectID: &email, Note: "Schadenmeldung bestätigt"},
		{Kind: ItemNote, Note: "Gutachter kommt Montag", OccurredOn: dayp("2026-03-02")},
	} {
		if _, err := f.svc.AddItem(ctx, a, acc.ID, in); err != nil {
			t.Fatalf("add %+v: %v", in, err)
		}
	}
	if _, err := f.svc.AddTask(ctx, a, acc.ID, NewTask{Title: "Gutachten anfordern", Due: dayp("2026-12-15")}); err != nil {
		t.Fatal(err)
	}
	attest := f.refs.put(ItemDocument, b.UserID, scope.Private, "Attest Boris")
	towing := f.refs.put(ItemTransaction, b.UserID, scope.Household, "Abschleppdienst")
	for _, in := range []ItemInput{{Kind: ItemDocument, SubjectID: &attest}, {Kind: ItemTransaction, SubjectID: &towing}} {
		if _, err := f.svc.AddItem(ctx, b, acc.ID, in); err != nil {
			t.Fatal(err)
		}
	}
	taxCase, err := f.svc.Create(ctx, a, Input{Title: strp("Steuerbescheid 2025 Einspruch"), Kind: &tax})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AddItem(ctx, a, taxCase.ID, ItemInput{Kind: ItemDocument, SubjectID: &letter}); err != nil {
		t.Fatal(err)
	}
	borisCase, err := f.svc.Create(ctx, b, Input{Title: strp("Kündigung Fitnessstudio")})
	if err != nil {
		t.Fatal(err)
	}
	ref := DocRef{Kind: "aktenzeichen", Value: "LEA12345", Display: "LEA-12345"}
	invite := f.refs.put(ItemDocument, a.UserID, scope.Household, "Einladung Ausländerbehörde")
	fiktion := f.refs.put(ItemDocument, a.UserID, scope.Private, "Fiktionsbescheinigung")
	f.docs.docs = []SourceDocument{
		{ID: invite, OwnerID: a.UserID, Visibility: scope.Household, Title: "Einladung", Issuer: "Landesamt für Einwanderung",
			Date: dayp("2026-04-01"), Refs: []DocRef{ref}},
		{ID: fiktion, OwnerID: a.UserID, Visibility: scope.Private, Title: "Fiktionsbescheinigung", Issuer: "Landesamt für Einwanderung",
			Date: dayp("2026-05-01"), Refs: []DocRef{ref}},
	}

	who := a
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, NewServer(f.svc), discard) },
		func(s *rpc.Servers) { NewRPCServer(f.svc).Register(s.Public) })
	items := rpctest.Shape{}
	wrap := rpctest.Shape{Wrap: "case"}
	list := func(query string, req *casesv1.ListCasesRequest) rpctest.Op {
		return op("GET", "/api/cases"+query, "", casesv1connect.CasesServiceListCasesProcedure, req, &casesv1.ListCasesResponse{})
	}
	get := func(id uuid.UUID) rpctest.Op {
		return op("GET", "/api/cases/"+id.String(), "", casesv1connect.CasesServiceGetCaseProcedure,
			&casesv1.GetCaseRequest{Id: id.String()}, &casesv1.GetCaseResponse{})
	}
	steps := func(id uuid.UUID) rpctest.Op {
		return op("GET", "/api/cases/"+id.String()+"/steps", "", casesv1connect.CasesServiceCaseStepsProcedure,
			&casesv1.CaseStepsRequest{Id: id.String()}, &casesv1.CaseStepsResponse{})
	}
	forSubject := func(kind string, k casesv1.ItemKind, id uuid.UUID) rpctest.Op {
		return op("GET", "/api/cases/for-subject?kind="+kind+"&id="+id.String(), "", casesv1connect.CasesServiceCasesForSubjectProcedure,
			&casesv1.CasesForSubjectRequest{Kind: k, Id: id.String()}, &casesv1.CasesForSubjectResponse{})
	}
	suggestions := op("GET", "/api/cases/suggestions", "", casesv1connect.CasesServiceListCaseSuggestionsProcedure,
		&casesv1.ListCaseSuggestionsRequest{}, &casesv1.ListCaseSuggestionsResponse{})
	lists := []struct {
		query string
		req   *casesv1.ListCasesRequest
	}{
		{"", &casesv1.ListCasesRequest{}},
		{"?status=open", &casesv1.ListCasesRequest{Status: casesv1.Status_STATUS_OPEN.Enum()}},
		{"?status=closed", &casesv1.ListCasesRequest{Status: casesv1.Status_STATUS_CLOSED.Enum()}},
	}
	subjects := []struct {
		kind string
		k    casesv1.ItemKind
		id   uuid.UUID
	}{
		{ItemDocument, casesv1.ItemKind_ITEM_KIND_DOCUMENT, report}, {ItemDocument, casesv1.ItemKind_ITEM_KIND_DOCUMENT, letter},
		{ItemEmail, casesv1.ItemKind_ITEM_KIND_EMAIL, email}, {ItemDocument, casesv1.ItemKind_ITEM_KIND_DOCUMENT, attest},
		{ItemTransaction, casesv1.ItemKind_ITEM_KIND_TRANSACTION, towing},
	}
	own := map[string][]uuid.UUID{"Anna": {acc.ID, taxCase.ID}, "Boris": {acc.ID, borisCase.ID}}
	foreign := map[string][]uuid.UUID{"Anna": {borisCase.ID}, "Boris": {taxCase.ID}}
	for _, as := range []struct {
		name string
		sc   scope.Scope
	}{{"Anna", a}, {"Boris", b}} {
		who = as.sc
		n := func(s string) string { return s + " as " + as.name }
		for _, l := range lists {
			rpctest.Same(t, h, n("ListCases"+l.query), list(l.query, l.req), items)
		}
		for _, id := range own[as.name] {
			rpctest.Same(t, h, n("GetCase"), get(id), wrap)
			rpctest.Same(t, h, n("CaseSteps"), steps(id), items)
		}
		for _, id := range foreign[as.name] {
			rpctest.Fails(t, h, n("GetCase of the other's private case"), "not_found", get(id))
			rpctest.Fails(t, h, n("CaseSteps of the other's private case"), "not_found", steps(id))
		}
		for _, s := range subjects {
			rpctest.Same(t, h, n("CasesForSubject "+s.kind), forSubject(s.kind, s.k, s.id), items)
		}
		rpctest.Same(t, h, n("ListCaseSuggestions"), suggestions, items)
	}

	// Each sees the shared case without the other's private records, emails or their count.
	for _, as := range []struct {
		name    string
		sc      scope.Scope
		secrets []string
		items   int
	}{
		{"Boris", b, []string{"Arztbrief", "Mail der Versicherung", "Schadenmeldung", letter.String(), email.String(), "Steuerbescheid",
			taxCase.ID.String(), "LEA", "Fiktion", "Einladung"}, 5},
		{"Anna", a, []string{"Attest Boris", attest.String(), "Fitnessstudio", borisCase.ID.String()}, 6},
	} {
		who = as.sc
		for _, o := range []rpctest.Op{list("", &casesv1.ListCasesRequest{}), get(acc.ID), suggestions,
			forSubject(ItemEmail, casesv1.ItemKind_ITEM_KIND_EMAIL, email), forSubject(ItemDocument, casesv1.ItemKind_ITEM_KIND_DOCUMENT, attest)} {
			code, body := rpctest.Do(t, h, o.Method, o.Target, "")
			if rc, reason := rpctest.Call(t, h, o.Procedure, o.Req, o.Resp); code != http.StatusOK || rc != http.StatusOK {
				t.Fatalf("%s as %s: REST %d, RPC %d %q", o.Target, as.name, code, rc, reason)
			}
			rpcBody := asJSON(t, o.Resp)
			for _, secret := range as.secrets {
				if strings.Contains(string(body), secret) || strings.Contains(rpcBody, secret) {
					t.Errorf("%s: %s sees %s", o.Target, as.name, secret)
				}
			}
		}
		resp := &casesv1.GetCaseResponse{}
		if rpctest.Call(t, h, casesv1connect.CasesServiceGetCaseProcedure, &casesv1.GetCaseRequest{Id: acc.ID.String()}, resp); resp.GetCase().GetItems() != int32(as.items) ||
			len(resp.GetCase().GetTimeline()) != as.items {
			t.Errorf("%s: the accident case counts %d items, shows %d, want %d", as.name, resp.GetCase().GetItems(),
				len(resp.GetCase().GetTimeline()), as.items)
		}
	}

	// Boris may co-edit the shared case but not delete or unshare it; Anna's private case is not
	// there for him at all.
	who = b
	rpctest.Fails(t, h, "DeleteCase of Anna's shared as Boris", "not_owner", op("DELETE", "/api/cases/"+acc.ID.String(), "",
		casesv1connect.CasesServiceDeleteCaseProcedure, &casesv1.DeleteCaseRequest{Id: acc.ID.String()}, &casesv1.DeleteCaseResponse{}))
	rpctest.Fails(t, h, "SetCaseVisibility of Anna's shared as Boris", "not_owner", op("PUT", "/api/cases/"+acc.ID.String()+"/visibility",
		`{"visibility":"private"}`, casesv1connect.CasesServiceSetCaseVisibilityProcedure, &casesv1.SetCaseVisibilityRequest{
			Id: acc.ID.String(), Visibility: commonv1.Visibility_VISIBILITY_PRIVATE}, &casesv1.SetCaseVisibilityResponse{}))
	rpctest.Fails(t, h, "AddCaseItem Anna's private letter as Boris", "not_found", op("POST", "/api/cases/"+acc.ID.String()+"/items",
		`{"kind":"document","subject_id":"`+letter.String()+`"}`, casesv1connect.CasesServiceAddCaseItemProcedure,
		&casesv1.AddCaseItemRequest{Id: acc.ID.String(), Kind: casesv1.ItemKind_ITEM_KIND_DOCUMENT, SubjectId: proto.String(letter.String())},
		&casesv1.AddCaseItemResponse{}))
	for _, o := range []rpctest.Op{
		op("PATCH", "/api/cases/"+taxCase.ID.String(), `{"status":"closed"}`, casesv1connect.CasesServiceUpdateCaseProcedure,
			&casesv1.UpdateCaseRequest{Id: taxCase.ID.String(), Status: casesv1.Status_STATUS_CLOSED.Enum()}, &casesv1.UpdateCaseResponse{}),
		op("DELETE", "/api/cases/"+taxCase.ID.String(), "", casesv1connect.CasesServiceDeleteCaseProcedure,
			&casesv1.DeleteCaseRequest{Id: taxCase.ID.String()}, &casesv1.DeleteCaseResponse{}),
		op("POST", "/api/cases/"+taxCase.ID.String()+"/items", `{"kind":"note","note":"x"}`, casesv1connect.CasesServiceAddCaseItemProcedure,
			&casesv1.AddCaseItemRequest{Id: taxCase.ID.String(), Kind: casesv1.ItemKind_ITEM_KIND_NOTE, Note: "x"}, &casesv1.AddCaseItemResponse{}),
		op("POST", "/api/cases/"+taxCase.ID.String()+"/tasks", `{"title":"x"}`, casesv1connect.CasesServiceAddCaseTaskProcedure,
			&casesv1.AddCaseTaskRequest{Id: taxCase.ID.String(), Title: "x"}, &casesv1.AddCaseTaskResponse{}),
	} {
		rpctest.Fails(t, h, o.Method+" Anna's private case as Boris", "not_found", o)
	}
	// Co-edit through each API: the same answer.
	rpctest.Same(t, h, "UpdateCase as Boris", op("PATCH", "/api/cases/"+acc.ID.String(), `{"status":"waiting","notes":"Warten auf Gutachten"}`,
		casesv1connect.CasesServiceUpdateCaseProcedure, &casesv1.UpdateCaseRequest{Id: acc.ID.String(),
			Status: casesv1.Status_STATUS_WAITING.Enum(), Notes: proto.String("Warten auf Gutachten")}, &casesv1.UpdateCaseResponse{}),
		rpctest.Shape{Wrap: "case", Ignore: []string{"updated_at", "last_activity"}})

	// Changes through both APIs, as Anna.
	who = a
	create := func(body string, req *casesv1.CreateCaseRequest) rpctest.Op {
		return op("POST", "/api/cases", body, casesv1connect.CasesServiceCreateCaseProcedure, req, &casesv1.CreateCaseResponse{})
	}
	rpctest.Same(t, h, "CreateCase", create(`{"title":"Umzug Berlin","kind":"move","status":"waiting","reference":"U-1",`+
		`"notes":"Kartons","opened_on":"2026-10-01","visibility":"household"}`, &casesv1.CreateCaseRequest{Title: "Umzug Berlin",
		Kind: casesv1.Kind_KIND_MOVE.Enum(), Status: casesv1.Status_STATUS_WAITING.Enum(), Reference: proto.String("U-1"),
		Notes: proto.String("Kartons"), OpenedOn: proto.String("2026-10-01"), Visibility: commonv1.Visibility_VISIBILITY_HOUSEHOLD.Enum()}),
		rpctest.Shape{Wrap: "case", Ignore: []string{"id", "created_at", "updated_at", "last_activity"}})
	rpctest.Same(t, h, "CreateCase defaults", create(`{"title":"Kleinkram"}`, &casesv1.CreateCaseRequest{Title: "Kleinkram"}),
		rpctest.Shape{Wrap: "case", Ignore: []string{"id", "created_at", "updated_at", "last_activity", "opened_on"}})
	addItem := func(id uuid.UUID, body string, req *casesv1.AddCaseItemRequest) rpctest.Op {
		req.Id = id.String()
		return op("POST", "/api/cases/"+id.String()+"/items", body, casesv1connect.CasesServiceAddCaseItemProcedure, req,
			&casesv1.AddCaseItemResponse{})
	}
	// Twice the same record is one item: REST adds it, the RPC answers the same case.
	rpctest.Same(t, h, "AddCaseItem", addItem(taxCase.ID, `{"kind":"document","subject_id":"`+report.String()+`","occurred_on":"2026-06-01"}`,
		&casesv1.AddCaseItemRequest{Kind: casesv1.ItemKind_ITEM_KIND_DOCUMENT, SubjectId: proto.String(report.String()),
			OccurredOn: proto.String("2026-06-01")}), rpctest.Shape{Wrap: "case", Ignore: []string{"updated_at", "last_activity"}})
	rpctest.Fails(t, h, "AddCaseItem Boris's private attest", "not_found", addItem(acc.ID, `{"kind":"document","subject_id":"`+attest.String()+`"}`,
		&casesv1.AddCaseItemRequest{Kind: casesv1.ItemKind_ITEM_KIND_DOCUMENT, SubjectId: proto.String(attest.String())}))
	rpctest.Fails(t, h, "SetCaseVisibility private with Boris's entries", "conflict", op("PUT", "/api/cases/"+acc.ID.String()+"/visibility",
		`{"visibility":"private"}`, casesv1connect.CasesServiceSetCaseVisibilityProcedure, &casesv1.SetCaseVisibilityRequest{
			Id: acc.ID.String(), Visibility: commonv1.Visibility_VISIBILITY_PRIVATE}, &casesv1.SetCaseVisibilityResponse{}))
	rpctest.Same(t, h, "SetCaseVisibility", op("PUT", "/api/cases/"+taxCase.ID.String()+"/visibility", `{"visibility":"household"}`,
		casesv1connect.CasesServiceSetCaseVisibilityProcedure, &casesv1.SetCaseVisibilityRequest{Id: taxCase.ID.String(),
			Visibility: commonv1.Visibility_VISIBILITY_HOUSEHOLD}, &casesv1.SetCaseVisibilityResponse{}),
		rpctest.Shape{Wrap: "case", Ignore: []string{"updated_at", "last_activity"}})
	// Shared now, the tax case still hides Anna's private letter from Boris.
	who = b
	if got := rpctest.Same(t, h, "GetCase the shared tax case as Boris", get(taxCase.ID), wrap).(map[string]any); strings.Contains(asJSON(t,
		get(taxCase.ID).Resp), "Arztbrief") || got["items"] != float64(1) {
		t.Errorf("Boris's view of the shared tax case: %v", got)
	}
	who = a
	// A note through each API (its id and time differ), a task through REST.
	note := addItem(acc.ID, `{"kind":"note","note":"Rechnung eingereicht","occurred_on":"2026-04-02"}`,
		&casesv1.AddCaseItemRequest{Kind: casesv1.ItemKind_ITEM_KIND_NOTE, Note: "Rechnung eingereicht", OccurredOn: proto.String("2026-04-02")})
	rpctest.Same(t, h, "AddCaseItem note", note, rpctest.Shape{Wrap: "case", Ignore: []string{"id", "created_at", "updated_at",
		"last_activity", "items", "timeline"}})
	rpctest.Same(t, h, "AddCaseTask", op("POST", "/api/cases/"+acc.ID.String()+"/tasks", `{"title":"Werkstatt anrufen","notes":"vor 10 Uhr","due_on":"2026-12-03"}`,
		casesv1connect.CasesServiceAddCaseTaskProcedure, &casesv1.AddCaseTaskRequest{Id: acc.ID.String(), Title: "Werkstatt anrufen",
			Notes: "vor 10 Uhr", DueOn: proto.String("2026-12-03")}, &casesv1.AddCaseTaskResponse{}),
		rpctest.Shape{Wrap: "case", Ignore: []string{"id", "subject_id", "url", "created_at", "updated_at", "last_activity", "items", "timeline"}})
	// Suggestions: accepted through the RPC, then REST finds it gone; a dismissal through each.
	sg := &casesv1.ListCaseSuggestionsResponse{}
	if code, reason := rpctest.Call(t, h, casesv1connect.CasesServiceListCaseSuggestionsProcedure, &casesv1.ListCaseSuggestionsRequest{}, sg); code != http.StatusOK ||
		len(sg.GetItems()) != 1 {
		t.Fatalf("suggestions: %d %q %v", code, reason, sg)
	}
	key := sg.GetItems()[0].GetKey()
	accepted := &casesv1.AcceptCaseSuggestionResponse{}
	if code, reason := rpctest.Call(t, h, casesv1connect.CasesServiceAcceptCaseSuggestionProcedure, &casesv1.AcceptCaseSuggestionRequest{
		Key: key, Title: "Aufenthalt LEA", Visibility: commonv1.Visibility_VISIBILITY_HOUSEHOLD}, accepted); code != http.StatusOK ||
		accepted.GetCase().GetKind() != casesv1.Kind_KIND_RESIDENCE || len(accepted.GetCase().GetTimeline()) != 2 {
		t.Fatalf("accept: %d %q %v", code, reason, accepted)
	}
	rpctest.Same(t, h, "GetCase accepted", get(uuid.MustParse(accepted.GetCase().GetId())), wrap)
	acceptBody := `{"key":"` + key + `"}`
	rpctest.Fails(t, h, "AcceptCaseSuggestion twice", "not_found", op("POST", "/api/cases/suggestions/accept", acceptBody,
		casesv1connect.CasesServiceAcceptCaseSuggestionProcedure, &casesv1.AcceptCaseSuggestionRequest{Key: key},
		&casesv1.AcceptCaseSuggestionResponse{}))
	later := f.refs.put(ItemDocument, a.UserID, scope.Private, "Termin")
	f.docs.docs = append(f.docs.docs, SourceDocument{ID: later, OwnerID: a.UserID, Visibility: scope.Private, Title: "Termin",
		Issuer: "Landesamt für Einwanderung", Date: dayp("2026-06-01"), Refs: []DocRef{ref}})
	rpctest.Same(t, h, "ListCaseSuggestions for the case", suggestions, items)
	if code, reason := rpctest.Call(t, h, suggestions.Procedure, suggestions.Req, sg); code != http.StatusOK || len(sg.GetItems()) != 1 {
		t.Fatalf("add-to-case suggestion: %d %q", code, reason)
	}
	dismiss := op("POST", "/api/cases/suggestions/dismiss", `{"key":"`+sg.GetItems()[0].GetKey()+`"}`,
		casesv1connect.CasesServiceDismissCaseSuggestionProcedure, &casesv1.DismissCaseSuggestionRequest{Key: sg.GetItems()[0].GetKey()},
		&casesv1.DismissCaseSuggestionResponse{})
	rpctest.Same(t, h, "DismissCaseSuggestion", dismiss, items)
	rpctest.Same(t, h, "ListCaseSuggestions after the dismissal", suggestions, items)
	// Removing items: Anna's note through REST, the email through the RPC; Boris's private attest
	// is not hers to remove.
	d, err := f.svc.Get(ctx, a, acc.ID)
	if err != nil {
		t.Fatal(err)
	}
	var noteID, emailID uuid.UUID
	for _, it := range d.Items {
		switch {
		case it.Kind == ItemNote && noteID == uuid.Nil:
			noteID = it.ID
		case it.Kind == ItemEmail:
			emailID = it.ID
		}
	}
	if code, body := rpctest.Do(t, h, "DELETE", "/api/cases/"+acc.ID.String()+"/items/"+noteID.String(), ""); code != http.StatusNoContent {
		t.Fatalf("REST remove: %d %s", code, body)
	}
	if code, reason := rpctest.Call(t, h, casesv1connect.CasesServiceRemoveCaseItemProcedure, &casesv1.RemoveCaseItemRequest{
		Id: acc.ID.String(), ItemId: emailID.String()}, &casesv1.RemoveCaseItemResponse{}); code != http.StatusOK {
		t.Fatalf("RPC remove: %d %s", code, reason)
	}
	for _, id := range []uuid.UUID{noteID, emailID} {
		rpctest.Fails(t, h, "RemoveCaseItem removed", "not_found", op("DELETE", "/api/cases/"+acc.ID.String()+"/items/"+id.String(), "",
			casesv1connect.CasesServiceRemoveCaseItemProcedure, &casesv1.RemoveCaseItemRequest{Id: acc.ID.String(), ItemId: id.String()},
			&casesv1.RemoveCaseItemResponse{}))
	}
	rpctest.Same(t, h, "GetCase after the removals", get(acc.ID), wrap)
	// Deleting: the tax case through REST, the accident case through the RPC; Boris's stays.
	if code, body := rpctest.Do(t, h, "DELETE", "/api/cases/"+taxCase.ID.String(), ""); code != http.StatusNoContent {
		t.Fatalf("REST delete: %d %s", code, body)
	}
	if code, reason := rpctest.Call(t, h, casesv1connect.CasesServiceDeleteCaseProcedure, &casesv1.DeleteCaseRequest{Id: acc.ID.String()},
		&casesv1.DeleteCaseResponse{}); code != http.StatusOK {
		t.Fatalf("RPC delete: %d %s", code, reason)
	}
	for _, id := range []uuid.UUID{taxCase.ID, acc.ID} {
		rpctest.Fails(t, h, "GetCase deleted", "not_found", get(id))
	}
	who = b
	rpctest.Same(t, h, "GetCase Boris's own at the end", get(borisCase.ID), wrap)
	rpctest.Same(t, h, "ListCases as Boris at the end", list("?status="+url.QueryEscape("open"), &casesv1.ListCasesRequest{
		Status: casesv1.Status_STATUS_OPEN.Enum()}), items)
}

func asJSON(t *testing.T, m proto.Message) string {
	t.Helper()
	b, err := rpc.Codec().MarshalOptions.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
