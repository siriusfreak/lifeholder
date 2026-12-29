package subscriptions

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/internal/subscriptions/port"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/module"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// household is the shared scenario: A pays Netflix from a private account, Vodafone (SEPA) and a
// PayPal subscription from the joint account, and buys Apple storage by card (mail only). The
// PayPal payments are linked to A's private Spotify receipts.
type household struct {
	priv, joint uuid.UUID
	spotify     []uuid.UUID // A's private receipts linked to the PayPal bookings
}

func seed(t *testing.T, f *fixture, netflixMonths int) household {
	t.Helper()
	A := f.hh.A
	h := household{priv: uuid.New(), joint: uuid.New()}
	f.bk.accs = []finport.AccountRef{{ID: h.priv, OwnerID: A.UserID, Name: "Girokonto", IBANTail: "1234"},
		{ID: h.joint, OwnerID: A.UserID, Name: "Gemeinschaftskonto", IBANTail: "4321", Shared: true}}
	f.bk.add(monthlyBookings(A.UserID, h.priv, false, "2026-01-05", netflixMonths, "13.99",
		finport.Booking{Name: "NETFLIX.COM", MerchantKey: "netflix", MerchantName: "Netflix", CategoryKey: "subscriptions.streaming"})...)
	f.bk.add(monthlyBookings(A.UserID, h.joint, true, "2025-12-28", 11, "39.99",
		finport.Booking{Name: "Vodafone GmbH", CreditorID: "DE98ZZZ09999999999", MandateRef: "VF-1", CategoryKey: "housing.internet"})...)
	paypal := monthlyBookings(A.UserID, h.joint, true, "2026-01-20", 10, "10.99",
		finport.Booking{Name: "PayPal Europe S.a.r.l. et Cie S.C.A", CreditorID: "LU96ZZZ0000000000000000058", MandateRef: "PP-1"})
	for i := range paypal {
		x := uuid.New()
		h.spotify = append(h.spotify, x)
		paypal[i].Payables = []finport.LinkedPayable{{ExtractionID: x, OwnerID: A.UserID}}
		on := paypal[i].BookingDate
		f.pay.items = append(f.pay.items, mailport.Payable{ID: x, OwnerID: A.UserID, Visibility: scope.Private, Kind: "receipt",
			Merchant: "Spotify", Total: dec("10.99"), Currency: "EUR", OccurredOn: &on})
	}
	f.bk.add(paypal...)
	for i := range 6 {
		on := addMonths(d("2026-06-01"), i)
		f.pay.items = append(f.pay.items, mailport.Payable{ID: uuid.New(), OwnerID: A.UserID, Visibility: scope.Private,
			Kind: "receipt", Merchant: "Apple Services", Total: dec("2.99"), Currency: "EUR", OccurredOn: &on})
	}
	return h
}

func TestRefreshDetectsWithPrivacy(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	seed(t, f, 11)
	res := f.refresh(t, A)
	if res.Detected != 4 {
		t.Fatalf("detected %+v", res)
	}
	mine := f.list(t, A)
	netflix, vodafone, paypal, apple := mine["Netflix"], mine["Vodafone GmbH"], mine["PayPal"], mine["Apple Services"]
	if netflix.ID == uuid.Nil || vodafone.ID == uuid.Nil || paypal.ID == uuid.Nil || apple.ID == uuid.Nil {
		t.Fatalf("subscriptions: %v", keys(mine))
	}
	if netflix.Visibility != scope.Private || vodafone.Visibility != scope.Household || paypal.Visibility != scope.Household ||
		apple.Visibility != scope.Private || apple.Origin != OriginMail || netflix.Origin != OriginBank {
		t.Errorf("visibility/origin: %s %s %s %s/%s", netflix.Visibility, vodafone.Visibility, paypal.Visibility, apple.Visibility, apple.Origin)
	}
	if netflix.Status != StatusSuggested || netflix.Cadence != Monthly || netflix.Category != "streaming" ||
		netflix.NextCharge == nil || netflix.NextCharge.Format(time.DateOnly) != "2026-12-05" || netflix.AccountName != "Girokonto ·1234" {
		t.Errorf("netflix %+v", netflix)
	}
	if vodafone.Category != "telecom" || vodafone.CreditorID != "DE98ZZZ09999999999" || vodafone.MandateRef != "VF-1" {
		t.Errorf("vodafone %+v", vodafone)
	}
	// A's private receipt names the shared PayPal subscription for A only.
	if paypal.ViaMerchant != "Spotify" {
		t.Errorf("A's via merchant %q", paypal.ViaMerchant)
	}
	spouse := f.list(t, B)
	if len(spouse) != 2 || spouse["PayPal"].ViaMerchant != "" || spouse["Vodafone GmbH"].ID != vodafone.ID {
		t.Fatalf("spouse sees %v (via %q)", keys(spouse), spouse["PayPal"].ViaMerchant)
	}
	if _, err := f.svc.Get(ctx, B, netflix.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse reads a private subscription: %v", err)
	}
	dt, err := f.svc.Get(ctx, B, paypal.ID)
	if err != nil || len(dt.Charges) != 10 || len(dt.Signals) != 0 {
		t.Fatalf("spouse's paypal detail: %d charges, %d signals, %v", len(dt.Charges), len(dt.Signals), err)
	}
	if da, _ := f.svc.Get(ctx, A, paypal.ID); len(da.Signals) != 10 || da.Signals[0].Kind != "receipt" {
		t.Errorf("A's receipt signals: %d", len(da.Signals))
	}

	// Unconfirmed suggestions are counted for the badge only, never in the money or the strip.
	if s0, err := f.svc.Summary(ctx, A, ListAll); err != nil || !s0.Monthly.IsZero() || s0.Suggested != 4 || len(s0.Upcoming) != 0 ||
		len(s0.ByPerson) != 0 {
		t.Fatalf("A's summary before confirming %+v %v", s0, err)
	}
	if s0, _ := f.svc.Summary(ctx, B, ListAll); !s0.Monthly.IsZero() || s0.Suggested != 2 {
		t.Fatalf("B's summary before confirming %+v", s0)
	}
	active := StatusActive
	for _, x := range []Subscription{netflix, vodafone, paypal, apple} {
		if _, err := f.svc.Update(ctx, A, x.ID, Patch{Status: &active}); err != nil {
			t.Fatal(err)
		}
	}

	// Totals: the spouse never counts A's private subscriptions.
	sa, err := f.svc.Summary(ctx, A, ListAll)
	if err != nil || sa.Monthly.StringFixed(2) != "67.96" || sa.Active != 4 || sa.Suggested != 0 || sa.SharedMonthly.StringFixed(2) != "50.98" {
		t.Fatalf("A's summary %+v %v", sa, err)
	}
	if sa.Yearly.StringFixed(2) != "815.52" || len(sa.ByPerson) != 1 || !sa.ByPerson[0].Mine {
		t.Errorf("A's yearly/by person %+v", sa)
	}
	sb, _ := f.svc.Summary(ctx, B, ListAll)
	if sb.Monthly.StringFixed(2) != "50.98" || sb.Active != 2 || len(sb.ByPerson) != 1 || sb.ByPerson[0].Mine {
		t.Fatalf("B's summary %+v", sb)
	}
	if sh, _ := f.svc.Summary(ctx, A, ListHousehold); sh.Monthly.StringFixed(2) != "50.98" {
		t.Errorf("household scope %s", sh.Monthly)
	}
	if mineOnly, _ := f.svc.Summary(ctx, B, ListMine); !mineOnly.Monthly.IsZero() {
		t.Errorf("B's own %s", mineOnly.Monthly)
	}
	var upcomingNetflix bool
	for _, u := range sa.Upcoming {
		upcomingNetflix = upcomingNetflix || (u.SubscriptionID == netflix.ID && u.Date.Format(time.DateOnly) == "2026-12-05")
	}
	if !upcomingNetflix {
		t.Errorf("upcoming %+v", sa.Upcoming)
	}
	if ev := f.eventKinds(t, A); ev[KindDetected] != 4 {
		t.Errorf("A's events %v", ev)
	}
	if ev := f.eventKinds(t, B); ev[KindDetected] != 2 {
		t.Errorf("B's events %v", ev)
	}

	// Idempotent.
	if res := f.refresh(t, A); res.Detected != 0 || res.Updated != 4 {
		t.Fatalf("second run %+v", res)
	}
	if d2, _ := f.svc.Get(ctx, A, netflix.ID); len(d2.Charges) != 11 {
		t.Errorf("charges after rerun: %d", len(d2.Charges))
	}
	// The spouse's own run finds nothing of A's.
	if res := f.refresh(t, B); res.Detected != 0 {
		t.Errorf("B's run %+v", res)
	}
}

