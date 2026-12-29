package permits

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	permitsv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/permits/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/permits/v1/permitsv1connect"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The contract between /api/permits and lifeholder.permits.v1.PermitsService (ARCH-V2 §7.2):
// Anna's own entry with a Blue Card track, a second person she keeps documents for, her passport
// (notes, number, source scan; shared with Boris), a private driving licence, proposals read from a
// scan of her residence documents, a confirmed trip and a calendar proposal; Boris's own passport
// and trip. Every read through both APIs as Anna and as Boris, the answers in the REST shape and
// refusals by their code. Private per person: neither API gives Boris her people, trips, private
// items or proposals, nor the notes, holder or source scan of the one item she shares, nor lets
// him change, share or delete any of it.

func op(method, target, body, procedure string, req, resp proto.Message) rpctest.Op {
	return rpctest.Op{Method: method, Target: target, Body: body, Procedure: procedure, Req: req, Resp: resp}
}

func TestContractPermits(t *testing.T) {
	f := newFixture(t, at(2026, 11, 21))
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	o, err := f.svc.Overview(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	self := selfHolder(t, o)
	if _, err := f.svc.SaveHolder(ctx, a, self.ID, HolderInput{Name: self.Name, ResidentSince: dp(2022, 3, 1),
		BlueCardSince: dp(2022, 3, 1), GermanLevel: "b1", LivelihoodOK: true, RVMonthsManual: 12, RVManualThrough: dp(2023, 2, 28)}); err != nil {
		t.Fatal(err)
	}
	erika, err := f.svc.AddHolder(ctx, a, HolderInput{Name: "Erika", ResidentSince: dp(2023, 5, 1), GermanLevel: "a2"})
	if err != nil {
		t.Fatal(err)
	}
	scan := f.seedDocument(t, a)
	pass, err := f.svc.AddDocument(ctx, a, DocumentInput{HolderID: self.ID, Kind: KindPassport, Country: "ind", IssuedOn: dp(2021, 9, 2),
		ExpiresOn: dp(2031, 9, 1), Notes: "im Safe", NumberTail: "1234", DocumentID: &scan})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SetVisibility(ctx, a, pass.ID, scope.Household); err != nil {
		t.Fatal(err)
	}
	licence, err := f.svc.AddDocument(ctx, a, DocumentInput{HolderID: self.ID, Kind: KindDrivingLicence, ExpiresOn: dp(2037, 10, 9),
		Notes: "Führerschein Klasse B"})
	if err != nil {
		t.Fatal(err)
	}
	f.docs.by[a.UserID] = []SourceDocument{{ID: f.seedDocument(t, a), Title: "Ausweise", Text: bundle}}
	f.cal.by[a.UserID] = []CalendarEvent{ev("1", "Flight to Bologna (XX 4321)", "Berlin BER", d(2026, 4, 16), 1),
		ev("2", "Flight to Berlin (XX 4322)", "Bologna BLQ", d(2026, 4, 21), 1)}
	if res, err := f.svc.Check(ctx, a); err != nil || res.Proposed == 0 || res.TripsProposed != 1 {
		t.Fatalf("check: %+v %v", res, err)
	}
	trip, err := f.svc.AddTrip(ctx, a, TripInput{HolderID: self.ID, LeftOn: d(2025, 8, 1), ReturnedOn: dp(2025, 8, 20), Destination: "Kreta"})
	if err != nil {
		t.Fatal(err)
	}
	ob, err := f.svc.Overview(ctx, b)
	if err != nil {
		t.Fatal(err)
	}
	borisSelf := selfHolder(t, ob)
	borisPass, err := f.svc.AddDocument(ctx, b, DocumentInput{HolderID: borisSelf.ID, Kind: KindPassport, Country: "deu",
		ExpiresOn: dp(2030, 1, 1), Notes: "Boris Notiz"})
	if err != nil {
		t.Fatal(err)
	}
	borisTrip, err := f.svc.AddTrip(ctx, b, TripInput{HolderID: borisSelf.ID, LeftOn: d(2026, 2, 1), ReturnedOn: dp(2026, 2, 5),
		Destination: "Wien"})
	if err != nil {
		t.Fatal(err)
	}
	o, _ = f.svc.Overview(ctx, a)
	var proposals []uuid.UUID
	for _, x := range o.Documents {
		if x.Status == StatusProposed {
			proposals = append(proposals, x.ID)
		}
	}
	if len(proposals) == 0 {
		t.Fatal("no proposals")
	}

	who := a
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, NewServer(f.svc), discard) },
		func(s *rpc.Servers) { NewRPCServer(f.svc).Register(s.Public) })
	overview := func() rpctest.Op {
		return op("GET", "/api/permits/overview", "", permitsv1connect.PermitsServiceGetPermitsOverviewProcedure,
			&permitsv1.GetPermitsOverviewRequest{}, &permitsv1.GetPermitsOverviewResponse{})
	}
	wrap := rpctest.Shape{Wrap: "overview"}
	for _, as := range []struct {
		name string
		sc   scope.Scope
	}{{"Anna", a}, {"Boris", b}} {
		who = as.sc
		got := rpctest.Same(t, h, "GetPermitsOverview as "+as.name, overview(), wrap).(map[string]any)
		if as.name == "Boris" {
			shared, _ := got["shared"].([]any)
			if len(shared) != 1 || shared[0].(map[string]any)["id"] != pass.ID.String() {
				t.Errorf("Boris's shared items: %v", shared)
			}
		}
	}

	// Private per person: nothing but the one shared item reaches Boris, and that without Anna's
	// bookkeeping.
	who = b
	o2 := overview()
	code, body := rpctest.Do(t, h, o2.Method, o2.Target, "")
	if rc, reason := rpctest.Call(t, h, o2.Procedure, o2.Req, o2.Resp); code != http.StatusOK || rc != http.StatusOK {
		t.Fatalf("overview as Boris: REST %d, RPC %d %q", code, rc, reason)
	}
	rpcBody := asJSON(t, o2.Resp)
	for _, secret := range []string{"im Safe", "Klasse B", "Erika", "Kreta", "Bologna", scan.String(), self.ID.String(),
		erika.ID.String(), licence.ID.String(), trip.ID.String(), proposals[0].String()} {
		if strings.Contains(string(body), secret) || strings.Contains(rpcBody, secret) {
			t.Errorf("Boris sees Anna's %s", secret)
		}
	}
	if resp := o2.Resp.(*permitsv1.GetPermitsOverviewResponse).GetOverview(); len(resp.GetHolders()) != 1 || len(resp.GetDocuments()) != 1 ||
		len(resp.GetTrips()) != 1 {
		t.Errorf("Boris's own: %d holders, %d documents, %d trips", len(resp.GetHolders()), len(resp.GetDocuments()), len(resp.GetTrips()))
	}
	holderBody := `{"name":"x","german_level":"","livelihood_ok":false,"rv_months_manual":0}`
	for _, id := range []uuid.UUID{self.ID, erika.ID} {
		rpctest.Fails(t, h, "SavePermitHolder of Anna's as Boris", "not_found", op("PUT", "/api/permits/holders/"+id.String(), holderBody,
			permitsv1connect.PermitsServiceSavePermitHolderProcedure, &permitsv1.SavePermitHolderRequest{Id: id.String(),
				Holder: &permitsv1.HolderInput{Name: "x"}}, &permitsv1.SavePermitHolderResponse{}))
	}
	rpctest.Fails(t, h, "DeletePermitHolder of Anna's as Boris", "not_found", op("DELETE", "/api/permits/holders/"+erika.ID.String(), "",
		permitsv1connect.PermitsServiceDeletePermitHolderProcedure, &permitsv1.DeletePermitHolderRequest{Id: erika.ID.String()},
		&permitsv1.DeletePermitHolderResponse{}))
	for _, id := range append([]uuid.UUID{pass.ID, licence.ID}, proposals...) {
		rpctest.Fails(t, h, "SavePermitDocument of Anna's as Boris", "not_found", op("PUT", "/api/permits/documents/"+id.String(),
			`{"holder_id":"`+borisSelf.ID.String()+`","kind":"passport"}`, permitsv1connect.PermitsServiceSavePermitDocumentProcedure,
			&permitsv1.SavePermitDocumentRequest{Id: id.String(), Document: &permitsv1.DocumentInput{HolderId: borisSelf.ID.String(),
				Kind: permitsv1.DocKind_DOC_KIND_PASSPORT}}, &permitsv1.SavePermitDocumentResponse{}))
		rpctest.Fails(t, h, "SetPermitDocumentVisibility of Anna's as Boris", "not_found", op("POST",
			"/api/permits/documents/"+id.String()+"/visibility", `{"visibility":"private"}`,
			permitsv1connect.PermitsServiceSetPermitDocumentVisibilityProcedure, &permitsv1.SetPermitDocumentVisibilityRequest{Id: id.String(),
				Visibility: commonv1.Visibility_VISIBILITY_PRIVATE}, &permitsv1.SetPermitDocumentVisibilityResponse{}))
		rpctest.Fails(t, h, "SetPermitDocumentStatus of Anna's as Boris", "not_found", op("POST",
			"/api/permits/documents/"+id.String()+"/status", `{"status":"dismissed"}`,
			permitsv1connect.PermitsServiceSetPermitDocumentStatusProcedure, &permitsv1.SetPermitDocumentStatusRequest{Id: id.String(),
				Status: permitsv1.Decision_DECISION_DISMISSED}, &permitsv1.SetPermitDocumentStatusResponse{}))
		rpctest.Fails(t, h, "DeletePermitDocument of Anna's as Boris", "not_found", op("DELETE", "/api/permits/documents/"+id.String(), "",
			permitsv1connect.PermitsServiceDeletePermitDocumentProcedure, &permitsv1.DeletePermitDocumentRequest{Id: id.String()},
			&permitsv1.DeletePermitDocumentResponse{}))
	}
	rpctest.Fails(t, h, "SavePermitTrip of Anna's as Boris", "not_found", op("PUT", "/api/permits/trips/"+trip.ID.String(),
		`{"holder_id":"`+borisSelf.ID.String()+`","left_on":"2025-08-01","returned_on":"2025-08-02"}`,
		permitsv1connect.PermitsServiceSavePermitTripProcedure, &permitsv1.SavePermitTripRequest{Id: trip.ID.String(),
			Trip: &permitsv1.TripInput{HolderId: borisSelf.ID.String(), LeftOn: "2025-08-01", ReturnedOn: "2025-08-02"}},
		&permitsv1.SavePermitTripResponse{}))
	rpctest.Fails(t, h, "DeletePermitTrip of Anna's as Boris", "not_found", op("DELETE", "/api/permits/trips/"+trip.ID.String(), "",
		permitsv1connect.PermitsServiceDeletePermitTripProcedure, &permitsv1.DeletePermitTripRequest{Id: trip.ID.String()},
		&permitsv1.DeletePermitTripResponse{}))
	rpctest.Fails(t, h, "AddPermitDocument for Anna's person as Boris", "bad_request", op("POST", "/api/permits/documents",
		`{"holder_id":"`+erika.ID.String()+`","kind":"passport"}`, permitsv1connect.PermitsServiceAddPermitDocumentProcedure,
		&permitsv1.AddPermitDocumentRequest{Document: &permitsv1.DocumentInput{HolderId: erika.ID.String(), Kind: permitsv1.DocKind_DOC_KIND_PASSPORT}},
		&permitsv1.AddPermitDocumentResponse{}))

	// Changes through both APIs, as Anna.
	who = a
	rpctest.Same(t, h, "SavePermitHolder", op("PUT", "/api/permits/holders/"+erika.ID.String(),
		`{"name":"Erika","resident_since":"2023-05-01","german_level":"b2","test_passed_on":"2026-01-15","livelihood_ok":true,"rv_months_manual":3}`,
		permitsv1connect.PermitsServiceSavePermitHolderProcedure, &permitsv1.SavePermitHolderRequest{Id: erika.ID.String(),
			Holder: &permitsv1.HolderInput{Name: "Erika", ResidentSince: "2023-05-01", GermanLevel: "b2", TestPassedOn: "2026-01-15",
				LivelihoodOk: true, RvMonthsManual: 3}}, &permitsv1.SavePermitHolderResponse{}), rpctest.Shape{Wrap: "holder"})
	rpctest.Same(t, h, "AddPermitHolder", op("POST", "/api/permits/holders", `{"name":"Max","german_level":"","livelihood_ok":false,"rv_months_manual":0}`,
		permitsv1connect.PermitsServiceAddPermitHolderProcedure, &permitsv1.AddPermitHolderRequest{Holder: &permitsv1.HolderInput{Name: "Max"}},
		&permitsv1.AddPermitHolderResponse{}), rpctest.Shape{Wrap: "holder", Ignore: []string{"id"}})
	addDoc := op("POST", "/api/permits/documents",
		`{"holder_id":"`+erika.ID.String()+`","kind":"residence_permit","title":"Aufenthaltserlaubnis","country":"BRA",`+
			`"issued_on":"2024-01-10","expires_on":"2034-01-09","title_valid_until":"2027-01-09","legal_basis":"§ 18b AufenthG","notes":"Termin LEA"}`,
		permitsv1connect.PermitsServiceAddPermitDocumentProcedure, &permitsv1.AddPermitDocumentRequest{Document: &permitsv1.DocumentInput{
			HolderId: erika.ID.String(), Kind: permitsv1.DocKind_DOC_KIND_RESIDENCE_PERMIT, Title: "Aufenthaltserlaubnis", Country: "BRA",
			IssuedOn: "2024-01-10", ExpiresOn: "2034-01-09", TitleValidUntil: "2027-01-09", LegalBasis: "§ 18b AufenthG", Notes: "Termin LEA"}},
		&permitsv1.AddPermitDocumentResponse{})
	rpctest.Same(t, h, "AddPermitDocument", addDoc, rpctest.Shape{Wrap: "document", Ignore: []string{"id"}})
	rpctest.Same(t, h, "SavePermitDocument", op("PUT", "/api/permits/documents/"+licence.ID.String(),
		`{"holder_id":"`+self.ID.String()+`","kind":"driving_licence","expires_on":"2038-10-09","number_tail":"77","unlimited":false}`,
		permitsv1connect.PermitsServiceSavePermitDocumentProcedure, &permitsv1.SavePermitDocumentRequest{Id: licence.ID.String(),
			Document: &permitsv1.DocumentInput{HolderId: self.ID.String(), Kind: permitsv1.DocKind_DOC_KIND_DRIVING_LICENCE,
				ExpiresOn: "2038-10-09", NumberTail: "77"}}, &permitsv1.SavePermitDocumentResponse{}), rpctest.Shape{Wrap: "document"})
	rpctest.Fails(t, h, "SetPermitDocumentVisibility of a proposal", "bad_request", op("POST",
		"/api/permits/documents/"+proposals[0].String()+"/visibility", `{"visibility":"household"}`,
		permitsv1connect.PermitsServiceSetPermitDocumentVisibilityProcedure, &permitsv1.SetPermitDocumentVisibilityRequest{
			Id: proposals[0].String(), Visibility: commonv1.Visibility_VISIBILITY_HOUSEHOLD}, &permitsv1.SetPermitDocumentVisibilityResponse{}))
	rpctest.Same(t, h, "SetPermitDocumentVisibility", op("POST", "/api/permits/documents/"+licence.ID.String()+"/visibility",
		`{"visibility":"household"}`, permitsv1connect.PermitsServiceSetPermitDocumentVisibilityProcedure,
		&permitsv1.SetPermitDocumentVisibilityRequest{Id: licence.ID.String(), Visibility: commonv1.Visibility_VISIBILITY_HOUSEHOLD},
		&permitsv1.SetPermitDocumentVisibilityResponse{}), rpctest.Shape{Wrap: "document"})
	// Deciding proposals: the first confirmed for Anna herself (REST, then the RPC answers the
	// same decided item), the next dismissed.
	rpctest.Same(t, h, "SetPermitDocumentStatus confirm", op("POST", "/api/permits/documents/"+proposals[0].String()+"/status",
		`{"status":"confirmed","holder_id":"`+self.ID.String()+`"}`, permitsv1connect.PermitsServiceSetPermitDocumentStatusProcedure,
		&permitsv1.SetPermitDocumentStatusRequest{Id: proposals[0].String(), Status: permitsv1.Decision_DECISION_CONFIRMED,
			HolderId: proto.String(self.ID.String())}, &permitsv1.SetPermitDocumentStatusResponse{}), rpctest.Shape{Wrap: "document"})
	if len(proposals) > 1 {
		rpctest.Same(t, h, "SetPermitDocumentStatus dismiss", op("POST", "/api/permits/documents/"+proposals[1].String()+"/status",
			`{"status":"dismissed"}`, permitsv1connect.PermitsServiceSetPermitDocumentStatusProcedure,
			&permitsv1.SetPermitDocumentStatusRequest{Id: proposals[1].String(), Status: permitsv1.Decision_DECISION_DISMISSED},
			&permitsv1.SetPermitDocumentStatusResponse{}), rpctest.Shape{Wrap: "document"})
	}
	// Trips: one through each API (the same answer but for the id), a save, refusals.
	rpctest.Same(t, h, "AddPermitTrip", op("POST", "/api/permits/trips",
		`{"holder_id":"`+self.ID.String()+`","left_on":"2026-07-01","returned_on":"2026-07-14","destination":"Lissabon"}`,
		permitsv1connect.PermitsServiceAddPermitTripProcedure, &permitsv1.AddPermitTripRequest{Trip: &permitsv1.TripInput{
			HolderId: self.ID.String(), LeftOn: "2026-07-01", ReturnedOn: "2026-07-14", Destination: "Lissabon"}},
		&permitsv1.AddPermitTripResponse{}), rpctest.Shape{Wrap: "trip", Ignore: []string{"id"}})
	rpctest.Fails(t, h, "AddPermitTrip open without still abroad", "bad_request", op("POST", "/api/permits/trips",
		`{"holder_id":"`+self.ID.String()+`","left_on":"2026-06-01"}`, permitsv1connect.PermitsServiceAddPermitTripProcedure,
		&permitsv1.AddPermitTripRequest{Trip: &permitsv1.TripInput{HolderId: self.ID.String(), LeftOn: "2026-06-01"}},
		&permitsv1.AddPermitTripResponse{}))
	rpctest.Same(t, h, "SavePermitTrip", op("PUT", "/api/permits/trips/"+trip.ID.String(),
		`{"holder_id":"`+self.ID.String()+`","left_on":"2025-08-02","returned_on":"2025-08-21","destination":"Kreta"}`,
		permitsv1connect.PermitsServiceSavePermitTripProcedure, &permitsv1.SavePermitTripRequest{Id: trip.ID.String(),
			Trip: &permitsv1.TripInput{HolderId: self.ID.String(), LeftOn: "2025-08-02", ReturnedOn: "2025-08-21", Destination: "Kreta"}},
		&permitsv1.SavePermitTripResponse{}), rpctest.Shape{Wrap: "trip"})
	rpctest.Fails(t, h, "DeletePermitHolder self", "bad_request", op("DELETE", "/api/permits/holders/"+self.ID.String(), "",
		permitsv1connect.PermitsServiceDeletePermitHolderProcedure, &permitsv1.DeletePermitHolderRequest{Id: self.ID.String()},
		&permitsv1.DeletePermitHolderResponse{}))
	before := len(f.jobs.checks())
	rpctest.Same(t, h, "CheckPermits", op("POST", "/api/permits/check", "", permitsv1connect.PermitsServiceCheckPermitsProcedure,
		&permitsv1.CheckPermitsRequest{}, &permitsv1.CheckPermitsResponse{}), rpctest.Shape{})
	if n := len(f.jobs.checks()) - before; n != 2 {
		t.Errorf("checks queued: %d, want 2", n)
	}
	rpctest.Same(t, h, "GetPermitsOverview after the changes", overview(), wrap)
	// Deletes: the trip through REST, the licence through the RPC, Erika (with her documents)
	// through REST.
	if code, body := rpctest.Do(t, h, "DELETE", "/api/permits/trips/"+trip.ID.String(), ""); code != http.StatusNoContent {
		t.Fatalf("REST delete trip: %d %s", code, body)
	}
	if code, reason := rpctest.Call(t, h, permitsv1connect.PermitsServiceDeletePermitDocumentProcedure,
		&permitsv1.DeletePermitDocumentRequest{Id: licence.ID.String()}, &permitsv1.DeletePermitDocumentResponse{}); code != http.StatusOK {
		t.Fatalf("RPC delete document: %d %s", code, reason)
	}
	if code, reason := rpctest.Call(t, h, permitsv1connect.PermitsServiceDeletePermitHolderProcedure,
		&permitsv1.DeletePermitHolderRequest{Id: erika.ID.String()}, &permitsv1.DeletePermitHolderResponse{}); code != http.StatusOK {
		t.Fatalf("RPC delete holder: %d %s", code, reason)
	}
	rpctest.Fails(t, h, "DeletePermitTrip deleted", "not_found", op("DELETE", "/api/permits/trips/"+trip.ID.String(), "",
		permitsv1connect.PermitsServiceDeletePermitTripProcedure, &permitsv1.DeletePermitTripRequest{Id: trip.ID.String()},
		&permitsv1.DeletePermitTripResponse{}))
	rpctest.Same(t, h, "GetPermitsOverview after the deletes", overview(), wrap)
	// Boris's own passport and trip are untouched, and Anna's licence left his view with it.
	who = b
	got := rpctest.Same(t, h, "GetPermitsOverview as Boris at the end", overview(), wrap).(map[string]any)
	if docs, _ := got["documents"].([]any); len(docs) != 1 || docs[0].(map[string]any)["id"] != borisPass.ID.String() {
		t.Errorf("Boris's documents: %v", docs)
	}
	if trips, _ := got["trips"].([]any); len(trips) != 1 || trips[0].(map[string]any)["id"] != borisTrip.ID.String() {
		t.Errorf("Boris's trips: %v", trips)
	}
	if shared, _ := got["shared"].([]any); len(shared) != 1 {
		t.Errorf("Boris's shared after the licence went: %v", shared)
	}
}

func asJSON(t *testing.T, m proto.Message) string {
	t.Helper()
	b, err := rpc.Codec().MarshalOptions.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
