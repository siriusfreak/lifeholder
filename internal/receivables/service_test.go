package receivables

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/internal/receivables/port"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// TestLoanClosesOnInflow is the acceptance case: a loan of 300 € to a friend, recorded from the
// outgoing booking, closes by itself when 300 € come back from her IBAN; the settlement is linked
// (settles), published, attached to the finance story, and the spouse sees none of it.
func TestLoanClosesOnInflow(t *testing.T) {
	f := newFixture(t, at("2026-10-02"))
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	anna := "DE44500105175407324931"
	out := f.bookings.add(a, finport.Booking{BookingDate: day("2026-10-01"), Amount: dec("-300"), Name: "Anna Schäfer",
		CounterpartyIBAN: anna, Purpose: "Leihe"})
	exp := day("2026-11-30")
	r, err := f.svc.Create(ctx, a, Input{Kind: port.KindLoanToPerson, OriginTx: &out.ID, ExpectedBy: &exp})
	if err != nil {
		t.Fatal(err)
	}
	if r.Counterparty != "Anna Schäfer" || r.CounterpartyIBAN != anna || r.Amount == nil || !r.Amount.Equal(dec("300")) ||
		r.OriginOn.Format(time.DateOnly) != "2026-10-01" || r.Visibility != scope.Private || r.OriginTx() != out.ID ||
		r.ClaimDeadline.Format(time.DateOnly) != "2029-12-31" {
		t.Fatalf("created %+v", r)
	}
	if f.jobs.checks() == 0 {
		t.Error("no run queued")
	}
	f.check(t, a)
	if got, _ := f.svc.Get(ctx, a, r.ID); got.Status != StatusOpen {
		t.Fatalf("status before the money %s", got.Status)
	}

	f.clock.Set(at("2026-10-20"))
	back := f.bookings.add(a, finport.Booking{BookingDate: day("2026-10-19"), Amount: dec("300"), Name: "ANNA SCHAEFER",
		CounterpartyIBAN: anna, Purpose: "zurück, danke"})
	res := f.check(t, a)
	got, err := f.svc.Get(ctx, a, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	settling := got.Settling()
	if res.Settled != 1 || got.Status != StatusPaid || got.PaidOn.Format(time.DateOnly) != "2026-10-19" ||
		len(settling) != 1 || settling[0].TransactionID != back.ID || !settling[0].Seen || settling[0].Manual {
		t.Fatalf("after the inflow %+v (%+v)", got, res)
	}
	if !slices.Contains(f.events(t, a), KindSettled) {
		t.Errorf("events %v", f.events(t, a))
	}
	if len(f.stories.attached) != 1 || f.stories.attached[0] != out.ID.String()+">"+back.ID.String()+":returned_to" {
		t.Errorf("story %v", f.stories.attached)
	}
	// Idempotent: a second run changes nothing and attaches nothing again.
	if res := f.check(t, a); res.Settled != 0 || len(f.stories.attached) != 1 {
		t.Errorf("rerun %+v %v", res, f.stories.attached)
	}
	// The spouse sees neither the receivable nor its counts nor its events.
	l, err := f.svc.List(ctx, b, ListFilter{Status: GroupAll})
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Items) != 0 || l.Summary.Expected != 0 || len(f.events(t, b)) != 0 {
		t.Errorf("spouse sees %+v %v", l, f.events(t, b))
	}
	if _, err := f.svc.Get(ctx, b, r.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse get: %v", err)
	}
	if rs, _ := f.svc.OpenReceivables(ctx, b); len(rs) != 0 {
		t.Errorf("spouse port %v", rs)
	}
	// Unsettle hands it back to the matching, which finds the credit again.
	if got, err = f.svc.Unsettle(ctx, a, r.ID); err != nil || got.Status != StatusOpen {
		t.Fatalf("unsettle %v %+v", err, got)
	}
	f.check(t, a)
	if got, _ = f.svc.Get(ctx, a, r.ID); got.Status != StatusPaid {
		t.Errorf("rematched %s", got.Status)
	}
}