func keys(m map[string]Subscription) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestAnomaliesRaiseAndResolve(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	h := seed(t, f, 10)
	f.clock.Set(time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)) // before the November charges
	f.refresh(t, A)
	subs := f.list(t, A)
	active := StatusActive
	for _, n := range []string{"Netflix", "Vodafone GmbH"} {
		if _, err := f.svc.Update(ctx, A, subs[n].ID, Patch{Status: &active}); err != nil {
			t.Fatal(err)
		}
	}
	// A price increase on the newest charge: a level the next charge has to repeat (a charge in a
	// foreign currency moves by cents every month), so no alarm yet.
	f.bk.add(monthlyBookings(A.UserID, h.priv, false, "2026-11-05", 1, "15.99",
		finport.Booking{Name: "NETFLIX.COM", MerchantKey: "netflix", MerchantName: "Netflix"})...)
	f.refresh(t, A)
	if d0, _ := f.svc.Get(ctx, A, subs["Netflix"].ID); len(d0.Events) != 0 {
		t.Fatalf("unconfirmed rise raised %+v", d0.Events)
	}
	// December's charge holds the new price: the rise of 5 November is reported.
	f.clock.Set(time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC))
	f.bk.add(monthlyBookings(A.UserID, h.priv, false, "2026-12-05", 1, "15.99",
		finport.Booking{Name: "NETFLIX.COM", MerchantKey: "netflix", MerchantName: "Netflix"})...)
	f.refresh(t, A)
	d1, _ := f.svc.Get(ctx, A, subs["Netflix"].ID)
	if len(d1.Events) != 1 || d1.Events[0].Kind != EvPriceChanged || d1.Events[0].Status != "open" ||
		d1.Events[0].NewAmount.StringFixed(2) != "15.99" || d1.Amount.StringFixed(2) != "15.99" {
		t.Fatalf("price event %+v amount %s", d1.Events, d1.Amount)
	}
	if ts := f.tasks.withPrefix("subscriptions.price_changed:"); len(ts) != 1 || !strings.Contains(ts[0].Title, "13,99 € → 15,99 €") ||
		ts[0].Visibility != scope.Private {
		t.Fatalf("price task %+v", ts)
	}
	if f.eventKinds(t, A)[KindPriceChanged] != 1 {
		t.Error("no price_changed event")
	}

	// The Vodafone debit of 28 November does not come: missing after the grace.
	f.clock.Set(time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC))
	f.refresh(t, A)
	d2, _ := f.svc.Get(ctx, A, subs["Vodafone GmbH"].ID)
	if len(d2.Events) != 1 || d2.Events[0].Kind != EvChargeMissing || d2.Events[0].On.Format(time.DateOnly) != "2026-11-28" ||
		d2.Events[0].Status != "open" {
		t.Fatalf("missing %+v", d2.Events)
	}
	if dt, _ := f.svc.Get(ctx, f.hh.B, subs["Vodafone GmbH"].ID); len(dt.Events) != 1 {
		t.Errorf("the spouse does not see the shared alert")
	}
	ts := f.tasks.withPrefix("subscriptions.charge_missing:")
	if len(ts) != 1 || ts[0].Visibility != scope.Household {
		t.Fatalf("missing task %+v", ts)
	}
	// It arrives late; the alarm resolves and its to-do closes.
	f.bk.add(monthlyBookings(A.UserID, h.joint, true, "2026-12-02", 1, "39.99",
		finport.Booking{Name: "Vodafone GmbH", CreditorID: "DE98ZZZ09999999999", MandateRef: "VF-1"})...)
	f.refresh(t, A)
	d3, _ := f.svc.Get(ctx, A, subs["Vodafone GmbH"].ID)
	if d3.Events[0].Status != "resolved" || d3.OpenEvents != 0 {
		t.Fatalf("not resolved %+v", d3.Events)
	}
	if len(f.tasks.closed) != 1 || !strings.HasPrefix(f.tasks.closed[0], "subscriptions.charge_missing:") {
		t.Errorf("closed %v", f.tasks.closed)
	}

	// Cancelling resolves what is open; nothing is raised for it any more.
	cancelled := StatusCancelled
	if _, err := f.svc.Update(ctx, A, subs["Netflix"].ID, Patch{Status: &cancelled}); err != nil {
		t.Fatal(err)
	}
	if d4, _ := f.svc.Get(ctx, A, subs["Netflix"].ID); d4.OpenEvents != 0 || d4.CancelledOn == nil {
		t.Errorf("cancelled %+v", d4.Subscription)
	}
}

