package tax

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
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

// list_trips job_applications and plan_job_applications (§9.87): the list shows the caller's own
// application mails and decision, never the spouse's; a plan that accepts with a count, own costs,
// share and a mail left out previews from → to without changing anything, applies (the item
// reaches the return, shared as «Weitere Werbungskosten») and reverts (the claim back to
// suggested, the mail counted again); the spouse can neither plan nor apply it.
func TestApplicationToolsPlanApplyRevert(t *testing.T) {
	d := dbtest.New(t)
	h := seedCouple(t, d)
	a, b := h.A, h.B
	ctx := context.Background()
	src := &fakeTripSources{apps: []ApplicationSignal{
		{EmailID: uuid.New(), ReceivedOn: day(2025, 1, 20), Kind: ApplicationSent, Portal: "jobs.example.com"},
		{EmailID: uuid.New(), ReceivedOn: day(2025, 1, 22), Kind: ApplicationSent, Portal: "careers.example.org"},
		{EmailID: uuid.New(), ReceivedOn: day(2025, 2, 3), Kind: ApplicationSent, Portal: "jobs.example.com"},
		{EmailID: uuid.New(), ReceivedOn: day(2025, 2, 5), Kind: ApplicationInterview, Portal: "hr.example.net"},
	}}
	svc, _ := newTripsService(t, d, src)
	if _, err := svc.RefreshTrips(ctx, a, 2025); err != nil {
		t.Fatal(err)
	}
	list := func(ctx context.Context, s scope.Scope) ApplicationsOut {
		t.Helper()
		ov, err := svc.TripsOverview(ctx, s, 2025)
		if err != nil {
			t.Fatal(err)
		}
		out, err := listTripsOutput(ov, ListTripsInput{Year: 2025}, agenttools.MailAllowed(ctx), true)
		if err != nil {
			t.Fatal(err)
		}
		return out.Applications
	}
	la := list(ctx, a)
	if !la.Exists || la.Status != "suggested" || la.Detected != 3 || la.Interviews != 1 || la.Count != 3 || la.AmountEUR != "7.50" ||
		len(la.Mails) != 4 || la.Fix == nil || la.Fix.Tool != ToolPlanApplications {
		t.Fatalf("A's applications = %+v", la)
	}
	for _, m := range la.Mails {
		if m.Portal == "" || !strings.HasPrefix(m.Ref, "email:") {
			t.Errorf("mail %+v", m)
		}
	}
	noMail := agenttools.WithCaller(ctx, agenttools.Caller{Surface: agenttools.SurfaceMCP, Ref: "tok"})
	for _, m := range list(noMail, a).Mails {
		if m.Portal != "" || m.Ref != "" || !m.MailHidden {
			t.Errorf("mail for a token without mail = %+v", m)
		}
	}
	if lb := list(ctx, b); lb.Exists || len(lb.Mails) != 0 || lb.Fix != nil {
		t.Fatalf("B sees A's applications: %+v", lb)
	}

	client, err := river.NewClient(riverpgxv5.New(nil), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	reg, err := actions.NewRegistry(NewApplicationsPlanAction(svc))
	if err != nil {
		t.Fatal(err)
	}
	if !reg.Applicable(ActionApplicationsPlan) {
		t.Fatal("tax.applications_plan is not MCP-applicable")
	}
	props := actions.NewProposals(d, reg, client)
	ref := actions.MCPRef(dbtest.MCPToken(t, d, a))
	plan := func(s scope.Scope, in PlanApplicationsInput) (actions.Planned, ApplicationsPlanResult, string) {
		t.Helper()
		params, summary, err := planApplications(ctx, svc, s, in)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(params)
		if err := reg.ValidateParams(ActionApplicationsPlan, raw); err != nil {
			t.Fatalf("params %s: %v", raw, err)
		}
		pl, err := props.Plan(ctx, s, actions.NewProposal{Kind: ActionApplicationsPlan, Params: raw, Summary: summary,
			Origin: actions.OriginMCP, OriginRef: ref})
		if err != nil {
			t.Fatal(err)
		}
		var preview ApplicationsPlanResult
		if err := json.Unmarshal(pl.Preview, &preview); err != nil {
			t.Fatalf("preview %s: %v", pl.Preview, err)
		}
		return pl, preview, summary
	}
	apply := func(s scope.Scope, id uuid.UUID) actions.ApplyResult {
		t.Helper()
		res, err := props.ApplyNow(ctx, s, []uuid.UUID{id}, ref)
		if err != nil {
			t.Fatal(err)
		}
		return res[0]
	}
	items := func(s scope.Scope) []string {
		t.Helper()
		var out []string
		if err := d.InScope(ctx, s, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, `SELECT description || ' ' || amount::text FROM tax_items
				WHERE origin_key LIKE 'application:%' ORDER BY 1`)
			if err != nil {
				return err
			}
			out, err = pgx.CollectRows(rows, pgx.RowTo[string])
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}

	// Five applications (two on paper), 19.90 € for photos and print, shared, a mail left out:
	// 5 × 2.50 + 19.90 = 32.40 €.
	dropped := la.Mails[2].ID
	pl, preview, summary := plan(a, PlanApplicationsInput{Year: 2025, Person: "owner", Status: "accept", Count: ptr(5),
		ExtraCostsEUR: ptr("19.9"), Share: ptr(true), Mails: []PlanApplicationMail{{ID: dropped, Excluded: true}}})
	if !strings.Contains(summary, "status suggested → accepted") || !strings.Contains(summary, "count 3 → 5") ||
		!strings.Contains(summary, "own costs 0.00 → 19.90") {
		t.Errorf("summary %q", summary)
	}
	ch := preview.Changes
	if ch.Claim == nil || ch.Claim.Outcome != "changed" || ch.Claim.Before.Status != "suggested" || ch.Claim.After.Status != "accepted" ||
		!ch.Claim.After.Share || ch.Claim.After.Count == nil || *ch.Claim.After.Count != 5 || ch.Claim.After.Extra != "19.90" ||
		len(ch.Mails) != 1 || ch.Mails[0].Outcome != "changed" || preview.StatusBefore != "suggested" || preview.AmountBefore != "7.50" ||
		ch.StatusAfter != "accepted" || ch.CountAfter != 5 || ch.AmountAfter != "32.40" {
		t.Fatalf("preview = %s", pl.Preview)
	}
	if v := list(ctx, a); v.Status != "suggested" || v.Detected != 3 || len(items(a)) != 0 {
		t.Fatalf("the plan changed the register: %+v", v)
	}
	// B: A's mails are not found, A is not B's to decide, A's plan is refused.
	if _, _, err := planApplications(ctx, svc, b, PlanApplicationsInput{Year: 2025, Mails: []PlanApplicationMail{{ID: dropped, Excluded: true}}}); !errors.Is(err, ErrNotFound) {
		t.Errorf("B plans A's mail: %v", err)
	}
	if _, _, err := planApplications(ctx, svc, b, PlanApplicationsInput{Year: 2025, Person: "owner", Status: "accept"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("B decides A's Bewerbungskosten: %v", err)
	}
	if r := apply(b, pl.ID); r.Status != actions.ApplyRefused {
		t.Errorf("B applied A's plan: %+v", r)
	}
	if r := apply(a, pl.ID); r.Status != actions.ApplyExecuted {
		t.Fatalf("apply = %+v", r)
	}
	after := list(ctx, a)
	if after.Status != "accepted" || !after.Share || after.Count != 5 || !after.CountManual || after.Detected != 2 ||
		after.ExtraEUR != "19.90" || after.AmountEUR != "32.40" || after.Fix != nil {
		t.Fatalf("after apply: %+v", after)
	}
	if got := items(a); len(got) != 1 || !strings.HasPrefix(got[0], "Weitere Werbungskosten 32.4") {
		t.Fatalf("items after apply = %v", got)
	}
	if got := items(b); len(got) != 1 {
		t.Errorf("the shared sum is not in the spouse's view: %v", got)
	}
	if _, err := props.RevertNow(ctx, a, pl.ID); err != nil {
		t.Fatal(err)
	}
	back := list(ctx, a)
	if back.Status != "suggested" || back.Share || back.CountManual || back.Count != 3 || back.Detected != 3 ||
		back.ExtraEUR != "0.00" || back.AmountEUR != "7.50" || len(items(a)) != 0 {
		t.Fatalf("after revert: %+v items %v", back, items(a))
	}

	// count_detected after a count set in the app; reject; a revert after a later app edit leaves it.
	if _, err := svc.SetWorkClaim(ctx, a, 2025, ClaimApplication, "", ClaimInput{Count: ptr(8)}); err != nil {
		t.Fatal(err)
	}
	pl, preview, _ = plan(a, PlanApplicationsInput{Year: 2025, CountDetected: true, Status: "reject"})
	if ch := preview.Changes; ch.CountAfter != 3 || ch.StatusAfter != "dismissed" || preview.CountBefore != 8 {
		t.Fatalf("count_detected preview = %s", pl.Preview)
	}
	if r := apply(a, pl.ID); r.Status != actions.ApplyExecuted {
		t.Fatalf("apply 2 = %+v", r)
	}
	if _, err := svc.SetWorkClaim(ctx, a, 2025, ClaimApplication, "", ClaimInput{Share: ptr(true)}); err != nil {
		t.Fatal(err)
	}
	if _, err := props.RevertNow(ctx, a, pl.ID); err != nil {
		t.Fatal(err)
	}
	if v := list(ctx, a); v.Status != "dismissed" || v.Count != 3 || !v.Share {
		t.Errorf("revert after an app edit changed the claim: %+v", v)
	}

	// A year with no claim yet: the plan creates it, revert removes it.
	claims := func() int {
		t.Helper()
		n := 0
		if err := d.InScope(ctx, a, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*) FROM tax_work_claims WHERE year = 2026 AND kind = 'application'`).Scan(&n)
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}
	in26 := PlanApplicationsInput{Year: 2026, Status: "accept", Count: ptr(2)}
	pl, preview, _ = plan(a, in26)
	if ch := preview.Changes.Claim; ch == nil || ch.Outcome != "created" || ch.ID != nil || preview.Changes.AmountAfter != "5.00" || claims() != 0 {
		t.Fatalf("create preview %s, claims %d", pl.Preview, claims())
	}
	if r := apply(a, pl.ID); r.Status != actions.ApplyExecuted || claims() != 1 {
		t.Fatalf("apply create = %+v, claims %d", r, claims())
	}
	if _, err := props.RevertNow(ctx, a, pl.ID); err != nil {
		t.Fatal(err)
	}
	if n := claims(); n != 0 {
		t.Fatalf("claims after revert = %d", n)
	}

	// Refusals.
	for name, in := range map[string]PlanApplicationsInput{
		"nothing":   {Year: 2025},
		"status":    {Year: 2025, Status: "maybe"},
		"both":      {Year: 2025, Count: ptr(2), CountDetected: true},
		"negative":  {Year: 2025, ExtraCostsEUR: ptr("-1")},
		"decimals":  {Year: 2025, RateEUR: ptr("2.505")},
		"count":     {Year: 2025, Count: ptr(5000)},
		"mail id":   {Year: 2025, Mails: []PlanApplicationMail{{ID: "x"}}},
		"stranger":  {Year: 2025, Person: "nobody", Status: "accept"},
		"other yr":  {Year: 2026, Mails: []PlanApplicationMail{{ID: dropped, Excluded: true}}},
		"duplicate": {Year: 2025, Mails: []PlanApplicationMail{{ID: dropped}, {ID: dropped}}},
	} {
		if _, _, err := planApplications(ctx, svc, a, in); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
