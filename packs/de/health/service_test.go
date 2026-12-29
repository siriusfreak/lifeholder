package health

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func at(day string) time.Time { return mustDay(day).Add(9 * time.Hour) }

// TestZusatzRiseCreatesOneTask is the acceptance fixture: a payslip with a rate change produces
// exactly one to-do with the € figure, however often the check runs.
func TestZusatzRiseCreatesOneTask(t *testing.T) {
	f := newFixture(t, at("2026-01-28"))
	ctx := context.Background()
	a := f.hh.A
	f.kv.by[a.UserID] = []payport.KVContribution{slip(month(2025, 11), "2.9"), slip(month(2025, 12), "2.9"),
		slip(month(2026, 1), "3.3")}
	for range 3 {
		if _, err := f.svc.Check(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	tasks := f.tasks.of(a)
	if len(tasks) != 1 {
		t.Fatalf("tasks %v", tasks)
	}
	task, ok := tasks["health.zusatz:2026:3.30"]
	if !ok || !strings.Contains(task.Notes, "140 €") || task.Due == nil || task.Visibility != scope.Private {
		t.Fatalf("task %+v", task)
	}
	// The spouse has no payslips here and gets nothing; the watch can be switched off.
	if len(f.tasks.of(f.hh.B)) != 0 {
		t.Error("spouse got a to-do")
	}
	o, err := f.svc.Overview(ctx, a, 2026)
	if err != nil {
		t.Fatal(err)
	}
	if o.Zusatz.Current == nil || !o.Zusatz.Rose || len(o.Zusatz.Months) != 3 || o.Profile.Saved {
		t.Errorf("overview %+v", o.Zusatz)
	}
}

func TestZusatzWatchOff(t *testing.T) {
	f := newFixture(t, at("2026-01-28"))
	ctx := context.Background()
	a := f.hh.A
	p := DefaultProfile()
	p.WatchZusatz = false
	if _, err := f.svc.SaveProfile(ctx, a, p); err != nil {
		t.Fatal(err)
	}
	f.kv.by[a.UserID] = []payport.KVContribution{slip(month(2025, 12), "2.9"), slip(month(2026, 1), "3.3")}
	if _, err := f.svc.Check(ctx, a); err != nil {
		t.Fatal(err)
	}
	if len(f.tasks.of(a)) != 0 {
		t.Errorf("watch off: %v", f.tasks.of(a))
	}
}

// TestBonusFromCalendarAndPayout: the checklist fills from calendar fixtures, the February to-do
// asks to hand it in, the payout is matched and published, and the Bonusheft to-do follows dentist
// visits.
func TestBonusFromCalendarAndPayout(t *testing.T) {
	f := newFixture(t, at("2025-12-01"))
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	if _, err := f.svc.SaveProfile(ctx, a, Profile{InsurerName: "Nordlicht Krankenkasse", BonusProgramme: true,
		WatchZusatz: true, BonusDeadlineMonth: 3, BonusDeadlineDay: 31, Bonusheft: true}); err != nil {
		t.Fatal(err)
	}
	if len(f.jobs.checks()) == 0 {
		t.Error("saving the profile queued no check")
	}
	f.cal.by[a.UserID] = []CalendarEvent{
		{Ref: "ev1", Summary: "Zahnarzt Kontrolle", Day: mustDay("2025-03-10")},
		{Ref: "ev2", Summary: "Grippeimpfung", Day: mustDay("2025-10-20")},
		{Ref: "ev3", Summary: "Check-up Hausarzt", Day: mustDay("2025-11-05")},
		{Ref: "ev4", Summary: "Team lunch", Day: mustDay("2025-11-06")},
		{Ref: "ev5", Summary: "Zahnreinigung", Day: mustDay("2025-12-20")}, // in the future: not yet
	}
	res, err := f.svc.Check(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	if res.Proposed != 3 {
		t.Fatalf("proposed %d", res.Proposed)
	}
	if res, _ = f.svc.Check(ctx, a); res.Proposed != 0 {
		t.Errorf("proposed again: %d", res.Proposed)
	}
	o, err := f.svc.Overview(ctx, a, 2025)
	if err != nil {
		t.Fatal(err)
	}
	kinds := []Kind{}
	for _, e := range o.Entries {
		kinds = append(kinds, e.Kind)
		if e.Status != StatusProposed || e.Source != SourceCalendar {
			t.Errorf("entry %+v", e)
		}
	}
	if !slices.Equal(kinds, []Kind{KindDentist, KindVaccination, KindCheckup}) || o.DentistOn == nil {
		t.Fatalf("kinds %v dentist %v", kinds, o.DentistOn)
	}
	// The dentist visit is on record, so no Bonusheft to-do in December.
	if _, ok := f.tasks.of(a)["health.bonusheft:2025"]; ok {
		t.Error("bonusheft to-do despite a dentist visit")
	}
	// Dismissing a proposal keeps it from coming back; a calendar entry is dismissed, not deleted.
	vacc := o.Entries[1]
	if err := f.svc.DeleteEntry(ctx, a, vacc.ID); err != nil {
		t.Fatal(err)
	}
	if res, _ = f.svc.Check(ctx, a); res.Proposed != 0 {
		t.Errorf("dismissed proposal came back")
	}
	// A manual entry.
	if _, err := f.svc.AddEntry(ctx, a, EntryInput{Kind: KindSports, DoneOn: mustDay("2025-06-01"), Title: "Sportverein"}); err != nil {
		t.Fatal(err)
	}

	// February: the hand-in to-do.
	f.clock.Set(at("2026-02-02"))
	if _, err := f.svc.Check(ctx, a); err != nil {
		t.Fatal(err)
	}
	submit, ok := f.tasks.of(a)["health.bonus_submit:2025"]
	if !ok || submit.Due == nil || !submit.Due.Equal(mustDay("2026-03-31")) || !strings.Contains(submit.Title, "2025") {
		t.Fatalf("submit task %+v", submit)
	}
	// The payout arrives in April and is matched by the insurer's name.
	f.clock.Set(at("2026-04-20"))
	payout := finport.Booking{ID: uuid.New(), OwnerID: a.UserID, BookingDate: mustDay("2026-04-15"), Amount: d("150.00"),
		Currency: "EUR", Name: "NORDLICHT KRANKENKASSE", Purpose: "Bonusprogramm 2025"}
	f.bookings.by[a.UserID] = []finport.Booking{payout,
		{ID: uuid.New(), BookingDate: mustDay("2026-04-16"), Amount: d("150.00"), Currency: "EUR", Name: "AOK", Purpose: "Bonus"}}
	res, err = f.svc.Check(ctx, a)
	if err != nil || res.Paid != 1 {
		t.Fatalf("paid %d %v", res.Paid, err)
	}
	if res, _ = f.svc.Check(ctx, a); res.Paid != 0 {
		t.Error("paid twice")
	}
	o, err = f.svc.Overview(ctx, a, 2025)
	if err != nil {
		t.Fatal(err)
	}
	if o.Bonus.PayoutAmount == nil || !o.Bonus.PayoutAmount.Equal(d("150")) || len(o.Bonus.PayoutTxIDs) != 1 ||
		o.Bonus.PayoutTxIDs[0] != payout.ID {
		t.Fatalf("bonus %+v", o.Bonus)
	}
	if !f.tasks.isClosed(a, "health.bonus_submit:2025") {
		t.Error("hand-in to-do not closed by the payout")
	}
	evs := f.events(t, a)
	if n := countOf(evs, KindBonusPaid); n != 1 {
		t.Errorf("bonus_paid events %d (%v)", n, evs)
	}
	// Regression (review finding 3): the match never flips back. The booking leaves the matcher's
	// view (marked a transfer), the payout stays; a second bonus credit adds up; plain refunds are
	// ignored — and health.bonus_paid stays published once.
	gone := payout
	gone.IsTransfer = true
	f.bookings.by[a.UserID] = []finport.Booking{gone,
		{ID: uuid.New(), OwnerID: a.UserID, BookingDate: mustDay("2026-05-02"), Amount: d("40.00"), Currency: "EUR",
			Name: "Nordlicht Krankenkasse", Purpose: "Erstattung Professionelle Zahnreinigung"}}
	if res, err = f.svc.Check(ctx, a); err != nil || res.Paid != 0 {
		t.Fatalf("after the booking left: paid %d %v", res.Paid, err)
	}
	if o, _ = f.svc.Overview(ctx, a, 2025); o.Bonus.PayoutAmount == nil || !o.Bonus.PayoutAmount.Equal(d("150")) {
		t.Fatalf("payout cleared: %+v", o.Bonus)
	}
	second := finport.Booking{ID: uuid.New(), OwnerID: a.UserID, BookingDate: mustDay("2026-06-01"), Amount: d("100.00"),
		Currency: "EUR", Name: "Nordlicht Krankenkasse", Purpose: "NLK-Bonus Restzahlung 2025"}
	f.bookings.by[a.UserID] = []finport.Booking{payout, second}
	if res, err = f.svc.Check(ctx, a); err != nil || res.Paid != 0 {
		t.Fatalf("second credit: paid %d %v", res.Paid, err)
	}
	if o, _ = f.svc.Overview(ctx, a, 2025); o.Bonus.PayoutAmount == nil || !o.Bonus.PayoutAmount.Equal(d("250")) {
		t.Fatalf("second credit not added: %+v", o.Bonus)
	}
	if n := countOf(f.events(t, a), KindBonusPaid); n != 1 {
		t.Errorf("bonus_paid published %d times", n)
	}
	f.bookings.by[a.UserID] = []finport.Booking{payout}
	if _, err := f.svc.Check(ctx, a); err != nil {
		t.Fatal(err)
	}
	payouts, err := f.svc.BonusPayouts(ctx, a, 2026)
	if err != nil || len(payouts) != 1 || payouts[0].ProgrammeYear != 2025 {
		t.Errorf("port %+v %v", payouts, err)
	}
	// The spouse sees none of it: no entries, no payout, no events, no port rows.
	ob, err := f.svc.Overview(ctx, b, 2025)
	if err != nil {
		t.Fatal(err)
	}
	if len(ob.Entries) != 0 || ob.Bonus.PayoutAmount != nil || ob.Profile.Saved || len(f.events(t, b)) != 0 {
		t.Errorf("spouse sees %+v", ob)
	}
	if p, _ := f.svc.BonusPayouts(ctx, b, 2026); len(p) != 0 {
		t.Error("spouse reads the payout")
	}
	// The spouse cannot touch A's entry either.
	if _, err := f.svc.UpdateEntry(ctx, b, o.Entries[0].ID, EntryPatch{Title: ptr("x")}); err != ErrNotFound {
		t.Errorf("spouse update: %v", err)
	}
}

func TestBonusheftReminder(t *testing.T) {
	f := newFixture(t, at("2026-09-30"))
	ctx := context.Background()
	a := f.hh.A
	if _, err := f.svc.Check(ctx, a); err != nil {
		t.Fatal(err)
	}
	if len(f.tasks.of(a)) != 0 {
		t.Fatal("to-do before 1 October")
	}
	f.clock.Set(at("2026-10-01"))
	// Nothing says the member keeps a Bonusheft (no profile saved, no dentist visit): no nagging.
	if _, err := f.svc.Check(ctx, a); err != nil {
		t.Fatal(err)
	}
	if len(f.tasks.of(a)) != 0 {
		t.Fatal("to-do without any dentist history")
	}
	// Last year's visit says they go: this year's reminder comes.
	if _, err := f.svc.AddEntry(ctx, a, EntryInput{Kind: KindDentist, DoneOn: mustDay("2025-04-10")}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Check(ctx, a); err != nil {
		t.Fatal(err)
	}
	task, ok := f.tasks.of(a)["health.bonusheft:2026"]
	if !ok || task.Due == nil || !task.Due.Equal(mustDay("2026-12-31")) || !strings.Contains(task.Notes, "70 %") {
		t.Fatalf("bonusheft %+v", task)
	}
	// A visit recorded by hand closes it.
	if _, err := f.svc.AddEntry(ctx, a, EntryInput{Kind: KindDentist, DoneOn: mustDay("2026-10-05")}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Check(ctx, a); err != nil {
		t.Fatal(err)
	}
	if !f.tasks.isClosed(a, "health.bonusheft:2026") {
		t.Error("not closed")
	}
}

func TestManualYearAndValidation(t *testing.T) {
	f := newFixture(t, at("2026-05-01"))
	ctx := context.Background()
	a := f.hh.A
	amount, paid := d("90"), mustDay("2026-04-01")
	y, err := f.svc.SaveYear(ctx, a, 2025, YearInput{SubmittedOn: ptr(mustDay("2026-02-10")), ManualPayout: true,
		Amount: &amount, PaidOn: &paid})
	if err != nil || !y.PayoutManual || y.SubmittedOn == nil {
		t.Fatalf("%+v %v", y, err)
	}
	if n := countOf(f.events(t, a), KindBonusPaid); n != 1 {
		t.Errorf("bonus_paid %d", n)
	}
	if _, err := f.svc.SaveYear(ctx, a, 2025, YearInput{ManualPayout: true, Amount: &amount}); err == nil {
		t.Error("amount without day accepted")
	}
	if _, err := f.svc.SaveProfile(ctx, a, Profile{InsurerIBAN: "nope", BonusDeadlineMonth: 3, BonusDeadlineDay: 31}); err == nil {
		t.Error("bad IBAN accepted")
	}
	if _, err := f.svc.SaveProfile(ctx, a, Profile{MemberNo: "A12345", BonusDeadlineMonth: 3, BonusDeadlineDay: 31}); err == nil {
		t.Error("bad member number accepted")
	}
	if _, err := f.svc.SaveProfile(ctx, a, Profile{MemberNo: "a 123 456 789", BonusDeadlineMonth: 3, BonusDeadlineDay: 31}); err != nil {
		t.Fatal(err)
	}
	if o, err := f.svc.Overview(ctx, a, 2026); err != nil || o.Profile.MemberNo != "A123456789" {
		t.Errorf("member number %q %v", o.Profile.MemberNo, err)
	}
	if _, err := f.svc.AddEntry(ctx, a, EntryInput{Kind: "spa", DoneOn: mustDay("2026-01-01")}); err == nil {
		t.Error("bad kind accepted")
	}
}

// TestIsolation: every health table is private; the spouse, another household and an unscoped
// transaction read nothing, and a household row is refused.
func TestIsolation(t *testing.T) {
	d := dbtest.New(t)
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
	t.Run("health_profiles", func(t *testing.T) {
		dbtest.AssertIsolation(t, d, insert(`INSERT INTO health_profiles (owner_id, household_id, visibility)
			VALUES ($1, $2, $3) RETURNING id`), read("health_profiles"), dbtest.PrivateOnly())
	})
	t.Run("health_bonus_entries", func(t *testing.T) {
		dbtest.AssertIsolation(t, d, insert(`INSERT INTO health_bonus_entries (owner_id, household_id, visibility, kind, done_on,
			source) VALUES ($1, $2, $3, 'dentist', '2026-03-01', 'manual') RETURNING id`), read("health_bonus_entries"), dbtest.PrivateOnly())
	})
	t.Run("health_bonus_years", func(t *testing.T) {
		dbtest.AssertIsolation(t, d, insert(`INSERT INTO health_bonus_years (owner_id, household_id, visibility, year)
			VALUES ($1, $2, $3, 2025) RETURNING id`), read("health_bonus_years"), dbtest.PrivateOnly())
	})
}

func TestHTTP(t *testing.T) {
	f := newFixture(t, at("2026-03-01"))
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
	if rec := do(a, "PUT", "/api/health/profile", `{"insurer_name":"NLK","insurer_iban":"","watch_zusatz":true,
		"bonus_programme":true,"bonus_deadline_month":3,"bonus_deadline_day":31,"bonusheft":true}`); rec.Code != 200 {
		t.Fatalf("profile %d %s", rec.Code, rec.Body)
	}
	rec := do(a, "POST", "/api/health/entries", `{"kind":"dentist","done_on":"2026-02-10","title":"Zahnarzt"}`)
	if rec.Code != 201 {
		t.Fatalf("entry %d %s", rec.Code, rec.Body)
	}
	if rec := do(a, "PUT", "/api/health/bonus-years/2025", `{"submitted_on":"2026-02-11"}`); rec.Code != 200 {
		t.Fatalf("year %d %s", rec.Code, rec.Body)
	}
	rec = do(a, "GET", "/api/health/overview?year=2026", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"insurer_name":"NLK"`) ||
		!strings.Contains(rec.Body.String(), `"dentist_on":"2026-02-10"`) {
		t.Fatalf("overview %d %s", rec.Code, rec.Body)
	}
	if rec := do(f.hh.B, "GET", "/api/health/overview?year=2026", ""); strings.Contains(rec.Body.String(), "Zahnarzt") ||
		strings.Contains(rec.Body.String(), `"insurer_name":"NLK"`) {
		t.Errorf("spouse sees %s", rec.Body)
	}
	if rec := do(a, "POST", "/api/health/check", ""); rec.Code != 202 {
		t.Errorf("check %d", rec.Code)
	}
	if rec := do(a, "PATCH", "/api/health/entries/"+uuid.NewString(), `{"title":"x"}`); rec.Code != 404 {
		t.Errorf("missing entry %d", rec.Code)
	}
	if rec := do(a, "GET", "/api/health/overview?year=1900", ""); rec.Code != 400 {
		t.Errorf("bad year %d", rec.Code)
	}
}

func countOf(xs []string, x string) int {
	n := 0
	for _, v := range xs {
		if v == x {
			n++
		}
	}
	return n
}

func ptr[T any](v T) *T { return &v }