func TestDeadlineReminders(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	sub, err := f.svc.Create(ctx, A, NewSubscription{Name: "McFit", Amount: dec("24.90"), Cadence: Monthly, Shared: true})
	if err != nil || sub.Status != StatusActive || sub.Category != "fitness" || sub.Visibility != scope.Household {
		t.Fatalf("create %+v %v", sub, err)
	}
	start := d("2020-01-15")
	sub, err = f.svc.SetTerms(ctx, A, sub.ID, Terms{Start: &start, MinTermMonths: 24, NoticeValue: 3, NoticeUnit: NoticeMonths,
		RenewalMonths: 12, Consumer: true}, nil)
	if err != nil || sub.CancelBy == nil || sub.CancelBy.Format(time.DateOnly) != "2027-10-14" ||
		sub.TermEnd.Format(time.DateOnly) != "2028-01-14" || sub.AnyTime {
		t.Fatalf("terms %+v %v", sub, err)
	}
	f.refresh(t, A)
	if len(f.cal.events) != 1 || f.cal.events[0].Date.Format(time.DateOnly) != "2027-09-30" ||
		!strings.Contains(f.cal.events[0].Title, "14.10.2027") {
		t.Fatalf("calendar %+v", f.cal.events)
	}
	if len(f.tasks.withPrefix("subscriptions.cancel:")) != 0 {
		t.Fatal("task before the reminder window")
	}
	// Inside the 14-day window: event + to-do due on the last day; no second calendar proposal.
	f.clock.Set(time.Date(2027, 10, 1, 9, 0, 0, 0, time.UTC))
	f.refresh(t, A)
	f.refresh(t, A)
	ts := f.tasks.withPrefix("subscriptions.cancel:")
	if len(ts) != 1 || ts[0].Due == nil || ts[0].Due.Format(time.DateOnly) != "2027-10-14" || ts[0].Visibility != scope.Household {
		t.Fatalf("deadline task %+v", ts)
	}
	if len(f.cal.events) != 1 {
		t.Errorf("calendar proposed again: %d", len(f.cal.events))
	}
	if f.eventKinds(t, f.hh.B)[KindCancellationDue] != 1 {
		t.Error("the spouse gets no cancellation_due of a shared subscription")
	}
	sum, _ := f.svc.Summary(ctx, A, ListAll)
	if len(sum.Deadlines) != 1 || sum.Deadlines[0].Date.Format(time.DateOnly) != "2027-10-14" {
		t.Errorf("deadlines %+v", sum.Deadlines)
	}
	// «Jederzeit kündbar» needs no reminder.
	start22 := d("2023-05-10")
	any, err := f.svc.SetTerms(ctx, A, sub.ID, Terms{Start: &start22, MinTermMonths: 24, NoticeValue: 1, NoticeUnit: NoticeMonths,
		Consumer: true}, nil)
	if err != nil || !any.AnyTime {
		t.Fatalf("any time %+v %v", any, err)
	}
	// The old deadline's reminders go: its event resolves, its to-do closes, the pending calendar
	// proposal is withdrawn.
	f.refresh(t, A)
	if d, _ := f.svc.Get(ctx, A, sub.ID); d.OpenEvents != 0 || d.CalendarFor != nil || d.CalendarProposal != nil {
		t.Fatalf("stale reminders: open %d calendar %v/%v", d.OpenEvents, d.CalendarFor, d.CalendarProposal)
	}
	if len(f.tasks.closed) != 1 || !strings.HasPrefix(f.tasks.closed[0], "subscriptions.cancel:") {
		t.Errorf("closed %v", f.tasks.closed)
	}
	if len(f.cal.withdrawn) != 1 || f.cal.withdrawn[0] != f.cal.ids[0] {
		t.Errorf("withdrawn %v of %v", f.cal.withdrawn, f.cal.ids)
	}
	// New fixed terms: a new deadline and a new proposal; nothing more is withdrawn.
	end := d("2027-12-31")
	if _, err := f.svc.SetTerms(ctx, A, sub.ID, Terms{End: &end, NoticeValue: 30, NoticeUnit: NoticeDays, Consumer: true}, nil); err != nil {
		t.Fatal(err)
	}
	f.refresh(t, A)
	if len(f.cal.events) != 2 || len(f.cal.withdrawn) != 1 {
		t.Errorf("calendar after new terms: %d proposed, %d withdrawn", len(f.cal.events), len(f.cal.withdrawn))
	}
	if d, _ := f.svc.Get(ctx, A, sub.ID); d.CalendarFor == nil || d.CalendarFor.Format(time.DateOnly) != "2027-12-01" ||
		d.CalendarProposal == nil || *d.CalendarProposal != f.cal.ids[1] {
		t.Errorf("new proposal %v %v", d.CalendarFor, d.CalendarProposal)
	}
}

func TestMailSignals(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	seed(t, f, 11)
	price, trial, confirm, vf := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	eff := d("2026-12-01")
	trialEnd := d("2026-11-27")
	f.mail.sigs[A.UserID] = []mailport.SubscriptionSignal{
		{EmailID: price, Kind: mailport.SignalPriceChange, Sender: "Netflix", SenderDomain: "netflix.com", Subject: "Preisanpassung",
			ReceivedAt: t0.AddDate(0, 0, -3), Amount: ptr(dec("16.99")), EffectiveOn: &eff},
		{EmailID: trial, Kind: mailport.SignalTrialEnd, Sender: "Disney+", Subject: "Dein Probemonat endet", ReceivedAt: t0,
			EffectiveOn: &trialEnd},
		{EmailID: confirm, Kind: mailport.SignalConfirmation, Sender: "Babbel", Subject: "Willkommen bei Babbel Plus", ReceivedAt: t0},
		{EmailID: vf, Kind: mailport.SignalRenewal, Sender: "Vodafone", Subject: "Ihr Vertrag verlängert sich", ReceivedAt: t0},
	}
	f.refresh(t, A)
	subs := f.list(t, A)
	dn, _ := f.svc.Get(ctx, A, subs["Netflix"].ID)
	if len(dn.Events) != 1 || dn.Events[0].Source != "mail" || dn.Events[0].Visibility != scope.Private ||
		dn.Events[0].NewAmount.StringFixed(2) != "16.99" {
		t.Fatalf("mail price event %+v", dn.Events)
	}
	if ts := f.tasks.withPrefix("subscriptions.trial:"); len(ts) != 1 || ts[0].Due.Format(time.DateOnly) != "2026-11-26" ||
		ts[0].Visibility != scope.Private || !strings.Contains(ts[0].Title, "Disney+") {
		t.Fatalf("trial task %+v", ts)
	}
	open, err := f.svc.Signals(ctx, A)
	if err != nil || len(open) != 2 { // Disney+ trial and Babbel: no subscription took them
		t.Fatalf("open signals %+v %v", open, err)
	}
	// A's mail about a shared subscription is A's alone.
	dv, _ := f.svc.Get(ctx, A, subs["Vodafone GmbH"].ID)
	if len(dv.Signals) != 1 || dv.Signals[0].Visibility != scope.Private {
		t.Fatalf("A's vodafone signals %+v", dv.Signals)
	}
	if bv, _ := f.svc.Get(ctx, B, subs["Vodafone GmbH"].ID); len(bv.Signals) != 0 {
		t.Fatalf("the spouse sees A's mail signal: %+v", bv.Signals)
	}
	if bs, _ := f.svc.Signals(ctx, B); len(bs) != 0 {
		t.Fatalf("spouse's signals %+v", bs)
	}
	if ev := f.eventKinds(t, B); ev[KindSignalFound] != 0 || ev[KindTrialEnding] != 0 {
		t.Errorf("the spouse got mail events %v", ev)
	}
	// Create a subscription from a signal; dismiss the other.
	var babbel Signal
	for _, g := range open {
		if g.Sender == "Babbel" {
			babbel = g
		}
	}
	created, err := f.svc.Create(ctx, A, NewSubscription{Name: "Babbel", Amount: dec("12.99"), Cadence: Monthly, SignalID: &babbel.ID})
	if err != nil || created.Visibility != scope.Private {
		t.Fatal(err)
	}
	yes := true
	for _, g := range open {
		if g.ID != babbel.ID {
			if err := f.svc.UpdateSignal(ctx, A, g.ID, &yes, nil, false); err != nil {
				t.Fatal(err)
			}
		}
	}
	if left, _ := f.svc.Signals(ctx, A); len(left) != 0 {
		t.Errorf("signals left %+v", left)
	}
	if err := f.svc.UpdateSignal(ctx, B, babbel.ID, &yes, nil, false); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse edits A's signal: %v", err)
	}
	// Signals are re-read on every run without coming back.
	f.refresh(t, A)
	if left, _ := f.svc.Signals(ctx, A); len(left) != 0 {
		t.Errorf("signals came back %+v", left)
	}
	if ts := f.tasks.withPrefix("subscriptions.trial:"); len(ts) != 1 {
		t.Errorf("trial tasks %d", len(ts))
	}
}