// TestKautionSixMonthsAfterMoveOut: the Kaution is proposed from the first large transfer to the
// landlord's IBAN, takes the move-out from the rent contract, is expected six months later and opens
// its to-do the day after that — not before. A joint account's Kaution is household.
func TestKautionSixMonthsAfterMoveOut(t *testing.T) {
	f := newFixture(t, at("2026-05-01"))
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	kaution := f.bookings.add(a, finport.Booking{BookingDate: day("2024-01-10"), Amount: dec("-2700"),
		Name: "Hausverwaltung Schmidt", CounterpartyIBAN: landlordIBAN, Shared: true}, b)
	for _, rb := range rentBookings(a.UserID, day("2024-02-01"), 26, "900") {
		rb.ID, rb.Shared = uuid.Nil, true
		f.bookings.add(a, rb, b)
	}
	contract := RentContract{ID: uuid.New(), Name: "Wohnung", Merchant: "Hausverwaltung Schmidt", Shared: true,
		Ends: dayp("2026-03-31")}
	f.contracts.list = []RentContract{contract}
	if res := f.check(t, a); res.Proposed != 1 || res.Dated != 1 {
		t.Fatalf("run %+v", res)
	}
	l, err := f.svc.List(ctx, a, ListFilter{})
	if err != nil || len(l.Items) != 1 {
		t.Fatalf("list %v %+v", err, l)
	}
	k := l.Items[0]
	if k.Kind != port.KindDeposit || k.Status != StatusProposed || k.Visibility != scope.Household ||
		!k.Amount.Equal(dec("2700")) || k.OriginTx() != kaution.ID || k.EventOn.Format(time.DateOnly) != "2026-03-31" ||
		k.ExpectedBy.Format(time.DateOnly) != "2026-09-30" || k.ClaimDeadline.Format(time.DateOnly) != "2029-12-31" ||
		k.ContractID == nil || *k.ContractID != contract.ID || l.Summary.Proposed != 1 {
		t.Fatalf("kaution %+v", k)
	}
	// The spouse sees the joint Kaution but cannot change it.
	lb, _ := f.svc.List(ctx, b, ListFilter{})
	if len(lb.Items) != 1 {
		t.Fatalf("spouse list %+v", lb)
	}
	if _, err := f.svc.SetStatus(ctx, b, k.ID, ActionConfirm, nil); !errors.Is(err, ErrForbidden) {
		t.Errorf("spouse confirm: %v", err)
	}
	if _, err := f.svc.SetStatus(ctx, a, k.ID, ActionConfirm, nil); err != nil {
		t.Fatal(err)
	}
	f.clock.Set(at("2026-09-30"))
	f.check(t, a)
	if len(f.tasks.open(a)) != 0 {
		t.Fatalf("to-do before six months %v", f.tasks.open(a))
	}
	f.clock.Set(at("2026-10-01"))
	f.check(t, a)
	open := f.tasks.open(a)
	key := "receivables.overdue:" + k.ID.String() + ":1"
	task, ok := open[key]
	if len(open) != 1 || !ok || !strings.Contains(task.Title, "Kaution") || !strings.Contains(task.Notes, "§548 BGB") ||
		task.Visibility != scope.Household || task.Due == nil || task.Due.Format(time.DateOnly) != "2026-10-01" {
		t.Fatalf("to-do %v", open)
	}
	// The Kaution comes back (less a deduction the owner accepts): the to-do closes.
	f.clock.Set(at("2026-10-20"))
	f.bookings.add(a, finport.Booking{BookingDate: day("2026-10-15"), Amount: dec("2500"), Name: "Hausverwaltung Schmidt",
		CounterpartyIBAN: landlordIBAN, Purpose: "Kautionsabrechnung", Shared: true}, b)
	f.check(t, a)
	got, _ := f.svc.Get(ctx, a, k.ID)
	if got.Status != StatusOpen || !got.Received.Equal(dec("2500")) || got.Outstanding().String() != "200" {
		t.Fatalf("partial %+v", got)
	}
	if _, err := f.svc.SetStatus(ctx, a, k.ID, ActionWriteOff, nil); err != nil {
		t.Fatal(err)
	}
	if len(f.tasks.open(a)) != 0 {
		t.Errorf("to-do still open %v", f.tasks.open(a))
	}
	// Dismissing the proposal of another Kaution keeps it from coming back.
	if err := f.svc.Delete(ctx, a, k.ID); err != nil {
		t.Fatal(err)
	}
	f.check(t, a)
	if l, _ := f.svc.List(ctx, a, ListFilter{Status: GroupAll}); len(l.Items) != 0 {
		t.Errorf("dismissed Kaution back: %+v", l.Items)
	}
}

