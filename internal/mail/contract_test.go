package mail

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	mailv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/mail/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/mail/v1/mailv1connect"
	"github.com/siriusfreak/lifeholder/internal/mail/port"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The contract between /api/mail + /api/google and lifeholder.mail.v1.MailService (ARCH-V2 §7.2):
// Anna's linked Gmail with an order mail (its private extraction), an invoice mail (its
// extraction shared with the household), a personal mail, a newsletter already done and a
// shopping mail with a PDF attachment; Boris's linked Gmail with a receipt (private extraction)
// and an offer (shared extraction). Every read through both APIs as Anna and as Boris, the answers
// in the REST shape and refusals by their code. Mail is strictly its owner's: neither API lists,
// shows, counts or changes the other's emails, private extractions or Gmail actions, and a shared
// extraction reaches the spouse without its source email.

func op(method, target, body, procedure string, req, resp proto.Message) rpctest.Op {
	return rpctest.Op{Method: method, Target: target, Body: body, Procedure: procedure, Req: req, Resp: resp}
}

// paged moves REST's next_cursor into the PageInfo (mail lists are not counted).
func paged(v any) any {
	m := v.(map[string]any)
	pg := map[string]any{"next_page_token": "", "total_size": float64(0), "truncated": false}
	if n, ok := m["next_cursor"].(string); ok {
		pg["next_page_token"] = n
	}
	delete(m, "next_cursor")
	m["page"] = pg
	return m
}

type mailSeed struct {
	emails      []uuid.UUID
	extractions []uuid.UUID // [private, shared]
}

