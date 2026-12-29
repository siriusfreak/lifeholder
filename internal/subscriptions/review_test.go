package subscriptions

import (
	"context"
	"testing"
	"time"
)

// The review reads every visible subscription with its price changes in the window, under RLS:
// the spouse sees neither A's private subscription nor its findings.
func TestReviewSubscriptions(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	shared, err := f.svc.Create(ctx, A, NewSubscription{Name: "Haftpflicht", Amount: dec("84.00"), Cadence: Yearly, Shared: true})
	if err != nil {
		t.Fatal(err)
	}
	private, err := f.svc.Create(ctx, A, NewSubscription{Name: "Netflix", Amount: dec("13.99"), Cadence: Monthly})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []struct {
		sub any
		vis string
		on  string
	}{{private.ID, "private", "2026-10-05"}, {shared.ID, "household", "2026-10-07"}, {shared.ID, "household", "2026-06-01"}} {
		f.db.MustExec(t, A, `INSERT INTO subscription_events (owner_id, household_id, visibility, subscription_id, kind,
			on_date, old_amount, new_amount, source) VALUES ($1, $2, $3, $4, 'price_changed', $5, 10, 12, 'bank')`,
			A.UserID, A.HouseholdID, e.vis, e.sub, e.on)
	}
	from, to := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 10, 31, 0, 0, 0, 0, time.UTC)
	mine, err := f.svc.ReviewSubscriptions(ctx, A, from, to)
	if err != nil || len(mine) != 2 {
		t.Fatalf("A's review %+v %v", mine, err)
	}
	for _, x := range mine {
		if len(x.PriceChanges) != 1 || x.PriceChanges[0].New.StringFixed(2) != "12.00" {
			t.Fatalf("A's changes of %s: %+v", x.Name, x.PriceChanges)
		}
	}
	theirs, err := f.svc.ReviewSubscriptions(ctx, B, from, to)
	if err != nil || len(theirs) != 1 || theirs[0].Name != "Haftpflicht" || len(theirs[0].PriceChanges) != 1 ||
		theirs[0].Amount.StringFixed(2) != "84.00" {
		t.Fatalf("B's review %+v %v", theirs, err)
	}
}
