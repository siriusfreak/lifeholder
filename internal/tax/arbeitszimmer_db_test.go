package tax

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"github.com/siriusfreak/lifeholder/internal/taxworkroom"
	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// azSources fakes the workdays, wages, bookings and tenancies of whoever asks.
type azSources struct {
	home      map[uuid.UUID]int // home days per month per user
	out       []Outflow
	housing   Housing
	housingOK bool
}

func (f *azSources) Workdays(_ context.Context, s scope.Scope, _ int) ([]WorkdaySummary, error) {
	w := WorkdaySummary{UserID: s.UserID, Visibility: scope.Private, CommuteKm: dec("30")}
	for m := range 12 {
		w.Months[m] = WorkMonth{Home: f.home[s.UserID], Office: 4}
		w.HomeofficeDays += f.home[s.UserID]
		w.OfficeDays += 4
	}
	return []WorkdaySummary{w}, nil
}

func (f *azSources) AnnualWages(_ context.Context, s scope.Scope, _ int) ([]WageSummary, error) {
	return []WageSummary{employee(s.UserID, "60000", scope.Private)}, nil
}

func (f *azSources) Outflows(_ context.Context, s scope.Scope, _ OutflowFilter) ([]Outflow, error) {
	out := make([]Outflow, len(f.out))
	for i, o := range f.out {
		o.OwnerID = s.UserID
		out[i] = o
	}
	return out, nil
}

func (f *azSources) Housing(context.Context, scope.Scope) (Housing, error) {
	if !f.housingOK {
		return Housing{}, errors.New("rent down")
	}
	return f.housing, nil
}

func newAZService(t *testing.T, d *dbtest.DB, src *azSources) *Service {
	t.Helper()
	ins := &recordingInserter{}
	catalog, err := events.NewCatalog(KindSpecs()...)
	if err != nil {
		t.Fatal(err)
	}
	clk := clock.NewFake(today)
	return withModules(NewService(d, events.NewOutbox(catalog, ins, clk), Sources{Workdays: src, Wages: src, Outflows: src}, clk, discard)).
		WithPurchases(PurchaseOptions{Jobs: ins}).WithHousing(src)
}