func TestCoOwnedEditing(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	seed(t, f, 11)
	f.refresh(t, A)
	subs := f.list(t, A)
	vf, nf := subs["Vodafone GmbH"].ID, subs["Netflix"].ID
	active := StatusActive
	name := "Vodafone Kabel"
	got, err := f.svc.Update(ctx, B, vf, Patch{Status: &active, Name: &name})
	if err != nil || got.Status != StatusActive || got.Name != "Vodafone Kabel" {
		t.Fatalf("spouse edits shared: %+v %v", got, err)
	}
	next := d("2026-12-01")
	if _, err := f.svc.Update(ctx, B, vf, Patch{NextOn: &next}); !errors.Is(err, ErrNotOwner) {
		t.Errorf("spouse changes the detector's next charge: %v", err)
	}
	if _, err := f.svc.Update(ctx, B, nf, Patch{Status: &active}); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse edits a private subscription: %v", err)
	}
	if err := f.svc.Delete(ctx, A, vf); !errors.Is(err, ErrInvalid) {
		t.Errorf("deleting a detected subscription: %v", err)
	}
	share := true
	if _, err := f.svc.Update(ctx, A, nf, Patch{Shared: &share}); !errors.Is(err, ErrNotOwner) {
		t.Errorf("sharing a detected subscription by hand: %v", err)
	}
	// A rerun keeps the name a person gave.
	f.refresh(t, A)
	if f.list(t, A)["Vodafone Kabel"].ID != vf {
		t.Error("detection overwrote the manual name")
	}
	// Documents: a shared link only for a shared document.
	privDoc := addDocument(t, f.db, A, scope.Private, "Vertrag")
	sharedDoc := addDocument(t, f.db, A, scope.Household, "Vertrag")
	// Terms cannot cite a document the caller does not see.
	if _, err := f.svc.SetTerms(ctx, B, vf, Terms{NoticeValue: 1, NoticeUnit: NoticeMonths}, &privDoc); !errors.Is(err, ErrInvalid) {
		t.Errorf("spouse cites A's private document: %v", err)
	}
	if _, err := f.svc.SetTerms(ctx, B, vf, Terms{NoticeValue: 1, NoticeUnit: NoticeMonths}, &sharedDoc); err != nil {
		t.Errorf("spouse cites a shared document: %v", err)
	}
	for _, doc := range []uuid.UUID{privDoc, sharedDoc} {
		if err := f.svc.LinkDocument(ctx, A, vf, doc, "contract"); err != nil {
			t.Fatal(err)
		}
	}
	if db, _ := f.svc.Get(ctx, B, vf); len(db.Documents) != 1 || db.Documents[0].DocumentID != sharedDoc {
		t.Fatalf("spouse's documents %+v", db.Documents)
	}
	if err := (DocumentDerived{}).SetSubjectVisibility(ctx, nil, "invoice", sharedDoc, scope.Private); err != nil {
		t.Fatal(err)
	}
	err = f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		return DocumentDerived{}.SetSubjectVisibility(ctx, tx, "document", sharedDoc, scope.Private)
	})
	if err != nil {
		t.Fatal(err)
	}
	if db, _ := f.svc.Get(ctx, B, vf); len(db.Documents) != 0 {
		t.Fatalf("unshared document still linked for the spouse: %+v", db.Documents)
	}
}

func TestTaxSubscriptions(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	seed(t, f, 11)
	f.refresh(t, A)
	subs := f.list(t, A)
	wk, vs := TaxWerbungskosten, TaxVorsorge
	active := StatusActive
	vf, err := f.svc.Update(ctx, A, subs["Vodafone GmbH"].ID, Patch{TaxKind: &wk, Status: &active})
	if err != nil || vf.WorkShare == nil || vf.WorkShare.String() != "0.2" {
		t.Fatalf("mark werbungskosten %+v %v", vf.WorkShare, err)
	}
	if _, err := f.svc.Update(ctx, A, subs["Netflix"].ID, Patch{TaxKind: &vs, Status: &active}); err != nil {
		t.Fatal(err)
	}
	// A tax-marked suggestion is not claimed until it is confirmed.
	if _, err := f.svc.Update(ctx, A, subs["PayPal"].ID, Patch{TaxKind: &vs}); err != nil {
		t.Fatal(err)
	}
	manual, _ := f.svc.Create(ctx, A, NewSubscription{Name: "HUK Haftpflicht", Amount: dec("7.00"), Cadence: Monthly})
	if _, err := f.svc.Update(ctx, A, manual.ID, Patch{TaxKind: &vs}); err != nil {
		t.Fatal(err)
	}
	// created_at is the database's clock, the estimate counts months up to the fixture's: created
	// on the fixture's day, whatever day the test runs on.
	if err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE subscriptions SET created_at = $2 WHERE id = $1`, manual.ID, t0)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	got, err := f.svc.TaxSubscriptions(ctx, A, 2026)
	if err != nil || len(got) != 3 {
		t.Fatalf("A's tax subscriptions %+v %v", got, err)
	}
	by := map[string]int{}
	for i, x := range got {
		by[x.Name] = i
	}
	v := got[by["Vodafone GmbH"]]
	if v.Charges != 10 || v.Paid.StringFixed(2) != "399.90" || v.Deductible.StringFixed(2) != "79.98" || len(v.TransactionIDs) != 10 {
		t.Errorf("vodafone %+v", v)
	}
	if h := got[by["HUK Haftpflicht"]]; !h.Estimated || h.Paid.StringFixed(2) != "7.00" {
		t.Errorf("estimated manual %+v", h) // created in November 2026: one month so far
	}
	spouse, _ := f.svc.TaxSubscriptions(ctx, B, 2026)
	if len(spouse) != 1 || spouse[0].Name != "Vodafone GmbH" {
		t.Fatalf("spouse's tax subscriptions %+v", spouse)
	}
	// A bank subscription with no charges in a year paid nothing that year: no estimate (Netflix's
	// charges start in 2026, even if it had been known since 2025).
	if err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE subscriptions SET created_at = '2025-01-01' WHERE owner_id = $1`, A.UserID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	y25, err := f.svc.TaxSubscriptions(ctx, A, 2025)
	if err != nil {
		t.Fatal(err)
	}
	names25 := map[string]port.TaxSubscription{}
	for _, x := range y25 {
		names25[x.Name] = x
	}
	if _, ok := names25["Netflix"]; ok || len(y25) != 2 || names25["Vodafone GmbH"].Charges != 1 || !names25["HUK Haftpflicht"].Estimated {
		t.Fatalf("2025 tax subscriptions %+v", y25)
	}
}