// TestTripProposalAndClaimDeadline: a train trip in the calendar proposes «delayed?» the day after,
// with a to-do that carries the Fahrgastrechte deadline; confirming it turns it into the claim to-do,
// claiming closes that one.
func TestTripProposalAndClaimDeadline(t *testing.T) {
	f := newFixture(t, at("2026-11-19"))
	ctx := context.Background()
	a := f.hh.A
	f.cal.by[a.UserID] = []CalendarEvent{{Ref: "evt1", Summary: "ICE 1234 Berlin Hbf → München Hbf", Day: day("2026-11-19")},
		{Ref: "evt2", Summary: "Zahnarzt", Day: day("2026-11-18")}, {Ref: "old", Summary: "ICE 9 Köln", Day: day("2026-10-01")}}
	if res := f.check(t, a); res.Proposed != 0 {
		t.Fatalf("proposed on the trip's day %+v", res)
	}
	f.clock.Set(at("2026-11-20"))
	if res := f.check(t, a); res.Proposed != 1 {
		t.Fatalf("run %+v", res)
	}
	l, _ := f.svc.List(ctx, a, ListFilter{})
	if len(l.Items) != 1 {
		t.Fatalf("list %+v", l.Items)
	}
	r := l.Items[0]
	if r.Kind != port.KindRailComp || r.Status != StatusProposed || r.ClaimDeadline.Format(time.DateOnly) != "2027-02-19" ||
		r.Visibility != scope.Private {
		t.Fatalf("proposal %+v", r)
	}
	trip := f.tasks.open(a)["receivables.trip:"+r.ID.String()]
	if trip.Due == nil || trip.Due.Format(time.DateOnly) != "2027-02-19" || !strings.Contains(trip.Title, "19.02.2027") {
		t.Fatalf("trip to-do %+v", f.tasks.open(a))
	}
	if _, err := f.svc.SetStatus(ctx, a, r.ID, ActionConfirm, nil); err != nil {
		t.Fatal(err)
	}
	f.check(t, a)
	open := f.tasks.open(a)
	claim, ok := open["receivables.claim:"+r.ID.String()]
	if len(open) != 1 || !ok || claim.Due.Format(time.DateOnly) != "2027-02-19" || !strings.Contains(claim.Notes, "Fahrgastrechte") {
		t.Fatalf("claim to-do %v", open)
	}
	if _, err := f.svc.SetStatus(ctx, a, r.ID, ActionClaim, nil); err != nil {
		t.Fatal(err)
	}
	if len(f.tasks.open(a)) != 0 {
		t.Errorf("claim to-do still open %v", f.tasks.open(a))
	}
	// The compensation arrives without an amount known: the DB's wording and name settle it.
	f.bookings.add(a, finport.Booking{BookingDate: day("2026-12-10"), Amount: dec("21.40"), Name: "DB Fernverkehr AG",
		Purpose: "Fahrgastrechte Entschaedigung"})
	f.clock.Set(at("2026-12-11"))
	f.check(t, a)
	if got, _ := f.svc.Get(ctx, a, r.ID); got.Status != StatusPaid || !got.Received.Equal(dec("21.40")) {
		t.Errorf("paid %+v", got)
	}
}

