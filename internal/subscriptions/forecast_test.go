package subscriptions

import (
	"context"
	"testing"
	"time"

	"github.com/siriusfreak/lifeholder/internal/subscriptions/port"
)

// The forecast reads the active subscriptions under RLS: the spouse sees the shared one only.
func TestPlannedSubscriptions(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	next := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if _, err := f.svc.Create(ctx, A, NewSubscription{Name: "Haftpflicht", Amount: dec("84.00"), Cadence: Yearly,
		NextOn: &next, Shared: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Create(ctx, A, NewSubscription{Name: "Netflix", Amount: dec("13.99"), Cadence: Monthly}); err != nil {
		t.Fatal(err)
	}
	mine, err := f.svc.PlannedSubscriptions(ctx, A)
	if err != nil || len(mine) != 2 {
		t.Fatalf("A's planned %+v %v", mine, err)
	}
	theirs, err := f.svc.PlannedSubscriptions(ctx, B)
	if err != nil || len(theirs) != 1 || theirs[0].Name != "Haftpflicht" || theirs[0].Cadence != port.CadenceYearly ||
		theirs[0].NextCharge == nil || !theirs[0].NextCharge.Equal(next) || theirs[0].Amount.StringFixed(2) != "84.00" {
		t.Fatalf("B's planned %+v %v", theirs, err)
	}
}