func TestExtractTerms(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	sub, _ := f.svc.Create(ctx, A, NewSubscription{Name: "Telekom MagentaZuhause", Amount: dec("44.95"), Cadence: Monthly})
	doc := addDocument(t, f.db, A, scope.Private, "Mindestvertragslaufzeit 24 Monate ab 01.02.2025, Kündigungsfrist 3 Monate.")
	f.ex.json = `{"contract_start":"2025-02-01","contract_end":null,"min_term_months":24,"notice_value":3,"notice_unit":"months",
		"notice_month_end":false,"renewal_months":12,"cancellable_anytime":false,"quote":"Mindestvertragslaufzeit 24 Monate"}`
	sug, err := f.svc.ExtractTerms(ctx, A, sub.ID, TermsSource{DocumentID: &doc})
	if err != nil || sug.Terms.MinTermMonths != 24 || !sug.Terms.Consumer || sug.Terms.Source != "document" || sug.Deadline == nil ||
		sug.Deadline.CancelBy.Format(time.DateOnly) != "2026-12-31" || sug.Model != "claude-test" {
		t.Fatalf("suggestion %+v %v", sug, err)
	}
	if !strings.Contains(f.ex.req.Text, "Mindestvertragslaufzeit") || f.ex.req.Task != TermsTask {
		t.Errorf("request %+v", f.ex.req.Task)
	}
	// Nothing was stored.
	if got, _ := f.svc.Get(ctx, A, sub.ID); got.Terms.Set() {
		t.Error("extraction stored terms")
	}
	email := uuid.New()
	f.mail.text[email] = mailport.EmailText{Subject: "Vertragsbestätigung", Text: "jederzeit kündbar"}
	f.ex.json = `{"contract_start":null,"contract_end":null,"min_term_months":null,"notice_value":1,"notice_unit":"months",
		"notice_month_end":true,"renewal_months":null,"cancellable_anytime":true,"quote":""}`
	sug, err = f.svc.ExtractTerms(ctx, A, sub.ID, TermsSource{EmailID: &email})
	if err != nil || !sug.AnyTime || sug.Terms.Source != "mail" || sug.Deadline == nil || !sug.Deadline.AnyTime {
		t.Fatalf("mail suggestion %+v %v", sug, err)
	}
	if _, err := f.svc.ExtractTerms(ctx, A, sub.ID, TermsSource{EmailID: ptr(uuid.New())}); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown email: %v", err)
	}
	if _, err := f.svc.ExtractTerms(ctx, B, sub.ID, TermsSource{DocumentID: &doc}); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse extracts from A's private subscription: %v", err)
	}
	if _, err := f.svc.ExtractTerms(ctx, A, sub.ID, TermsSource{}); !errors.Is(err, ErrInvalid) {
		t.Errorf("no source: %v", err)
	}
}

func TestIsolation(t *testing.T) {
	d := dbtest.New(t)
	read := func(table string) dbtest.ReadFunc {
		return func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
			var n int
			err := tx.QueryRow(ctx, `SELECT count(*) FROM `+table+` WHERE id = $1`, id).Scan(&n)
			return n == 1, err
		}
	}
	newSub := func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
		var id uuid.UUID
		err := tx.QueryRow(ctx, `INSERT INTO subscriptions (owner_id, household_id, visibility, origin, name, amount, cadence)
			VALUES ($1, $2, $3, 'manual', 'x', 1, 'monthly') RETURNING id`, s.UserID, s.HouseholdID, string(v)).Scan(&id)
		return id, err
	}
	child := func(insert string) dbtest.InsertFunc {
		return func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			sub, err := newSub(ctx, tx, s, v)
			if err != nil {
				return uuid.Nil, err
			}
			var id uuid.UUID
			err = tx.QueryRow(ctx, insert, s.UserID, s.HouseholdID, string(v), sub).Scan(&id)
			return id, err
		}
	}
	t.Run("subscriptions", func(t *testing.T) { dbtest.AssertIsolation(t, d, newSub, read("subscriptions")) })
	t.Run("subscription_charges", func(t *testing.T) {
		dbtest.AssertIsolation(t, d, child(`INSERT INTO subscription_charges (owner_id, household_id, visibility, subscription_id,
			source, transaction_id, charged_on, amount) VALUES ($1, $2, $3, $4, 'bank', gen_random_uuid(), '2026-11-01', 1) RETURNING id`),
			read("subscription_charges"))
	})
	t.Run("subscription_signals", func(t *testing.T) {
		dbtest.AssertIsolation(t, d, child(`INSERT INTO subscription_signals (owner_id, household_id, visibility, subscription_id,
			source, source_id, kind, received_on) VALUES ($1, $2, $3, $4, 'extraction', gen_random_uuid(), 'receipt', '2026-11-01')
			RETURNING id`), read("subscription_signals"))
	})
	t.Run("subscription_signals from email are private only", func(t *testing.T) {
		dbtest.AssertIsolation(t, d, child(`INSERT INTO subscription_signals (owner_id, household_id, visibility, subscription_id,
			source, source_id, kind, received_on) VALUES ($1, $2, $3, $4, 'email', gen_random_uuid(), 'renewal', '2026-11-01')
			RETURNING id`), read("subscription_signals"), dbtest.PrivateOnly())
	})
	t.Run("subscription_events", func(t *testing.T) {
		dbtest.AssertIsolation(t, d, child(`INSERT INTO subscription_events (owner_id, household_id, visibility, subscription_id,
			kind, on_date) VALUES ($1, $2, $3, $4, 'charge_missing', '2026-11-01') RETURNING id`), read("subscription_events"))
	})
	t.Run("subscription_documents", func(t *testing.T) {
		dbtest.AssertIsolation(t, d, func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			sub, err := newSub(ctx, tx, s, v)
			if err != nil {
				return uuid.Nil, err
			}
			var doc, id uuid.UUID
			if err := tx.QueryRow(ctx, `INSERT INTO documents (owner_id, household_id, visibility, blob_key, sha256, mime_type,
					size_bytes, title, source) VALUES ($1, $2, $3, gen_random_uuid(), sha256(gen_random_uuid()::text::bytea),
					'application/pdf', 1, 't', 'upload') RETURNING id`, s.UserID, s.HouseholdID, string(v)).Scan(&doc); err != nil {
				return uuid.Nil, err
			}
			err = tx.QueryRow(ctx, `INSERT INTO subscription_documents (owner_id, household_id, visibility, subscription_id,
				document_id) VALUES ($1, $2, $3, $4, $5) RETURNING id`, s.UserID, s.HouseholdID, string(v), sub, doc).Scan(&id)
			return id, err
		}, read("subscription_documents"))
	})
}

