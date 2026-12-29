package shipments

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/riverqueue/river"

	"github.com/siriusfreak/lifeholder/internal/shipments/port"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/jobstest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

func TestTrackWorker(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	sh := f.add(t, f.hh.A, AddInput{TrackingNumber: "00340434161094000501", Visibility: scope.Household})
	w := NewTrackWorker(f.db, f.svc, discard)
	run := func(s scope.Scope) {
		t.Helper()
		if _, err := jobstest.Run(t, f.db, w, TrackArgs{ScopedArgs: jobs.Scoped(s), ShipmentID: sh.ID}, nil); err != nil {
			t.Fatalf("work: %v", err)
		}
	}

	// In transit, out for delivery: history grows, status changes are published to the household.
	at1 := t0.Add(-2 * time.Hour)
	eta := t0.Add(5 * time.Hour)
	f.dhl.set(Status{Code: StatusInTransit, Text: "Paketzentrum", At: &at1, ETAFrom: &eta},
		[]Event{{At: at1, Code: StatusInTransit, Description: "Paketzentrum"}}, nil)
	run(f.hh.A)
	got, err := f.svc.Get(ctx, f.hh.A, sh.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != StatusInTransit || got.ETAFrom == nil || len(got.Events) != 1 || got.LastCheckedAt == nil ||
		got.NextCheckAt == nil || !got.NextCheckAt.Equal(t0.Add(DefaultCadence()[StatusInTransit])) {
		t.Fatalf("after first poll = %+v", got)
	}

	// Ready for pickup: shipment.delivered fires (the user can go and get it), polling goes on.
	f.clock.Advance(DefaultPollInterval)
	at2 := t0.Add(time.Hour)
	f.dhl.set(Status{Code: StatusReadyForPickup, Text: "Packstation", At: &at2, PickupPoint: "Packstation 123, Berlin"},
		[]Event{{At: at1, Code: StatusInTransit, Description: "Paketzentrum"}, {At: at2, Code: StatusReadyForPickup, Description: "Packstation"}}, nil)
	run(f.hh.A)
	got, _ = f.svc.Get(ctx, f.hh.A, sh.ID)
	if got.Status != StatusReadyForPickup || got.PickupPoint != "Packstation 123, Berlin" || len(got.Events) != 2 || got.NextCheckAt == nil {
		t.Fatalf("after pickup = %+v", got)
	}

	// Delivered: terminal, polling stops, a further job does not call the carrier.
	f.clock.Advance(DefaultPollInterval)
	at3 := t0.Add(3 * time.Hour)
	f.dhl.set(Status{Code: StatusDelivered, Text: "Abgeholt", At: &at3}, []Event{{At: at3, Code: StatusDelivered, Description: "Abgeholt"}}, nil)
	run(f.hh.A)
	got, _ = f.svc.Get(ctx, f.hh.A, sh.ID)
	if got.Status != StatusDelivered || got.NextCheckAt != nil || got.DeliveredAt == nil || got.PickupPoint != "" {
		t.Fatalf("after delivery = %+v", got)
	}
	calls := f.dhl.calls
	run(f.hh.A)
	if f.dhl.calls != calls {
		t.Error("a delivered parcel was polled again")
	}
	wantKinds := []string{KindCreated, KindStatusChanged, KindStatusChanged, KindDelivered, KindStatusChanged}
	if got := kinds(f.eventsFor(t, f.hh.B, sh.ID)); !slices.Equal(got, wantKinds) {
		t.Errorf("spouse sees events %v, want %v", got, wantKinds)
	}
}

func TestTrackWorkerFailures(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	sh := f.add(t, f.hh.A, AddInput{TrackingNumber: "00340434161094000501"})
	w := NewTrackWorker(f.db, f.svc, discard)
	args := TrackArgs{ScopedArgs: jobs.Scoped(f.hh.A), ShipmentID: sh.ID}

	// Not scanned yet: nothing stored, still polled later.
	f.dhl.set(Status{}, nil, ErrUnknownNumber)
	if _, err := jobstest.Run(t, f.db, w, args, nil); err != nil {
		t.Fatal(err)
	}
	got, _ := f.svc.Get(ctx, f.hh.A, sh.ID)
	if got.Status != StatusPending || got.LastCheckedAt == nil || got.NextCheckAt == nil {
		t.Fatalf("unknown number = %+v", got)
	}

	// Rate limited: snoozed, not failed.
	f.dhl.set(Status{}, nil, &jobs.RateLimitError{Service: "dhl", RetryAfter: time.Minute})
	res, err := jobstest.Run(t, f.db, w, args, nil)
	if err != nil || res.EventKind != river.EventKindJobSnoozed {
		t.Fatalf("rate limit: %v %+v", err, res)
	}

	// Any other carrier error moves the parcel to its next regular poll and is not retried.
	f.db.MustExec(t, f.hh.A, `UPDATE shipments SET next_check_at = $2 WHERE id = $1`, sh.ID, f.clock.Now().Add(-time.Minute))
	f.dhl.set(Status{}, nil, errors.New("dhl: HTTP 400"))
	res, err = jobstest.Run(t, f.db, w, args, nil)
	if err != nil || res.EventKind != river.EventKindJobCancelled {
		t.Fatalf("carrier error: %v %+v", err, res)
	}
	if got, _ := f.svc.Get(ctx, f.hh.A, sh.ID); got.NextCheckAt == nil || got.NextCheckAt.Before(f.clock.Now().Add(time.Hour)) {
		t.Fatalf("carrier error left the parcel due: %v", got.NextCheckAt)
	}

	// The spouse's scope cannot see A's private parcel: cancelled.
	res, err = jobstest.Run(t, f.db, w, TrackArgs{ScopedArgs: jobs.Scoped(f.hh.B), ShipmentID: sh.ID}, nil)
	if err != nil || res.EventKind != river.EventKindJobCancelled {
		t.Fatalf("wrong scope: %v %+v", err, res)
	}

	// Past the polling horizon a not-found number is given up. created_at is the database's
	// now(), not the fake clock: pin it to the fake clock so the horizon does not depend on the
	// wall-clock time the test runs at.
	f.db.MustExec(t, f.hh.A, `UPDATE shipments SET created_at = $1 WHERE id = $2`, f.clock.Now(), sh.ID)
	f.clock.Advance(DefaultHorizon + time.Hour)
	f.dhl.set(Status{}, nil, ErrUnknownNumber)
	if _, err := jobstest.Run(t, f.db, w, args, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.svc.Get(ctx, f.hh.A, sh.ID); got.NextCheckAt != nil {
		t.Errorf("still polled after the horizon: %v", got.NextCheckAt)
	}
}

func TestPolling(t *testing.T) {
	f := newFixture(t)
	due := f.add(t, f.hh.A, AddInput{TrackingNumber: "00340434161094000501"})
	f.add(t, f.hh.A, AddInput{TrackingNumber: "H1003210812345678901"}) // mail-only: never due
	spouse := f.add(t, f.hh.B, AddInput{TrackingNumber: "JJD000390000000000152"})
	f.clock.Advance(DefaultCadence()[StatusPending] + time.Minute)
	f.jobs.reset()

	// The periodic job enumerates members only (system path) ...
	if _, err := jobstest.Run(t, f.db, NewPollWorker(f.db, f.jobs), PollArgs{}, nil); err != nil {
		t.Fatal(err)
	}
	var members []scope.Scope
	for _, a := range f.jobs.args {
		if p, ok := a.(PollUserArgs); ok {
			members = append(members, p.Scope())
		}
	}
	if !slices.Contains(members, f.hh.A) || !slices.Contains(members, f.hh.B) {
		t.Fatalf("fan-out = %v", members)
	}

	// ... and each member's job queues only that member's due parcels.
	f.jobs.reset()
	pu := NewPollUserWorker(f.db, f.svc, f.jobs)
	if _, err := jobstest.Run(t, f.db, pu, PollUserArgs{ScopedArgs: jobs.Scoped(f.hh.A)}, nil); err != nil {
		t.Fatal(err)
	}
	if got := f.jobs.trackJobs(); len(got) != 1 || got[0].ShipmentID != due.ID || got[0].Scope() != f.hh.A {
		t.Fatalf("A's due parcels = %+v", got)
	}
	f.jobs.reset()
	if _, err := jobstest.Run(t, f.db, pu, PollUserArgs{ScopedArgs: jobs.Scoped(f.hh.B)}, nil); err != nil {
		t.Fatal(err)
	}
	if got := f.jobs.trackJobs(); len(got) != 1 || got[0].ShipmentID != spouse.ID {
		t.Fatalf("B's due parcels = %+v", got)
	}
	if PeriodicPoll() == nil {
		t.Fatal("no periodic job")
	}
}

// pollCarrier is a scripted adapter that must not be asked about one parcel more often than every
// minPoll (the optional direct adapters' 4 h).
type pollCarrier struct {
	fakeCarrier
	minPoll time.Duration
}

func (p *pollCarrier) MinPollInterval() time.Duration { return p.minPoll }

// A permanent refusal of a direct adapter (an unexpected JSON 4xx) is not asked again before the
// adapter's 4 h minimum.
func TestTrackWorkerCarrierErrorReschedules(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	c := &pollCarrier{fakeCarrier: fakeCarrier{id: Hermes, err: errors.New("example: HTTP 422")}, minPoll: 4 * time.Hour}
	f.svc.carriers[Hermes] = c
	sh := f.add(t, f.hh.A, AddInput{TrackingNumber: "H1003210812345678901"})
	f.db.MustExec(t, f.hh.A, `UPDATE shipments SET next_check_at = $2 WHERE id = $1`, sh.ID, f.clock.Now().Add(-time.Minute))
	res, err := jobstest.Run(t, f.db, NewTrackWorker(f.db, f.svc, discard), TrackArgs{ScopedArgs: jobs.Scoped(f.hh.A), ShipmentID: sh.ID}, nil)
	if err != nil || res.EventKind != river.EventKindJobCancelled || c.calls != 1 {
		t.Fatalf("refusal: %v %+v (%d calls)", err, res, c.calls)
	}
	got, _ := f.svc.Get(ctx, f.hh.A, sh.ID)
	if got.NextCheckAt == nil || got.NextCheckAt.Before(f.clock.Now().Add(c.minPoll)) {
		t.Fatalf("next = %v", got.NextCheckAt)
	}
}

// Milestones that are days without a time (a tracking page's «DD.MM.»: local midnight, a status
// without a time): a «delivered» dated today is applied even after an event from earlier today (a
// mail at 08:00 saying «in Zustellung»), not dropped as stale.
func TestTrackWorkerDateOnlyMilestones(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	day := func(d int) time.Time { return time.Date(2026, 11, d, 0, 0, 0, 0, berlin) }
	c := &pollCarrier{fakeCarrier: fakeCarrier{id: DPD, status: Status{Code: StatusDelivered, Text: "Zugestellt"},
		events: []Event{{At: day(18), Code: StatusPending, Description: "Paketinfo übergeben"},
			{At: day(19), Code: StatusInTransit, Description: "Paket unterwegs"},
			{At: day(20), Code: StatusInTransit, Description: "Paket im Paketzustellzentrum"},
			{At: day(20), Code: StatusOutForDelivery, Description: "Paket in Zustellung"},
			{At: day(20), Code: StatusDelivered, Description: "Paket zugestellt"}}}, minPoll: 4 * time.Hour}
	f.svc.carriers[DPD] = c
	sh := f.add(t, f.hh.A, AddInput{TrackingNumber: "09999999999901", Carrier: DPD})
	earlier := t0.Add(-time.Hour) // 09:00 Berlin, the same day as the milestones
	f.db.MustExec(t, f.hh.A, `UPDATE shipments SET status = 'out_for_delivery', last_event_at = $2, next_check_at = $3 WHERE id = $1`,
		sh.ID, earlier, f.clock.Now().Add(-time.Minute))
	if _, err := jobstest.Run(t, f.db, NewTrackWorker(f.db, f.svc, discard), TrackArgs{ScopedArgs: jobs.Scoped(f.hh.A), ShipmentID: sh.ID}, nil); err != nil {
		t.Fatal(err)
	}
	got, err := f.svc.Get(ctx, f.hh.A, sh.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != StatusDelivered || len(got.Events) != 5 || c.calls != 1 {
		t.Fatalf("after poll = %+v (%d calls)", got, c.calls)
	}
	// Delivered on the Delivered milestone's day, not at the poll.
	if want := day(20); got.DeliveredAt == nil || !got.DeliveredAt.Equal(want) {
		t.Errorf("delivered_at = %v, want %v", got.DeliveredAt, want)
	}
}

// An adapter that answers a status without events or time (a lookup by number alone): a change is
// news at the poll, so a pickup reached days after the last mail is not closed early by the 10-day
// pickup hold.
func TestTrackWorkerStatusWithoutEvents(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	c := &pollCarrier{fakeCarrier: fakeCarrier{id: GLS, status: Status{Code: StatusReadyForPickup,
		Text: "Das Paket liegt im PaketShop zur Abholung bereit."}}, minPoll: 4 * time.Hour}
	f.svc.carriers[GLS] = c
	mailAt := t0.Add(-8 * oneDay)
	id, err := f.svc.RecordFromMail(ctx, A, port.MailShipment{TrackingNumber: "99999999901", Carrier: "gls", Status: "in_transit",
		At: &mailAt, EmailID: uuid.New()})
	if err != nil {
		t.Fatal(err)
	}
	poll := func() {
		t.Helper()
		f.db.MustExec(t, A, `UPDATE shipments SET next_check_at = $2 WHERE id = $1`, id, f.clock.Now().Add(-time.Minute))
		if _, err := jobstest.Run(t, f.db, NewTrackWorker(f.db, f.svc, discard), TrackArgs{ScopedArgs: jobs.Scoped(A), ShipmentID: id}, nil); err != nil {
			t.Fatal(err)
		}
	}
	poll()
	sh, err := f.svc.Get(ctx, A, id)
	if err != nil {
		t.Fatal(err)
	}
	if sh.Status != StatusReadyForPickup || sh.LastEventAt == nil || !sh.LastEventAt.Equal(t0) || len(sh.Events) != 2 {
		t.Fatalf("after poll = %+v", sh)
	}
	// The same answer again is no news: no second entry, last_event_at stays.
	f.clock.Advance(c.minPoll)
	poll()
	if sh, _ = f.svc.Get(ctx, A, id); len(sh.Events) != 2 || !sh.LastEventAt.Equal(t0) {
		t.Fatalf("repeated answer = %+v", sh)
	}
	// 11 days after the mail, 3 since the pickup was seen: still waiting, not pickup_expired.
	f.clock.Advance(3*oneDay - c.minPoll)
	if r, err := f.svc.Expire(ctx, A); err != nil || r.Exceptions != 0 {
		t.Fatalf("expire: %+v %v", r, err)
	}
	if sh, _ = f.svc.Get(ctx, A, id); sh.Status != StatusReadyForPickup || sh.ClosedReason != ClosedNone {
		t.Fatalf("after expire = %+v", sh)
	}
}