// seedMail ingests mails for s and gives them kinds, a done mark and extractions.
func (f *fixture) seedMail(t *testing.T, s scope.Scope, acc Account, tag string, mails []struct {
	subject, kind string
	done          bool
	extraction    string // kind of its extraction, "" for none
	shared        bool
	merchant      string
}) mailSeed {
	t.Helper()
	ctx := context.Background()
	var out mailSeed
	for i, m := range mails {
		id := f.ingest(t, s, acc, fmt.Sprintf("%s%03x", tag, i), rawMail("shop@"+strings.ToLower(m.merchant)+".example", m.subject,
			"Beleg von "+m.merchant), "INBOX")
		out.emails = append(out.emails, id)
		if err := f.db.InScope(ctx, s, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `UPDATE emails SET kind = $2, classified_by = 'rule', internal_at = $3,
				done_at = CASE WHEN $4 THEN now() END WHERE id = $1`, id, m.kind, t0.Add(-time.Duration(i+1)*24*time.Hour), m.done); err != nil {
				return err
			}
			if m.extraction == "" {
				return nil
			}
			vis := scope.Private
			if m.shared {
				vis = scope.Household
			}
			var xid uuid.UUID
			err := tx.QueryRow(ctx, `INSERT INTO mail_extractions (owner_id, household_id, visibility, email_id, kind, merchant, total,
				currency, occurred_on, order_ref, items, llm_model) VALUES ($1, $2, $3, $4, $5, $6, 79.99, 'EUR', $7, 'ORD-'||$8::int,
				'[{"desc": "Kopfhörer", "qty": 1.5, "amount": "79.99"}, {"desc": "Versand"}]', 'test-model') RETURNING id`,
				s.UserID, s.HouseholdID, string(vis), id, m.extraction, m.merchant, t0.AddDate(0, 0, -i-1), i).Scan(&xid)
			out.extractions = append(out.extractions, xid)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func TestContractMail(t *testing.T) {
	f := newFixture(t)
	a, b := f.hh.A, f.hh.B
	prop := &fakeProposer{}
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	svc := NewService(f.db, f.outbox, f.jobs, prop, f.clock.Now).WithLocation(berlin)
	annaAcc := f.mustLink(t, a, "sub-anna", port.CapGmail, port.CapCalendar)
	borisAcc := f.mustLink(t, b, "sub-boris", port.CapGmail)
	type m = struct {
		subject, kind string
		done          bool
		extraction    string
		shared        bool
		merchant      string
	}
	anna := f.seedMail(t, a, annaAcc, "a", []m{
		{"Ihre Bestellung bei Muster", "order", false, "order", false, "Musterladen"},
		{"Ihre Rechnung Strom", "invoice", false, "invoice", true, "Stadtwerke Muster"},
		{"Liebe Grüße von Oma", "personal", false, "", false, "Privat"},
		{"Newsletter November", "newsletter", true, "", false, "Muster News"},
	})
	pdfMail := f.ingest(t, a, annaAcc, "a0ff", rawMailWithPDF("rechnung@muster.example", "Rechnung mit PDF", "<p>Anbei</p>"), "INBOX")
	boris := f.seedMail(t, b, borisAcc, "b", []m{
		{"Kassenbon Baumarkt", "receipt", false, "receipt", false, "Baumarkt Boris"},
		{"20 % Rabatt", "offer", false, "offer", true, "Sportladen"},
	})
	f.clock.Advance(time.Minute)

	who := a
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, NewServer(svc, f.g, discard), discard) },
		func(s *rpc.Servers) { NewRPCServer(svc, f.g).Register(s.Public) })
	account := op("GET", "/api/google/account", "", mailv1connect.MailServiceGetGoogleAccountProcedure,
		&mailv1.GetGoogleAccountRequest{}, &mailv1.GetGoogleAccountResponse{})
	summary := op("GET", "/api/mail/summary", "", mailv1connect.MailServiceGetMailSummaryProcedure,
		&mailv1.GetMailSummaryRequest{}, &mailv1.GetMailSummaryResponse{})
	emails := func(query string, req *mailv1.ListEmailsRequest) rpctest.Op {
		return op("GET", "/api/mail/emails"+query, "", mailv1connect.MailServiceListEmailsProcedure, req, &mailv1.ListEmailsResponse{})
	}
	emailMonths := func(query string, v mailv1.EmailView) rpctest.Op {
		return op("GET", "/api/mail/emails/months"+query, "", mailv1connect.MailServiceListEmailMonthsProcedure,
			&mailv1.ListEmailMonthsRequest{View: v}, &mailv1.ListEmailMonthsResponse{})
	}
	getEmail := func(id uuid.UUID) rpctest.Op {
		return op("GET", "/api/mail/emails/"+id.String(), "", mailv1connect.MailServiceGetEmailProcedure,
			&mailv1.GetEmailRequest{Id: id.String()}, &mailv1.GetEmailResponse{})
	}
	extractions := func(query string, req *mailv1.ListExtractionsRequest) rpctest.Op {
		return op("GET", "/api/mail/extractions"+query, "", mailv1connect.MailServiceListExtractionsProcedure, req,
			&mailv1.ListExtractionsResponse{})
	}
	extractionMonths := func(query string, req *mailv1.ListExtractionMonthsRequest) rpctest.Op {
		return op("GET", "/api/mail/extractions/months"+query, "", mailv1connect.MailServiceListExtractionMonthsProcedure, req,
			&mailv1.ListExtractionMonthsResponse{})
	}
	getExtraction := func(id uuid.UUID) rpctest.Op {
		return op("GET", "/api/mail/extractions/"+id.String(), "", mailv1connect.MailServiceGetExtractionProcedure,
			&mailv1.GetExtractionRequest{Id: id.String()}, &mailv1.GetExtractionResponse{})
	}
	list := rpctest.Shape{Rest: paged}
	emailLists := []struct {
		query string
		req   *mailv1.ListEmailsRequest
	}{
		{"", &mailv1.ListEmailsRequest{}},
		{"?view=all", &mailv1.ListEmailsRequest{View: mailv1.EmailView_EMAIL_VIEW_ALL}},
		{"?view=all&before=2026-11-18", &mailv1.ListEmailsRequest{View: mailv1.EmailView_EMAIL_VIEW_ALL, Before: "2026-11-18"}},
	}
	extractionLists := []struct {
		query string
		req   *mailv1.ListExtractionsRequest
		mreq  *mailv1.ListExtractionMonthsRequest
	}{
		{"", &mailv1.ListExtractionsRequest{}, &mailv1.ListExtractionMonthsRequest{}},
		{"?scope=mine", &mailv1.ListExtractionsRequest{Scope: commonv1.ListScope_LIST_SCOPE_MINE},
			&mailv1.ListExtractionMonthsRequest{Scope: commonv1.ListScope_LIST_SCOPE_MINE}},
		{"?scope=household", &mailv1.ListExtractionsRequest{Scope: commonv1.ListScope_LIST_SCOPE_HOUSEHOLD},
			&mailv1.ListExtractionMonthsRequest{Scope: commonv1.ListScope_LIST_SCOPE_HOUSEHOLD}},
		{"?kind=order", &mailv1.ListExtractionsRequest{Kind: mailv1.ExtractionKind_EXTRACTION_KIND_ORDER},
			&mailv1.ListExtractionMonthsRequest{Kind: mailv1.ExtractionKind_EXTRACTION_KIND_ORDER}},
		{"?kind=offer&scope=all", &mailv1.ListExtractionsRequest{Kind: mailv1.ExtractionKind_EXTRACTION_KIND_OFFER,
			Scope: commonv1.ListScope_LIST_SCOPE_ALL}, &mailv1.ListExtractionMonthsRequest{Kind: mailv1.ExtractionKind_EXTRACTION_KIND_OFFER,
			Scope: commonv1.ListScope_LIST_SCOPE_ALL}},
	}
	type person struct {
		name    string
		sc      scope.Scope
		own     mailSeed
		other   mailSeed
		secrets []string
	}
	people := []person{
		{"Anna", a, mailSeed{emails: append(anna.emails, pdfMail), extractions: anna.extractions}, boris,
			[]string{"sub-boris", "Kassenbon", "Baumarkt", "Rabatt", boris.emails[0].String(), boris.emails[1].String(), boris.extractions[0].String()}},
		{"Boris", b, mailSeed{emails: boris.emails, extractions: boris.extractions}, anna,
			[]string{"sub-anna", "Ihre Bestellung", "Musterladen", "Rechnung Strom", "Oma", "Newsletter", "Rechnung mit PDF",
				"Rechnung.pdf", anna.emails[0].String(), anna.emails[1].String(), pdfMail.String(), anna.extractions[0].String()}},
	}
	for _, as := range people {
		who = as.sc
		n := func(s string) string { return s + " as " + as.name }
		rpctest.Same(t, h, n("GetGoogleAccount"), account, rpctest.Shape{Wrap: "account"})
		rpctest.Same(t, h, n("GetMailSummary"), summary, rpctest.Shape{Wrap: "summary"})
		for _, l := range emailLists {
			rpctest.Same(t, h, n("ListEmails"+l.query), emails(l.query, l.req), list)
		}
		// Page by page: REST's cursor is the RPC's token.
		next, pages := "", 0
		for {
			target, req := "?view=all&limit=2", &mailv1.ListEmailsRequest{View: mailv1.EmailView_EMAIL_VIEW_ALL, PageSize: 2, PageToken: next}
			if next != "" {
				target += "&cursor=" + url.QueryEscape(next)
			}
			got := rpctest.Same(t, h, n(fmt.Sprintf("ListEmails page %d", pages+1)), emails(target, req), list)
			pages++
			next, _ = got.(map[string]any)["next_cursor"].(string)
			if next == "" || pages > 10 {
				break
			}
		}
		if want := (len(as.own.emails) + 1) / 2; pages != want {
			t.Errorf("%s: %d pages of 2, want %d", as.name, pages, want)
		}
		rpctest.Same(t, h, n("ListEmailMonths"), emailMonths("", 0), rpctest.Shape{})
		rpctest.Same(t, h, n("ListEmailMonths all"), emailMonths("?view=all", mailv1.EmailView_EMAIL_VIEW_ALL), rpctest.Shape{})
		for _, id := range as.own.emails {
			rpctest.Same(t, h, n("GetEmail"), getEmail(id), rpctest.Shape{Wrap: "email"})
		}
		for _, id := range as.other.emails {
			rpctest.Fails(t, h, n("GetEmail of the spouse's"), "not_found", getEmail(id))
		}
		for _, l := range extractionLists {
			rpctest.Same(t, h, n("ListExtractions"+l.query), extractions(l.query, l.req), list)
			rpctest.Same(t, h, n("ListExtractionMonths"+l.query), extractionMonths(l.query, l.mreq), rpctest.Shape{})
		}
		next, pages = "", 0
		for {
			target, req := "?limit=1", &mailv1.ListExtractionsRequest{PageSize: 1, PageToken: next}
			if next != "" {
				target += "&cursor=" + url.QueryEscape(next)
			}
			got := rpctest.Same(t, h, n(fmt.Sprintf("ListExtractions page %d", pages+1)), extractions(target, req), list)
			pages++
			next, _ = got.(map[string]any)["next_cursor"].(string)
			if next == "" || pages > 10 {
				break
			}
		}
		if pages != 3 { // two own, the spouse's shared one
			t.Errorf("%s: %d extraction pages of 1, want 3", as.name, pages)
		}
		for _, id := range append(as.own.extractions, as.other.extractions[1]) {
			got := rpctest.Same(t, h, n("GetExtraction"), getExtraction(id), rpctest.Shape{Wrap: "extraction"}).(map[string]any)
			if _, has := got["source"]; has != (got["is_mine"] == true) {
				t.Errorf("%s: extraction %s source %v, mine %v", as.name, id, has, got["is_mine"])
			}
		}
		rpctest.Fails(t, h, n("GetExtraction of the spouse's private"), "not_found", getExtraction(as.other.extractions[0]))

		// Nothing of the spouse's mail reaches the caller through either API, not even a count.
		for _, o := range []rpctest.Op{account, summary, emails("?view=all", &mailv1.ListEmailsRequest{View: mailv1.EmailView_EMAIL_VIEW_ALL}),
			emailMonths("?view=all", mailv1.EmailView_EMAIL_VIEW_ALL), extractions("", &mailv1.ListExtractionsRequest{}),
			extractionMonths("", &mailv1.ListExtractionMonthsRequest{}), getExtraction(as.other.extractions[1])} {
			code, body := rpctest.Do(t, h, o.Method, o.Target, "")
			if rc, reason := rpctest.Call(t, h, o.Procedure, o.Req, o.Resp); code != http.StatusOK || rc != http.StatusOK {
				t.Fatalf("%s as %s: REST %d, RPC %d %q", o.Target, as.name, code, rc, reason)
			}
			rpcBody := asJSON(t, o.Resp)
			for _, secret := range as.secrets {
				if strings.Contains(string(body), secret) || strings.Contains(rpcBody, secret) {
					t.Errorf("%s: %s sees the spouse's %s", o.Target, as.name, secret)
				}
			}
		}
		got := &mailv1.GetMailSummaryResponse{}
		rpctest.Call(t, h, summary.Procedure, summary.Req, got)
		months := &mailv1.ListEmailMonthsResponse{}
		rpctest.Call(t, h, mailv1connect.MailServiceListEmailMonthsProcedure, &mailv1.ListEmailMonthsRequest{View: mailv1.EmailView_EMAIL_VIEW_ALL}, months)
		total := 0
		for _, mc := range months.GetItems() {
			total += int(mc.GetCount())
		}
		if total != len(as.own.emails) {
			t.Errorf("%s: months count %d emails, own %d", as.name, total, len(as.own.emails))
		}
		if as.name == "Boris" && (got.GetSummary().GetTriage() != 2 || got.GetSummary().GetOrders() != 0) {
			t.Errorf("Boris's counters carry Anna's mail: %v", got.GetSummary())
		}
	}

	// The spouse changes nothing of the other's mail through either API.
	who = b
	for _, id := range anna.emails[:2] {
		rpctest.Fails(t, h, "SetEmailDone of Anna's as Boris", "not_found", op("POST", "/api/mail/emails/"+id.String()+"/done",
			`{"done":true}`, mailv1connect.MailServiceSetEmailDoneProcedure, &mailv1.SetEmailDoneRequest{Id: id.String(), Done: true},
			&mailv1.SetEmailDoneResponse{}))
		rpctest.Fails(t, h, "RequestEmailAction on Anna's as Boris", "not_found", op("POST", "/api/mail/emails/"+id.String()+"/actions",
			`{"kind":"gmail.archive","approve":true}`, mailv1connect.MailServiceRequestEmailActionProcedure,
			&mailv1.RequestEmailActionRequest{Id: id.String(), Kind: ActionArchive, Approve: true}, &mailv1.RequestEmailActionResponse{}))
	}
	rpctest.Fails(t, h, "UpdateExtraction of Anna's private as Boris", "not_found", op("PATCH", "/api/mail/extractions/"+anna.extractions[0].String(),
		`{"visibility":"household"}`, mailv1connect.MailServiceUpdateExtractionProcedure, &mailv1.UpdateExtractionRequest{
			Id: anna.extractions[0].String(), Visibility: commonv1.Visibility_VISIBILITY_HOUSEHOLD}, &mailv1.UpdateExtractionResponse{}))
	rpctest.Fails(t, h, "UpdateExtraction of Anna's shared as Boris", "not_owner", op("PATCH", "/api/mail/extractions/"+anna.extractions[1].String(),
		`{"visibility":"private"}`, mailv1connect.MailServiceUpdateExtractionProcedure, &mailv1.UpdateExtractionRequest{
			Id: anna.extractions[1].String(), Visibility: commonv1.Visibility_VISIBILITY_PRIVATE}, &mailv1.UpdateExtractionResponse{}))
	if len(prop.proposed) != 0 {
		t.Fatalf("the spouse's requests reached the proposer: %d", len(prop.proposed))
	}

	// Changes through both APIs, as Anna.
	who = a
	done := func(id uuid.UUID, d bool) rpctest.Op {
		return op("POST", "/api/mail/emails/"+id.String()+"/done", fmt.Sprintf(`{"done":%v}`, d), mailv1connect.MailServiceSetEmailDoneProcedure,
			&mailv1.SetEmailDoneRequest{Id: id.String(), Done: d}, &mailv1.SetEmailDoneResponse{})
	}
	rpctest.Same(t, h, "SetEmailDone", done(anna.emails[0], true), rpctest.Shape{Wrap: "email"})
	rpctest.Same(t, h, "SetEmailDone back", done(anna.emails[0], false), rpctest.Shape{Wrap: "email"})
	action := func(id uuid.UUID, body string, req *mailv1.RequestEmailActionRequest) rpctest.Op {
		req.Id = id.String()
		return op("POST", "/api/mail/emails/"+id.String()+"/actions", body, mailv1connect.MailServiceRequestEmailActionProcedure, req,
			&mailv1.RequestEmailActionResponse{})
	}
	rpctest.Same(t, h, "RequestEmailAction label", action(anna.emails[1], `{"kind":"gmail.label","add":["lh/invoice"],"remove":["lh/todo"]}`,
		&mailv1.RequestEmailActionRequest{Kind: ActionLabel, Add: []string{"lh/invoice"}, Remove: []string{"lh/todo"}}),
		rpctest.Shape{Wrap: "action", Ignore: []string{"id", "add", "remove", "created_at"}})
	rpctest.Same(t, h, "RequestEmailAction archive approved", action(anna.emails[1], `{"kind":"gmail.archive","approve":true}`,
		&mailv1.RequestEmailActionRequest{Kind: ActionArchive, Approve: true}), rpctest.Shape{Wrap: "action", Ignore: []string{"id", "created_at"}})
	if len(prop.proposed) != 4 || len(prop.approved) != 2 {
		t.Errorf("proposals %d, approvals %d; want 4 and 2", len(prop.proposed), len(prop.approved))
	}
	// A system label: REST's use case refuses it, protovalidate the RPC before it.
	starred := action(anna.emails[1], `{"kind":"gmail.label","add":["STARRED"]}`,
		&mailv1.RequestEmailActionRequest{Kind: ActionLabel, Add: []string{"STARRED"}})
	if code, body := rpctest.Do(t, h, starred.Method, starred.Target, starred.Body); code != http.StatusUnprocessableEntity ||
		rpctest.Problem(t, body) != "label_not_allowed" {
		t.Errorf("a system label: REST %d %s", code, body)
	}
	if code, reason := rpctest.Call(t, h, starred.Procedure, starred.Req, starred.Resp); code != http.StatusBadRequest {
		t.Errorf("a system label: RPC %d %q", code, reason)
	}
	rpctest.Fails(t, h, "RequestEmailAction a label action without labels", "bad_request", action(anna.emails[1], `{"kind":"gmail.label"}`,
		&mailv1.RequestEmailActionRequest{Kind: ActionLabel}))
	rpctest.Same(t, h, "RevertEmailAction", op("POST", "/api/mail/actions/"+uuid.NewString()+"/revert", "",
		mailv1connect.MailServiceRevertEmailActionProcedure, &mailv1.RevertEmailActionRequest{Id: uuid.NewString()},
		&mailv1.RevertEmailActionResponse{}), rpctest.Shape{})
	share := func(id uuid.UUID, v string, pv commonv1.Visibility) rpctest.Op {
		return op("PATCH", "/api/mail/extractions/"+id.String(), `{"visibility":"`+v+`"}`, mailv1connect.MailServiceUpdateExtractionProcedure,
			&mailv1.UpdateExtractionRequest{Id: id.String(), Visibility: pv}, &mailv1.UpdateExtractionResponse{})
	}
	rpctest.Same(t, h, "UpdateExtraction share", share(anna.extractions[0], "household", commonv1.Visibility_VISIBILITY_HOUSEHOLD),
		rpctest.Shape{Wrap: "extraction"})
	// Shared now: Boris sees the order without its mail.
	who = b
	got := rpctest.Same(t, h, "GetExtraction Anna's shared order as Boris", getExtraction(anna.extractions[0]),
		rpctest.Shape{Wrap: "extraction"}).(map[string]any)
	if _, has := got["source"]; has || got["is_mine"] != false || got["owner_name"] == "" {
		t.Errorf("Boris's view of the shared order: %v", got)
	}
	who = a
	rpctest.Same(t, h, "UpdateExtraction private again", share(anna.extractions[0], "private", commonv1.Visibility_VISIBILITY_PRIVATE),
		rpctest.Shape{Wrap: "extraction"})
	who = b
	rpctest.Fails(t, h, "GetExtraction Anna's private again as Boris", "not_found", getExtraction(anna.extractions[0]))
	who = a
	rpctest.Same(t, h, "GetEmail after the actions", getEmail(anna.emails[1]), rpctest.Shape{Wrap: "email", Ignore: []string{"id", "created_at"}})
	rpctest.Same(t, h, "SyncGoogle", op("POST", "/api/google/sync", "", mailv1connect.MailServiceSyncGoogleProcedure,
		&mailv1.SyncGoogleRequest{}, &mailv1.SyncGoogleResponse{}), rpctest.Shape{})
	// Boris disconnects through the RPC: his mail goes, Anna's stays.
	who = b
	if code, reason := rpctest.Call(t, h, mailv1connect.MailServiceDisconnectGoogleProcedure, &mailv1.DisconnectGoogleRequest{},
		&mailv1.DisconnectGoogleResponse{}); code != http.StatusOK {
		t.Fatalf("RPC disconnect: %d %q", code, reason)
	}
	rpctest.Same(t, h, "GetGoogleAccount after the disconnect", account, rpctest.Shape{Wrap: "account"})
	rpctest.Fails(t, h, "GetEmail after the disconnect", "not_found", getEmail(boris.emails[0]))
	who = a
	rpctest.Same(t, h, "GetEmail Anna's after Boris's disconnect", getEmail(anna.emails[0]), rpctest.Shape{Wrap: "email"})
}

func asJSON(t *testing.T, m proto.Message) string {
	t.Helper()
	b, err := rpc.Codec().MarshalOptions.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