func TestEventHandlerQueuesDetection(t *testing.T) {
	f := newFixture(t)
	h := &EventHandler{db: f.db, ins: f.jobs, now: f.clock.Now}
	ctx := context.Background()
	A := f.hh.A
	evs := []events.Event{
		{Kind: "finance.transaction_imported", OwnerID: A.UserID, HouseholdID: A.HouseholdID, Visibility: scope.Private},
		{Kind: "finance.transaction_imported", OwnerID: A.UserID, HouseholdID: A.HouseholdID, Visibility: scope.Household},
		{Kind: "mail.receipt_extracted", OwnerID: A.UserID, HouseholdID: A.HouseholdID, Visibility: scope.Private},
		{Kind: "document.created", OwnerID: A.UserID, HouseholdID: A.HouseholdID},
		// The cross-account pairing re-categorised a booking: detect again; other categorisations not.
		{Kind: "finance.transaction_categorized", OwnerID: A.UserID, HouseholdID: A.HouseholdID, Visibility: scope.Private,
			Payload: json.RawMessage(`{"source":"pair"}`)},
		{Kind: "finance.transaction_categorized", OwnerID: A.UserID, HouseholdID: A.HouseholdID, Visibility: scope.Private,
			Payload: json.RawMessage(`{"category":"groceries.supermarket","source":"llm"}`)},
	}
	for _, e := range evs {
		if err := h.HandleEvent(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	jobs := f.jobs.detectJobs()
	if len(jobs) != 5 { // owner, both members, owner, owner (pairing); nothing for the document or the LLM
		t.Fatalf("jobs %+v", jobs)
	}
	members := map[uuid.UUID]bool{}
	for _, j := range jobs {
		members[j.UserID] = true
	}
	if !members[f.hh.B.UserID] {
		t.Error("the spouse's run was not queued for a shared booking")
	}
}

func TestModuleAndHTTP(t *testing.T) {
	f := newFixture(t)
	m, err := New(Deps{DB: f.db, Publisher: nopPublisher{}, Jobs: f.jobs, Bookings: f.bk, Logger: discard})
	if err != nil {
		t.Fatal(err)
	}
	set, err := module.NewSet(m)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := set.EventCatalog(); err != nil {
		t.Fatal(err)
	}
	if tools, err := set.ToolRegistry(); err != nil || tools.Names()[0] != "list_subscriptions" {
		t.Fatalf("tools %v", err)
	}
	if _, err := New(Deps{}); err == nil {
		t.Fatal("missing deps accepted")
	}

	seed(t, f, 11)
	f.refresh(t, f.hh.A)
	mux := http.NewServeMux()
	as := func(s scope.Scope) httpx.Chain {
		return httpx.Chain{func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				next.ServeHTTP(w, r.WithContext(scope.With(r.Context(), s)))
			})
		}}
	}
	Mount(mux, as(f.hh.A), NewServer(f.svc), discard)
	do := func(method, path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		mux.ServeHTTP(rec, req)
		return rec
	}
	rec := do("GET", "/api/subscriptions?status=suggested", "")
	var list struct {
		Items []map[string]any `json:"items"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &list) != nil || len(list.Items) != 4 {
		t.Fatalf("list %d %s", rec.Code, rec.Body)
	}
	var vf map[string]any
	for _, it := range list.Items {
		if it["name"] == "Vodafone GmbH" {
			vf = it
		}
	}
	if vf["tax_hint"].(map[string]any)["kind"] != "werbungskosten" || vf["editable"] != true || vf["monthly"] != "39.99" {
		t.Fatalf("vodafone %v", vf)
	}
	id := vf["id"].(string)
	if rec := do("PATCH", "/api/subscriptions/"+id, `{"status":"active","tax_kind":"werbungskosten","work_share":"0.5"}`); rec.Code != 200 ||
		!strings.Contains(rec.Body.String(), `"work_share":"0.50"`) {
		t.Fatalf("patch %d %s", rec.Code, rec.Body)
	}
	if rec := do("PATCH", "/api/subscriptions/"+id, `{"tax_kind":"none"}`); rec.Code != 200 || strings.Contains(rec.Body.String(), `"tax_kind"`) {
		t.Fatalf("unmark %d %s", rec.Code, rec.Body)
	}
	// A telecom contract past its initial term runs on monthly (§56 Abs. 3 TKG), whatever it says
	// about renewals: cancellable today, to a month from now.
	if rec := do("PUT", "/api/subscriptions/"+id+"/terms", `{"contract_start":"2020-01-15","min_term_months":24,"notice_value":3,
		"notice_unit":"months","notice_month_end":false,"renewal_months":12,"consumer_rules":true}`); rec.Code != 200 ||
		!strings.Contains(rec.Body.String(), `"cancel_anytime":true`) || !strings.Contains(rec.Body.String(), `"term_end":"2026-12-20"`) {
		t.Fatalf("terms %d %s", rec.Code, rec.Body)
	}
	if rec := do("GET", "/api/subscriptions/"+id, ""); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"charges":[{`) {
		t.Fatalf("detail %d %s", rec.Code, rec.Body)
	}
	// Only the confirmed Vodafone counts; the shared PayPal suggestion does not.
	if rec := do("GET", "/api/subscriptions/summary?scope=household", ""); rec.Code != 200 ||
		!strings.Contains(rec.Body.String(), `"monthly":"39.99"`) || !strings.Contains(rec.Body.String(), `"suggested":1`) {
		t.Fatalf("summary %d %s", rec.Code, rec.Body)
	}
	if rec := do("POST", "/api/subscriptions", `{"name":"Zeit Online","amount":"9.90","cadence":"monthly"}`); rec.Code != 201 ||
		!strings.Contains(rec.Body.String(), `"category":"news"`) {
		t.Fatalf("create %d %s", rec.Code, rec.Body)
	}
	if rec := do("POST", "/api/subscriptions", `{"name":"x","amount":"-1","cadence":"monthly"}`); rec.Code != 400 {
		t.Errorf("negative amount %d", rec.Code)
	}
	// Unknown (or invisible) ids are a 400, not a 500.
	if rec := do("POST", "/api/subscriptions", `{"name":"Zeit","amount":"9.90","cadence":"monthly","account_id":"`+uuid.NewString()+`"}`); rec.Code != 400 {
		t.Errorf("unknown account %d %s", rec.Code, rec.Body)
	}
	if rec := do("PUT", "/api/subscriptions/"+id+"/terms", `{"notice_value":1,"notice_unit":"months","notice_month_end":false,
		"renewal_months":0,"consumer_rules":true,"document_id":"`+uuid.NewString()+`"}`); rec.Code != 400 {
		t.Errorf("unknown terms document %d %s", rec.Code, rec.Body)
	}
	if rec := do("GET", "/api/subscriptions/"+uuid.NewString(), ""); rec.Code != 404 {
		t.Errorf("unknown %d", rec.Code)
	}
	if rec := do("POST", "/api/subscriptions/detect", ""); rec.Code != 202 {
		t.Errorf("detect %d", rec.Code)
	}
	if rec := do("GET", "/api/subscriptions/signals", ""); rec.Code != 200 {
		t.Errorf("signals %d", rec.Code)
	}
	if rec := do("POST", "/api/subscriptions/"+id+"/terms/extract", `{}`); rec.Code != 400 {
		t.Errorf("extract without source %d %s", rec.Code, rec.Body)
	}
}

