package shipments

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/siriusfreak/lifeholder/internal/shipments/port"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/jobstest"
)

const oneDay = 24 * time.Hour

// The polling horizon counts from the parcel's real age (the mail's date), not from when the mail
// backfill created the row.
func TestRecordFromMailRealAge(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	mail := func(number, status string, ago time.Duration) Shipment {
		t.Helper()
		at := t0.Add(-ago)
		id, err := f.svc.RecordFromMail(ctx, A, port.MailShipment{TrackingNumber: number, Carrier: "dhl", Status: status,
			At: &at, EmailID: uuid.New()})
		if err != nil {
			t.Fatal(err)
		}
		sh, err := f.svc.Get(ctx, A, id)
		if err != nil {
			t.Fatal(err)
		}
		return sh
	}
	// A recent mail without status: polled, mail_at kept, no carrier call recorded.
	fresh := mail("00340434161094000101", "", 2*oneDay)
	if fresh.Status != StatusPending || fresh.NextCheckAt == nil || fresh.MailAt == nil || !fresh.MailAt.Equal(t0.Add(-2*oneDay)) ||
		fresh.LastCheckedAt != nil || len(f.jobs.trackJobs()) != 1 {
		t.Fatalf("fresh = %+v jobs %v", fresh, f.jobs.trackJobs())
	}
	// A mail status does not count as a carrier check either.
	withStatus := mail("00340434161094000102", "in_transit", oneDay)
	if withStatus.Status != StatusInTransit || withStatus.LastCheckedAt != nil || withStatus.NextCheckAt == nil {
		t.Fatalf("mail status = %+v", withStatus)
	}
	// Older than MailStaleAfter: created closed, never polled.
	f.jobs.reset()
	old := mail("00340434161094000103", "", 40*oneDay)
	oldTransit := mail("00340434161094000104", "in_transit", 40*oneDay)
	if old.Status != StatusExpired || old.ClosedReason != ClosedStale || old.NextCheckAt != nil ||
		oldTransit.Status != StatusExpired || oldTransit.NextCheckAt != nil || len(oldTransit.Events) != 1 || len(f.jobs.trackJobs()) != 0 {
		t.Fatalf("old = %+v / %+v jobs %v", old, oldTransit, f.jobs.trackJobs())
	}
	// ... unless the old mail says it arrived.
	if d := mail("00340434161094000105", "delivered", 40*oneDay); d.Status != StatusDelivered || d.ClosedReason != ClosedNone {
		t.Fatalf("old delivery = %+v", d)
	}
	// Within MailStaleAfter but past the horizon of a shorter-horizon carrier is a nextCheck matter.
	if f.svc.nextCheck(DHL, StatusInTransit, t0.Add(-DefaultHorizon-time.Hour), t0) != nil {
		t.Error("polled past the horizon")
	}
	if n := f.svc.nextCheck(DHL, StatusOutForDelivery, t0.Add(-oneDay), t0); n == nil || !n.Equal(t0.Add(time.Hour)) {
		t.Errorf("out for delivery next = %v", n)
	}
	// A later mail about a known parcel moves mail_at forward, never back.
	at := t0.Add(-time.Hour)
	if _, err := f.svc.RecordFromMail(ctx, A, port.MailShipment{TrackingNumber: "00340434161094000101", Carrier: "dhl", At: &at,
		EmailID: uuid.New()}); err != nil {
		t.Fatal(err)
	}
	early := t0.Add(-5 * oneDay)
	if _, err := f.svc.RecordFromMail(ctx, A, port.MailShipment{TrackingNumber: "00340434161094000101", Carrier: "dhl", At: &early,
		EmailID: uuid.New()}); err != nil {
		t.Fatal(err)
	}
	if sh, _ := f.svc.Get(ctx, A, fresh.ID); sh.MailAt == nil || !sh.MailAt.Equal(at) || sh.DaysSinceNews(t0) != 0 {
		t.Errorf("mail_at = %v", sh.MailAt)
	}
}

