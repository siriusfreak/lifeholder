package share

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	sharev1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/share/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/share/v1/sharev1connect"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The contract between /api/share and lifeholder.share.v1.ShareService (ARCH-V2 §7.2): Anna's
// documents (a private payslip, a shared lease, a private mail-derived Schufa letter), Boris's (a
// private one and a shared mail-derived invoice), Anna's link to a flat application (payslip, the
// confirmed Schufa letter, Boris's lease and a tax sheet; opened and downloaded once), a revoked
// one, and Boris's own link. Every read through both APIs as Anna and as Boris, the answers in the
// REST shape and refusals by their code. Links are private to their creator: neither API lists,
// shows or changes them for the spouse, and a mail-derived document goes out only from its
// mailbox owner with an explicit confirmation.

func op(method, target, body, procedure string, req, resp proto.Message) rpctest.Op {
	return rpctest.Op{Method: method, Target: target, Body: body, Procedure: procedure, Req: req, Resp: resp}
}

func TestContractShare(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	pdf := pdfFixture(t)
	payslip := f.addDoc(t, a, scope.Private, "upload", "Gehaltsabrechnung Oktober", "application/pdf", pdf)
	schufa := f.addDoc(t, a, scope.Private, "gmail", "Schufa Auskunft", "application/pdf", []byte("%PDF-1.4 m"))
	lease := f.addDoc(t, a, scope.Household, "upload", "Mietvertrag Muster GmbH", "application/pdf", []byte("%PDF-1.4 l"))
	borisPrivate := f.addDoc(t, b, scope.Private, "upload", "Arztbrief Boris", "application/pdf", []byte("%PDF-1.4 b"))
	borisMail := f.addDoc(t, b, scope.Household, "gmail", "Rechnung Muster GmbH", "application/pdf", []byte("%PDF-1.4 bm"))
	flat, err := f.svc.Create(ctx, a, Input{Recipient: "Hausverwaltung Muster GmbH", Purpose: PurposeFlat, Lang: "de", Watermark: true,
		Note: "Bitte bis Freitag", PIN: "4711", Documents: []uuid.UUID{payslip, schufa, lease}, ConfirmMail: []uuid.UUID{schufa},
		Summaries: []SummaryRef{{Kind: SummaryTaxSheet, Key: "2025"}}})
	if err != nil {
		t.Fatal(err)
	}
	// The recipient opens the page with the PIN and downloads the payslip: the log has rows.
	cl := f.client()
	base := PublicPrefix + tokenOfURL(t, flat.URL)
	readAll(t, f.post(t, cl, base+"/unlock", "pin=0000"))
	r := f.post(t, cl, base+"/unlock", "pin=4711")
	readAll(t, r)
	cookies := r.Cookies()
	if len(cookies) != 1 {
		t.Fatalf("unlock: %d %v", r.StatusCode, cookies)
	}
	readAll(t, f.get(t, cl, base, cookies...))
	readAll(t, f.post(t, cl, base+"/files/"+flat.Detail.Entries[0].ID.String(), "", cookies...))
	revoked, err := f.svc.Create(ctx, a, Input{Recipient: "Steuerberater Anna", Purpose: PurposeTax, Lang: "en", Documents: []uuid.UUID{lease}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Revoke(ctx, a, revoked.Detail.ID); err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(time.Minute)
	borisLink, err := f.svc.Create(ctx, b, Input{Recipient: "Versicherung Muster", Purpose: PurposeInsurer, Lang: "ru",
		Documents: []uuid.UUID{borisPrivate}, Watermark: true})
	if err != nil {
		t.Fatal(err)
	}

	who := a
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, NewServer(f.svc), discard) },
		func(s *rpc.Servers) { NewRPCServer(f.svc).Register(s.Public) })
	items := rpctest.Shape{}
	bundle := rpctest.Shape{Wrap: "bundle"}
	list := op("GET", "/api/share/bundles", "", sharev1connect.ShareServiceListShareBundlesProcedure,
		&sharev1.ListShareBundlesRequest{}, &sharev1.ListShareBundlesResponse{})
	get := func(id uuid.UUID) rpctest.Op {
		return op("GET", "/api/share/bundles/"+id.String(), "", sharev1connect.ShareServiceGetShareBundleProcedure,
			&sharev1.GetShareBundleRequest{Id: id.String()}, &sharev1.GetShareBundleResponse{})
	}
	candidates := func(query string, req *sharev1.ListShareCandidatesRequest) rpctest.Op {
		return op("GET", "/api/share/candidates"+query, "", sharev1connect.ShareServiceListShareCandidatesProcedure, req,
			&sharev1.ListShareCandidatesResponse{})
	}
	summaries := op("GET", "/api/share/summaries", "", sharev1connect.ShareServiceListShareSummariesProcedure,
		&sharev1.ListShareSummariesRequest{}, &sharev1.ListShareSummariesResponse{})

	own := map[string][]uuid.UUID{"Anna": {flat.Detail.ID, revoked.Detail.ID}, "Boris": {borisLink.Detail.ID}}
	for _, as := range []struct {
		name, other string
		sc          scope.Scope
	}{{"Anna", "Boris", a}, {"Boris", "Anna", b}} {
		who = as.sc
		n := func(s string) string { return s + " as " + as.name }
		got := rpctest.Same(t, h, n("ListShareBundles"), list, items).(map[string]any)["items"].([]any)
		if len(got) != len(own[as.name]) {
			t.Errorf("%s sees %d links, want %d", as.name, len(got), len(own[as.name]))
		}
		for _, id := range own[as.name] {
			got := rpctest.Same(t, h, n("GetShareBundle"), get(id), bundle).(map[string]any)
			if log, _ := got["log"].([]any); id == flat.Detail.ID && (len(log) < 3 || got["downloads"] != float64(1)) {
				t.Errorf("the flat link's log: %v, %v downloads", log, got["downloads"])
			}
		}
		for _, id := range own[as.other] {
			rpctest.Fails(t, h, n("GetShareBundle of "+as.other), "not_found", get(id))
		}
		for _, c := range []struct {
			query string
			req   *sharev1.ListShareCandidatesRequest
		}{
			{"", &sharev1.ListShareCandidatesRequest{}},
			{"?q=" + url.QueryEscape("Muster"), &sharev1.ListShareCandidatesRequest{Q: "Muster"}},
			{"?q=nothing", &sharev1.ListShareCandidatesRequest{Q: "nothing"}},
		} {
			rpctest.Same(t, h, n("ListShareCandidates"+c.query), candidates(c.query, c.req), items)
		}
		rpctest.Same(t, h, n("ListShareSummaries"), summaries, items)
	}

	// Private to their creator: nothing of Anna's links reaches Boris through either API, and he
	// sees neither her private payslip nor her mail-derived letter among the candidates.
	who = b
	for _, o := range []rpctest.Op{list, candidates("", &sharev1.ListShareCandidatesRequest{})} {
		code, body := rpctest.Do(t, h, o.Method, o.Target, "")
		if rc, reason := rpctest.Call(t, h, o.Procedure, o.Req, o.Resp); code != http.StatusOK || rc != http.StatusOK {
			t.Fatalf("%s: REST %d, RPC %d %q", o.Target, code, rc, reason)
		}
		rpcBody := asJSON(t, o.Resp)
		for _, secret := range []string{flat.Detail.ID.String(), revoked.Detail.ID.String(), payslip.String(), schufa.String(),
			"Hausverwaltung", "Schufa", "Gehaltsabrechnung"} {
			if strings.Contains(string(body), secret) || strings.Contains(rpcBody, secret) {
				t.Errorf("%s: the spouse sees Anna's %s", o.Target, secret)
			}
		}
	}
	for _, id := range own["Anna"] {
		rpctest.Fails(t, h, "UpdateShareBundle of Anna's as Boris", "not_found", op("PATCH", "/api/share/bundles/"+id.String(), `{"days":30}`,
			sharev1connect.ShareServiceUpdateShareBundleProcedure, &sharev1.UpdateShareBundleRequest{Id: id.String(), Days: 30},
			&sharev1.UpdateShareBundleResponse{}))
		rpctest.Fails(t, h, "RevokeShareBundle of Anna's as Boris", "not_found", op("POST", "/api/share/bundles/"+id.String()+"/revoke", "",
			sharev1connect.ShareServiceRevokeShareBundleProcedure, &sharev1.RevokeShareBundleRequest{Id: id.String()},
			&sharev1.RevokeShareBundleResponse{}))
		rpctest.Fails(t, h, "DeleteShareBundle of Anna's as Boris", "not_found", op("DELETE", "/api/share/bundles/"+id.String(), "",
			sharev1connect.ShareServiceDeleteShareBundleProcedure, &sharev1.DeleteShareBundleRequest{Id: id.String()},
			&sharev1.DeleteShareBundleResponse{}))
	}
	// Creating: Anna's private payslip is not visible to Boris, Anna's mail-derived letter neither;
	// his own mail-derived invoice needs his confirmation.
	create := func(body string, req *sharev1.CreateShareBundleRequest) rpctest.Op {
		return op("POST", "/api/share/bundles", body, sharev1connect.ShareServiceCreateShareBundleProcedure, req,
			&sharev1.CreateShareBundleResponse{})
	}
	rpctest.Fails(t, h, "CreateShareBundle with Anna's payslip as Boris", "bad_request", create(
		`{"recipient":"X","purpose":"other","documents":["`+payslip.String()+`"]}`,
		&sharev1.CreateShareBundleRequest{Recipient: "X", Purpose: sharev1.Purpose_PURPOSE_OTHER, Documents: []string{payslip.String()}}))
	rpctest.Fails(t, h, "CreateShareBundle with Anna's mail letter as Boris", "bad_request", create(
		`{"recipient":"X","purpose":"other","documents":["`+schufa.String()+`"],"confirm_mail":["`+schufa.String()+`"]}`,
		&sharev1.CreateShareBundleRequest{Recipient: "X", Purpose: sharev1.Purpose_PURPOSE_OTHER, Documents: []string{schufa.String()},
			ConfirmMail: []string{schufa.String()}}))
	rpctest.Fails(t, h, "CreateShareBundle with his mail invoice unconfirmed", "mail_confirm_required", create(
		`{"recipient":"X","purpose":"other","documents":["`+borisMail.String()+`"]}`,
		&sharev1.CreateShareBundleRequest{Recipient: "X", Purpose: sharev1.Purpose_PURPOSE_OTHER, Documents: []string{borisMail.String()}}))

	// Anna: Boris's shared mail-derived invoice is his to hand out, never hers.
	who = a
	rpctest.Fails(t, h, "CreateShareBundle with Boris's mail invoice", "mail_foreign", create(
		`{"recipient":"X","purpose":"other","documents":["`+borisMail.String()+`"],"confirm_mail":["`+borisMail.String()+`"]}`,
		&sharev1.CreateShareBundleRequest{Recipient: "X", Purpose: sharev1.Purpose_PURPOSE_OTHER, Documents: []string{borisMail.String()},
			ConfirmMail: []string{borisMail.String()}}))
	rpctest.Fails(t, h, "CreateShareBundle with no items", "bad_request", create(`{"recipient":"X","purpose":"other","documents":[]}`,
		&sharev1.CreateShareBundleRequest{Recipient: "X", Purpose: sharev1.Purpose_PURPOSE_OTHER}))
	// A link through each API: the same answer but for its id, token and items' ids.
	days, lang, title := int32(30), sharev1.Lang_LANG_EN, " Unterlagen "
	created := rpctest.Same(t, h, "CreateShareBundle", create(
		`{"title":" Unterlagen ","recipient":"Muster  GmbH","purpose":"authority","lang":"en","days":30,"watermark":false,`+
			`"documents":["`+lease.String()+`","`+schufa.String()+`"],"confirm_mail":["`+schufa.String()+`"],`+
			`"summaries":[{"kind":"tax_sheet","key":"2025"}]}`,
		&sharev1.CreateShareBundleRequest{Title: &title, Recipient: "Muster  GmbH", Purpose: sharev1.Purpose_PURPOSE_AUTHORITY, Lang: &lang,
			Days: &days, Watermark: new(bool), Documents: []string{lease.String(), schufa.String()}, ConfirmMail: []string{schufa.String()},
			Summaries: []*sharev1.SummaryRef{{Kind: sharev1.SummaryKind_SUMMARY_KIND_TAX_SHEET, Key: "2025"}}}),
		rpctest.Shape{Ignore: []string{"id", "url", "token_hint", "created_at"}}).(map[string]any)
	if bd := created["bundle"].(map[string]any); bd["recipient"] != "Muster GmbH" || bd["items"] != float64(3) || bd["watermark"] != false {
		t.Errorf("created: %v", bd)
	}
	if bd := created["bundle"].(map[string]any); bd["lang"] != "en" || bd["lang_tag"] != "en" {
		t.Errorf("created lang: %v %v", bd["lang"], bd["lang_tag"])
	}
	// The language as a tag (ADR 0009 §3): the same link through both APIs; a disagreement with
	// the deprecated enum, and a language the page has no texts in, are refused by both.
	tagged := rpctest.Same(t, h, "CreateShareBundle lang_tag", create(
		`{"recipient":"Muster","purpose":"other","lang_tag":"ru","documents":["`+payslip.String()+`"]}`,
		&sharev1.CreateShareBundleRequest{Recipient: "Muster", Purpose: sharev1.Purpose_PURPOSE_OTHER, LangTag: proto.String("ru"),
			Documents: []string{payslip.String()}}),
		rpctest.Shape{Ignore: []string{"id", "url", "token_hint", "created_at"}}).(map[string]any)
	if bd := tagged["bundle"].(map[string]any); bd["lang"] != "ru" || bd["lang_tag"] != "ru" || bd["title"] != "Документы" {
		t.Errorf("tagged: %v %v %v", bd["lang"], bd["lang_tag"], bd["title"])
	}
	rpctest.Fails(t, h, "CreateShareBundle lang and lang_tag disagree", "bad_request", create(
		`{"recipient":"Muster","purpose":"other","lang":"de","lang_tag":"ru","documents":["`+payslip.String()+`"]}`,
		&sharev1.CreateShareBundleRequest{Recipient: "Muster", Purpose: sharev1.Purpose_PURPOSE_OTHER, Lang: sharev1.Lang_LANG_DE.Enum(),
			LangTag: proto.String("ru"), Documents: []string{payslip.String()}}))
	rpctest.Fails(t, h, "CreateShareBundle lang_tag without texts", "bad_request", create(
		`{"recipient":"Muster","purpose":"other","lang_tag":"fr","documents":["`+payslip.String()+`"]}`,
		&sharev1.CreateShareBundleRequest{Recipient: "Muster", Purpose: sharev1.Purpose_PURPOSE_OTHER, LangTag: proto.String("fr"),
			Documents: []string{payslip.String()}}))
	// Defaults: no lang, days or watermark.
	rpctest.Same(t, h, "CreateShareBundle defaults", create(`{"recipient":"Muster","purpose":"other","documents":["`+payslip.String()+`"]}`,
		&sharev1.CreateShareBundleRequest{Recipient: "Muster", Purpose: sharev1.Purpose_PURPOSE_OTHER, Documents: []string{payslip.String()}}),
		rpctest.Shape{Ignore: []string{"id", "url", "token_hint", "created_at"}})
	rpcCreated := &sharev1.CreateShareBundleResponse{}
	if code, reason := rpctest.Call(t, h, sharev1connect.ShareServiceCreateShareBundleProcedure, &sharev1.CreateShareBundleRequest{
		Recipient: "X", Purpose: sharev1.Purpose_PURPOSE_OTHER, Documents: []string{"not-a-uuid"}}, rpcCreated); code != http.StatusBadRequest {
		t.Errorf("a bad document id: RPC %d %q", code, reason)
	}

	// Changing Anna's flat link through each API: the expiry moves, then both end it.
	update := op("PATCH", "/api/share/bundles/"+flat.Detail.ID.String(), `{"days":30}`, sharev1connect.ShareServiceUpdateShareBundleProcedure,
		&sharev1.UpdateShareBundleRequest{Id: flat.Detail.ID.String(), Days: 30}, &sharev1.UpdateShareBundleResponse{})
	rpctest.Same(t, h, "UpdateShareBundle", update, bundle)
	del := func(id uuid.UUID) rpctest.Op {
		return op("DELETE", "/api/share/bundles/"+id.String(), "", sharev1connect.ShareServiceDeleteShareBundleProcedure,
			&sharev1.DeleteShareBundleRequest{Id: id.String()}, &sharev1.DeleteShareBundleResponse{})
	}
	rpctest.Fails(t, h, "DeleteShareBundle while active", "share_active", del(flat.Detail.ID))
	got := rpctest.Same(t, h, "RevokeShareBundle", op("POST", "/api/share/bundles/"+flat.Detail.ID.String()+"/revoke", "",
		sharev1connect.ShareServiceRevokeShareBundleProcedure, &sharev1.RevokeShareBundleRequest{Id: flat.Detail.ID.String()},
		&sharev1.RevokeShareBundleResponse{}), bundle).(map[string]any)
	if got["status"] != StatusRevoked {
		t.Errorf("revoked: %v", got["status"])
	}
	rpctest.Fails(t, h, "UpdateShareBundle ended", "share_ended", update)
	// Deleting the two ended links, one through each API.
	if code, body := rpctest.Do(t, h, "DELETE", "/api/share/bundles/"+flat.Detail.ID.String(), ""); code != http.StatusNoContent {
		t.Fatalf("REST delete: %d %s", code, body)
	}
	if code, reason := rpctest.Call(t, h, sharev1connect.ShareServiceDeleteShareBundleProcedure,
		&sharev1.DeleteShareBundleRequest{Id: revoked.Detail.ID.String()}, &sharev1.DeleteShareBundleResponse{}); code != http.StatusOK {
		t.Fatalf("RPC delete: %d %s", code, reason)
	}
	for _, id := range []uuid.UUID{flat.Detail.ID, revoked.Detail.ID} {
		rpctest.Fails(t, h, "GetShareBundle deleted", "not_found", get(id))
	}
	// Boris's link is untouched.
	who = b
	rpctest.Same(t, h, "GetShareBundle Boris's own", get(borisLink.Detail.ID), bundle)
}

func asJSON(t *testing.T, m proto.Message) string {
	t.Helper()
	b, err := rpc.Codec().MarshalOptions.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