type nopPublisher struct{}

func (nopPublisher) Publish(context.Context, pgx.Tx, events.Event) error { return nil }

// A shared manual subscription never takes on the owner's private payments: their payee, account,
// dates and anomalies would reach the spouse through it.
func TestSharedManualKeepsPrivatePaymentsOut(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	manual, err := f.svc.Create(ctx, A, NewSubscription{Name: "Netflix", Amount: dec("13.99"), Cadence: Monthly, Shared: true})
	if err != nil {
		t.Fatal(err)
	}
	seed(t, f, 11) // Netflix is paid from A's private account
	f.refresh(t, A)
	got, err := f.svc.Get(ctx, B, manual.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Visibility != scope.Household || got.AccountID != nil || got.LastCharge != nil || got.DetectKey != "" ||
		got.Merchant != "Netflix" || len(got.Charges) != 0 || len(got.Events) != 0 {
		t.Fatalf("shared manual took private payments: %+v", got.Subscription)
	}
	all, _ := f.svc.List(ctx, A, ListFilter{})
	var private *Subscription
	for i, x := range all {
		if x.Name == "Netflix" && x.ID != manual.ID {
			private = &all[i]
		}
	}
	if private == nil || private.Visibility != scope.Private || private.Origin != OriginBank {
		t.Fatalf("the private payments became no private suggestion: %+v", private)
	}
	// A private manual subscription does take them (and stays private).
	f2 := newFixture(t)
	own, _ := f2.svc.Create(ctx, f2.hh.A, NewSubscription{Name: "Netflix", Amount: dec("13.99"), Cadence: Monthly})
	seed(t, f2, 11)
	f2.refresh(t, f2.hh.A)
	if d, _ := f2.svc.Get(ctx, f2.hh.A, own.ID); len(d.Charges) != 11 || d.Visibility != scope.Private {
		t.Fatalf("private manual: %d charges, %s", len(d.Charges), d.Visibility)
	}
}

func TestNameScore(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		ok   bool
	}{
		{"Deutsche Telekom", "Telekom", true},
		{"Deutsche Telekom", "Telekom Deutschland GmbH", true},
		{"Deutsche Telekom", "Deutsche Bahn", false},
		{"Deutsche Telekom", "Deutsche Bank AG", false},
		{"Hamburger Sparkasse", "Hamburger Wasserwerke", false},
		{"PayPal", "PayPal Europe S.a.r.l.", false},
		{"Spotify · PayPal", "Spotify AB", true},
		{"Spotify · PayPal", "PayPal", false},
		{"Vodafone Kabel Deutschland", "Vodafone Kundenservice", true},
		{"Netflix", "NETFLIX.COM SECRET", true},
		{"Netflix", "netflix", true},
		{"Disney+", "Netflix", false},
	} {
		if got := sameName(tc.a, tc.b); got != tc.ok {
			t.Errorf("sameName(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.ok)
		}
	}
}

// Mail news links to the subscription its sender names, not to any that shares a first word.
func TestMailSignalsMatchByName(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	telekom, err := f.svc.Create(ctx, A, NewSubscription{Name: "Deutsche Telekom", Amount: dec("40.00"), Cadence: Monthly})
	if err != nil {
		t.Fatal(err)
	}
	bahn, bank, own := uuid.New(), uuid.New(), uuid.New()
	f.mail.sigs[A.UserID] = []mailport.SubscriptionSignal{
		{EmailID: bahn, Kind: mailport.SignalPriceChange, Sender: "Deutsche Bahn", SenderDomain: "bahn.de", Subject: "Preisanpassung BahnCard",
			ReceivedAt: t0, Amount: ptr(dec("45.00"))},
		{EmailID: bank, Kind: mailport.SignalPriceChange, Sender: "Deutsche Bank", SenderDomain: "deutsche-bank.de",
			Subject: "Preisänderung Kontomodell", ReceivedAt: t0, Amount: ptr(dec("12.90"))},
	}
	f.refresh(t, A)
	if d, _ := f.svc.Get(ctx, A, telekom.ID); len(d.Events) != 0 || len(d.Signals) != 0 {
		t.Fatalf("other companies' mail on Telekom: events %+v signals %+v", d.Events, d.Signals)
	}
	if len(f.tasks.withPrefix("subscriptions.price_changed:")) != 0 {
		t.Fatal("a to-do for another company's price change")
	}
	f.mail.sigs[A.UserID] = append(f.mail.sigs[A.UserID], mailport.SubscriptionSignal{EmailID: own, Kind: mailport.SignalPriceChange,
		Sender: "Telekom Deutschland GmbH", SenderDomain: "telekom.de", Subject: "Preisanpassung", ReceivedAt: t0, Amount: ptr(dec("45.00"))})
	f.refresh(t, A)
	if d, _ := f.svc.Get(ctx, A, telekom.ID); len(d.Events) != 1 || len(d.Signals) != 1 {
		t.Fatalf("Telekom's own mail: events %+v signals %+v", d.Events, d.Signals)
	}
}

// A suggestion whose payments stopped ends by itself and leaves the badge; when they start again
// it is suggested anew. A person's own «cancelled» stays.
func TestSuggestionLapses(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	h := seed(t, f, 11) // Vodafone to 28 October, Netflix to 5 November 2026
	f.refresh(t, A)
	f.clock.Set(time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC))
	f.refresh(t, A)
	subs := f.list(t, A)
	vf, nf := subs["Vodafone GmbH"], subs["Netflix"]
	if vf.Status != StatusCancelled || vf.CancelledOn == nil || vf.CancelledOn.Format(time.DateOnly) != "2026-10-28" {
		t.Fatalf("lapsed suggestion %s %v", vf.Status, vf.CancelledOn)
	}
	if nf.Status != StatusSuggested {
		t.Fatalf("running suggestion %s", nf.Status)
	}
	if sum, _ := f.svc.Summary(ctx, A, ListAll); sum.Suggested != 1 || !sum.Monthly.IsZero() {
		t.Errorf("summary %+v", sum)
	}
	// Vodafone debits again: suggested anew.
	f.bk.add(monthlyBookings(A.UserID, h.joint, true, "2026-12-02", 1, "39.99",
		finport.Booking{Name: "Vodafone GmbH", CreditorID: "DE98ZZZ09999999999", MandateRef: "VF-1"})...)
	f.refresh(t, A)
	if s := f.list(t, A)["Vodafone GmbH"]; s.Status != StatusSuggested || s.CancelledOn != nil {
		t.Errorf("resumed series %s %v", s.Status, s.CancelledOn)
	}
	// Cancelled by hand: a later payment does not bring it back.
	cancelled := StatusCancelled
	if _, err := f.svc.Update(ctx, A, nf.ID, Patch{Status: &cancelled}); err != nil {
		t.Fatal(err)
	}
	f.bk.add(monthlyBookings(A.UserID, h.priv, false, "2026-12-05", 1, "13.99",
		finport.Booking{Name: "NETFLIX.COM", MerchantKey: "netflix", MerchantName: "Netflix"})...)
	f.refresh(t, A)
	if s := f.list(t, A)["Netflix"]; s.Status != StatusCancelled {
		t.Errorf("cancelled by hand came back as %s", s.Status)
	}
}