// PollUserWorker arms parcels without a next poll: API carriers only, fresh, not terminal, not
// given up as unknown numbers.
func TestPollArmsUnscheduled(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	add := func(number string) Shipment { return f.add(t, A, AddInput{TrackingNumber: number}) }
	fresh := add("00340434161094000201")
	old := add("00340434161094000202")
	delivered := add("00340434161094000203")
	unknown := add("00340434161094000204")
	hermes := add("H1003210812345678901")
	f.db.MustExec(t, A, `UPDATE shipments SET next_check_at = NULL, created_at = $1`, t0.Add(-time.Hour))
	f.db.MustExec(t, A, `UPDATE shipments SET created_at = $2 WHERE id = $1`, old.ID, t0.Add(-DefaultHorizon-oneDay))
	f.db.MustExec(t, A, `UPDATE shipments SET status = 'delivered' WHERE id = $1`, delivered.ID)
	f.db.MustExec(t, A, `UPDATE shipments SET unknown_since = $2 WHERE id = $1`, unknown.ID, t0.Add(-UnknownNumberCutoff-time.Hour))
	f.jobs.reset()
	if _, err := jobstest.Run(t, f.db, NewPollUserWorker(f.db, f.svc, f.jobs), PollUserArgs{ScopedArgs: jobs.Scoped(A)}, nil); err != nil {
		t.Fatal(err)
	}
	got := f.jobs.trackJobs()
	if len(got) != 1 || got[0].ShipmentID != fresh.ID {
		t.Fatalf("queued %+v, want only %s", got, fresh.ID)
	}
	for _, id := range []uuid.UUID{old.ID, delivered.ID, unknown.ID, hermes.ID} {
		if sh, _ := f.svc.Get(ctx, A, id); sh.NextCheckAt != nil {
			t.Errorf("%s armed: %+v", id, sh)
		}
	}
}

