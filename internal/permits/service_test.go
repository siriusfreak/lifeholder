package permits

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func at(y int, m time.Month, dd int) time.Time { return time.Date(y, m, dd, 9, 0, 0, 0, time.UTC) }

func docByKind(t *testing.T, ds []DocumentView, k Kind, hint string) DocumentView {
	t.Helper()
	for _, x := range ds {
		if x.Kind == k && (hint == "" || sameName(x.HolderHint, hint)) {
			return x
		}
	}
	t.Fatalf("no %s (%s) in %+v", k, hint, ds)
	return DocumentView{}
}

func selfHolder(t *testing.T, o Overview) HolderView {
	t.Helper()
	for _, h := range o.Holders {
		if h.IsSelf {
			return h
		}
	}
	t.Fatal("no own entry")
	return HolderView{}
}

func hasPrefix(m map[string]bool, prefix string) bool {
	for k := range m {
		if strings.HasPrefix(k, prefix) {
			return true
		}
	}
	return false
}

func keys[T any](m map[string]T) map[string]bool {
	out := map[string]bool{}
	for k := range m {
		out[k] = true
	}
	return out
}

// TestDocumentsToProposalsAndTasks: one scan holds two people's cards (the spouse's passport,
// Aufenthaltserlaubnis (ended) and eGK, the member's NE and eGK). The member assigns the people once; the
// ended title opens a private to-do that a Fiktionsbescheinigung closes.
func TestDocumentsToProposalsAndTasks(t *testing.T) {
	f := newFixture(t, at(2026, 11, 21))
	ctx := context.Background()
	a := f.hh.A
	src := f.seedDocument(t, a)
	f.docs.by[a.UserID] = []SourceDocument{{ID: src, Title: "Ausweise", Text: bundle},
		{ID: f.seedDocument(t, a), Title: "NE", Text: eatSettlement}}
	res, err := f.svc.Check(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if res.Proposed != 5 {
		t.Fatalf("proposed %d", res.Proposed)
	}
	open := f.tasks.open(a)
	if len(open) != 1 || !hasPrefix(keys(open), "permits.review:") {
		t.Fatalf("review to-do %v", open)
	}
	var reviewKey string
	for k := range open {
		reviewKey = k
	}
	// A second run proposes nothing new (copies share a key).
	if res, err := f.svc.Check(ctx, a); err != nil || res.Proposed != 0 || res.Tasks != 0 {
		t.Fatalf("rerun %+v %v", res, err)
	}
	o, err := f.svc.Overview(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	self := selfHolder(t, o)
	ne := docByKind(t, o.Documents, KindSettlementPermit, "Max Mustermann")
	if ne.State != StateProposed || ne.HolderID != nil || ne.DocumentID == nil {
		t.Fatalf("NE proposal %+v", ne)
	}
	// «This is me»: the name is learnt, the member's other proposal (eGK) follows.
	if _, err := f.svc.SetStatus(ctx, a, ne.ID, StatusInput{Status: StatusConfirmed, HolderID: &self.ID}); err != nil {
		t.Fatal(err)
	}
	// Deciding one proposal keeps the same review to-do (regression: a new one per decision, each notified).
	if _, err := f.svc.Check(ctx, a); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.tasks.open(a)[reviewKey]; !ok || f.tasks.made(a, "permits.review:") != 1 {
		t.Fatalf("review to-do switched: %v", keys(f.tasks.open(a)))
	}
	ae := docByKind(t, o.Documents, KindResidencePermit, "Erika Musterfrau")
	got, err := f.svc.SetStatus(ctx, a, ae.ID, StatusInput{Status: StatusConfirmed, NewHolderName: "Erika"})
	if err != nil {
		t.Fatal(err)
	}
	if got.State != StateExpired || got.HolderName != "Erika" {
		t.Fatalf("AE %+v", got)
	}
	o, _ = f.svc.Overview(ctx, a)
	if g := docByKind(t, o.Documents, KindHealthCard, "Max Mustermann"); g.HolderID == nil || *g.HolderID != self.ID || g.Status != StatusProposed {
		t.Errorf("member's eGK follows the name: %+v", g)
	}
	if g := docByKind(t, o.Documents, KindPassport, "Erika Musterfrau"); g.HolderID == nil || g.HolderName != "Erika" {
		t.Errorf("spouse's passport follows the alias: %+v", g)
	}
	if _, err := f.svc.Check(ctx, a); err != nil {
		t.Fatal(err)
	}
	open = f.tasks.open(a)
	aeKey := "permits.renew:" + ae.ID.String() + ":2026-08-15"
	task, ok := open[aeKey]
	if !ok || task.Visibility != scope.Private || task.Due == nil || !task.Due.Equal(d(2026, 11, 21)) ||
		!strings.Contains(task.Title, "закончилась 15.08.2026") || !strings.Contains(task.Title, "(Erika)") {
		t.Fatalf("expired title to-do %+v in %v", task, keys(open))
	}
	// The NE's card ends 2033: no to-do; the passport ends 2031: none yet.
	for k := range open {
		if strings.Contains(k, ne.ID.String()) {
			t.Errorf("NE to-do %s", k)
		}
	}
	// The Fiktionsbescheinigung replaces the ended title: the to-do is closed.
	var erika uuid.UUID
	for _, h := range o.Holders {
		if h.Name == "Erika" {
			erika = h.ID
		}
	}
	if _, err := f.svc.AddDocument(ctx, a, DocumentInput{HolderID: erika, Kind: KindFiktion, IssuedOn: dp(2026, 8, 3),
		ExpiresOn: dp(2027, 2, 3), TitleValidUntil: dp(2027, 2, 3)}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Check(ctx, a); err != nil {
		t.Fatal(err)
	}
	if _, still := f.tasks.open(a)[aeKey]; still {
		t.Error("to-do not closed after the Fiktionsbescheinigung")
	}
	// The spouse never sees any of it.
	ob, err := f.svc.Overview(ctx, f.hh.B)
	if err != nil {
		t.Fatal(err)
	}
	if len(ob.Documents) != 0 || len(ob.Shared) != 0 || len(ob.Holders) != 1 || len(f.tasks.open(f.hh.B)) != 0 {
		t.Errorf("spouse sees %+v", ob)
	}
}

// TestSharingOneItem: only an item the owner shares is visible to the spouse, read-only and without the
// owner's notes, holder row or source document; taking it back hides it again.
func TestSharingOneItem(t *testing.T) {
	f := newFixture(t, at(2026, 11, 21))
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	o, _ := f.svc.Overview(ctx, a)
	self := selfHolder(t, o)
	src := f.seedDocument(t, a)
	pass, err := f.svc.AddDocument(ctx, a, DocumentInput{HolderID: self.ID, Kind: KindPassport, Country: "ind",
		ExpiresOn: dp(2031, 9, 1), Notes: "im Safe", NumberTail: "1234", DocumentID: &src})
	if err != nil {
		t.Fatal(err)
	}
	if pass.Country != "IND" || pass.Visibility != scope.Private || pass.Title != "Reisepass" {
		t.Fatalf("passport %+v", pass)
	}
	if _, err := f.svc.AddDocument(ctx, a, DocumentInput{HolderID: self.ID, Kind: KindDrivingLicence, ExpiresOn: dp(2037, 10, 9)}); err != nil {
		t.Fatal(err)
	}
	if ob, _ := f.svc.Overview(ctx, b); len(ob.Shared) != 0 {
		t.Fatal("visible before sharing")
	}
	if _, err := f.svc.SetVisibility(ctx, a, pass.ID, scope.Household); err != nil {
		t.Fatal(err)
	}
	ob, _ := f.svc.Overview(ctx, b)
	if len(ob.Shared) != 1 || ob.Shared[0].ID != pass.ID || ob.Shared[0].Mine {
		t.Fatalf("shared %+v", ob.Shared)
	}
	api := documentToAPI(ob.Shared[0])
	if api.HolderId != nil || api.Notes != "" || api.DocumentId != nil || api.HolderName != "A" {
		t.Errorf("spouse's view leaks %+v", api)
	}
	// The spouse cannot change or unshare it, nor see the holder or trips.
	if _, err := f.svc.SetVisibility(ctx, b, pass.ID, scope.Private); err == nil {
		t.Error("spouse unshared the owner's item")
	}
	if err := f.svc.DeleteDocument(ctx, b, pass.ID); err == nil {
		t.Error("spouse deleted the owner's item")
	}
	if _, err := f.svc.SaveHolder(ctx, b, self.ID, HolderInput{Name: "x"}); err == nil {
		t.Error("spouse edited the owner's person")
	}
	if _, err := f.svc.SetVisibility(ctx, a, pass.ID, scope.Private); err != nil {
		t.Fatal(err)
	}
	if ob, _ := f.svc.Overview(ctx, b); len(ob.Shared) != 0 {
		t.Error("still visible after unsharing")
	}
	// A proposal cannot be shared; a dismissed item goes private.
	f.docs.by[a.UserID] = []SourceDocument{{ID: src, Text: eatSettlement}}
	if _, err := f.svc.Check(ctx, a); err != nil {
		t.Fatal(err)
	}
	o, _ = f.svc.Overview(ctx, a)
	prop := docByKind(t, o.Documents, KindSettlementPermit, "")
	if _, err := f.svc.SetVisibility(ctx, a, prop.ID, scope.Household); err == nil {
		t.Error("a proposal was shared")
	}
	if err := f.svc.DeleteDocument(ctx, a, prop.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Check(ctx, a); err != nil {
		t.Fatal(err)
	}
	o, _ = f.svc.Overview(ctx, a)
	if x := docByKind(t, o.Documents, KindSettlementPermit, ""); x.Status != StatusDismissed {
		t.Errorf("dismissed proposal came back %+v", x)
	}
}

// TestTripsAndAbsence: trips come from the calendar, a long stay warns, a dismissed one is not proposed again.
func TestTripsAndAbsence(t *testing.T) {
	f := newFixture(t, at(2026, 10, 15))
	ctx := context.Background()
	a := f.hh.A
	f.cal.by[a.UserID] = []CalendarEvent{
		ev("1", "Flight to Bologna (XX 4321)", "Berlin BER", d(2026, 4, 16), 1),
		ev("2", "Flight to Berlin (XX 4322)", "Bologna BLQ", d(2026, 4, 21), 1),
		ev("3", "Flight to Madeira (XX 2750)", "Berlin (Brandenburg) BER", d(2026, 6, 1), 1),
	}
	res, err := f.svc.Check(ctx, a)
	if err != nil || res.TripsProposed != 2 {
		t.Fatalf("%+v %v", res, err)
	}
	o, _ := f.svc.Overview(ctx, a)
	self := selfHolder(t, o)
	if self.Readiness.Abroad.Proposed != 2 || self.Readiness.Abroad.TripsCounted != 0 || len(f.tasks.open(a)) != 0 {
		t.Fatalf("proposals count only when confirmed: %+v", self.Readiness.Abroad)
	}
	var bologna, madeira Trip
	for _, tr := range o.Trips {
		if tr.Destination == "Bologna" {
			bologna = tr
		} else {
			madeira = tr
		}
	}
	if madeira.ReturnedOn != nil || bologna.ReturnedOn == nil {
		t.Fatalf("trips %+v", o.Trips)
	}
	// A trip without a return found that started months ago is not confirmed as an open stay by one tap
	// (regression: it counted as abroad since departure and reset the Einbürgerung count).
	if _, err := f.svc.SaveTrip(ctx, a, madeira.ID, TripInput{HolderID: self.ID, LeftOn: madeira.LeftOn,
		Destination: "Madeira"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("open past trip without «still abroad»: %v", err)
	}
	if recent, err := f.svc.AddTrip(ctx, a, TripInput{HolderID: self.ID, LeftOn: d(2026, 10, 10)}); err != nil {
		t.Fatalf("a recent open trip needs no confirmation: %v", err)
	} else if err := f.svc.DeleteTrip(ctx, a, recent.ID); err != nil {
		t.Fatal(err)
	}
	// Confirming the open one (still away) warns: six months end on 01.12.2026.
	if _, err := f.svc.SaveTrip(ctx, a, madeira.ID, TripInput{HolderID: self.ID, LeftOn: madeira.LeftOn, Destination: "Madeira",
		StillAbroad: true}); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.DeleteTrip(ctx, a, bologna.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Check(ctx, a); err != nil {
		t.Fatal(err)
	}
	key := "permits.absence:" + madeira.ID.String() + ":2026-12-01"
	task, ok := f.tasks.open(a)[key]
	if !ok || !strings.Contains(task.Title, "01.12.2026") || !task.Due.Equal(d(2026, 11, 24)) {
		t.Fatalf("absence to-do %+v %v", task, keys(f.tasks.open(a)))
	}
	o, _ = f.svc.Overview(ctx, a)
	self = selfHolder(t, o)
	if self.Readiness.Abroad.CurrentTripID == nil || *self.Readiness.Abroad.CurrentTripID != madeira.ID ||
		self.Readiness.Abroad.Proposed != 0 || self.Readiness.Abroad.TripsCounted != 1 {
		t.Errorf("abroad %+v", self.Readiness.Abroad)
	}
	// Back home: the to-do closes; the dismissed calendar trip stays dismissed.
	back := d(2026, 10, 20)
	f.clock.Set(at(2026, 10, 21))
	if _, err := f.svc.SaveTrip(ctx, a, madeira.ID, TripInput{HolderID: self.ID, LeftOn: madeira.LeftOn, ReturnedOn: &back,
		Destination: "Madeira"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Check(ctx, a); err != nil {
		t.Fatal(err)
	}
	if _, still := f.tasks.open(a)[key]; still {
		t.Error("absence to-do not closed after the return")
	}
	o, _ = f.svc.Overview(ctx, a)
	for _, tr := range o.Trips {
		if tr.ID == bologna.ID && tr.Status != StatusDismissed {
			t.Errorf("dismissed trip %+v", tr)
		}
	}
	// A manual trip for another person; invalid input is refused.
	other, err := f.svc.AddHolder(ctx, a, HolderInput{Name: "Erika", GermanLevel: "a2"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AddTrip(ctx, a, TripInput{HolderID: other.ID, LeftOn: d(2026, 1, 1), ReturnedOn: dp(2025, 12, 1)}); err == nil {
		t.Error("return before leaving accepted")
	}
	if _, err := f.svc.AddTrip(ctx, f.hh.B, TripInput{HolderID: other.ID, LeftOn: d(2026, 1, 1)}); err == nil {
		t.Error("spouse used the owner's person")
	}
	if err := f.svc.DeleteHolder(ctx, a, self.ID); err == nil {
		t.Error("own entry deleted")
	}
	if err := f.svc.DeleteHolder(ctx, a, other.ID); err != nil {
		t.Fatal(err)
	}
}

// TestSettlementTask: a Blue Card holder with B1, the test and own payslips with pension contributions
// gets the «apply for the Niederlassungserlaubnis» to-do 8 weeks before the 21 months.
func TestSettlementTask(t *testing.T) {
	f := newFixture(t, at(2024, 11, 28))
	ctx := context.Background()
	a := f.hh.A
	o, _ := f.svc.Overview(ctx, a)
	self := selfHolder(t, o)
	if _, err := f.svc.SaveHolder(ctx, a, self.ID, HolderInput{Name: "Max", GermanLevel: "b1", TestPassedOn: dp(2024, 8, 1),
		LivelihoodOK: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.AddDocument(ctx, a, DocumentInput{HolderID: self.ID, Kind: KindBlueCard, IssuedOn: dp(2023, 4, 11),
		ExpiresOn: dp(2027, 4, 10), LegalBasis: "§ 18g Abs. 1 S. 1 AufenthG"}); err != nil {
		t.Fatal(err)
	}
	f.rv.by[a.UserID] = months(d(2023, 4, 1), 20) // Apr 2023 – Nov 2024
	if _, err := f.svc.Check(ctx, a); err != nil {
		t.Fatal(err)
	}
	key := "permits.ne:" + self.ID.String() + ":blue_card"
	task, ok := f.tasks.open(a)[key]
	if !ok || !strings.Contains(task.Title, "11.01.2025") || !strings.Contains(task.Title, "§ 18c Abs. 2 AufenthG") {
		t.Fatalf("NE to-do %+v %v", task, keys(f.tasks.open(a)))
	}
	o, _ = f.svc.Overview(ctx, a)
	ne := selfHolder(t, o).Readiness.NE
	if ne == nil || ne.RVFromPayslips != 20 || ne.RequiredMonths != 21 || ne.Ready {
		t.Errorf("readiness %+v", ne)
	}
	// The NE arrives: the to-do closes.
	if _, err := f.svc.AddDocument(ctx, a, DocumentInput{HolderID: self.ID, Kind: KindSettlementPermit, IssuedOn: dp(2025, 1, 20),
		ExpiresOn: dp(2033, 8, 21)}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Check(ctx, a); err != nil {
		t.Fatal(err)
	}
	if _, still := f.tasks.open(a)[key]; still {
		t.Error("NE to-do still open")
	}
	// Bad input.
	if _, err := f.svc.SaveHolder(ctx, a, self.ID, HolderInput{GermanLevel: "x"}); err == nil {
		t.Error("bad level accepted")
	}
	if _, err := f.svc.AddDocument(ctx, a, DocumentInput{HolderID: self.ID, Kind: "visa"}); err == nil {
		t.Error("bad kind accepted")
	}
	if _, err := f.svc.AddDocument(ctx, a, DocumentInput{HolderID: self.ID, Kind: KindPassport, IssuedOn: dp(2030, 1, 1),
		ExpiresOn: dp(2029, 1, 1)}); err == nil {
		t.Error("expiry before issue accepted")
	}
}

// TestIsolation: holders and trips are private only; a document is private unless shared (household).
func TestIsolation(t *testing.T) {
	db := dbtest.New(t)
	insert := func(q string) dbtest.InsertFunc {
		return func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			var id uuid.UUID
			err := tx.QueryRow(ctx, q, s.UserID, s.HouseholdID, string(v)).Scan(&id)
			return id, err
		}
	}
	read := func(table string) dbtest.ReadFunc {
		return func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
			var n int
			err := tx.QueryRow(ctx, `SELECT count(*) FROM `+table+` WHERE id = $1`, id).Scan(&n)
			return n > 0, err
		}
	}
	t.Run("permit_holders", func(t *testing.T) {
		dbtest.AssertIsolation(t, db, insert(`INSERT INTO permit_holders (owner_id, household_id, visibility, name)
			VALUES ($1, $2, $3, 'X') RETURNING id`), read("permit_holders"), dbtest.PrivateOnly())
	})
	t.Run("permit_documents", func(t *testing.T) {
		dbtest.AssertIsolation(t, db, insert(`WITH h AS (INSERT INTO permit_holders (owner_id, household_id, name)
				VALUES ($1, $2, 'X') RETURNING id)
			INSERT INTO permit_documents (owner_id, household_id, visibility, holder_id, kind, source)
			SELECT $1, $2, $3, h.id, 'passport', 'manual' FROM h RETURNING id`), read("permit_documents"))
	})
	t.Run("permit_trips", func(t *testing.T) {
		dbtest.AssertIsolation(t, db, insert(`WITH h AS (INSERT INTO permit_holders (owner_id, household_id, name)
				VALUES ($1, $2, 'X') RETURNING id)
			INSERT INTO permit_trips (owner_id, household_id, visibility, holder_id, left_on, source)
			SELECT $1, $2, $3, h.id, '2026-01-01', 'manual' FROM h RETURNING id`), read("permit_trips"), dbtest.PrivateOnly())
	})
}

func TestHTTP(t *testing.T) {
	f := newFixture(t, at(2026, 11, 21))
	mux := http.NewServeMux()
	Mount(mux, httpx.Chain{}, NewServer(f.svc), discard)
	do := func(s scope.Scope, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(scope.With(req.Context(), s))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	a := f.hh.A
	rec := do(a, "GET", "/api/permits/overview", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"is_self":true`) || !strings.Contains(rec.Body.String(), "gesetze-im-internet.de") {
		t.Fatalf("overview %d %s", rec.Code, rec.Body)
	}
	rec = do(a, "POST", "/api/permits/holders", `{"name":"Erika","german_level":"b1","livelihood_ok":false,"rv_months_manual":0}`)
	if rec.Code != 201 {
		t.Fatalf("holder %d %s", rec.Code, rec.Body)
	}
	id := between(rec.Body.String(), `"id":"`, `"`)
	rec = do(a, "POST", "/api/permits/documents", `{"holder_id":"`+id+`","kind":"residence_permit","expires_on":"2027-01-10",
		"title_valid_until":"2027-01-10","legal_basis":"§ 30 AufenthG"}`)
	if rec.Code != 201 || !strings.Contains(rec.Body.String(), `"state":"expiring"`) || !strings.Contains(rec.Body.String(), `"due_on":"2026-11-15"`) {
		t.Fatalf("document %d %s", rec.Code, rec.Body)
	}
	doc := between(rec.Body.String(), `"id":"`, `"`)
	if rec := do(a, "POST", "/api/permits/documents/"+doc+"/visibility", `{"visibility":"household"}`); rec.Code != 200 {
		t.Fatalf("share %d %s", rec.Code, rec.Body)
	}
	if rec := do(f.hh.B, "GET", "/api/permits/overview", ""); !strings.Contains(rec.Body.String(), doc) {
		t.Errorf("spouse overview %s", rec.Body)
	}
	if rec := do(f.hh.B, "DELETE", "/api/permits/documents/"+doc, ""); rec.Code != 404 {
		t.Errorf("spouse delete %d", rec.Code)
	}
	if rec := do(a, "POST", "/api/permits/trips", `{"holder_id":"`+id+`","left_on":"2026-01-01","returned_on":"2026-01-05"}`); rec.Code != 201 ||
		!strings.Contains(rec.Body.String(), `"days":5`) {
		t.Fatalf("trip %d %s", rec.Code, rec.Body)
	}
	if rec := do(a, "POST", "/api/permits/documents", `{"holder_id":"`+id+`","kind":"visa"}`); rec.Code != 400 {
		t.Errorf("bad kind %d", rec.Code)
	}
	if rec := do(a, "POST", "/api/permits/check", ""); rec.Code != 202 || len(f.jobs.checks()) == 0 {
		t.Errorf("check %d", rec.Code)
	}
	if rec := do(a, "DELETE", "/api/permits/holders/"+id, ""); rec.Code != 204 {
		t.Errorf("delete holder %d %s", rec.Code, rec.Body)
	}
}

func between(s, a, b string) string {
	i := strings.Index(s, a)
	if i < 0 {
		return ""
	}
	s = s[i+len(a):]
	return s[:strings.Index(s, b)]
}

// TestTripsReadInPieces: the calendar refuses ranges over three years, so the six years back plus one
// ahead are read in pieces; trips from every piece are proposed (regression: the whole check failed).
func TestTripsReadInPieces(t *testing.T) {
	f := newFixture(t, at(2026, 10, 15))
	ctx := context.Background()
	a := f.hh.A
	f.cal.by[a.UserID] = []CalendarEvent{
		ev("old1", "Flight to Bologna (XX 4321)", "Berlin BER", d(2021, 3, 4), 1),
		ev("old2", "Flight to Berlin (XX 4322)", "Bologna BLQ", d(2021, 3, 9), 1),
		ev("mid1", "Flight to Lisbon (XX 1541)", "Berlin BER", d(2024, 3, 7), 1),
		ev("mid2", "Flight to Berlin (XX 1540)", "Lisbon LIS", d(2024, 3, 12), 1),
		ev("new1", "Flight to Bologna (XX 4321)", "Berlin BER", d(2027, 2, 1), 1),
		ev("new2", "Flight to Berlin (XX 4322)", "Bologna BLQ", d(2027, 2, 5), 1),
	}
	res, err := f.svc.Check(ctx, a)
	if err != nil || res.TripsProposed != 3 {
		t.Fatalf("%+v %v", res, err)
	}
}