// TestManualSettleAndProposer: the owner settles by picking a credit (kept by the run); another
// module proposes a bonus once per key.
func TestManualSettleAndProposer(t *testing.T) {
	f := newFixture(t, at("2026-10-01"))
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	amt := dec("500")
	r, err := f.svc.Create(ctx, a, Input{Kind: port.KindInsurancePayout, Counterparty: "Allianz", Amount: &amt, Shared: true})
	if err != nil {
		t.Fatal(err)
	}
	c := f.bookings.add(a, finport.Booking{BookingDate: day("2026-10-05"), Amount: dec("450"), Name: "Allianz Versicherungs-AG",
		Purpose: "Schaden 123", Shared: true}, b)
	f.check(t, a)
	if got, _ := f.svc.Get(ctx, a, r.ID); got.Status != StatusOpen {
		t.Fatalf("450 of 500 settled automatically: %s", got.Status)
	}
	cs, err := f.svc.Candidates(ctx, a, r.ID)
	if err != nil || len(cs) != 1 || cs[0].Booking.ID != c.ID {
		t.Fatalf("candidates %v %+v", err, cs)
	}
	if _, err := f.svc.Candidates(ctx, b, r.ID); !errors.Is(err, ErrForbidden) {
		t.Errorf("spouse candidates %v", err)
	}
	got, err := f.svc.Settle(ctx, a, r.ID, []uuid.UUID{c.ID})
	if err != nil || got.Status != StatusPaid || !got.SettleManual || !got.Received.Equal(dec("450")) {
		t.Fatalf("settle %v %+v", err, got)
	}
	f.check(t, a)
	if got, _ = f.svc.Get(ctx, a, r.ID); got.Status != StatusPaid || len(got.Settling()) != 1 || !got.Settling()[0].Manual {
		t.Errorf("run undid the manual settlement %+v", got)
	}
	// Shared receivable and shared credit: the spouse sees the link too.
	if gb, _ := f.svc.Get(ctx, b, r.ID); len(gb.Settling()) != 1 {
		t.Errorf("spouse links %+v", gb.Links)
	}
	// Unsharing makes the link private.
	in := Input{Kind: got.Kind, Counterparty: got.Counterparty, Amount: got.Amount}
	if _, err := f.svc.Update(ctx, a, r.ID, in); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Get(ctx, b, r.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("unshared still visible: %v", err)
	}
	var vis string
	_ = f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT visibility FROM evidence_links WHERE from_id = $1 AND role = 'settles'`, r.ID).Scan(&vis)
	})
	if vis != "private" {
		t.Errorf("link visibility %q", vis)
	}

	bonus := dec("100")
	id, created, err := f.svc.ProposeReceivable(ctx, a, port.NewReceivable{Kind: port.KindBonus, Title: "Neukundenbonus",
		Counterparty: "Check24", Amount: &bonus, SourceKind: "subscription", SourceKey: "promo:x"})
	if err != nil || !created {
		t.Fatal(err, created)
	}
	if id2, created, err := f.svc.ProposeReceivable(ctx, a, port.NewReceivable{Kind: port.KindBonus, SourceKey: "promo:x"}); err != nil ||
		created || id2 != id {
		t.Errorf("second proposal %v %v", created, err)
	}
	rs, err := f.svc.OpenReceivables(ctx, a)
	if err != nil || len(rs) != 0 {
		t.Errorf("a proposal is not expected money yet: %+v", rs)
	}
	if _, err := f.svc.SetStatus(ctx, a, id, ActionConfirm, nil); err != nil {
		t.Fatal(err)
	}
	if rs, _ = f.svc.OpenReceivables(ctx, a); len(rs) != 1 || !rs[0].Outstanding.Equal(bonus) {
		t.Errorf("open %+v", rs)
	}
}

func TestValidation(t *testing.T) {
	f := newFixture(t, at("2026-10-01"))
	ctx := context.Background()
	a := f.hh.A
	neg := dec("-1")
	other := uuid.New()
	for name, in := range map[string]Input{
		"kind":   {Kind: "return_refund"},
		"amount": {Kind: port.KindOther, Amount: &neg},
		"iban":   {Kind: port.KindOther, CounterpartyIBAN: "not an iban"},
		"origin": {Kind: port.KindOther, OriginTx: &other},
		"dates":  {Kind: port.KindOther, OriginOn: dayp("2026-10-01"), ExpectedBy: dayp("2026-09-01")},
	} {
		if _, err := f.svc.Create(ctx, a, in); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	r, err := f.svc.Create(ctx, a, Input{Kind: port.KindOther, Title: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SetStatus(ctx, a, r.ID, ActionConfirm, nil); !errors.Is(err, ErrInvalid) {
		t.Errorf("confirm an open one: %v", err)
	}
	if err := f.svc.Delete(ctx, f.hh.B, r.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse delete: %v", err)
	}
	if err := f.svc.Delete(ctx, a, r.ID); err != nil {
		t.Fatal(err)
	}
}

func TestIsolation(t *testing.T) {
	d := dbtest.New(t)
	dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
		var id uuid.UUID
		err := tx.QueryRow(ctx, `INSERT INTO receivables (owner_id, household_id, visibility, kind, title)
			VALUES ($1, $2, $3, 'loan_to_person', 'x') RETURNING id`, s.UserID, s.HouseholdID, string(v)).Scan(&id)
		return id, err
	}, func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
		var n int
		err := tx.QueryRow(ctx, `SELECT count(*) FROM receivables WHERE id = $1`, id).Scan(&n)
		return n == 1, err
	})
}

func TestHTTP(t *testing.T) {
	f := newFixture(t, at("2026-10-01"))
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
	rec := do(a, "POST", "/api/receivables", `{"kind":"flight_comp","title":"EW 123 BER-PMI","counterparty":"Eurowings",
		"amount":"400","origin_on":"2026-08-01"}`)
	if rec.Code != 201 || !strings.Contains(rec.Body.String(), `"claim_deadline":"2029-12-31"`) {
		t.Fatalf("create %d %s", rec.Code, rec.Body)
	}
	if rec := do(a, "GET", "/api/receivables?status=active", ""); rec.Code != 200 ||
		!strings.Contains(rec.Body.String(), `"outstanding":"400.00"`) {
		t.Fatalf("list %d %s", rec.Code, rec.Body)
	}
	if rec := do(b, "GET", "/api/receivables", ""); rec.Code != 200 || strings.Contains(rec.Body.String(), "Eurowings") ||
		!strings.Contains(rec.Body.String(), `"expected":0`) {
		t.Fatalf("spouse list %d %s", rec.Code, rec.Body)
	}
	if rec := do(a, "GET", "/api/receivables?scope=nope", ""); rec.Code != 400 {
		t.Errorf("bad scope %d", rec.Code)
	}
	if rec := do(a, "POST", "/api/receivables/check", ""); rec.Code != 202 {
		t.Errorf("check %d", rec.Code)
	}
	if rec := do(a, "GET", "/api/receivables/origin-candidates", ""); rec.Code != 200 {
		t.Errorf("origins %d", rec.Code)
	}
}

// A credit a shared subscription's participant paid their share with (subscriptions' pool payment,
// evidence_links subscription_pool → transaction) never settles a receivable: the friend's Spotify
// share is not the loan she owes.
func TestPoolCreditIsTaken(t *testing.T) {
	f := newFixture(t, at("2026-10-02"))
	ctx := context.Background()
	a := f.hh.A
	anna := "DE44500105175407324931"
	out := f.bookings.add(a, finport.Booking{BookingDate: day("2026-10-01"), Amount: dec("-9"), Name: "Anna Schäfer",
		CounterpartyIBAN: anna, Purpose: "Leihe"})
	r, err := f.svc.Create(ctx, a, Input{Kind: port.KindLoanToPerson, OriginTx: &out.ID})
	if err != nil {
		t.Fatal(err)
	}
	back := f.bookings.add(a, finport.Booking{BookingDate: day("2026-10-05"), Amount: dec("9"), Name: "ANNA SCHAEFER",
		CounterpartyIBAN: anna, Purpose: "Spotify"})
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO evidence_links (owner_id, household_id, from_kind, from_id, to_kind, to_id, role)
			VALUES ($1, $2, 'subscription_pool', gen_random_uuid(), 'transaction', $3, 'settles')`, a.UserID, a.HouseholdID, back.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	f.check(t, a)
	if got, _ := f.svc.Get(ctx, a, r.ID); got.Status != StatusOpen || len(got.Settling()) != 0 {
		t.Fatalf("settled by a pool credit: %+v", got)
	}
}