// Three days of «number unknown» stop polling; a later answer with the parcel clears the mark.
// An adapter that is off moves the next poll without recording a call.
func TestUnknownNumberCutoff(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	sh := f.add(t, A, AddInput{TrackingNumber: "00340434161094000301"})
	f.db.MustExec(t, A, `UPDATE shipments SET created_at = $1`, t0)
	w := NewTrackWorker(f.db, f.svc, discard)
	args := TrackArgs{ScopedArgs: jobs.Scoped(A), ShipmentID: sh.ID}
	run := func() Shipment {
		t.Helper()
		if _, err := jobstest.Run(t, f.db, w, args, nil); err != nil {
			t.Fatal(err)
		}
		got, err := f.svc.Get(ctx, A, sh.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	f.dhl.set(Status{}, nil, ErrUnknownNumber)
	first := run()
	if first.UnknownSince == nil || !first.UnknownSince.Equal(t0) || first.NextCheckAt == nil || first.LastCheckedAt == nil {
		t.Fatalf("first unknown = %+v", first)
	}
	f.clock.Advance(UnknownNumberCutoff - time.Hour)
	if got := run(); !got.UnknownSince.Equal(t0) || got.NextCheckAt == nil {
		t.Fatalf("within cutoff = %+v", got)
	}
	f.clock.Advance(2 * time.Hour)
	if got := run(); got.NextCheckAt != nil {
		t.Fatalf("past cutoff still polled: %+v", got)
	}
	// The user refreshes; this time the carrier knows it.
	at := f.clock.Now().Add(-time.Hour)
	f.dhl.set(Status{Code: StatusInTransit, At: &at}, []Event{{At: at, Code: StatusInTransit, Description: "Paketzentrum"}}, nil)
	if got := run(); got.UnknownSince != nil || got.Status != StatusInTransit || got.NextCheckAt == nil {
		t.Fatalf("after success = %+v", got)
	}

	// Switched off: next poll at the end of the pause (at most unavailableRecheck away),
	// last_checked_at untouched.
	checked := run().LastCheckedAt
	f.clock.Advance(time.Hour)
	until := f.clock.Now().Add(5 * time.Hour)
	f.dhl.set(Status{}, nil, &UnavailableError{Service: "dhl", Until: until, Reason: "test"})
	if got := run(); got.NextCheckAt == nil || !got.NextCheckAt.Equal(until) || !got.LastCheckedAt.Equal(*checked) {
		t.Fatalf("unavailable = %+v", got)
	}
	long := f.clock.Now().Add(20 * time.Hour)
	f.dhl.set(Status{}, nil, &UnavailableError{Service: "dhl", Until: long, Reason: "test"})
	if got := run(); got.NextCheckAt == nil || !got.NextCheckAt.Equal(f.clock.Now().Add(unavailableRecheck)) {
		t.Fatalf("long pause = %+v", got)
	}
}

// A key rejected «until restart» does not park parcels for good: after a restart with a working
// key they are due again within unavailableRecheck.
func TestSwitchOffUntilRestartKeepsParcelsDue(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	sh := f.add(t, A, AddInput{TrackingNumber: "00340434161094000311"})
	f.db.MustExec(t, A, `UPDATE shipments SET created_at = $1, next_check_at = $1 WHERE id = $2`, t0, sh.ID)
	f.dhl.set(Status{}, nil, &UnavailableError{Service: "dhl", Until: t0.Add(UntilRestart), Reason: "key rejected"})
	if _, err := jobstest.Run(t, f.db, NewTrackWorker(f.db, f.svc, discard), TrackArgs{ScopedArgs: jobs.Scoped(A), ShipmentID: sh.ID}, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.svc.Get(ctx, A, sh.ID); got.NextCheckAt == nil || got.NextCheckAt.After(t0.Add(unavailableRecheck)) {
		t.Fatalf("switched off: next = %v", got.NextCheckAt)
	}
	// Restart with a corrected key (a new gate): the next poll run queues the parcel.
	at := t0
	f.dhl.set(Status{Code: StatusInTransit, At: &at}, nil, nil)
	f.clock.Advance(unavailableRecheck)
	f.jobs.reset()
	if _, err := jobstest.Run(t, f.db, NewPollUserWorker(f.db, f.svc, f.jobs), PollUserArgs{ScopedArgs: jobs.Scoped(A)}, nil); err != nil {
		t.Fatal(err)
	}
	if got := f.jobs.trackJobs(); len(got) != 1 || got[0].ShipmentID != sh.ID {
		t.Fatalf("after restart queued %+v", got)
	}
}

// A pickup the expire run turned into exception/pickup_expired stays closed: the poll does not
// re-arm it, and the carrier repeating the old ready_for_pickup (a refresh) changes nothing.
func TestPickupExpiredDoesNotFlap(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	at := t0.Add(-11 * oneDay)
	id, err := f.svc.RecordFromMail(ctx, A, port.MailShipment{TrackingNumber: "00340434161094000321", Carrier: "dhl",
		Status: "ready_for_pickup", At: &at, EmailID: uuid.New()})
	if err != nil {
		t.Fatal(err)
	}
	if r, err := f.svc.Expire(ctx, A); err != nil || r.Exceptions != 1 {
		t.Fatalf("expire: %+v %v", r, err)
	}
	before := len(f.eventsFor(t, A, id))
	f.dhl.set(Status{Code: StatusReadyForPickup, At: &at, PickupPoint: "Filiale"},
		[]Event{{At: at, Code: StatusReadyForPickup, Description: "Abholbereit"}}, nil)
	f.jobs.reset()
	if _, err := jobstest.Run(t, f.db, NewPollUserWorker(f.db, f.svc, f.jobs), PollUserArgs{ScopedArgs: jobs.Scoped(A)}, nil); err != nil {
		t.Fatal(err)
	}
	if got := f.jobs.trackJobs(); len(got) != 0 {
		t.Fatalf("closed pickup re-armed: %+v", got)
	}
	if _, err := jobstest.Run(t, f.db, NewTrackWorker(f.db, f.svc, discard), TrackArgs{ScopedArgs: jobs.Scoped(A), ShipmentID: id}, nil); err != nil {
		t.Fatal(err)
	}
	sh, _ := f.svc.Get(ctx, A, id)
	if sh.Status != StatusException || sh.ClosedReason != ClosedPickupExpired || sh.NextCheckAt != nil {
		t.Fatalf("after refresh = %+v", sh)
	}
	if after := len(f.eventsFor(t, A, id)); after != before {
		t.Errorf("refresh published %d events", after-before)
	}
	// Newer news does move it (the parcel was picked up after all).
	later := t0.Add(-time.Hour)
	f.dhl.set(Status{Code: StatusDelivered, At: &later}, nil, nil)
	if _, err := jobstest.Run(t, f.db, NewTrackWorker(f.db, f.svc, discard), TrackArgs{ScopedArgs: jobs.Scoped(A), ShipmentID: id}, nil); err != nil {
		t.Fatal(err)
	}
	if sh, _ := f.svc.Get(ctx, A, id); sh.Status != StatusDelivered || sh.ClosedReason != ClosedNone {
		t.Fatalf("newer news = %+v", sh)
	}
}

// The API does not know the number, a mail reports it: the expire run leaves it to the mail-only
// thresholds instead of closing it as unknown_number.
func TestUnknownNumberWithFreshMailStaysOpen(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	at := t0.Add(-oneDay)
	id, err := f.svc.RecordFromMail(ctx, A, port.MailShipment{TrackingNumber: "00340434161094000331", Carrier: "dhl",
		Status: "out_for_delivery", At: &at, EmailID: uuid.New()})
	if err != nil {
		t.Fatal(err)
	}
	f.db.MustExec(t, A, `UPDATE shipments SET unknown_since = $2 WHERE id = $1`, id, t0.Add(-8*oneDay))
	if r, err := f.svc.Expire(ctx, A); err != nil || r != (ExpireResult{}) {
		t.Fatalf("expire: %+v %v", r, err)
	}
	if sh, _ := f.svc.Get(ctx, A, id); sh.Status != StatusOutForDelivery {
		t.Fatalf("closed despite fresh mail: %+v", sh)
	}
}

// A refresh of an expired parcel asks the carrier; fresh news reopens it, old news does not.
func TestRefreshExpiredParcel(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	sh := f.add(t, A, AddInput{TrackingNumber: "00340434161094000401"})
	f.db.MustExec(t, A, `UPDATE shipments SET status = 'expired', closed_reason = 'stale', next_check_at = NULL WHERE id = $1`, sh.ID)
	w := NewTrackWorker(f.db, f.svc, discard)
	args := TrackArgs{ScopedArgs: jobs.Scoped(A), ShipmentID: sh.ID}
	old := t0.Add(-40 * oneDay)
	f.dhl.set(Status{Code: StatusInTransit, At: &old}, []Event{{At: old, Code: StatusInTransit, Description: "alt"}}, nil)
	if _, err := jobstest.Run(t, f.db, w, args, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.svc.Get(ctx, A, sh.ID); got.Status != StatusExpired || got.ClosedReason != ClosedStale || got.NextCheckAt != nil {
		t.Fatalf("old news reopened: %+v", got)
	}
	fresh := t0.Add(-time.Hour)
	f.dhl.set(Status{Code: StatusOutForDelivery, At: &fresh}, []Event{{At: fresh, Code: StatusOutForDelivery, Description: "Zustellung"}}, nil)
	if _, err := jobstest.Run(t, f.db, w, args, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.svc.Get(ctx, A, sh.ID); got.Status != StatusOutForDelivery || got.ClosedReason != ClosedNone || got.NextCheckAt == nil {
		t.Fatalf("fresh news = %+v", got)
	}
}