// The person's setup changes only their own calculation: the room's costs come from their
// bookings and the tenancy, the Kaution stays out, and the spouse's view has neither the setup nor
// the deduction.
func TestAZServiceSpouseIsolation(t *testing.T) {
	d := dbtest.New(t)
	h := seedCouple(t, d)
	a, b := h.A, h.B
	ctx := context.Background()
	lease := HousingLease{ID: uuid.New(), Title: "Wohnung", AreaM2: ptr(dec("60")), StartOn: ptr(day(2020, 1, 1)),
		LandlordIBAN: "DE02120300000000202051", Rents: []HousingRent{{From: day(2020, 1, 1), Monthly: dec("1500")}}}
	src := &azSources{home: map[uuid.UUID]int{a.UserID: 15, b.UserID: 15}, housing: Housing{Leases: []HousingLease{lease}},
		housingOK: true}
	for m := time.January; m <= time.December; m++ {
		src.out = append(src.out, Outflow{ID: uuid.New(), BookingDate: day(2025, m, 1), Amount: dec("-1500"), Currency: "EUR",
			CounterpartyIBAN: lease.LandlordIBAN, Purpose: "Miete"})
	}
	kaution := Outflow{ID: uuid.New(), BookingDate: day(2025, 1, 5), Amount: dec("-4500"), Currency: "EUR",
		CounterpartyIBAN: lease.LandlordIBAN, Purpose: "Mietkaution"}
	src.out = append(src.out, kaution)
	svc := newAZService(t, d, src)

	// Before a setup: the tenancy is offered as a period, nothing changes.
	st, err := svc.ArbeitszimmerStatus(ctx, a, 2025)
	if err != nil {
		t.Fatal(err)
	}
	if st.Evaluation.Setup != nil || len(st.Suggested) != 1 || !st.Suggested[0].FlatM2.Equal(dec("60")) {
		t.Fatalf("status before: %+v", st.Suggested)
	}
	setup := NewAZSetup(2025)
	setup.Periods = []AZPeriod{{FromMonth: 1, ToMonth: 12, RoomM2: dec("12"), FlatM2: dec("60"), LeaseID: &lease.ID}}
	setup.ExclusiveUse, setup.NotPassage, setup.SameWork, setup.Mittelpunkt = ptr(true), ptr(true), ptr(true), AZMittelpunktYes
	st, err = svc.PutArbeitszimmer(ctx, a, setup)
	if err != nil {
		t.Fatal(err)
	}
	e := st.Evaluation
	if !e.Applies() || e.Chosen.Key != AZVariantActual || !e.Actual.Equal(dec("3600")) {
		t.Fatalf("A: chosen %s actual %s blockers %v", e.Chosen.Key, e.Actual, e.Blockers)
	}
	for _, l := range e.Lines {
		if l.SourceID == kaution.ID && (l.Include || l.Reason != AZReasonDeposit) {
			t.Errorf("Kaution counted: %+v", l)
		}
	}
	if !st.Effect.IsPositive() {
		t.Errorf("effect %s", st.Effect)
	}
	// A's own calculation has the room and no Tagespauschale; B's has neither A's setup nor the deduction.
	snapA, err := svc.Snapshot(ctx, a, 2025)
	if err != nil {
		t.Fatal(err)
	}
	inA := snapA.Input()
	if i := indexOf(inA, a.UserID); i < 0 || !inA.Persons[i].Arbeitszimmer.Equal(dec("3600")) || inA.Persons[i].ArbeitszimmerDays != 180 {
		t.Fatalf("A input %+v", inA.Persons)
	}
	snapB, err := svc.Snapshot(ctx, b, 2025)
	if err != nil {
		t.Fatal(err)
	}
	if snapB.Facts.Arbeitszimmer != nil || (snapB.Facts.AZ != nil && snapB.Facts.AZ.Setup != nil) {
		t.Fatal("B reads A's setup")
	}
	for _, p := range snapB.Input().Persons {
		if p.Arbeitszimmer.IsPositive() || p.ArbeitszimmerDays > 0 {
			t.Fatalf("B's calculation carries an Arbeitszimmer: %+v", p)
		}
	}
	stB, err := svc.ArbeitszimmerStatus(ctx, b, 2025)
	if err != nil || stB.Evaluation.Setup != nil || stB.Evaluation.UserID != b.UserID {
		t.Fatalf("B status %+v %v", stB.Evaluation.Setup, err)
	}
	if err := svc.DeleteArbeitszimmer(ctx, b, 2025); !errors.Is(err, ErrNotFound) {
		t.Errorf("B deleted A's setup? %v", err)
	}
	// A period naming a tenancy A does not see is refused; a failing rent module cannot be checked.
	bad := setup
	bad.Periods = []AZPeriod{{FromMonth: 1, ToMonth: 12, RoomM2: dec("12"), FlatM2: dec("60"), LeaseID: ptr(uuid.New())}}
	if _, err := svc.PutArbeitszimmer(ctx, a, bad); !errors.Is(err, ErrInvalid) {
		t.Errorf("foreign lease: %v", err)
	}
	// Overriding the Kaution counts it (the person's decision); deleting goes back to the Tagespauschale.
	setup.Overrides = []AZOverride{{Key: "transaction:" + kaution.ID.String(), Include: true}}
	if st, err = svc.PutArbeitszimmer(ctx, a, setup); err != nil || !st.Evaluation.Actual.Equal(dec("4500")) {
		t.Fatalf("with kaution: %s %v", st.Evaluation.Actual, err)
	}
	if err := svc.DeleteArbeitszimmer(ctx, a, 2025); err != nil {
		t.Fatal(err)
	}
	if st, _ = svc.ArbeitszimmerStatus(ctx, a, 2025); st.Evaluation.Setup != nil || st.Evaluation.Applies() {
		t.Fatal("setup survives delete")
	}
	// The rent module down: the status still answers and names the failed source.
	src.housingOK = false
	setup.Periods[0].LeaseID = nil
	if st, err = svc.PutArbeitszimmer(ctx, a, setup); err != nil || len(st.Evaluation.SourcesFailed) != 1 {
		t.Fatalf("rent down: %v %v", st.Evaluation.SourcesFailed, err)
	}
}

func indexOf(in Input, user uuid.UUID) int {
	for i, p := range in.Persons {
		if p.UserID == user {
			return i
		}
	}
	return -1
}

