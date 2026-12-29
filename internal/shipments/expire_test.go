package shipments

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/shipments/port"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/jobstest"
)

func TestExpireRule(t *testing.T) {
	now := t0
	ago := func(d time.Duration) *time.Time {
		x := now.Add(-d)
		return &x
	}
	const h, day = time.Hour, 24 * time.Hour
	parcel := func(st StatusCode, news time.Duration) Shipment {
		return Shipment{Status: st, LastEventAt: ago(news), CreatedAt: now.Add(-100 * day)}
	}
	// No news since the carrier stopped knowing the number.
	unknown := parcel(StatusPending, ExpireUnknownNumber+2*h)
	unknown.UnknownSince = ago(ExpireUnknownNumber + h)
	unknownFresh := unknown
	unknownFresh.UnknownSince = ago(ExpireUnknownNumber - h)
	// The API does not know it, but a mail reported it since: mail-only thresholds.
	unknownByMail := parcel(StatusOutForDelivery, day)
	unknownByMail.UnknownSince = ago(ExpireUnknownNumber + day)
	unknownByMailOld := parcel(StatusOutForDelivery, ExpireOutForDelivery+h)
	unknownByMailOld.UnknownSince = ago(ExpireUnknownNumber + day)
	pickupProblem := parcel(StatusException, PickupHold+ExpireException-h)
	pickupProblem.ClosedReason = ClosedPickupExpired
	pickupProblemOld := parcel(StatusException, PickupHold+ExpireException+h)
	pickupProblemOld.ClosedReason = ClosedPickupExpired
	mailOnly := parcel(StatusInTransit, 2*day)
	mailOnly.LastEventAt = nil
	mailOnly.MailAt = ago(ExpireMailOnly + h) // only a mail without status: its date counts
	tests := []struct {
		name string
		sh   Shipment
		api  bool
		want *expireVerdict
	}{
		{"mail-only out for delivery, just under", parcel(StatusOutForDelivery, ExpireOutForDelivery-h), false, nil},
		{"mail-only out for delivery, just over", parcel(StatusOutForDelivery, ExpireOutForDelivery+h), false, &expireVerdict{StatusExpired, ClosedStale}},
		{"mail-only in transit, under", parcel(StatusInTransit, ExpireMailOnly-h), false, nil},
		{"mail-only in transit, over", parcel(StatusInTransit, ExpireMailOnly+h), false, &expireVerdict{StatusExpired, ClosedStale}},
		{"mail-only pending, over", parcel(StatusPending, ExpireMailOnly+h), false, &expireVerdict{StatusExpired, ClosedStale}},
		{"mail-only by mail date", mailOnly, false, &expireVerdict{StatusExpired, ClosedStale}},
		{"api out for delivery is polled", parcel(StatusOutForDelivery, ExpireMailOnly+h), true, nil},
		{"api without events, under", parcel(StatusInTransit, ExpireAPI-h), true, nil},
		{"api without events, over", parcel(StatusInTransit, ExpireAPI+h), true, &expireVerdict{StatusExpired, ClosedStale}},
		{"api unknown number, over", unknown, true, &expireVerdict{StatusExpired, ClosedUnknownNumber}},
		{"api unknown number, under", unknownFresh, true, nil},
		{"api unknown number, mail news since", unknownByMail, true, nil},
		{"api unknown number, mail news since but stale", unknownByMailOld, true, &expireVerdict{StatusExpired, ClosedStale}},
		{"pickup, under", parcel(StatusReadyForPickup, PickupHold-h), true, nil},
		{"pickup, over", parcel(StatusReadyForPickup, PickupHold+h), false, &expireVerdict{StatusException, ClosedPickupExpired}},
		{"pickup long over", parcel(StatusReadyForPickup, PickupHold+ExpireException+h), true, &expireVerdict{StatusExpired, ClosedPickupExpired}},
		{"pickup problem, under", pickupProblem, true, nil},
		{"pickup problem, over", pickupProblemOld, true, &expireVerdict{StatusExpired, ClosedPickupExpired}},
		{"exception, under", parcel(StatusException, ExpireException-h), false, nil},
		{"exception, over", parcel(StatusException, ExpireException+h), true, &expireVerdict{StatusExpired, ClosedStale}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := expireRule(tc.sh, tc.api, now)
			if tc.want == nil {
				if ok {
					t.Fatalf("closed as %+v", got)
				}
				return
			}
			if !ok || got != *tc.want {
				t.Fatalf("got %+v %v, want %+v", got, ok, *tc.want)
			}
		})
	}
}

