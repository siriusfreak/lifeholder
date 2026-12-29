package payroll

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/jobstest"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type nopPublisher struct{}

func (nopPublisher) Publish(context.Context, pgx.Tx, events.Event) error { return nil }

type nopDB struct{}

func (nopDB) InScope(context.Context, scope.Scope, func(pgx.Tx) error) error {
	return errors.New("no db")
}

func (nopDB) AsSystem(context.Context, string, func(pgx.Tx) error) error {
	return errors.New("no db")
}

func TestModuleWiring(t *testing.T) {
	if _, err := New(Deps{}); err == nil {
		t.Fatal("missing deps accepted")
	}
	m, err := New(Deps{DB: nopDB{}, Publisher: nopPublisher{}, Jobs: &recordingInserter{}, Documents: dbDocs{}, Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	set, err := module.NewSet(m)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := set.EventCatalog(); err != nil {
		t.Fatal(err)
	}
	if err := set.RegisterJobs(jobs.NewCollector()); err != nil {
		t.Fatal(err)
	}
	if tools, err := set.ToolRegistry(); err != nil || tools.Names()[0] != "list_payslips" {
		t.Fatalf("tools: %v", err)
	}
	if _, err := set.RefRegistry(); err != nil {
		t.Fatal(err)
	}
	if m.EventHandler().Name() != "payroll" {
		t.Error("handler name")
	}
}

func TestEventHandler(t *testing.T) {
	f := newFixture(t)
	h := EventHandler{svc: f.svc}
	inScope := scope.With(context.Background(), f.hh.A)
	payslip := addDocument(t, f.db, f.hh.A, scope.Private, "payslip", datevPayslip)
	invoice := addDocument(t, f.db, f.hh.A, scope.Private, "invoice", "Rechnung 4711")
	shared := addDocument(t, f.db, f.hh.B, scope.Household, "payslip", datevPayslip)
	email := uuid.New()
	tests := []struct {
		name string
		e    events.Event
	}{
		{"payslip extracted", events.Event{Kind: DocumentExtractedKind, SubjectID: payslip, OwnerID: f.hh.A.UserID}},
		{"invoice extracted", events.Event{Kind: DocumentExtractedKind, SubjectID: invoice, OwnerID: f.hh.A.UserID}},
		{"spouse's document", events.Event{Kind: DocumentExtractedKind, SubjectID: shared, OwnerID: f.hh.B.UserID}},
		{"deleted document", events.Event{Kind: DocumentExtractedKind, SubjectID: uuid.New(), OwnerID: f.hh.A.UserID}},
		{"receipt mail", events.Event{Kind: MailClassifiedKind, SubjectID: uuid.New(), OwnerID: f.hh.A.UserID,
			Payload: json.RawMessage(`{"email_id":"x","kind":"receipt"}`)}},
		{"notice mail", events.Event{Kind: MailClassifiedKind, SubjectID: email, OwnerID: f.hh.A.UserID, CreatedAt: t0,
			Payload: json.RawMessage(`{"email_id":"` + email.String() + `","kind":"payslip_notice"}`)}},
		{"other kind", events.Event{Kind: "shipment.delivered", SubjectID: uuid.New(), OwnerID: f.hh.A.UserID}},
	}
	for _, tc := range tests {
		if err := h.HandleEvent(inScope, tc.e); err != nil {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
	if jobs := f.jobs.parseJobs(); len(jobs) != 1 || jobs[0].DocumentID != payslip || jobs[0].UserID != f.hh.A.UserID {
		t.Errorf("parse jobs = %+v", jobs)
	}
	if ns, _ := f.svc.Notices(context.Background(), f.hh.A); len(ns) != 1 || ns[0].EmailID != email {
		t.Errorf("notices = %+v", ns)
	}
	if err := h.HandleEvent(context.Background(), tests[0].e); err == nil {
		t.Error("no scope accepted")
	}
}

func TestParseWorker(t *testing.T) {
	f := newFixture(t)
	w := NewParseWorker(f.svc, discard)
	payslip := addDocument(t, f.db, f.hh.A, scope.Private, "payslip", datevPayslip)
	unreadable := addDocument(t, f.db, f.hh.A, scope.Private, "payslip", "Brutto/Netto\nnothing else")
	invoice := addDocument(t, f.db, f.hh.A, scope.Private, "invoice", "Rechnung")
	tests := []struct {
		name  string
		doc   uuid.UUID
		exErr error
		want  river.EventKind
	}{
		{"payslip", payslip, nil, river.EventKindJobCompleted},
		{"not payroll", invoice, nil, river.EventKindJobCompleted},
		{"gone", uuid.New(), nil, river.EventKindJobCompleted},
		{"unreadable even by the model", unreadable, llm.ErrRefused, river.EventKindJobCancelled},
		{"budget", unreadable, llm.ErrBudgetExceeded, river.EventKindJobSnoozed},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f.ex.err = tc.exErr
			res, err := jobstest.Run(t, f.db, w, ParseArgs{ScopedArgs: jobs.Scoped(f.hh.A), DocumentID: tc.doc}, nil)
			if err != nil || res.EventKind != tc.want {
				t.Fatalf("got %+v %v", res, err)
			}
		})
	}
	if slips, _ := f.svc.Payslips(context.Background(), f.hh.A, 2026, ListMine); len(slips) != 1 {
		t.Errorf("payslips = %d", len(slips))
	}
}

func TestHTTP(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	mux := http.NewServeMux()
	Mount(mux, httpx.Chain{func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(scope.With(r.Context(), f.hh.A)))
		})
	}}, NewServer(f.svc), discard)
	do := func(method, path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
		return rec
	}
	doc := addDocument(t, f.db, f.hh.A, scope.Private, "payslip", datevPayslip)
	if rec := do("POST", "/api/payroll/documents/"+doc.String()+"/parse"); rec.Code != http.StatusAccepted {
		t.Fatalf("parse: %d %s", rec.Code, rec.Body)
	}
	invoice := addDocument(t, f.db, f.hh.A, scope.Private, "invoice", "Rechnung")
	if rec := do("POST", "/api/payroll/documents/"+invoice.String()+"/parse"); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("invoice: %d %s", rec.Code, rec.Body)
	}
	spouses := addDocument(t, f.db, f.hh.B, scope.Household, "payslip", datevPayslip)
	if rec := do("POST", "/api/payroll/documents/"+spouses.String()+"/parse"); rec.Code != http.StatusForbidden {
		t.Errorf("spouse's document: %d %s", rec.Code, rec.Body)
	}
	if _, err := f.svc.ParseDocument(ctx, f.hh.A, doc); err != nil {
		t.Fatal(err)
	}
	rec := do("GET", "/api/payroll/payslips?year=2026")
	var slips []map[string]any
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &slips) != nil || len(slips) != 1 || slips[0]["period"] != "2026-10" ||
		slips[0]["gross"] != "6528.00" || slips[0]["is_mine"] != true || slips[0]["tax_class"] != 3.0 {
		t.Fatalf("payslips: %d %s", rec.Code, rec.Body)
	}
	if slips[0]["status"] != "canonical" || slips[0]["kind"] != "regular" || slips[0]["copies"] != 0.0 || slips[0]["covered"] != false {
		t.Errorf("resolution fields: %s", rec.Body)
	}
	put := func(path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("PUT", path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		mux.ServeHTTP(rec, req)
		return rec
	}
	if rec := put("/api/payroll/payslips/"+slips[0]["id"].(string), `{"gross": "6528.00", "net": "4123.78", "tax_gross": "6328.00", "lohnsteuer": "1051.25"}`); rec.Code != http.StatusNoContent {
		t.Errorf("fix: %d %s", rec.Code, rec.Body)
	}
	if rec := put("/api/payroll/payslips/"+slips[0]["id"].(string), `{"gross": "abc", "net": "1.00"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("fix bad amount: %d %s", rec.Code, rec.Body)
	}
	if rec := put("/api/payroll/payslips/"+uuid.NewString(), `{"gross": "1.00", "net": "1.00"}`); rec.Code != http.StatusNotFound {
		t.Errorf("fix unknown: %d %s", rec.Code, rec.Body)
	}
	if rec := do("GET", "/api/payroll/payslips?year=2026&scope=bogus"); rec.Code != http.StatusBadRequest {
		t.Errorf("bad scope: %d", rec.Code)
	}
	rec = do("GET", "/api/payroll/summary?year=2026")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"months":1`) || !strings.Contains(rec.Body.String(), `"kind":"payslips"`) || !strings.Contains(rec.Body.String(), `"lohnsteuer":"1051.25"`) {
		t.Fatalf("summary: %d %s", rec.Code, rec.Body)
	}
	if err := f.svc.NotePayslipNotice(ctx, f.hh.A, uuid.New(), t0); err != nil {
		t.Fatal(err)
	}
	rec = do("GET", "/api/payroll/notices")
	var ns []map[string]any
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &ns) != nil || len(ns) != 1 {
		t.Fatalf("notices: %d %s", rec.Code, rec.Body)
	}
	if rec := do("POST", "/api/payroll/notices/"+ns[0]["id"].(string)+"/dismiss"); rec.Code != http.StatusNoContent {
		t.Errorf("dismiss: %d %s", rec.Code, rec.Body)
	}
	if rec := do("POST", "/api/payroll/notices/"+ns[0]["id"].(string)+"/dismiss"); rec.Code != http.StatusNotFound {
		t.Errorf("dismiss twice: %d", rec.Code)
	}
}
