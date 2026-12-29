package subscriptions

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
)

func TestChangePlanApplyRevert(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	next := t0.AddDate(0, 0, 10)
	mk := func(name string, shared bool) Subscription {
		t.Helper()
		s, err := f.svc.Create(ctx, a, NewSubscription{Name: name, Amount: decimal.RequireFromString("9.99"), Cadence: Monthly,
			Category: "streaming", NextOn: &next, Shared: shared})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	one := mk("Video service", true)
	two := mk("Video service plus", false)
	f.db.MustExec(t, a, `INSERT INTO subscription_events (owner_id, household_id, visibility, subscription_id, kind,
		on_date, old_amount, new_amount, source) VALUES ($1, $2, 'private', $3, 'price_changed', '2026-10-05', 10, 12, 'bank')`,
		a.UserID, a.HouseholdID, two.ID)
	alertStatus := func() string {
		t.Helper()
		var st string
		if err := f.db.InScope(ctx, a, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT status FROM subscription_events WHERE subscription_id = $1`, two.ID).Scan(&st)
		}); err != nil {
			t.Fatal(err)
		}
		return st
	}

	client, err := river.NewClient(riverpgxv5.New(nil), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	reg, err := actions.NewRegistry(ChangeAction{svc: f.svc})
	if err != nil {
		t.Fatal(err)
	}
	props := actions.NewProposals(f.db, reg, client)
	ref := actions.MCPRef(dbtest.MCPToken(t, f.db, a))
	plan := func(items ...ChangeItem) (actions.Planned, error) {
		params, _ := json.Marshal(ChangeParams{Items: items})
		return props.Plan(ctx, a, actions.NewProposal{Kind: ActionChange, Params: params, Origin: actions.OriginMCP, OriginRef: ref})
	}
	p, err := plan(ChangeItem{ID: two.ID, Op: OpIgnore}, ChangeItem{ID: one.ID, Op: OpRename, Name: "Video"})
	if err != nil {
		t.Fatal(err)
	}
	if d, _ := f.svc.Get(ctx, a, two.ID); d.Status != one.Status {
		t.Fatal("the plan changed a subscription")
	}
	if res, err := props.ApplyNow(ctx, a, []uuid.UUID{p.ID}, ref); err != nil || res[0].Status != actions.ApplyExecuted {
		t.Fatalf("apply = %+v, %v", res, err)
	}
	d2, _ := f.svc.Get(ctx, a, two.ID)
	d1, _ := f.svc.Get(ctx, a, one.ID)
	if d2.Status != StatusIgnored || d1.Name != "Video" || !d1.NameManual || alertStatus() != "resolved" {
		t.Fatalf("after apply: %s %q alert %s", d2.Status, d1.Name, alertStatus())
	}
	if _, err := props.RevertNow(ctx, a, p.ID); err != nil {
		t.Fatal(err)
	}
	d2, _ = f.svc.Get(ctx, a, two.ID)
	d1, _ = f.svc.Get(ctx, a, one.ID)
	if d2.Status != two.Status || d1.Name != one.Name || d1.NameManual != one.NameManual {
		t.Fatalf("after revert: %s %q %v", d2.Status, d1.Name, d1.NameManual)
	}
	// The alert the ignore resolved is open again.
	if st := alertStatus(); st != "open" {
		t.Fatalf("alert after revert = %s", st)
	}
	// B cannot plan on A's private subscription; A's shared one B may change, as on the page.
	params, _ := json.Marshal(ChangeParams{Items: []ChangeItem{{ID: two.ID, Op: OpIgnore}}})
	if _, err := props.Plan(ctx, b, actions.NewProposal{Kind: ActionChange, Params: params, Origin: actions.OriginMCP, OriginRef: ref}); err == nil {
		t.Fatal("B planned on A's private subscription")
	}
}

func TestDuplicates(t *testing.T) {
	day := func(d int) *time.Time { x := t0.AddDate(0, 0, d); return &x }
	nine := decimal.RequireFromString("9.99")
	id := func(n int) uuid.UUID { return uuid.MustParse(fmt.Sprintf("00000000-0000-4000-8000-%012d", n)) }
	subs := []Subscription{
		{ID: id(1), Name: "Video Stream", Merchant: "VIDEOSTREAM GMBH", Status: StatusActive, Amount: nine, Cadence: Monthly, NextCharge: day(3)},
		{ID: id(2), Name: "Videostream", Merchant: "PAYPAL *VIDEOSTREAM", Status: StatusSuggested, Amount: nine, Cadence: Monthly, NextCharge: day(6)},
		{ID: id(3), Name: "Video Stream", Status: StatusActive, Amount: nine, Cadence: Monthly, NextCharge: day(20)},
		{ID: id(4), Name: "Video Stream", Status: StatusIgnored, Amount: nine, Cadence: Monthly, NextCharge: day(3)},
		// Same price and day, another service: not a duplicate.
		{ID: id(5), Name: "Cloud Storage", Merchant: "STORAGE LTD", Status: StatusActive, Amount: nine, Cadence: Monthly, NextCharge: day(4)},
	}
	got := duplicates(subs)
	if len(got) != 1 || got[0].Refs[1] != "subscription:00000000-0000-4000-8000-000000000002" || len(got[0].Sides) != 2 ||
		got[0].Sides[0].NameText != "Video Stream" || got[0].Sides[1].MerchantText != "PAYPAL *VIDEOSTREAM" ||
		got[0].Sides[1].Amount != "9.99" || got[0].Sides[1].Status != string(StatusSuggested) || got[0].Sides[0].NextCharge == "" {
		t.Fatalf("duplicates = %+v", got)
	}
	// The suggestion is the extra.
	items := got[0].Fix["args"].(map[string]any)["items"].([]map[string]any)
	if got[0].Fix["tool"] != ToolPlanChange || items[0]["id"] != "subscription:00000000-0000-4000-8000-000000000002" ||
		items[0]["op"] != OpIgnore || got[0].Extra != items[0]["id"] {
		t.Fatalf("fix = %+v", got[0].Fix)
	}
	// Neither a suggestion: the newer one is the extra, whatever the ids.
	older := Subscription{ID: id(9), Name: "Music", Status: StatusActive, Amount: nine, Cadence: Monthly, NextCharge: day(3), CreatedAt: t0}
	newer := Subscription{ID: id(8), Name: "Music", Status: StatusActive, Amount: nine, Cadence: Monthly, NextCharge: day(4),
		CreatedAt: t0.Add(time.Hour)}
	if got := duplicates([]Subscription{older, newer}); len(got) != 1 || got[0].Extra != "subscription:"+id(8).String() {
		t.Fatalf("extra = %+v", got)
	}
}