// plan_arbeitszimmer's action: the plan previews without writing, apply stores the setup in the
// planner's scope only, revert restores the previous state, and a later change by hand survives
// the revert.
func TestAZPlanApplyRevert(t *testing.T) {
	d := dbtest.New(t)
	h := seedCouple(t, d)
	a, b := h.A, h.B
	ctx := context.Background()
	src := &azSources{home: map[uuid.UUID]int{}, housingOK: true}
	svc := newAZService(t, d, src)
	client, err := river.NewClient(riverpgxv5.New(nil), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	reg, err := actions.NewRegistry(taxworkroom.NewSetAction(taxworkroom.Store{}, svc))
	if err != nil {
		t.Fatal(err)
	}
	if !reg.Applicable(ActionArbeitszimmerSet) {
		t.Fatal("not MCP-applicable")
	}
	props := actions.NewProposals(d, reg, client)
	ref := actions.MCPRef(dbtest.MCPToken(t, d, a))
	params, summary, err := planArbeitszimmer(ctx, svc, a, PlanAZInput{Year: 2025,
		Periods: []PlanAZPeriod{{FromMonth: 3, ToMonth: 12, RoomM2: "11.5", FlatM2: "70"}}, Mittelpunkt: ptr("yes"),
		ExclusiveUse: ptr(true), Exclude: []string{"transaction:" + uuid.NewString()}})
	if err != nil {
		t.Fatal(err)
	}
	if summary == "" {
		t.Error("no summary")
	}
	raw, _ := json.Marshal(params)
	plan, err := props.Plan(ctx, a, actions.NewProposal{Kind: ActionArbeitszimmerSet, Params: raw, Origin: actions.OriginMCP, OriginRef: ref})
	if err != nil {
		t.Fatal(err)
	}
	get := func(s scope.Scope) *AZSetup {
		t.Helper()
		var out *AZSetup
		if err := d.InScope(ctx, s, func(tx pgx.Tx) error {
			var err error
			out, err = svc.getAZSetup(ctx, tx, 2025)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if get(a) != nil {
		t.Fatal("the plan wrote the setup")
	}
	var preview AZSetResult
	if err := json.Unmarshal(plan.Preview, &preview); err != nil || preview.Changes[0].Outcome != "changed" {
		t.Fatalf("preview %s", plan.Preview)
	}
	// B cannot apply A's plan.
	if res, _ := props.ApplyNow(ctx, b, []uuid.UUID{plan.ID}, ref); res[0].Status != actions.ApplyRefused {
		t.Fatalf("B applied A's plan: %+v", res)
	}
	res, err := props.ApplyNow(ctx, a, []uuid.UUID{plan.ID}, ref)
	if err != nil || res[0].Status != actions.ApplyExecuted {
		t.Fatalf("apply %+v %v", res, err)
	}
	got := get(a)
	if got == nil || len(got.Periods) != 1 || !got.Periods[0].RoomM2.Equal(dec("11.5")) || got.Mittelpunkt != "yes" ||
		got.NotPassage != nil || len(got.Overrides) != 1 {
		t.Fatalf("applied %+v", got)
	}
	if get(b) != nil {
		t.Fatal("the plan wrote B's setup")
	}
	// A second plan only answers the passage question (other fields kept).
	params2, _, err := planArbeitszimmer(ctx, svc, a, PlanAZInput{Year: 2025, NotPassage: ptr(true)})
	if err != nil {
		t.Fatal(err)
	}
	if p := params2.(AZSetParams); p.Setup == nil || len(p.Setup.Periods) != 1 || p.Setup.Mittelpunkt != "yes" {
		t.Fatalf("merge lost fields: %+v", p.Setup)
	}
	// Revert: back to no setup.
	if _, err := props.RevertNow(ctx, a, plan.ID); err != nil {
		t.Fatal(err)
	}
	if get(a) != nil {
		t.Fatal("revert left the setup")
	}
	// Changed by hand after an apply: the revert leaves it alone.
	plan3, _ := props.Plan(ctx, a, actions.NewProposal{Kind: ActionArbeitszimmerSet, Params: raw, Origin: actions.OriginMCP, OriginRef: ref})
	if res, _ := props.ApplyNow(ctx, a, []uuid.UUID{plan3.ID}, ref); res[0].Status != actions.ApplyExecuted {
		t.Fatalf("apply 3 %+v", res)
	}
	by := *get(a)
	by.SharedPct = 80
	if _, err := svc.PutArbeitszimmer(ctx, a, by); err != nil {
		t.Fatal(err)
	}
	if _, err := props.RevertNow(ctx, a, plan3.ID); err != nil {
		t.Fatal(err)
	}
	if g := get(a); g == nil || g.SharedPct != 80 {
		t.Fatalf("revert undid a later change: %+v", g)
	}
	// A plan made before another change (a third plan applied, an edit in the app) is refused at
	// apply instead of overwriting it.
	params3, _, err := planArbeitszimmer(ctx, svc, a, PlanAZInput{Year: 2025, SharedPct: ptr(70)})
	if err != nil {
		t.Fatal(err)
	}
	execute := func(p any) error {
		t.Helper()
		raw, _ := json.Marshal(p)
		return d.InScope(ctx, a, func(tx pgx.Tx) error {
			_, err := taxworkroom.NewSetAction(taxworkroom.Store{}, svc).Execute(ctx, actions.Run{ProposalID: uuid.New(), Scope: a, Params: raw, Tx: tx})
			return err
		})
	}
	if err := execute(params3); err != nil {
		t.Fatal(err)
	}
	if err := execute(params2); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a plan built on an older row applied: %v", err)
	}
	if g := get(a); g == nil || g.SharedPct != 70 || g.NotPassage != nil {
		t.Fatalf("after the stale plan %+v", g)
	}
	if err := execute(params3); err != nil { // idempotent: the row is already the target
		t.Fatalf("second run: %v", err)
	}
	// Invalid input is refused at planning.
	if _, _, err := planArbeitszimmer(ctx, svc, a, PlanAZInput{Year: 2025, Mittelpunkt: ptr("maybe")}); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad mittelpunkt: %v", err)
	}
	if _, _, err := planArbeitszimmer(ctx, svc, a, PlanAZInput{Year: 2025}); !errors.Is(err, ErrInvalid) {
		t.Errorf("empty plan: %v", err)
	}
}
