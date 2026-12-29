package tax

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// list_trips and plan_trip (§9.81): the list shows the caller's own trips with the calculation and
// the costs (a booking found twice flagged), never the spouse's; a plan that accepts the trip, enters
// the employer's tax-free reimbursement, excludes the duplicate, adds a parking fee and accepts the
// year previews without changing anything, applies (the items reach the return) and reverts; a
// trip typed by hand is created and removed again; a plan on a trip changed since goes stale.
func TestTripToolsPlanApplyRevert(t *testing.T) {
	d := dbtest.New(t)
	h := seedCouple(t, d)
	a, b := h.A, h.B
	ctx := context.Background()
	src := &fakeTripSources{
		spans: []TripSpan{{From: day(2025, 5, 12), To: day(2025, 5, 14), Days: 3, Title: "Workshop", Location: "Wien"}},
		mail: []MailPurchase{
			{ID: uuid.New(), Kind: "invoice", Merchant: "Hotel Beispiel Wien", Currency: "EUR", Total: ptr(dec("180")),
				Date: ptr(day(2025, 5, 12)), Items: []PurchaseItem{{Desc: "2 Nächte"}}},
			{ID: uuid.New(), Kind: "invoice", Merchant: "Hotel Beispiel Wien", Currency: "EUR", Total: ptr(dec("180")),
				Date: ptr(day(2025, 5, 14)), Items: []PurchaseItem{{Desc: "2 Nächte"}}},
			{ID: uuid.New(), Kind: "receipt", Merchant: "DB Fernverkehr AG", Currency: "EUR", Total: ptr(dec("120")),
				Date: ptr(day(2025, 5, 12)), Items: []PurchaseItem{{Desc: "München - Wien"}}},
		},
	}
	svc, _ := newTripsService(t, d, src)
	for _, s := range []scope.Scope{a, b} {
		if _, err := svc.RefreshTrips(ctx, s, 2025); err != nil {
			t.Fatal(err)
		}
	}
	list := func(ctx context.Context, s scope.Scope) ListTripsOutput {
		t.Helper()
		ov, err := svc.TripsOverview(ctx, s, 2025)
		if err != nil {
			t.Fatal(err)
		}
		out, err := listTripsOutput(ov, ListTripsInput{Year: 2025, RateQuery: "österreich"}, agenttools.MailAllowed(ctx), true)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	la := list(ctx, a)
	if la.TripsTotal != 1 || len(la.Trips[0].Costs) != 3 {
		t.Fatalf("A's trips = %+v", la.Trips)
	}
	trip := la.Trips[0]
	lb := list(ctx, b)
	if lb.TripsTotal != 1 || lb.Trips[0].ID == trip.ID {
		t.Fatalf("B sees A's trip: %+v", lb.Trips)
	}
	// Wien 2025: 2 × 33 € arrival/departure + 1 × 50 € (BMF 2025 Österreich); travel 120 + 2 × 180.
	if trip.RateKey != "Österreich" || trip.Calc.MealsNetEUR != "116.00" || trip.Calc.FahrtEUR != "120.00" ||
		trip.Calc.LodgingEUR != "360.00" || trip.Calc.NetEUR != "596.00" || trip.DatesEditable || trip.Fix == nil {
		t.Fatalf("trip = %+v", trip)
	}
	if len(la.Rates) == 0 || la.Rates[0].Key != "Österreich" {
		t.Errorf("rates = %+v", la.Rates)
	}
	var dupes []string
	for _, c := range trip.Costs {
		if c.PossibleDuplicate {
			dupes = append(dupes, c.ID)
		}
		if c.Source != CostSourceMail || c.Ref == "" || c.Label == "" {
			t.Errorf("cost %+v", c)
		}
	}
	if len(dupes) != 2 {
		t.Fatalf("duplicates = %v", dupes)
	}
	// A token without mail access sees the amounts, not what the mail says.
	noMail := agenttools.WithCaller(ctx, agenttools.Caller{Surface: agenttools.SurfaceMCP, Ref: "tok"})
	for _, c := range list(noMail, a).Trips[0].Costs {
		if c.Label != "" || c.Ref != "" || !c.MailHidden || c.AmountEUR == "" {
			t.Errorf("mail cost for a token without mail = %+v", c)
		}
	}

	client, err := river.NewClient(riverpgxv5.New(nil), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	reg, err := actions.NewRegistry(NewTripPlanAction(svc))
	if err != nil {
		t.Fatal(err)
	}
	if !reg.Applicable(ActionTripPlan) {
		t.Fatal("tax.trip_plan is not MCP-applicable")
	}
	props := actions.NewProposals(d, reg, client)
	ref := actions.MCPRef(dbtest.MCPToken(t, d, a))
	plan := func(s scope.Scope, in PlanTripInput) (actions.Planned, TripPlanResult) {
		t.Helper()
		params, summary, err := planTrip(ctx, svc, s, in)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(params)
		if err := reg.ValidateParams(ActionTripPlan, raw); err != nil {
			t.Fatalf("params %s: %v", raw, err)
		}
		pl, err := props.Plan(ctx, s, actions.NewProposal{Kind: ActionTripPlan, Params: raw, Summary: summary,
			Origin: actions.OriginMCP, OriginRef: ref})
		if err != nil {
			t.Fatal(err)
		}
		var preview TripPlanResult
		if err := json.Unmarshal(pl.Preview, &preview); err != nil {
			t.Fatalf("preview %s: %v", pl.Preview, err)
		}
		return pl, preview
	}
	apply := func(s scope.Scope, id uuid.UUID) actions.ApplyResult {
		t.Helper()
		res, err := props.ApplyNow(ctx, s, []uuid.UUID{id}, ref)
		if err != nil {
			t.Fatal(err)
		}
		return res[0]
	}
	items := func(s scope.Scope) int {
		t.Helper()
		n := 0
		if err := d.InScope(ctx, s, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*) FROM tax_items WHERE origin_key LIKE 'trips:%'`).Scan(&n)
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}

	pl, preview := plan(a, PlanTripInput{Year: 2025, TripID: trip.ID, Status: "accept", ReimbursedTravelEU: ptr("100"),
		ReimbursedMealsEUR: ptr("0"), Costs: []PlanTripCostDecision{{ID: dupes[1], Status: "excluded"}},
		AddCosts: []PlanTripCost{{Kind: "other", Label: "Parken", On: "2025-05-12", AmountEUR: "12"}}, YearClaim: "accept"})
	ch := preview.Changes
	// 120 + 180 + 12 − 100 + 116 = 328 €.
	if ch.Trip == nil || ch.Trip.Outcome != "changed" || ch.Trip.After.Status != "accepted" || !ch.Trip.After.ReimbursementKnown ||
		len(ch.Costs) != 2 || ch.Claim == nil || ch.Claim.After.Status != "accepted" || ch.ClaimStatus != "accepted" ||
		preview.TripNetBefore != "596.00" || ch.TripNetAfter != "328.00" || ch.AcceptedAfter != "328.00" {
		t.Fatalf("preview = %s", pl.Preview)
	}
	if v := list(ctx, a).Trips[0]; v.Status != "suggested" || v.ReimbursementKnown || len(v.Costs) != 3 || items(a) != 0 {
		t.Fatalf("the plan changed the trip: %+v", v)
	}
	// B can neither plan on nor apply A's trip.
	if _, _, err := planTrip(ctx, svc, b, PlanTripInput{Year: 2025, TripID: trip.ID, Status: "exclude"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("B plans A's trip: %v", err)
	}
	if r := apply(b, pl.ID); r.Status != actions.ApplyRefused {
		t.Errorf("B applied A's plan: %+v", r)
	}
	if r := apply(a, pl.ID); r.Status != actions.ApplyExecuted {
		t.Fatalf("apply = %+v", r)
	}
	after := list(ctx, a)
	v := after.Trips[0]
	if v.Status != "accepted" || v.ReimbursedTravel != "100.00" || v.Calc.NetEUR != "328.00" || len(v.Costs) != 4 ||
		after.Claim.Status != "accepted" || after.Accepted.ReimbTravelEUR != "100.00" || items(a) == 0 {
		t.Fatalf("after apply: %+v claim %+v", v, after.Claim)
	}
	if lb := list(ctx, b); lb.Trips[0].Status != "suggested" || items(b) != 0 {
		t.Errorf("A's plan touched B's register: %+v", lb.Trips[0])
	}
	if _, err := props.RevertNow(ctx, a, pl.ID); err != nil {
		t.Fatal(err)
	}
	back := list(ctx, a)
	if v := back.Trips[0]; v.Status != "suggested" || v.ReimbursementKnown || len(v.Costs) != 3 || v.Calc.NetEUR != "596.00" ||
		back.Claim.Status != "suggested" || items(a) != 0 {
		t.Fatalf("after revert: %+v claim %+v", v, back.Claim)
	}

	// A calendar trip's dates follow the calendar.
	if _, _, err := planTrip(ctx, svc, a, PlanTripInput{Year: 2025, TripID: trip.ID, StartOn: "2025-05-11"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("calendar dates: %v", err)
	}
	if _, _, err := planTrip(ctx, svc, a, PlanTripInput{Year: 2025, TripID: trip.ID}); !errors.Is(err, ErrInvalid) {
		t.Errorf("nothing to change: %v", err)
	}
	// A trip typed by hand: created on apply, removed on revert.
	pl, preview = plan(a, PlanTripInput{Year: 2025, Create: true, StartOn: "2025-09-01", EndOn: "2025-09-01",
		Destination: ptr("Nürnberg"), CarKm: ptr("340"), AddCosts: []PlanTripCost{{Kind: "other", Label: "Parken", On: "2025-09-01", AmountEUR: "8"}}})
	if ch := preview.Changes; ch.Trip == nil || ch.Trip.ID != nil || ch.Trip.Outcome != "created" || ch.TripNetAfter != "124.00" {
		t.Fatalf("create preview = %s", pl.Preview) // 340 × 0.30 + 8 + 14 = 124
	}
	if r := apply(a, pl.ID); r.Status != actions.ApplyExecuted {
		t.Fatalf("apply create = %+v", r)
	}
	if n := list(ctx, a).TripsTotal; n != 2 {
		t.Fatalf("trips after create = %d", n)
	}
	if _, err := props.RevertNow(ctx, a, pl.ID); err != nil {
		t.Fatal(err)
	}
	if n := list(ctx, a).TripsTotal; n != 1 {
		t.Fatalf("trips after reverting the create = %d", n)
	}

	// A trip created undecided while the plan accepts the year: the year takes it along, the preview
	// and the apply agree (its fresh id is not part of the changes), and revert removes it.
	pl, preview = plan(a, PlanTripInput{Year: 2025, Create: true, Status: "suggest", StartOn: "2025-10-06", EndOn: "2025-10-06",
		CarKm: ptr("50"), YearClaim: "accept"})
	if ch := preview.Changes; ch.Trip == nil || ch.Trip.After.Status != "accepted" || ch.Claim == nil || len(ch.Claim.AutoAccepted) != 1 {
		t.Fatalf("create+accept preview = %s", pl.Preview)
	}
	if r := apply(a, pl.ID); r.Status != actions.ApplyExecuted {
		t.Fatalf("apply create+accept = %+v", r)
	}
	if _, err := props.RevertNow(ctx, a, pl.ID); err != nil {
		t.Fatal(err)
	}
	if back := list(ctx, a); back.TripsTotal != 1 || back.Trips[0].Status != "suggested" || back.Claim.Status != "suggested" {
		t.Fatalf("after reverting create+accept: %d trips, %+v claim %+v", back.TripsTotal, back.Trips[0], back.Claim)
	}

	// The first trip of a year makes the year's trips claim; reverting it removes both.
	claims := func() int {
		t.Helper()
		n := 0
		if err := d.InScope(ctx, a, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*) FROM tax_work_claims WHERE year = 2026 AND kind = 'trips'`).Scan(&n)
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}
	pl, preview = plan(a, PlanTripInput{Year: 2026, Create: true, StartOn: "2026-03-02", EndOn: "2026-03-02", CarKm: ptr("100")})
	if ch := preview.Changes.Claim; ch == nil || ch.Outcome != "created" || claims() != 0 {
		t.Fatalf("create in an empty year: preview %s, claims %d", pl.Preview, claims())
	}
	if r := apply(a, pl.ID); r.Status != actions.ApplyExecuted || claims() != 1 {
		t.Fatalf("apply create 2026 = %+v, claims %d", r, claims())
	}
	if _, err := props.RevertNow(ctx, a, pl.ID); err != nil {
		t.Fatal(err)
	}
	if n := claims(); n != 0 {
		t.Fatalf("claims after reverting the year's first trip = %d", n)
	}

	// A plan on a trip the person changed since in the app goes stale.
	pl, _ = plan(a, PlanTripInput{Year: 2025, TripID: trip.ID, Lunches: ptr(1)})
	id := uuid.MustParse(trip.ID)
	if _, err := svc.UpdateTrip(ctx, a, id, TripInput{Breakfasts: ptr(2)}); err != nil {
		t.Fatal(err)
	}
	if r := apply(a, pl.ID); r.Status == actions.ApplyExecuted {
		t.Fatalf("a plan on a changed trip applied: %+v", r)
	}
	if v := list(ctx, a).Trips[0]; v.Lunches != 0 || v.Breakfasts != 2 || !slices.Contains([]string{"suggested"}, v.Status) {
		t.Errorf("trip = %+v", v)
	}
}
