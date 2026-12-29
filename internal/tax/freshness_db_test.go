package tax

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/jobstest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// evalJobs counts the queued tax.evaluate jobs per "<user> <year id>[ rerun]".
func evalJobs(t *testing.T, f *fixture) map[string]int {
	t.Helper()
	ctx := context.Background()
	out := map[string]int{}
	err := f.db.Unscoped(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT args->>'user_id', args->>'tax_year_id', coalesce((args->>'rerun')::bool, false)
			FROM river_job WHERE kind = 'tax.evaluate' AND state <> 'completed'`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var user, year string
			var rerun bool
			if err := rows.Scan(&user, &year, &rerun); err != nil {
				return err
			}
			k := user + " " + year
			if rerun {
				k += " rerun"
			}
			out[k]++
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func r012(t *testing.T, f *fixture, s scope.Scope) Finding {
	t.Helper()
	fs, _, err := f.svc.Findings(context.Background(), s, 2025, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range fs {
		if x.RuleID == "R012" && x.PersonUserID != nil && *x.PersonUserID == s.UserID {
			return x
		}
	}
	t.Fatalf("no R012 for %s in %v", s.UserID, rules(fs))
	return Finding{}
}

// Regression: after a decision applied over MCP (plan_tax_items, plan_tax_purchases)
// list_tax_findings kept the old R012/R019 figures for a while: nothing queued the evaluation, and
// the jobs the refreshes queued were swallowed by an evaluation that had run within the hour. A
// decision now stamps the year's inputs and queues the evaluation for both members at once (a
// shared year); list_tax_findings says stale until it ran. A change made while an evaluation works
// queues the follow-up run (through River: it reports the running duplicate), and the evaluation
// clears the flag with the new figures.
func TestDecisionQueuesEvaluationAndFindingsSayStale(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	f.src.wages = []WageSummary{employee(a.UserID, "60000", scope.Household), employee(b.UserID, "30000", scope.Household)}
	c := jobs.NewCollector()
	if err := jobs.AddWorker(c, NewEvaluateWorker(f.db, f.svc)); err != nil {
		t.Fatal(err)
	}
	client, err := jobs.NewClient(f.db.App(), c, jobs.ClientConfig{Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	f.svc.WithPurchases(PurchaseOptions{Jobs: client})

	if _, err := f.svc.Evaluate(ctx, a, 2025, "user"); err != nil {
		t.Fatal(err)
	}
	if got := r012(t, f, a); got.Variant != "lump_sum" {
		t.Fatalf("R012 before = %s %v", got.Variant, got.Params)
	}
	out, err := listFindingsForAgent(ctx, f.svc, a, FindingsInput{Year: 2025})
	if err != nil {
		t.Fatal(err)
	}
	if out.Stale || out.EvaluatedAt != today.Format(time.RFC3339) || out.Note != "" {
		t.Fatalf("after the evaluation: stale %v evaluated_at %q note %q", out.Stale, out.EvaluatedAt, out.Note)
	}

	// A suggested Werbungskosten item above the Pauschbetrag, accepted through the plan's action.
	f.clock.Advance(time.Minute)
	var yearID, item uuid.UUID
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		y, _, err := ensureYear(ctx, tx, a, 2025)
		if err != nil {
			return err
		}
		yearID = y.ID
		item, _, err = insertItem(ctx, tx, newItemRow{scope: a, visibility: scope.Household, yearID: y.ID, person: uid(a.UserID),
			category: CatWKOther, desc: "Fachliteratur", amount: dec("2400"), share: decimal.NewFromInt(1), status: ItemSuggested,
			origin: "manual"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if n := len(evalJobs(t, f)); n != 0 {
		t.Fatalf("%d evaluations queued before the decision", n)
	}
	params, _ := json.Marshal(ItemDecideParams{Year: 2025, Items: []ItemDecision{{ID: item, Decision: "accept"}}})
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		_, err := NewItemDecideAction(f.svc).Execute(ctx, actions.Run{ProposalID: uuid.New(), Scope: a, Params: params, Tx: tx})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	ka, kb := a.UserID.String()+" "+yearID.String(), b.UserID.String()+" "+yearID.String()
	if got := evalJobs(t, f); len(got) != 2 || got[ka] != 1 || got[kb] != 1 {
		t.Fatalf("after the decision %v, want one evaluation per member", got)
	}
	out, err = listFindingsForAgent(ctx, f.svc, a, FindingsInput{Year: 2025})
	if err != nil {
		t.Fatal(err)
	}
	if !out.Stale || out.InputsChangedAt != today.Add(time.Minute).Format(time.RFC3339) || out.Note == "" {
		t.Fatalf("after the decision: stale %v changed %q note %q", out.Stale, out.InputsChangedAt, out.Note)
	}

	// Both evaluations work; another change (the page's item edit) queues one follow-up each.
	if err := f.db.Unscoped(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE river_job SET state = 'running', attempt = 1, attempted_at = now() WHERE kind = 'tax.evaluate'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(time.Minute)
	if _, err := f.svc.UpdateItem(ctx, a, item, ItemPatch{Amount: ptr(dec("2500"))}); err != nil {
		t.Fatal(err)
	}
	if got := evalJobs(t, f); len(got) != 4 || got[ka+" rerun"] != 1 || got[kb+" rerun"] != 1 {
		t.Fatalf("after a change mid-run %v, want the running ones plus one follow-up each", got)
	}

	// The follow-up runs: new figures, no longer stale.
	f.clock.Advance(time.Minute)
	if _, err := jobstest.Run(t, f.db, NewEvaluateWorker(f.db, f.svc),
		EvaluateArgs{ScopedArgs: jobs.Scoped(a), YearID: yearID, Rerun: true}, nil); err != nil {
		t.Fatal(err)
	}
	if got := r012(t, f, a); got.Variant != "itemised" {
		t.Fatalf("R012 after = %s %v", got.Variant, got.Params)
	}
	out, err = listFindingsForAgent(ctx, f.svc, a, FindingsInput{Year: 2025})
	if err != nil {
		t.Fatal(err)
	}
	if out.Stale || out.EvaluatedAt != today.Add(3*time.Minute).Format(time.RFC3339) {
		t.Fatalf("after the follow-up: stale %v evaluated_at %q", out.Stale, out.EvaluatedAt)
	}
	// The spouse's evaluation has not run yet: A's change of the shared year leaves hers stale
	// (her freshness row is private, the household-visible change row tells her), until it runs.
	outB, err := listFindingsForAgent(ctx, f.svc, b, FindingsInput{Year: 2025})
	if err != nil {
		t.Fatal(err)
	}
	if !outB.Stale || outB.InputsChangedAt != today.Add(2*time.Minute).Format(time.RFC3339) || outB.Note == "" {
		t.Fatalf("spouse before her evaluation: stale %v changed %q note %q", outB.Stale, outB.InputsChangedAt, outB.Note)
	}
	if _, err := jobstest.Run(t, f.db, NewEvaluateWorker(f.db, f.svc),
		EvaluateArgs{ScopedArgs: jobs.Scoped(b), YearID: yearID, Rerun: true}, nil); err != nil {
		t.Fatal(err)
	}
	if _, fr, err := f.svc.FindingsFreshness(ctx, b, 2025); err != nil || fr.Stale() {
		t.Fatalf("spouse freshness after her evaluation %+v %v", fr, err)
	}
}

// A change only the caller's evaluation follows (a private year, a register refresh) does not
// flag the spouse: nothing of hers is queued.
func TestOwnChangeDoesNotFlagSpouse(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	if _, err := f.svc.Evaluate(ctx, b, 2025, "user"); err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(time.Minute)
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		y, _, err := ensureYear(ctx, tx, a, 2025)
		if err != nil {
			return err
		}
		return queueEvaluation(ctx, nil, tx, a, y, 0, f.clock.Now(), false)
	}); err != nil {
		t.Fatal(err)
	}
	if _, fr, err := f.svc.FindingsFreshness(ctx, a, 2025); err != nil || !fr.Stale() {
		t.Fatalf("caller freshness %+v %v", fr, err)
	}
	if _, fr, err := f.svc.FindingsFreshness(ctx, b, 2025); err != nil || fr.Stale() {
		t.Fatalf("spouse freshness %+v %v", fr, err)
	}
}

// plan_tax_purchases' action queues the evaluation of the years the decided line reaches (the
// payment's year and the years after it up to now) for both members of the shared year; a line
// that was only skipped queues nothing.
func TestPurchaseDecisionQueuesEvaluation(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.hh.A
	ins := &recordingInserter{}
	f.svc.WithPurchases(PurchaseOptions{Jobs: ins})
	pay := []PurchaseMember{{SubjectKind: memberTransaction, SubjectID: uuid.New(), Role: rolePayment}}
	line := seedPurchase(t, f.db, a, purchaseSpec{vis: scope.Household, merchant: "Buchladen", paid: day(2025, 6, 10), members: pay,
		lines: []lineSpec{{desc: "Fachbuch", amount: "39.90", cat: LineFortbildung, sub: "books"}}}).Lines[0].ID
	exec := func(lines []PurchaseDecision) {
		t.Helper()
		params, _ := json.Marshal(PurchaseDecideParams{Year: 2025, Lines: lines})
		if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
			_, err := NewPurchaseDecideAction(f.svc).Execute(ctx, actions.Run{ProposalID: uuid.New(), Scope: a, Params: params, Tx: tx})
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	queued := func() map[string]int {
		out := map[string]int{}
		for _, x := range ins.args {
			if e, ok := x.(EvaluateArgs); ok {
				out[e.UserID.String()]++
			}
		}
		return out
	}
	exec([]PurchaseDecision{{ID: uuid.New(), Decision: ptr("accept")}}) // not found: nothing changed
	if got := queued(); len(got) != 0 {
		t.Fatalf("a plan that changed nothing queued %v", got)
	}
	exec([]PurchaseDecision{{ID: line, Decision: ptr("accept")}})
	years := 0
	for y := 2025; y <= today.Year(); y++ {
		if _, ok := ParamsFor(y); ok {
			years++
		}
	}
	if got := queued(); len(got) != 2 || got[a.UserID.String()] != years || got[f.hh.B.UserID.String()] != years {
		t.Fatalf("queued %v, want %d years for each member", got, years)
	}
	if _, fr, err := f.svc.FindingsFreshness(ctx, a, 2025); err != nil || !fr.Stale() {
		t.Fatalf("freshness after the decision %+v %v", fr, err)
	}
}

// A follow-up rerun can work while the evaluation it follows still does, and the older one can
// reach its write last. It must not overwrite the newer findings: an evaluation skips its write
// when a later one of the same member and year has stamped its start (§9.88).
func TestOlderEvaluationDoesNotOverwriteNewer(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.hh.A
	f.src.wages = []WageSummary{employee(a.UserID, "60000", scope.Household)}
	if _, err := f.svc.Evaluate(ctx, a, 2025, "user"); err != nil {
		t.Fatal(err)
	}
	if got := r012(t, f, a); got.Variant != "lump_sum" {
		t.Fatalf("R012 before = %s %v", got.Variant, got.Params)
	}
	var yearID uuid.UUID
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		y, _, err := ensureYear(ctx, tx, a, 2025)
		if err != nil {
			return err
		}
		yearID = y.ID
		_, _, err = insertItem(ctx, tx, newItemRow{scope: a, visibility: scope.Household, yearID: y.ID, person: uid(a.UserID),
			category: CatWKOther, desc: "Fachliteratur", amount: dec("2400"), share: decimal.NewFromInt(1), status: ItemConfirmed,
			origin: "manual"})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// A later evaluation has started (its start stamped) while this one, started earlier, writes.
	if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
		return markStarted(ctx, tx, a, yearID, today.Add(2*time.Minute))
	}); err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(time.Minute)
	res, err := f.svc.Evaluate(ctx, a, 2025, "system")
	if err != nil {
		t.Fatal(err)
	}
	if res != (EvalResult{}) {
		t.Fatalf("the superseded evaluation wrote %+v", res)
	}
	if got := r012(t, f, a); got.Variant != "lump_sum" {
		t.Fatalf("R012 after the superseded run = %s, want it untouched", got.Variant)
	}
	if _, fr, err := f.svc.FindingsFreshness(ctx, a, 2025); err != nil || fr.EvaluatedAt == nil || !fr.EvaluatedAt.Equal(today) {
		t.Fatalf("the superseded run stamped freshness %+v %v", fr, err)
	}
	// The later one writes.
	f.clock.Advance(2 * time.Minute)
	if _, err := f.svc.Evaluate(ctx, a, 2025, "system"); err != nil {
		t.Fatal(err)
	}
	if got := r012(t, f, a); got.Variant != "itemised" {
		t.Fatalf("R012 after the later run = %s %v", got.Variant, got.Params)
	}
}
