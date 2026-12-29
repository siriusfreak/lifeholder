package rent

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestIsolation(t *testing.T) {
	d := dbtest.New(t)
	newLease := func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
		var id uuid.UUID
		err := tx.QueryRow(ctx, `INSERT INTO rent_leases (owner_id, household_id, visibility, title) VALUES ($1, $2, $3, 'x')
			RETURNING id`, s.UserID, s.HouseholdID, string(v)).Scan(&id)
		return id, err
	}
	child := func(q string) dbtest.InsertFunc {
		return func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			l, err := newLease(ctx, tx, s, v)
			if err != nil {
				return uuid.Nil, err
			}
			var id uuid.UUID
			err = tx.QueryRow(ctx, q, s.UserID, s.HouseholdID, string(v), l).Scan(&id)
			return id, err
		}
	}
	for _, c := range []struct {
		table  string
		insert dbtest.InsertFunc
	}{
		{"rent_leases", newLease},
		{"rent_steps", child(`INSERT INTO rent_steps (owner_id, household_id, visibility, lease_id, effective_from, net_rent)
			VALUES ($1, $2, $3, $4, '2025-01-01', 800) RETURNING id`)},
		{"rent_requests", child(`INSERT INTO rent_requests (owner_id, household_id, visibility, lease_id, received_on, requested_rent)
			VALUES ($1, $2, $3, $4, '2025-01-01', 900) RETURNING id`)},
		{"rent_statements", child(`INSERT INTO rent_statements (owner_id, household_id, visibility, lease_id, title)
			VALUES ($1, $2, $3, $4, 'BK 2024') RETURNING id`)},
	} {
		t.Run(c.table, func(t *testing.T) {
			dbtest.AssertIsolation(t, d, c.insert, func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
				var n int
				err := tx.QueryRow(ctx, `SELECT count(*) FROM `+c.table+` WHERE id = $1`, id).Scan(&n)
				return n == 1, err
			})
		})
	}
}

