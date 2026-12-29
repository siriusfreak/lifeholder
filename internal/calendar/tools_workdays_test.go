package calendar

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

type fakeCounters struct {
	by map[uuid.UUID][]VacationCounter
}

func (f fakeCounters) VacationCounters(_ context.Context, s scope.Scope, _ int) ([]VacationCounter, error) {
	return f.by[s.UserID], nil
}

func (f *fixture) execWorkdays(t *testing.T, s scope.Scope, params any) (WorkdaysSetResult, json.RawMessage, error) {
	t.Helper()
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	var out json.RawMessage
	err = f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		var err error
		out, err = NewWorkdaysSetAction(f.svc).Execute(context.Background(), actions.Run{ProposalID: uuid.New(), Scope: s, Params: raw, Tx: tx})
		return err
	})
	var res WorkdaysSetResult
	if err == nil {
		if err := json.Unmarshal(out, &res); err != nil {
			t.Fatal(err)
		}
	}
	return res, out, err
}

func (f *fixture) revertWorkdays(t *testing.T, s scope.Scope, result json.RawMessage) {
	t.Helper()
	if err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		return NewWorkdaysSetAction(f.svc).Revert(context.Background(), actions.Run{ProposalID: uuid.New(), Scope: s, Tx: tx}, result)
	}); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) dayKind(t *testing.T, s scope.Scope, d time.Time) Day {
	t.Helper()
	days, _, err := f.svc.Days(context.Background(), s, d, d.AddDate(0, 0, 1))
	if err != nil {
		t.Fatal(err)
	}
	return days[0]
}