// The tax insurance register reads every visible insurance subscription (marked or not, ignored
// ones excepted) with its charges around the year; TaxSubscriptions carries mail-only charges.
func TestInsuranceSubscriptions(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	h := seed(t, f, 11)
	f.bk.add(monthlyBookings(A.UserID, h.joint, true, "2025-12-22", 12, "7.50",
		finport.Booking{Name: "HUK-COBURG Haftpflicht", CreditorID: "DE98ZZZ09999999999", MandateRef: "HUK-1"})...)
	f.refresh(t, A)
	subs := f.list(t, A)
	huk, apple, netflix := subs["HUK-COBURG Haftpflicht"], subs["Apple Services"], subs["Netflix"]
	if huk.ID == uuid.Nil || huk.Category != "insurance" {
		t.Fatalf("insurance not detected: %v", keys(subs))
	}
	vs, wk := TaxVorsorge, TaxWerbungskosten
	active, ignored := StatusActive, StatusIgnored
	if _, err := f.svc.Update(ctx, A, netflix.ID, Patch{TaxKind: &vs}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Update(ctx, A, apple.ID, Patch{TaxKind: &wk, Status: &active}); err != nil {
		t.Fatal(err)
	}
	ignoredIns, _ := f.svc.Create(ctx, A, NewSubscription{Name: "Alte Versicherung", Amount: dec("3.00"), Cadence: Monthly})
	if _, err := f.svc.Update(ctx, A, ignoredIns.ID, Patch{TaxKind: &vs, Status: &ignored}); err != nil {
		t.Fatal(err)
	}

	got, err := f.svc.InsuranceSubscriptions(ctx, A, 2026)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]port.InsuranceSubscription{}
	for _, x := range got {
		by[x.Name] = x
	}
	if len(got) != 2 {
		t.Fatalf("A's insurance subscriptions = %v", got)
	}
	in := by["HUK-COBURG Haftpflicht"]
	if in.Active || in.TaxKind != "" || in.CreditorID != "DE98ZZZ09999999999" || in.MandateRef != "HUK-1" ||
		in.Amount.StringFixed(2) != "7.50" || in.Cadence != string(Monthly) || len(in.TransactionIDs) != 12 ||
		in.Visibility != scope.Household {
		t.Errorf("huk = %+v", in)
	}
	if nf := by["Netflix"]; nf.TaxKind != string(TaxVorsorge) || len(nf.TransactionIDs) != 11 {
		t.Errorf("netflix marked vorsorge = %+v", nf)
	}
	y25, err := f.svc.InsuranceSubscriptions(ctx, A, 2025)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range y25 {
		if x.Name == "HUK-COBURG Haftpflicht" && len(x.TransactionIDs) != 1 {
			t.Errorf("2025 window takes the 22 December debit only: %+v", x)
		}
	}
	spouse, err := f.svc.InsuranceSubscriptions(ctx, B, 2026)
	if err != nil || len(spouse) != 1 || spouse[0].Name != "HUK-COBURG Haftpflicht" {
		t.Fatalf("spouse = %+v %v", spouse, err)
	}
	if _, err := f.svc.InsuranceSubscriptions(ctx, A, 1999); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad year: %v", err)
	}

	taxSubs, err := f.svc.TaxSubscriptions(ctx, A, 2026)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range taxSubs {
		if x.Name == "Apple Services" && (len(x.ExtractionIDs) != 6 || len(x.TransactionIDs) != 0) {
			t.Errorf("mail-only charges = %+v", x)
		}
	}
}

// fakeUtilityLinks is utilities/port.SupplyEnds: the subscriptions a utility contract is linked to.
type fakeUtilityLinks struct{ linked map[uuid.UUID]bool }

func (f *fakeUtilityLinks) SupplyEnds(context.Context, scope.Scope) (map[uuid.UUID]time.Time, error) {
	return map[uuid.UUID]time.Time{}, nil
}

func (f *fakeUtilityLinks) LinkedSubscriptions(context.Context, scope.Scope) (map[uuid.UUID]bool, error) {
	return f.linked, nil
}

// A subscription a utility contract is linked to raises no price_changed to-do: an Abschlag moves after every bill
// and at a switch, and the utilities' price steps and price_change alert own a real increase (§9.71).
func TestUtilityLinkedNoPriceAlarm(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	h := seed(t, f, 10)
	f.clock.Set(time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC))
	f.refresh(t, A)
	subs := f.list(t, A)
	active := StatusActive
	if _, err := f.svc.Update(ctx, A, subs["Netflix"].ID, Patch{Status: &active}); err != nil {
		t.Fatal(err)
	}
	f.svc.WithSupplyEnds(&fakeUtilityLinks{linked: map[uuid.UUID]bool{subs["Netflix"].ID: true}})
	for _, on := range []string{"2026-11-05", "2026-12-05"} {
		f.bk.add(monthlyBookings(A.UserID, h.priv, false, on, 1, "15.99",
			finport.Booking{Name: "NETFLIX.COM", MerchantKey: "netflix", MerchantName: "Netflix"})...)
	}
	f.clock.Set(time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC))
	f.refresh(t, A)
	if d, _ := f.svc.Get(ctx, A, subs["Netflix"].ID); len(d.Events) != 0 {
		t.Errorf("events of a utility-linked subscription %+v", d.Events)
	}
	if ts := f.tasks.withPrefix("subscriptions.price_changed:"); len(ts) != 0 {
		t.Errorf("price to-do of a utility-linked subscription %+v", ts)
	}
}

// A member without a display name is named by the part of their address before the «@», never by
// the whole address: the yearly breakdown and the drawer show a name.
func TestOwnerNameWithoutDisplayName(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	if err := f.db.AsSystem(ctx, "test", func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE users SET display_name = ' ', email = 'member.b@example.test' WHERE id = $1`, B.UserID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	sub, err := f.svc.Create(ctx, B, NewSubscription{Name: "Streaming", Amount: dec("9.99"), Cadence: Monthly, Shared: true})
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.svc.Get(ctx, A, sub.ID)
	if err != nil || got.OwnerName != "member.b" {
		t.Fatalf("owner name %q, %v", got.OwnerName, err)
	}
	sum, err := f.svc.Summary(ctx, A, ListAll)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range sum.ByPerson {
		if p.OwnerID == B.UserID && p.Name != "member.b" {
			t.Fatalf("by person %q", p.Name)
		}
	}
}