func mustLease(t *testing.T, f *fixture, s scope.Scope, in LeaseInput) LeaseView {
	t.Helper()
	v, err := f.svc.CreateLease(context.Background(), s, in)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestLeaseSharedEditingAndRequest(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, at("2025-11-25"))
	a, b := f.hh.A, f.hh.B
	l := mustLease(t, f, a, LeaseInput{Title: "Musterstraße", Landlord: "Hausverwaltung Muster", AreaM2: dp("70"),
		StartOn: dayPtr(day("2022-03-01")), StartRent: dp("800"),
		MS: Mietspiegel{Edition: "Berliner Mietspiegel 2026", Field: "H4", Mid: dp("13.50")}})
	if l.Visibility != scope.Household || len(l.Steps) != 1 || l.Steps[0].Kind != StepStart {
		t.Fatalf("lease %+v", l.Lease)
	}
	// The spouse sees it and edits it (co-owned), but neither deletes nor unshares it.
	in := LeaseInput{Title: "Musterstraße 1", Landlord: "Hausverwaltung Muster", AreaM2: dp("70"), StartOn: dayPtr(day("2022-03-01")),
		MS: l.MS, TenantNames: "Anna und Boris Muster"}
	if _, err := f.svc.UpdateLease(ctx, b, l.ID, in); err != nil {
		t.Fatalf("spouse edit: %v", err)
	}
	if err := f.svc.DeleteLease(ctx, b, l.ID); !errors.Is(err, ErrForbidden) {
		t.Errorf("spouse delete: %v", err)
	}
	in.Shared = boolp(false)
	if _, err := f.svc.UpdateLease(ctx, b, l.ID, in); !errors.Is(err, ErrForbidden) {
		t.Errorf("spouse unshare: %v", err)
	}
	in.Shared = nil
	// The 558 increase of 2024 by the spouse, then the new request by A.
	if _, err := f.svc.AddStep(ctx, b, l.ID, StepInput{From: day("2024-06-01"), Net: dp("880"), Kind: Step558}); err != nil {
		t.Fatal(err)
	}
	rv, err := f.svc.AddRequest(ctx, a, l.ID, RequestInput{ReceivedOn: day("2025-11-20"), RequestedRent: decimal.RequireFromString("960")})
	if err != nil {
		t.Fatal(err)
	}
	if !rv.Check.Has(IssueOverCap) || !rv.Check.Allowed.Equal(decimal.NewFromInt(920)) {
		t.Errorf("check %+v", rv.Check)
	}
	task, ok := f.tasks.open(a)[replyKey(rv.Request)]
	if !ok || task.Due == nil || !task.Due.Equal(day("2026-01-31")) || task.Visibility != scope.Household ||
		!strings.Contains(task.Title, "31.01.2026") || !strings.Contains(task.Notes, "Kappungsgrenze") {
		t.Fatalf("reply to-do %+v (open %v)", task, f.tasks.open(a))
	}
	// A owner may not unshare while the spouse has entries on it.
	in.Shared = boolp(false)
	if _, err := f.svc.UpdateLease(ctx, a, l.ID, in); !errors.Is(err, ErrConflict) {
		t.Errorf("unshare with the partner's entries: %v", err)
	}
	in.Shared = nil
	// The spouse records a partial consent: a confirmed step from the owed day; the owner's run
	// closes the to-do.
	part := RequestInput{ReceivedOn: day("2025-11-20"), RequestedRent: decimal.RequireFromString("960"),
		Decision: DecisionPartial, AgreedRent: dp("920")}
	if _, err := f.svc.UpdateRequest(ctx, b, rv.ID, part); err != nil {
		t.Fatal(err)
	}
	f.check(t, a)
	if _, ok := f.tasks.open(a)[replyKey(rv.Request)]; ok {
		t.Error("the reply to-do stays open after the decision")
	}
	o := f.overview(t, b)
	if len(o.Leases) != 1 {
		t.Fatalf("spouse overview %+v", o)
	}
	lv := o.Leases[0]
	var agreed *Step
	for i, s := range lv.Steps {
		if s.Source == SourceRequest {
			agreed = &lv.Steps[i]
		}
	}
	if agreed == nil || !agreed.From.Equal(day("2026-02-01")) || !agreed.Net.Equal(decimal.NewFromInt(920)) || agreed.Kind != Step558 {
		t.Fatalf("agreed step %+v", agreed)
	}
	if err := f.svc.DeleteStep(ctx, a, agreed.ID); !errors.Is(err, ErrConflict) {
		t.Errorf("the request's step is deleted with the request only: %v", err)
	}
	// The letter is checked without the step the decision made.
	lt, err := f.svc.RequestLetter(ctx, a, rv.ID, LetterPartial)
	if err != nil || !strings.Contains(lt.Body, "920,00 €") {
		t.Errorf("letter %v:\n%s", err, lt.Body)
	}
	// Back to open: the step goes.
	part.Decision, part.AgreedRent = DecisionOpen, nil
	if _, err := f.svc.UpdateRequest(ctx, a, rv.ID, part); err != nil {
		t.Fatal(err)
	}
	if o = f.overview(t, a); len(o.Leases[0].Steps) != 2 {
		t.Errorf("steps after reopening %+v", o.Leases[0].Steps)
	}
	if err := f.svc.DeleteRequest(ctx, b, rv.ID); err != nil {
		t.Fatal(err)
	}
	// A private tenancy is invisible to the spouse.
	p := mustLease(t, f, a, LeaseInput{Title: "Garage", Shared: boolp(false)})
	if _, err := f.svc.UpdateLease(ctx, b, p.ID, LeaseInput{Title: "x"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse edits a private tenancy: %v", err)
	}
	if o = f.overview(t, b); len(o.Leases) != 1 {
		t.Errorf("spouse sees %d tenancies", len(o.Leases))
	}
	if err := f.svc.DeleteLease(ctx, a, p.ID); err != nil {
		t.Fatal(err)
	}
	// Validation.
	if _, err := f.svc.CreateLease(ctx, a, LeaseInput{LandlordIBAN: "nope"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad IBAN: %v", err)
	}
	if _, err := f.svc.AddRequest(ctx, a, l.ID, RequestInput{ReceivedOn: day("2030-01-01"), RequestedRent: decimal.NewFromInt(1)}); !errors.Is(err, ErrInvalid) {
		t.Errorf("future Zugang: %v", err)
	}
}

func rentBookings(f *fixture, owner scope.Scope, iban string, shared bool, from time.Time, months int, amount func(int) string, also ...scope.Scope) {
	for i := range months {
		d := time.Date(from.Year(), from.Month()+time.Month(i), 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, -2)
		f.bookings.add(owner, finport.Booking{ID: uuid.New(), BookingDate: d, Amount: decimal.RequireFromString(amount(i)).Neg(),
			Currency: "EUR", CounterpartyIBAN: iban, CategoryKey: rentCategory, Name: "Muster Immobilien GmbH", Shared: shared}, also...)
	}
}

func TestCheckProposesFromContractsAndBank(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, at("2025-11-25"))
	a, b := f.hh.A, f.hh.B
	const iban = "DE89370400440532013000"
	contract := uuid.New()
	f.contracts.by[a.UserID] = []RentContract{{ID: contract, Name: "Miete Musterstraße", Merchant: "Muster Immobilien",
		Shared: true, Amount: decimal.NewFromInt(1000), Start: dayPtr(day("2024-01-01"))}}
	f.contracts.by[b.UserID] = f.contracts.by[a.UserID]
	rentBookings(f, a, iban, true, day("2024-01-01"), 23, func(i int) string {
		if i >= 18 { // from July 2025
			return "1080"
		}
		return "1000"
	}, b)
	res := f.check(t, a)
	if res.ProposedLeases != 1 || res.ProposedSteps != 2 {
		t.Fatalf("run %+v", res)
	}
	// The spouse's run proposes nothing more: the household proposal is visible to them.
	if res := f.check(t, b); res.ProposedLeases != 0 || res.ProposedSteps != 0 {
		t.Errorf("spouse run %+v", res)
	}
	o := f.overview(t, b)
	if len(o.Leases) != 1 || len(o.Unmatched) != 0 {
		t.Fatalf("overview %+v", o)
	}
	l := o.Leases[0]
	if l.Status != LeaseProposed || l.LandlordIBAN != iban || l.Visibility != scope.Household || l.ContractID == nil ||
		*l.ContractID != contract || l.Series == nil || len(l.Series.Steps) != 1 {
		t.Fatalf("lease %+v", l.Lease)
	}
	var rise *Step
	for i, s := range l.Steps {
		if s.Status != StepProposed || s.Source != SourceBank || s.Visibility != scope.Household {
			t.Errorf("step %+v", s)
		}
		if s.Kind == StepUnknown {
			rise = &l.Steps[i]
		}
	}
	if rise == nil || !rise.From.Equal(day("2025-07-01")) || !rise.Gross.Equal(decimal.NewFromInt(1080)) {
		t.Fatalf("rise %+v", rise)
	}
	if _, ok := f.tasks.open(a)[stepTaskKey(*rise)]; !ok {
		t.Errorf("rise to-do missing: %v", f.tasks.open(a))
	}
	// Confirming it as a §560 change keeps the net rent and closes the to-do.
	if _, err := f.svc.SetLeaseStatus(ctx, b, l.ID, ActionConfirm); err != nil {
		t.Fatal(err)
	}
	for _, s := range l.Steps {
		if s.Kind == StepStart {
			if _, err := f.svc.UpdateStep(ctx, b, s.ID, StepInput{From: s.From, Net: dp("850"), Kind: StepStart}); err != nil {
				t.Fatal(err)
			}
		}
	}
	st, err := f.svc.UpdateStep(ctx, a, rise.ID, StepInput{From: rise.From, Kind: Step560})
	if err != nil || st.Status != StepConfirmed || st.Net == nil || !st.Net.Equal(decimal.NewFromInt(850)) {
		t.Fatalf("560 step %+v %v", st, err)
	}
	if _, ok := f.tasks.open(a)[stepTaskKey(*rise)]; ok {
		t.Error("rise to-do still open")
	}
	// A second run proposes nothing again; a dismissed proposal stays dismissed.
	if res := f.check(t, a); res.ProposedLeases != 0 || res.ProposedSteps != 0 {
		t.Errorf("second run %+v", res)
	}
	if err := f.svc.DeleteLease(ctx, a, l.ID); err != nil {
		t.Fatal(err)
	}
	if res := f.check(t, a); res.ProposedLeases != 0 {
		t.Errorf("dismissed tenancy proposed again: %+v", res)
	}
	if o = f.overview(t, a); len(o.Leases) != 0 {
		t.Errorf("dismissed tenancy listed: %+v", o.Leases)
	}
}

func TestCheckKeepsPrivateBookingsPrivate(t *testing.T) {
	f := newFixture(t, at("2025-11-25"))
	a, b := f.hh.A, f.hh.B
	const iban = "DE02120300000000202051"
	rentBookings(f, a, iban, false, day("2025-03-01"), 9, func(int) string { return "900" })
	f.check(t, a)
	o := f.overview(t, a)
	if len(o.Leases) != 1 || o.Leases[0].Visibility != scope.Private || o.Leases[0].Source != SourceBookings {
		t.Fatalf("bank proposal %+v", o.Leases)
	}
	if o = f.overview(t, b); len(o.Leases) != 0 || len(o.Unmatched) != 0 {
		t.Errorf("the spouse sees a tenancy from A's private account: %+v", o)
	}
	// A shared tenancy never takes the IBAN of a private series.
	f2 := newFixture(t, at("2025-11-25"))
	mustLease(t, f2, f2.hh.A, LeaseInput{Title: "Wohnung", Landlord: "Muster Immobilien"})
	rentBookings(f2, f2.hh.A, iban, false, day("2025-03-01"), 9, func(int) string { return "900" })
	f2.check(t, f2.hh.A)
	for _, l := range f2.overview(t, f2.hh.A).Leases {
		if l.Visibility == scope.Household && l.LandlordIBAN != "" {
			t.Errorf("private IBAN in a shared tenancy: %+v", l.Lease)
		}
	}
}

func TestStatementsFromDocuments(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, at("2025-10-01"))
	a, b := f.hh.A, f.hh.B
	l := mustLease(t, f, a, LeaseInput{Title: "Wohnung", AreaM2: dp("70"), StartRent: dp("800"), StartOn: dayPtr(day("2022-01-01"))})
	doc := f.document(t, a, scope.Private)
	f.statements.by[a.UserID] = []SourceStatement{{DocumentID: doc, Title: "Betriebskostenabrechnung 2024", Text: sampleStatement,
		PeriodFrom: dayPtr(day("2024-01-01")), PeriodTo: dayPtr(day("2024-12-31")), ReceivedOn: dayPtr(day("2025-09-15")),
		Balance: dp("234")}}
	if res := f.check(t, a); res.Statements != 1 {
		t.Fatalf("run %+v", res)
	}
	o := f.overview(t, a)
	if len(o.Statements) != 1 {
		t.Fatalf("statements %+v", o.Statements)
	}
	sv := o.Statements[0]
	if sv.Visibility != scope.Private || sv.LeaseID == nil || *sv.LeaseID != l.ID || sv.HeatingMode != HeatFlat ||
		!sv.Check.HeatCut.Equal(decimal.NewFromInt(210)) {
		t.Fatalf("statement %+v check %+v", sv.Statement, sv.Check)
	}
	key := tasksport.FollowDocumentPrefix + "rent.heat:" + doc.String()
	task, ok := f.tasks.open(a)[key]
	if !ok || task.Due == nil || !task.Due.Equal(day("2026-09-15")) || task.SourceKind != "document" || task.Visibility != scope.Private {
		t.Fatalf("heat to-do %+v (%v)", task, f.tasks.open(a))
	}
	if o = f.overview(t, b); len(o.Statements) != 0 {
		t.Error("the spouse sees a private statement")
	}
	lt, err := f.svc.StatementLetter(ctx, a, sv.ID)
	if err != nil || !strings.Contains(lt.Body, "15 Prozent") {
		t.Errorf("letter %v", err)
	}
	// The person says heating was billed by consumption: kept by the next read, to-do closed.
	in := StatementInput{LeaseID: sv.LeaseID, Title: sv.Title, PeriodFrom: sv.PeriodFrom, PeriodTo: sv.PeriodTo, ReceivedOn: sv.ReceivedOn,
		HeatingMode: HeatConsumption}
	if _, err := f.svc.UpdateStatement(ctx, a, sv.ID, in); err != nil {
		t.Fatal(err)
	}
	f.check(t, a)
	if _, ok := f.tasks.open(a)[key]; ok {
		t.Error("heat to-do still open")
	}
	if o = f.overview(t, a); o.Statements[0].HeatingMode != HeatConsumption {
		t.Errorf("manual heating mode overwritten: %s", o.Statements[0].HeatingMode)
	}
	// Sharing the document shares the statement (documents.Derived); deleting it removes it.
	err = f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE documents SET visibility = 'household' WHERE id = $1`, doc); err != nil {
			return err
		}
		return DocumentDerived{}.SetSubjectVisibility(ctx, tx, "document", doc, scope.Household)
	})
	if err != nil {
		t.Fatal(err)
	}
	if o = f.overview(t, b); len(o.Statements) != 1 {
		t.Error("shared statement not visible to the spouse")
	}
	err = f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		return DocumentDerived{}.DeleteSubject(ctx, tx, "document", doc)
	})
	if err != nil {
		t.Fatal(err)
	}
	if o = f.overview(t, a); len(o.Statements) != 0 {
		t.Error("statement survives its document")
	}
	// A manual statement.
	sv2, err := f.svc.CreateStatement(ctx, b, StatementInput{LeaseID: &l.ID, Title: "BK 2023",
		Lines: []CostLine{{Label: "Grundsteuer", Amount: decimal.NewFromInt(500)}}})
	if err != nil || sv2.Lines[0].Cat != CatGrundsteuer || sv2.Visibility != scope.Household {
		t.Fatalf("manual %+v %v", sv2.Statement, err)
	}
	if err := f.svc.DeleteStatement(ctx, a, sv2.ID); !errors.Is(err, ErrForbidden) {
		t.Errorf("A deletes B's statement: %v", err)
	}
	if err := f.svc.DeleteStatement(ctx, b, sv2.ID); err != nil {
		t.Fatal(err)
	}
}

func TestMPBTask(t *testing.T) {
	f := newFixture(t, at("2025-01-10"))
	a := f.hh.A
	l := mustLease(t, f, a, LeaseInput{Title: "Wohnung", AreaM2: dp("60"), StartOn: dayPtr(day("2023-04-01")), StartRef: dp("10"),
		StartRent: dp("750")})
	if !l.MPB.Over {
		t.Fatalf("mpb %+v", l.MPB)
	}
	f.check(t, a)
	task, ok := f.tasks.open(a)[mpbKey(l.Lease)]
	if !ok || !task.Due.Equal(day("2025-09-30")) {
		t.Fatalf("mpb to-do %+v", task)
	}
	lt, err := f.svc.RuegeLetter(context.Background(), a, l.ID)
	if err != nil || !strings.Contains(lt.Body, "90,00 €") {
		t.Errorf("Rüge %v", err)
	}
	in := LeaseInput{Title: "Wohnung", AreaM2: dp("60"), StartOn: dayPtr(day("2023-04-01")), StartRef: dp("10"), PrevRent: dp("800")}
	if _, err := f.svc.UpdateLease(context.Background(), a, l.ID, in); err != nil {
		t.Fatal(err)
	}
	f.check(t, a)
	if _, ok := f.tasks.open(a)[mpbKey(l.Lease)]; ok {
		t.Error("mpb to-do stays open below the cap")
	}
}

func TestEventHandler(t *testing.T) {
	f := newFixture(t, at("2025-10-01"))
	h := &EventHandler{db: f.db, ins: f.jobs, now: f.clock.Now}
	ctx := context.Background()
	a := f.hh.A
	ev := func(kind, origin string, vis scope.Visibility) {
		t.Helper()
		if err := h.HandleEvent(ctx, eventOf(kind, origin, vis, a)); err != nil {
			t.Fatal(err)
		}
	}
	ev("finance.transaction_imported", "ingest", scope.Private)
	ev("document.created", "ingest", scope.Private)
	ev(KindUpdated, "ingest", scope.Household) // the run's own event: nothing
	if n := len(f.jobs.checks()); n != 1 {
		t.Fatalf("queued %d", n)
	}
	ev(KindUpdated, "user", scope.Household) // a person's edit: both members' runs
	if n := len(f.jobs.checks()); n != 3 {
		t.Errorf("queued %d after a shared edit", n)
	}
}

func TestHTTP(t *testing.T) {
	f := newFixture(t, at("2025-11-25"))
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
	a, b := f.hh.A, f.hh.B
	rec := do(a, "POST", "/api/rent/leases", `{"title":"Wohnung","area_m2":"70","start_on":"2022-03-01","start_rent":"800",
		"mietspiegel":{"edition":"Berliner Mietspiegel 2026","field":"H4","mid":"13.50"}}`)
	if rec.Code != 201 || !strings.Contains(rec.Body.String(), `"is_shared":true`) {
		t.Fatalf("create %d %s", rec.Code, rec.Body)
	}
	id := between(rec.Body.String(), `"id":"`, `"`)
	rec = do(b, "POST", "/api/rent/leases/"+id+"/requests", `{"kind":"558","received_on":"2025-11-20","requested_rent":"960"}`)
	if rec.Code != 201 || !strings.Contains(rec.Body.String(), `"allowed":"920.00"`) || !strings.Contains(rec.Body.String(), `"reply_by":"2026-01-31"`) {
		t.Fatalf("request %d %s", rec.Code, rec.Body)
	}
	reqID := between(rec.Body.String(), `"id":"`, `"`)
	if rec = do(a, "GET", "/api/rent/requests/"+reqID+"/letter?kind=reject", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), "Kappungsgrenze") {
		t.Errorf("letter %d %s", rec.Code, rec.Body)
	}
	if rec = do(a, "GET", "/api/rent/requests/"+reqID+"/letter?kind=bogus", ""); rec.Code != 400 {
		t.Errorf("bad letter kind %d", rec.Code)
	}
	if rec = do(b, "GET", "/api/rent", ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"over_cap"`) {
		t.Errorf("overview %d %s", rec.Code, rec.Body)
	}
	if rec = do(b, "DELETE", "/api/rent/leases/"+id, ""); rec.Code != 403 {
		t.Errorf("spouse delete %d", rec.Code)
	}
	if rec = do(a, "GET", "/api/rent/leases/"+id+"/letter", ""); rec.Code != 400 {
		t.Errorf("Rüge without excess %d %s", rec.Code, rec.Body)
	}
	if rec = do(a, "POST", "/api/rent/statements", `{"title":"BK","lines":[{"cat":"grundsteuer","label":"Grundsteuer","amount":"x"}]}`); rec.Code != 400 {
		t.Errorf("bad amount %d", rec.Code)
	}
	if rec = do(a, "POST", "/api/rent/check", ""); rec.Code != 202 {
		t.Errorf("check %d", rec.Code)
	}
	if rec = do(a, "PUT", "/api/rent/steps/"+uuid.NewString(), `{"from":"2025-01-01","kind":"558","net":"900"}`); rec.Code != 404 {
		t.Errorf("unknown step %d", rec.Code)
	}
}