// plan_workdays (§9.80): ranges become explicit weekdays against the caller's own corrections, the
// action writes them like the workday review, previews the kinds before and after, refuses a day
// changed since planning and reverts only what it left; list_workdays shows them with their
// source and the payslip counter; the spouse sees and changes none of it.
func TestPlanWorkdays(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.svc.counters = fakeCounters{by: map[uuid.UUID][]VacationCounter{
		f.hh.A.UserID: {{Employer: "ACME GmbH", Month: 2, Taken: decimal.RequireFromString("6")}}}}

	// Mon 2 – Sun 8 February 2026 as vacation, Wednesday sick (a later range wins).
	p, summary, err := f.svc.planWorkdays(ctx, f.hh.A, PlanWorkdaysInput{Ranges: []PlanWorkdayRange{
		{From: "2026-02-02", To: "2026-02-08", Kind: "vacation"}, {From: "2026-02-04", Kind: "sick"}}})
	if err != nil {
		t.Fatal(err)
	}
	params := p.(WorkdaysSetParams)
	if len(params.Days) != 5 || params.Days[2].Kind != "sick" || params.Days[0].Before != "" ||
		summary != "Workdays: vacation 4 days (02.02.2026–06.02.2026); sick 1 days (04.02.2026)" {
		t.Fatalf("plan = %+v %q", params, summary)
	}
	for _, bad := range []PlanWorkdayRange{{From: "2026-02-10", Kind: "holiday"}, {From: "2026-02-10", To: "2026-02-01", Kind: "sick"},
		{From: "2026-02-07", To: "2026-02-08", Kind: "vacation"}, {From: "2026-02-10", Kind: "clear"},
		{From: "1999-12-31", Kind: "sick"}, {From: "2026-01-01", To: "2027-06-01", Kind: "vacation"}} {
		if _, _, err := f.svc.planWorkdays(ctx, f.hh.A, PlanWorkdaysInput{Ranges: []PlanWorkdayRange{bad}}); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: %v", bad, err)
		}
	}

	res, raw, err := f.execWorkdays(t, f.hh.A, params)
	if err != nil {
		t.Fatal(err)
	}
	if res.ChangedCount != 5 || res.HomeBefore != 5 || res.HomeAfter != 0 || res.KindsAfter["vacation"] != 4 ||
		res.KindsAfter["sick"] != 1 || res.KindsBefore["home_office"] != 5 {
		t.Fatalf("result = %+v", res)
	}
	if d := f.dayKind(t, f.hh.A, Date(2026, 2, 4)); d.Kind != KindSick || d.Source != SourceUser {
		t.Errorf("4 Feb = %+v", d)
	}
	if d := f.dayKind(t, f.hh.A, Date(2026, 2, 7)); d.Kind != KindWeekend {
		t.Errorf("Saturday = %+v", d)
	}
	// The derived log follows (tax reads the classification, the log mirrors it) and one event per day.
	log, err := f.svc.Log(ctx, f.hh.A, Date(2026, 2, 2), Date(2026, 2, 7))
	if err != nil || len(log) != 5 || log[0].Kind != KindVacation || log[0].Source != SourceUser {
		t.Errorf("log = %+v %v", log, err)
	}
	n := 0
	for _, k := range f.eventKinds(t, f.hh.A) {
		if k == KindWorkdayUpdated {
			n++
		}
	}
	if n != 5 {
		t.Errorf("workday_updated events = %d", n)
	}
	// A second run finds every day at its target.
	if again, _, err := f.execWorkdays(t, f.hh.A, params); err != nil || again.ChangedCount != 0 {
		t.Errorf("rerun = %+v %v", again, err)
	}

	out, err := f.svc.ListWorkdays(ctx, f.hh.A, ListWorkdaysInput{Year: 2026, Month: 2}, false, true)
	if err != nil {
		t.Fatal(err)
	}
	feb := out.Months[1]
	if feb.Vacation != 4 || feb.Sick != 1 || feb.Corrections != 5 || feb.PayslipTaken != "6" || feb.VacationThrough != 4 ||
		out.Months[2].VacationThrough != 4 || len(out.Days) != 20 || out.Sources.HiBobFeed != FeedNone {
		t.Fatalf("list = %+v (%d days)", feb, len(out.Days))
	}
	if out.Days[0].Date != "2026-02-02" || out.Days[0].Source != "correction" || out.Days[0].Weekday != "Mon" {
		t.Errorf("first day = %+v", out.Days[0])
	}
	if out.Fix == nil || out.Fix.Tool != ToolPlanWorkdays || !strings.Contains(out.Fix.Note, "2 more") {
		t.Errorf("fix = %+v", out.Fix)
	}
	if ro, _ := f.svc.ListWorkdays(ctx, f.hh.A, ListWorkdaysInput{Year: 2026, Kinds: []string{"vacation"}}, false, false); len(ro.Days) != 4 || ro.Fix != nil {
		t.Errorf("vacation days = %+v", ro.Days)
	}

	// The spouse: none of A's days, corrections or counters; nothing of A's to clear.
	spouse, err := f.svc.ListWorkdays(ctx, f.hh.B, ListWorkdaysInput{Year: 2026, Month: 2}, true, true)
	if err != nil || spouse.Months[1].Vacation != 0 || spouse.Months[1].Corrections != 0 || spouse.Months[1].PayslipTaken != "" {
		t.Errorf("spouse sees %+v %v", spouse.Months[1], err)
	}
	if _, _, err := f.svc.planWorkdays(ctx, f.hh.B, PlanWorkdaysInput{Ranges: []PlanWorkdayRange{
		{From: "2026-02-02", To: "2026-02-06", Kind: "clear"}}}); !errors.Is(err, ErrInvalid) {
		t.Errorf("spouse clears A's days: %v", err)
	}
	if _, _, err := f.execWorkdays(t, f.hh.B, params); err != nil {
		t.Fatal(err) // B's own days: A's stay as they are
	}
	if d := f.dayKind(t, f.hh.A, Date(2026, 2, 4)); d.Kind != KindSick {
		t.Errorf("A's day after B's run = %+v", d)
	}

	// A plan made before a change in the app is refused.
	stale := WorkdaysSetParams{Days: []WorkdaySetDay{{Day: "2026-02-02", Kind: "office", Before: ""}}}
	if _, _, err := f.execWorkdays(t, f.hh.A, stale); !errors.Is(err, ErrInvalid) {
		t.Errorf("stale plan: %v", err)
	}

	// Revert: the days go back to the calendar, except one the person changed since.
	if _, err := f.svc.SetDay(ctx, f.hh.A, Date(2026, 2, 3), ptr(KindOffice)); err != nil {
		t.Fatal(err)
	}
	f.revertWorkdays(t, f.hh.A, raw)
	if d := f.dayKind(t, f.hh.A, Date(2026, 2, 2)); d.Kind != KindHomeOffice || d.Source == SourceUser {
		t.Errorf("reverted day = %+v", d)
	}
	if d := f.dayKind(t, f.hh.A, Date(2026, 2, 3)); d.Kind != KindOffice || d.Source != SourceUser {
		t.Errorf("day changed since = %+v", d)
	}

	// clear removes corrections; days already without one are left out.
	p, summary, err = f.svc.planWorkdays(ctx, f.hh.A, PlanWorkdaysInput{Ranges: []PlanWorkdayRange{
		{From: "2026-02-01", To: "2026-02-28", Kind: "clear"}}})
	if err != nil || len(p.(WorkdaysSetParams).Days) != 1 || summary != "Workdays: clear 1 days (03.02.2026)" {
		t.Errorf("clear = %+v %q %v", p, summary, err)
	}
}
