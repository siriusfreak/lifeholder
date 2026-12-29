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
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// plan_tax_items (§9.82): suggested Kz 380 items — the Rechtsschutz work share (R036) and the
// Kontoführungspauschale (R062) — are accepted and declined through a plan: the dry run changes
// nothing, the apply confirms them (they count in the Werbungskosten), the revert brings the
// suggestions back; the spouse's private item is never reached.
func TestItemDecidePlanApplyRevert(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	mk := func(s scope.Scope, vis scope.Visibility, origin, key, desc, amount string) uuid.UUID {
		t.Helper()
		var id uuid.UUID
		if err := f.db.InScope(ctx, s, func(tx pgx.Tx) error {
			y, _, err := ensureYear(ctx, tx, s, 2025)
			if err != nil {
				return err
			}
			id, _, err = insertItem(ctx, tx, newItemRow{scope: s, visibility: vis, yearID: y.ID, person: uid(s.UserID),
				category: CatWKOther, desc: desc, amount: dec(amount), share: decimal.NewFromInt(1), status: ItemSuggested,
				origin: origin, originKey: key, kz: kzWKOther})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	rs := mk(a, scope.Household, "rule:R036", "insurance:"+uuid.NewString()+":wk", "Rechtsschutz — beruflicher Anteil", "120")
	konto := mk(a, scope.Private, "rule:R062", KontofuehrungKey(a.UserID), "Kontoführungspauschale", "16")
	other := mk(a, scope.Private, "rule:R014", "subscription:"+uuid.NewString(), "Mobilfunk (20 %)", "60")
	spouses := mk(b, scope.Private, "rule:R062", KontofuehrungKey(b.UserID), "Kontoführungspauschale", "16")
	status := func(s scope.Scope, id uuid.UUID) string {
		t.Helper()
		st := "invisible"
		_ = f.db.InScope(ctx, s, func(tx pgx.Tx) error {
			err := tx.QueryRow(ctx, `SELECT status FROM tax_items WHERE id = $1`, id).Scan(&st)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			return err
		})
		return st
	}

	client, err := river.NewClient(riverpgxv5.New(nil), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	reg, err := actions.NewRegistry(NewItemDecideAction(f.svc))
	if err != nil {
		t.Fatal(err)
	}
	if !reg.Applicable(ActionItemDecide) {
		t.Fatal("tax.item_decide is not MCP-applicable")
	}
	props := actions.NewProposals(f.db, reg, client)
	ref := actions.MCPRef(dbtest.MCPToken(t, f.db, a))
	in := PlanItemsInput{Year: 2025, Items: []PlanItem{{ID: rs.String(), Decision: "accept"},
		{ID: konto.String(), Decision: "accept"}, {ID: other.String(), Decision: "decline"},
		{ID: spouses.String(), Decision: "accept"}}}
	params, summary, err := planItems(ctx, f.svc, a, in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(summary, "accept 3") || !strings.Contains(summary, "R036 ×1") || strings.Contains(summary, "R062 ×2") {
		t.Errorf("summary %q (B's private item must not be counted)", summary)
	}
	raw, _ := json.Marshal(params)
	if err := reg.ValidateParams(ActionItemDecide, raw); err != nil {
		t.Fatal(err)
	}
	plan, err := props.Plan(ctx, a, actions.NewProposal{Kind: ActionItemDecide, Params: raw, Summary: summary,
		Origin: actions.OriginMCP, OriginRef: ref})
	if err != nil {
		t.Fatal(err)
	}
	if status(a, rs) != "suggested" || status(a, konto) != "suggested" {
		t.Fatal("the plan changed items")
	}
	var preview ItemDecideResult
	if err := json.Unmarshal(plan.Preview, &preview); err != nil || preview.Changed != 3 {
		t.Fatalf("preview = %s", plan.Preview)
	}
	for _, ch := range preview.Changes {
		if ch.ID == spouses && ch.Outcome != "not_found" {
			t.Fatalf("A's plan reaches B's private item: %+v", ch)
		}
		if ch.ID == rs && (ch.Rule != "de:R036" || ch.Kz != "380" || ch.AmountEUR != "120.00" || ch.To != "confirmed") {
			t.Errorf("rs change %+v", ch)
		}
	}
	res, err := props.ApplyNow(ctx, a, []uuid.UUID{plan.ID}, ref)
	if err != nil || res[0].Status != actions.ApplyExecuted {
		t.Fatalf("apply = %+v, %v", res, err)
	}
	if status(a, rs) != "confirmed" || status(a, konto) != "confirmed" || status(a, other) != "rejected" ||
		status(b, spouses) != "suggested" {
		t.Fatalf("after apply: rs %s konto %s other %s spouse %s", status(a, rs), status(a, konto), status(a, other),
			status(b, spouses))
	}
	// They count: the snapshot's input has 136 € more Werbungskosten for A, and the sheet's Kz 380.
	snap, err := f.svc.Snapshot(ctx, a, 2025)
	if err != nil {
		t.Fatal(err)
	}
	for i, p := range snap.Input().Persons {
		if p.UserID == a.UserID && !p.WorkExpenses.Equal(dec("136")) {
			t.Errorf("work expenses %s (person %d)", p.WorkExpenses, i)
		}
	}
	// Decided again since: the revert leaves it alone; the others come back.
	if _, err := f.svc.UpdateItem(ctx, a, other, ItemPatch{Status: ptr(ItemConfirmed)}); err != nil {
		t.Fatal(err)
	}
	if _, err := props.RevertNow(ctx, a, plan.ID); err != nil {
		t.Fatal(err)
	}
	if status(a, rs) != "suggested" || status(a, konto) != "suggested" || status(a, other) != "confirmed" {
		t.Fatalf("after revert: rs %s konto %s other %s", status(a, rs), status(a, konto), status(a, other))
	}
	// Nothing visible: the plan is refused; B cannot apply A's plan.
	if _, _, err := planItems(ctx, f.svc, a, PlanItemsInput{Year: 2025, Items: []PlanItem{{ID: spouses.String(), Decision: "accept"}}}); !errors.Is(err, ErrNotFound) {
		t.Errorf("B's private item planned: %v", err)
	}
	if _, _, err := planItems(ctx, f.svc, a, PlanItemsInput{Year: 2025, Items: []PlanItem{{ID: rs.String(), Decision: "maybe"}}}); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad decision: %v", err)
	}
	if _, _, err := planItems(ctx, f.svc, a, PlanItemsInput{Year: 2025, Items: []PlanItem{{ID: rs.String(), Decision: "accept"},
		{ID: rs.String(), Decision: "decline"}}}); !errors.Is(err, ErrInvalid) {
		t.Errorf("twice listed item: %v", err)
	}
	plan2, _ := props.Plan(ctx, a, actions.NewProposal{Kind: ActionItemDecide, Params: raw, Origin: actions.OriginMCP, OriginRef: ref})
	if res, _ := props.ApplyNow(ctx, b, []uuid.UUID{plan2.ID}, ref); res[0].Status != actions.ApplyRefused {
		t.Fatalf("B applied A's plan: %+v", res)
	}
}