func between(s, from, to string) string {
	i := strings.Index(s, from)
	if i < 0 {
		return ""
	}
	s = s[i+len(from):]
	return s[:strings.Index(s, to)]
}

// Both spouses' first runs start together (rent.periodic queues one rent.check per member): they
// must not each propose the same shared tenancy, its steps and a «rent went up» to-do.
func TestCheckConcurrentSpousesProposeOnce(t *testing.T) {
	f := newFixture(t, at("2025-11-25"))
	a, b := f.hh.A, f.hh.B
	const iban = "DE89370400440532013000"
	f.contracts.by[a.UserID] = []RentContract{{ID: uuid.New(), Name: "Miete Musterstraße", Merchant: "Muster Immobilien",
		Shared: true, Amount: decimal.NewFromInt(1000), Start: dayPtr(day("2024-01-01"))}}
	f.contracts.by[b.UserID] = f.contracts.by[a.UserID]
	rentBookings(f, a, iban, true, day("2024-01-01"), 23, func(i int) string {
		if i >= 18 {
			return "1080"
		}
		return "1000"
	}, b)
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, sc := range []scope.Scope{a, b} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = f.svc.Check(context.Background(), sc)
		}()
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		t.Fatal(err)
	}
	o := f.overview(t, a)
	if len(o.Leases) != 1 || len(o.Leases[0].Steps) != 2 {
		t.Fatalf("leases %d, want 1 with 2 steps", len(o.Leases))
	}
	if n := len(f.tasks.open(a)) + len(f.tasks.open(b)); n != 1 {
		t.Errorf("rise to-dos: A %v B %v", f.tasks.open(a), f.tasks.open(b))
	}
}
