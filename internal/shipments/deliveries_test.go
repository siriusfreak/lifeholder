package shipments

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/shipments/port"
)

func TestDeliveredAt(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	record := func(number, ref, status string, at time.Time) {
		t.Helper()
		if _, err := f.svc.RecordFromMail(ctx, f.hh.A, port.MailShipment{TrackingNumber: number, Status: status, At: &at,
			EmailID: uuid.New(), Shop: "amazon", OrderRef: ref}); err != nil {
			t.Fatal(err)
		}
	}
	first, last := t0.Add(-48*time.Hour), t0.Add(-24*time.Hour)
	record("TBA123456789012", "302-1234567-1234567", "delivered", first)
	record("TBA123456789013", "302-1234567-1234567", "delivered", last)
	record("TBA123456789014", "302-7654321-7654321", "in_transit", first)

	got, err := f.svc.DeliveredAt(ctx, f.hh.A, []string{"302 1234567 1234567", "302-7654321-7654321", "", "nope"})
	if err != nil {
		t.Fatal(err)
	}
	if at, ok := got["302 1234567 1234567"]; !ok || !at.Equal(last) || len(got) != 1 {
		t.Fatalf("delivered = %v", got)
	}
	// A delivery day the owner set on the order wins, also for an order whose parcel is in transit.
	f.db.MustExec(t, f.hh.A, `UPDATE orders SET delivered_on_manual = '2026-01-03'
		WHERE upper(regexp_replace(order_ref, '[^[:alnum:]]', '', 'g')) = '30276543217654321'`)
	got, err = f.svc.DeliveredAt(ctx, f.hh.A, []string{"302-7654321-7654321"})
	if at, ok := got["302-7654321-7654321"]; err != nil || !ok || !at.Equal(time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("manual delivery = %v %v", got, err)
	}
	// The spouse has no orders of A's (private, and own orders only).
	if b, err := f.svc.DeliveredAt(ctx, f.hh.B, []string{"302-1234567-1234567"}); err != nil || len(b) != 0 {
		t.Fatalf("spouse = %v %v", b, err)
	}
	if none, err := f.svc.DeliveredAt(ctx, f.hh.A, nil); err != nil || len(none) != 0 {
		t.Fatalf("no refs = %v %v", none, err)
	}
}
