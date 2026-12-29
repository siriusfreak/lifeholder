package tax

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestFindingStatusPlanApplyRevert(t *testing.T) {
	d := dbtest.New(t)
	hh := seedCouple(t, d)
	a, b := hh.A, hh.B
	ctx := context.Background()
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	write := func(s scope.Scope, private bool, key string) uuid.UUID {
		t.Helper()
		var id uuid.UUID
		if err := d.InScope(ctx, s, func(tx pgx.Tx) error {
			y, _, err := ensureYear(ctx, tx, s, 2025)
			if err != nil {
				return err
			}
			f, _, err := upsertFinding(ctx, tx, s, y.ID, Draft{RuleID: "R020", Key: key, Severity: SevInfo, Form: FormN,
				Private: private}, now)
			id = f.ID
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	shared := write(a, false, "k1")
	mine := write(a, true, "k2")
	spouses := write(b, true, "k3")
	status := func(s scope.Scope, id uuid.UUID) string {
		t.Helper()
		var st string
		_ = d.InScope(ctx, s, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT status FROM tax_findings WHERE id = $1`, id).Scan(&st)
		})
		return st
	}
	client, err := river.NewClient(riverpgxv5.New(nil), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	reg, err := actions.NewRegistry(FindingStatusAction{})
	if err != nil {
		t.Fatal(err)
	}
	props := actions.NewProposals(d, reg, client)
	ref := actions.MCPRef(dbtest.MCPToken(t, d, a))
	params, _ := json.Marshal(FindingStatusParams{IDs: []uuid.UUID{shared, mine, spouses}, Status: "dismissed"})
	plan, err := props.Plan(ctx, a, actions.NewProposal{Kind: ActionFindingStatus, Params: params, Origin: actions.OriginMCP, OriginRef: ref})
	if err != nil {
		t.Fatal(err)
	}
	if status(a, shared) != "open" || status(a, mine) != "open" {
		t.Fatal("the plan changed findings")
	}
	var preview FindingStatusResult
	if err := json.Unmarshal(plan.Preview, &preview); err != nil || preview.Changed != 2 {
		t.Fatalf("preview = %s", plan.Preview)
	}
	for _, ch := range preview.Changes {
		if ch.ID == spouses && ch.Outcome != "not_found" {
			t.Fatalf("A's plan reaches B's private finding: %+v", ch)
		}
	}
	res, err := props.ApplyNow(ctx, a, []uuid.UUID{plan.ID}, ref)
	if err != nil || res[0].Status != actions.ApplyExecuted {
		t.Fatalf("apply = %+v, %v", res, err)
	}
	if status(a, shared) != "dismissed" || status(a, mine) != "dismissed" || status(b, spouses) != "open" {
		t.Fatal("apply changed the wrong findings")
	}
	// Resolved by the rules since: the revert leaves it alone.
	d.MustExec(t, a, `UPDATE tax_findings SET status = 'resolved' WHERE id = $1`, mine)
	if _, err := props.RevertNow(ctx, a, plan.ID); err != nil {
		t.Fatal(err)
	}
	if status(a, shared) != "open" || status(a, mine) != "resolved" {
		t.Fatalf("revert: shared %s, mine %s", status(a, shared), status(a, mine))
	}
	// B cannot apply A's plan.
	plan2, _ := props.Plan(ctx, a, actions.NewProposal{Kind: ActionFindingStatus, Params: params, Origin: actions.OriginMCP, OriginRef: ref})
	if res, _ := props.ApplyNow(ctx, b, []uuid.UUID{plan2.ID}, ref); res[0].Status != actions.ApplyRefused {
		t.Fatalf("B applied A's plan: %+v", res)
	}
}