func TestExpireRun(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	at := func(d time.Duration) *time.Time {
		x := t0.Add(-d)
		return &x
	}
	const day = 24 * time.Hour
	record := func(number, carrier, status string, ago time.Duration) uuid.UUID {
		t.Helper()
		id, err := f.svc.RecordFromMail(ctx, A, port.MailShipment{TrackingNumber: number, Carrier: carrier, Status: status,
			At: at(ago), EmailID: uuid.New()})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	staleAmazon := record("TBA123456789001", "amazon_logistics", "out_for_delivery", 5*day)
	freshAmazon := record("TBA123456789002", "amazon_logistics", "out_for_delivery", day)
	pickup := record("00340434161094000011", "dhl", "ready_for_pickup", 12*day)
	delivered := record("00340434161094000012", "dhl", "delivered", 25*day)
	f.db.MustExec(t, A, `UPDATE shipments SET created_at = $1`, t0.Add(-26*day))
	f.jobs.reset()

	res, err := jobstest.Run(t, f.db, NewExpireUserWorker(f.svc, discard), ExpireUserArgs{ScopedArgs: jobs.Scoped(A)}, nil)
	if err != nil {
		t.Fatalf("expire: %v %+v", err, res)
	}
	get := func(id uuid.UUID) Shipment {
		t.Helper()
		sh, err := f.svc.Get(ctx, A, id)
		if err != nil {
			t.Fatal(err)
		}
		return sh
	}
	if sh := get(staleAmazon); sh.Status != StatusExpired || sh.ClosedReason != ClosedStale || sh.NextCheckAt != nil ||
		len(sh.Events) != 2 || sh.Events[0].Code != StatusExpired || !sh.LastEventAt.Equal(*at(5 * day)) {
		t.Errorf("stale = %+v", sh)
	}
	if sh := get(freshAmazon); sh.Status != StatusOutForDelivery || sh.ClosedReason != ClosedNone {
		t.Errorf("fresh = %+v", sh)
	}
	if sh := get(pickup); sh.Status != StatusException || sh.ClosedReason != ClosedPickupExpired || sh.NextCheckAt != nil {
		t.Errorf("pickup = %+v", sh)
	}
	if sh := get(delivered); sh.Status != StatusDelivered {
		t.Errorf("delivered = %+v", sh)
	}
	// The closing history entry is the system's; the status change is published (origin system).
	var sources []string
	err = f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT source FROM shipment_events WHERE shipment_id = $1 ORDER BY occurred_at`, staleAmazon)
		if err != nil {
			return err
		}
		sources, err = pgx.CollectRows(rows, pgx.RowTo[string])
		return err
	})
	if err != nil || !slices.Equal(sources, []string{"mail", "system"}) {
		t.Errorf("event sources = %v %v", sources, err)
	}
	if got := kinds(f.eventsFor(t, A, staleAmazon)); !slices.Equal(got, []string{KindCreated, KindStatusChanged, KindStatusChanged}) {
		t.Errorf("events = %v", got)
	}
	// The agent's list leaves expired parcels out unless asked; the «active» list never has them.
	page, err := f.svc.List(ctx, A, ListFilter{HideExpired: true})
	if err != nil || page.Total != 3 {
		t.Errorf("hide expired: total %d %v", page.Total, err)
	}
	if page, _ := f.svc.List(ctx, A, ListFilter{ActiveOnly: true}); page.Total != 2 {
		t.Errorf("active total = %d", page.Total)
	}
	if page, _ := f.svc.List(ctx, A, ListFilter{}); page.Total != 4 {
		t.Errorf("all total = %d", page.Total)
	}

	// A second run changes nothing; later the pickup problem expires too, keeping its reason.
	before := len(f.eventsFor(t, A, pickup))
	if r, err := f.svc.Expire(ctx, A); err != nil || r != (ExpireResult{}) {
		t.Fatalf("second run: %+v %v", r, err)
	}
	if after := len(f.eventsFor(t, A, pickup)); after != before {
		t.Errorf("second run published %d events", after-before)
	}
	f.clock.Advance(ExpireException)
	if r, err := f.svc.Expire(ctx, A); err != nil || r.Expired != 2 {
		t.Fatalf("later run: %+v %v", r, err)
	}
	if sh := get(pickup); sh.Status != StatusExpired || sh.ClosedReason != ClosedPickupExpired {
		t.Errorf("pickup later = %+v", sh)
	}

	// Fresh news reopens an expired parcel and clears the reason; an old mail does not.
	f.clock.Set(t0)
	record("TBA123456789001", "amazon_logistics", "in_transit", 40*day)
	if sh := get(staleAmazon); sh.Status != StatusExpired {
		t.Errorf("old mail reopened: %+v", sh)
	}
	record("TBA123456789001", "amazon_logistics", "delivered", 0)
	if sh := get(staleAmazon); sh.Status != StatusDelivered || sh.ClosedReason != ClosedNone {
		t.Errorf("fresh delivery = %+v", sh)
	}
}

// The pickup to-do of a parcel the expire run turned into pickup_expired is closed by the
// purchases sync (the «Забрать посылку» task of the pipeline seed).
func TestExpiredPickupClosesTask(t *testing.T) {
	f := newPurchaseFixture(t)
	ctx := context.Background()
	at := t0.Add(-11 * 24 * time.Hour)
	id, err := f.svc.RecordFromMail(ctx, f.hh.A, port.MailShipment{TrackingNumber: "00340434161094000021", Carrier: "dhl",
		Status: "ready_for_pickup", At: &at, EmailID: uuid.New()})
	if err != nil {
		t.Fatal(err)
	}
	// Under the to-do's own staleness (14 days) only the expire run closes it.
	if _, err := f.svc.Expire(ctx, f.hh.A); err != nil {
		t.Fatal(err)
	}
	f.sync(t, f.hh.A)
	if !slices.Contains(f.tasks.closed, "pickup:"+id.String()) {
		t.Errorf("closed = %v", f.tasks.closed)
	}
}
