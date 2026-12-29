package subscriptions

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// promoSetup: A's private Telekom DSL at 19,95 € since June (an introductory price until the end of
// February, 49,95 € afterwards, read from A's mail), the shared Vodafone of seed and Netflix
// without any promo.
func promoSetup(t *testing.T) (*fixture, household, uuid.UUID) {
	t.Helper()
	f := newFixture(t)
	h := seed(t, f, 11)
	A := f.hh.A
	f.bk.add(monthlyBookings(A.UserID, h.priv, false, "2026-06-03", 6, "19.95",
		finport.Booking{Name: "Telekom Deutschland GmbH", CreditorID: "DE73ZZZ00000016456", MandateRef: "TK-1", CategoryKey: "housing.internet"})...)
	email := uuid.New()
	until := d("2027-02-28")
	f.mail.sigs[A.UserID] = []mailport.SubscriptionSignal{{EmailID: email, Kind: mailport.SignalPromoEnd, Sender: "Telekom",
		SenderDomain: "telekom.de", Subject: "Ihre Auftragsbestätigung", ReceivedAt: d("2026-05-20"), Amount: ptr(dec("19.95")),
		EffectiveOn: &until, Promo: &mailport.Promo{Until: &until, PromoPrice: ptr(dec("19.95")), RegularPrice: ptr(dec("49.95"))}}}
	return f, h, email
}

func (f *fixture) subID(t *testing.T, s scope.Scope, prefix string) Subscription {
	t.Helper()
	for name, x := range f.list(t, s) {
		if strings.HasPrefix(name, prefix) {
			return x
		}
	}
	t.Fatalf("no subscription %q in %v", prefix, keys(f.list(t, s)))
	return Subscription{}
}

func TestPromoFromMail(t *testing.T) {
	f, h, _ := promoSetup(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	f.refresh(t, A)
	tk := f.subID(t, A, "Telekom")
	active := StatusActive
	if _, err := f.svc.Update(ctx, A, tk.ID, Patch{Status: &active}); err != nil {
		t.Fatal(err)
	}
	// Terms: started 1 March 2026 for 12 months, one month's notice: the deadline (31.01.2027) is
	// in the to-do.
	start := d("2026-03-01")
	if _, err := f.svc.SetTerms(ctx, A, tk.ID, Terms{Start: &start, MinTermMonths: 12, NoticeValue: 1, NoticeUnit: NoticeMonths,
		Consumer: true, Source: "manual"}, nil); err != nil {
		t.Fatal(err)
	}
	f.refresh(t, A)
	if ts := f.tasks.withPrefix("subscriptions.promo:"); len(ts) != 0 {
		t.Fatalf("to-do opened more than four weeks before it is due: %+v", ts)
	}
	f.clock.Set(time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC))
	f.refresh(t, A)
	ps, err := f.svc.Promos(ctx, A, tk.ID)
	if err != nil || len(ps) != 1 {
		t.Fatalf("promos %+v %v", ps, err)
	}
	p := ps[0]
	if p.Source != PromoEmail || p.Visibility != scope.Private || p.Until.Format(time.DateOnly) != "2027-02-28" ||
		p.RegularPrice.StringFixed(2) != "49.95" || p.YearlyIncrease == nil || p.YearlyIncrease.StringFixed(2) != "360.00" {
		t.Fatalf("promo %+v", p)
	}
	ts := f.tasks.withPrefix("subscriptions.promo:")
	if len(ts) != 1 {
		t.Fatalf("promo tasks %+v", ts)
	}
	task := ts[0]
	if task.Visibility != scope.Private || task.Due.Format(time.DateOnly) != "2027-01-17" || !strings.Contains(task.Title, "49,95") ||
		!strings.Contains(task.Notes, "31.01.2027") || !strings.Contains(task.Notes, "360,00") {
		t.Fatalf("task %+v due %s", task, task.Due)
	}
	if ev := f.eventKinds(t, A); ev[KindPromoEnding] != 1 {
		t.Errorf("events %v", ev)
	}
	// Idempotent: a second run opens nothing new.
	f.refresh(t, A)
	if ev := f.eventKinds(t, A); ev[KindPromoEnding] != 1 || len(f.tasks.withPrefix("subscriptions.promo:")) != 1 {
		t.Errorf("second run: %v", ev)
	}
	// No promo, no to-do: Netflix has none.
	nf := f.subID(t, A, "Netflix")
	if ps, _ := f.svc.Promos(ctx, A, nf.ID); len(ps) != 0 {
		t.Errorf("netflix promos %+v", ps)
	}
	// The spouse sees neither the private subscription nor anything of A's mail.
	if _, err := f.svc.Promos(ctx, B, tk.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("spouse reads the promo: %v", err)
	}
	if ev := f.eventKinds(t, B); ev[KindPromoEnding] != 0 {
		t.Errorf("spouse events %v", ev)
	}

	// The promo ends; March is charged at the regular price.
	f.clock.Set(time.Date(2027, 3, 10, 12, 0, 0, 0, time.UTC))
	f.bk.add(monthlyBookings(A.UserID, h.priv, false, "2026-12-03", 3, "19.95",
		finport.Booking{Name: "Telekom Deutschland GmbH", CreditorID: "DE73ZZZ00000016456", MandateRef: "TK-1", CategoryKey: "housing.internet"})...)
	f.bk.add(monthlyBookings(A.UserID, h.priv, false, "2027-03-03", 1, "49.95",
		finport.Booking{Name: "Telekom Deutschland GmbH", CreditorID: "DE73ZZZ00000016456", MandateRef: "TK-1", CategoryKey: "housing.internet"})...)
	f.refresh(t, A)
	ps, _ = f.svc.Promos(ctx, A, tk.ID)
	if len(ps) != 1 || ps[0].Status != PromoEnded || ps[0].JumpOn == nil || ps[0].JumpOn.Format(time.DateOnly) != "2027-03-03" ||
		ps[0].JumpAmount.StringFixed(2) != "49.95" {
		t.Fatalf("after the jump %+v", ps)
	}
	jumps := f.tasks.withPrefix("subscriptions.promo_jump:")
	if len(jumps) != 1 || !strings.Contains(jumps[0].Title, "19,95 € → 49,95 €") || !strings.Contains(jumps[0].Notes, "Sonderkündigungsrecht") ||
		jumps[0].Visibility != scope.Private {
		t.Fatalf("jump tasks %+v", jumps)
	}
	// The agreed step is not also alarmed as a price increase.
	if pc := f.tasks.withPrefix("subscriptions.price_changed:" + tk.ID.String()); len(pc) != 0 {
		t.Errorf("generic price alert too: %+v", pc)
	}
	if !slices.Contains(f.tasks.closed, promoKey(p.ID, d("2027-02-28"))) {
		t.Errorf("expiry to-do not closed: %v", f.tasks.closed)
	}
	if ev := f.eventKinds(t, A); ev[KindPromoEnded] != 1 {
		t.Errorf("events %v", ev)
	}
}

// A promo read from A's mail for the shared Vodafone stays A's: the spouse sees the shared
// subscription and its bank alert, never the promo, its events or its to-dos.
func TestPromoSharedSubscriptionPrivacy(t *testing.T) {
	f, h, _ := promoSetup(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	until := d("2026-12-27")
	email := uuid.New()
	f.mail.sigs[A.UserID] = append(f.mail.sigs[A.UserID], mailport.SubscriptionSignal{EmailID: email, Kind: mailport.SignalPromoEnd,
		Sender: "Vodafone", SenderDomain: "vodafone.de", Subject: "Ihr Vertrag", ReceivedAt: d("2025-12-01"), EffectiveOn: &until,
		Promo: &mailport.Promo{Until: &until, RegularPrice: ptr(dec("59.99"))}})
	f.refresh(t, A)
	vf := f.subID(t, A, "Vodafone")
	active := StatusActive
	if _, err := f.svc.Update(ctx, A, vf.ID, Patch{Status: &active}); err != nil {
		t.Fatal(err)
	}
	f.refresh(t, A)
	if ps, _ := f.svc.Promos(ctx, A, vf.ID); len(ps) != 1 || ps[0].Visibility != scope.Private {
		t.Fatalf("A's promos %+v", ps)
	}
	ts := f.tasks.withPrefix("subscriptions.promo:")
	var vfTask bool
	for _, x := range ts {
		if x.SourceID == vf.ID {
			vfTask = x.Visibility == scope.Private
		}
	}
	if !vfTask {
		t.Fatalf("vodafone promo task %+v", ts)
	}
	if ps, err := f.svc.Promos(ctx, B, vf.ID); err != nil || len(ps) != 0 {
		t.Fatalf("spouse sees the promo: %+v %v", ps, err)
	}
	// The regular price starts: A gets the promo to-do (private); the spouse keeps the bank's neutral
	// facts of the shared subscription (the charge itself) and nothing of A's mail.
	f.clock.Set(time.Date(2027, 1, 5, 12, 0, 0, 0, time.UTC))
	f.bk.add(monthlyBookings(A.UserID, h.joint, true, "2026-11-28", 1, "39.99",
		finport.Booking{Name: "Vodafone GmbH", CreditorID: "DE98ZZZ09999999999", MandateRef: "VF-1", CategoryKey: "housing.internet"})...)
	f.bk.add(monthlyBookings(A.UserID, h.joint, true, "2026-12-28", 1, "59.99",
		finport.Booking{Name: "Vodafone GmbH", CreditorID: "DE98ZZZ09999999999", MandateRef: "VF-1", CategoryKey: "housing.internet"})...)
	f.refresh(t, A)
	var jump bool
	for k, x := range f.tasks.tasks {
		if strings.HasPrefix(k, "subscriptions.promo_jump:") && x.SourceID == vf.ID {
			jump = x.Visibility == scope.Private && strings.Contains(x.Title, "39,99 € → 59,99 €")
		}
	}
	if !jump {
		t.Fatalf("jump task: %v", f.tasks.tasks)
	}
	if ev := f.eventKinds(t, B); ev[KindPromoEnded] != 0 || ev[KindPromoEnding] != 0 {
		t.Errorf("spouse events %v", ev)
	}
	if ev := f.eventKinds(t, A); ev[KindPromoEnded] != 1 {
		t.Errorf("owner events %v", ev)
	}
	dv, err := f.svc.Get(ctx, B, vf.ID)
	if err != nil || len(dv.Charges) == 0 || dv.Charges[len(dv.Charges)-1].Amount.StringFixed(2) != "59.99" || len(dv.Signals) != 0 {
		t.Fatalf("spouse's view %+v %v", dv.Charges, err)
	}
}

// A promo a person enters on a shared subscription is the household's; the bonus is watched and its
// to-do closes when the credit arrives. Only the owner removes it.
func TestPromoManualBonus(t *testing.T) {
	f, h, _ := promoSetup(t)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	f.refresh(t, A)
	vf := f.subID(t, A, "Vodafone")
	until, bonusOn := d("2027-06-30"), d("2026-12-15")
	v, err := f.svc.SetPromo(ctx, B, vf.ID, PromoInput{Until: &until, PromoPrice: ptr(dec("39.99")), RegularPrice: ptr(dec("49.99")),
		BonusAmount: ptr(dec("100")), BonusExpected: &bonusOn})
	if err != nil {
		t.Fatal(err)
	}
	if v.Visibility != scope.Household || v.Source != PromoManual || v.OwnerID != B.UserID {
		t.Fatalf("manual promo %+v", v)
	}
	if ps, _ := f.svc.Promos(ctx, A, vf.ID); len(ps) != 1 || ps[0].ID != v.ID {
		t.Fatalf("A sees %+v", ps)
	}
	bonus := f.tasks.withPrefix("subscriptions.promo_bonus:")
	if len(bonus) != 1 || bonus[0].Due.Format(time.DateOnly) != "2026-12-29" || bonus[0].Visibility != scope.Household ||
		!strings.Contains(bonus[0].Title, "100,00 €") {
		t.Fatalf("bonus task %+v", bonus)
	}
	for _, x := range f.tasks.withPrefix("subscriptions.promo:") {
		if x.SourceID == vf.ID {
			t.Fatalf("expiry to-do half a year ahead: %+v", x)
		}
	}
	if err := f.svc.DismissPromo(ctx, A, vf.ID, v.ID); !errors.Is(err, ErrNotOwner) {
		t.Fatalf("A dismisses B's promo: %v", err)
	}
	if _, err := f.svc.SetPromo(ctx, B, vf.ID, PromoInput{PromoPrice: ptr(dec("1"))}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("no end, no bonus: %v", err)
	}
	if _, err := f.svc.SetPromo(ctx, B, vf.ID, PromoInput{Until: &until, PromoPrice: ptr(dec("50")), RegularPrice: ptr(dec("40"))}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("regular below promo: %v", err)
	}
	// The bonus is credited to the joint account.
	f.bk.add(finport.Booking{ID: uuid.New(), OwnerID: A.UserID, AccountID: h.joint, Shared: true, BookingDate: d("2026-12-12"),
		Amount: dec("100.00"), Currency: "EUR", Name: "Vodafone GmbH", Purpose: "Neukundenbonus"})
	f.clock.Set(time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC))
	f.refresh(t, B)
	ps, _ := f.svc.Promos(ctx, B, vf.ID)
	if len(ps) != 1 || ps[0].BonusPaidOn == nil || ps[0].BonusPaidOn.Format(time.DateOnly) != "2026-12-12" {
		t.Fatalf("bonus not matched %+v", ps)
	}
	if !slices.Contains(f.tasks.closed, promoBonusKey(v.ID, bonusOn)) {
		t.Errorf("bonus to-do not closed %v", f.tasks.closed)
	}
	if err := f.svc.DismissPromo(ctx, B, vf.ID, v.ID); err != nil {
		t.Fatal(err)
	}
	if ps, _ := f.svc.Promos(ctx, A, vf.ID); len(ps) != 0 {
		t.Fatalf("after delete %+v", ps)
	}
}

// A contract document linked to the subscription gives the promo; dismissing it keeps it away.
func TestPromoFromDocumentAndDismiss(t *testing.T) {
	f, _, email := promoSetup(t)
	ctx := context.Background()
	A := f.hh.A
	f.mail.sigs[A.UserID] = nil
	f.refresh(t, A)
	nf := f.subID(t, A, "Netflix")
	start := d("2026-01-05")
	if _, err := f.svc.SetTerms(ctx, A, nf.ID, Terms{Start: &start, NoticeValue: 1, NoticeUnit: NoticeMonths, Consumer: true,
		Source: "manual"}, nil); err != nil {
		t.Fatal(err)
	}
	doc := addDocument(t, f.db, A, scope.Private, "Vertragszusammenfassung. Ihr Tarif: die ersten 12 Monate 13,99 € monatlich, "+
		"ab dem 13. Monat 17,99 €.")
	if err := f.svc.LinkDocument(ctx, A, nf.ID, doc, RoleContract); err != nil {
		t.Fatal(err)
	}
	f.refresh(t, A)
	ps, _ := f.svc.Promos(ctx, A, nf.ID)
	if len(ps) != 1 || ps[0].Source != PromoDocument || ps[0].Until.Format(time.DateOnly) != "2027-01-04" ||
		ps[0].RegularPrice.StringFixed(2) != "17.99" {
		t.Fatalf("document promo %+v", ps)
	}
	if err := f.svc.DismissPromo(ctx, A, nf.ID, ps[0].ID); err != nil {
		t.Fatal(err)
	}
	f.refresh(t, A)
	if ps, _ := f.svc.Promos(ctx, A, nf.ID); len(ps) != 0 {
		t.Fatalf("dismissed promo came back %+v", ps)
	}
	// Unlinking the document removes the promo for good.
	if err := f.svc.UnlinkDocument(ctx, A, nf.ID, doc); err != nil {
		t.Fatal(err)
	}
	f.refresh(t, A)
	var n int
	if err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM subscription_promos WHERE subscription_id = $1`, nf.ID).Scan(&n)
	}); err != nil || n != 0 {
		t.Fatalf("promo rows after unlink: %d %v", n, err)
	}
	_ = email
}

func TestPromoIsolation(t *testing.T) {
	d := dbtest.New(t)
	read := func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
		var n int
		err := tx.QueryRow(ctx, `SELECT count(*) FROM subscription_promos WHERE id = $1`, id).Scan(&n)
		return n == 1, err
	}
	insert := func(source string) dbtest.InsertFunc {
		return func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			var sub, id uuid.UUID
			if err := tx.QueryRow(ctx, `INSERT INTO subscriptions (owner_id, household_id, visibility, origin, name, amount, cadence)
				VALUES ($1, $2, $3, 'manual', 'x', 1, 'monthly') RETURNING id`, s.UserID, s.HouseholdID, string(v)).Scan(&sub); err != nil {
				return uuid.Nil, err
			}
			err := tx.QueryRow(ctx, `INSERT INTO subscription_promos (owner_id, household_id, visibility, subscription_id, source,
				source_id, promo_until) VALUES ($1, $2, $3, $4, $5, gen_random_uuid(), '2027-01-31') RETURNING id`,
				s.UserID, s.HouseholdID, string(v), sub, source).Scan(&id)
			return id, err
		}
	}
	t.Run("document", func(t *testing.T) { dbtest.AssertIsolation(t, d, insert(PromoDocument), read) })
	t.Run("email is private only", func(t *testing.T) { dbtest.AssertIsolation(t, d, insert(PromoEmail), read, dbtest.PrivateOnly()) })
}

// A charge above the agreed regular price is no agreed promo end: the generic price alert stays and
// the to-do points at the Sonderkündigungsrecht of a Preiserhöhung (review finding 2).
func TestPromoJumpAboveAgreedKeepsAlert(t *testing.T) {
	f, h, _ := promoSetup(t)
	ctx := context.Background()
	A := f.hh.A
	f.refresh(t, A)
	tk := f.subID(t, A, "Telekom")
	active := StatusActive
	if _, err := f.svc.Update(ctx, A, tk.ID, Patch{Status: &active}); err != nil {
		t.Fatal(err)
	}
	f.clock.Set(time.Date(2027, 3, 10, 12, 0, 0, 0, time.UTC))
	tkb := finport.Booking{Name: "Telekom Deutschland GmbH", CreditorID: "DE73ZZZ00000016456", MandateRef: "TK-1", CategoryKey: "housing.internet"}
	f.bk.add(monthlyBookings(A.UserID, h.priv, false, "2026-12-03", 3, "19.95", tkb)...)
	f.bk.add(monthlyBookings(A.UserID, h.priv, false, "2027-03-03", 1, "59.95", tkb)...)
	f.refresh(t, A)
	ps, _ := f.svc.Promos(ctx, A, tk.ID)
	if len(ps) != 1 || ps[0].Status != PromoEnded || ps[0].JumpAmount == nil || ps[0].JumpAmount.StringFixed(2) != "59.95" {
		t.Fatalf("after the jump %+v", ps)
	}
	jumps := f.tasks.withPrefix("subscriptions.promo_jump:")
	if len(jumps) != 1 || !strings.Contains(jumps[0].Notes, "Preiserhöhung") || !strings.Contains(jumps[0].Notes, "49,95 €") {
		t.Fatalf("jump tasks %+v", jumps)
	}
	// No «already known» price_changed event is recorded for the charge: upkeep's bank alert (and
	// the mail's price_change alert) stay free to raise it.
	var n int
	if err := f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM subscription_events WHERE subscription_id = $1 AND kind = 'price_changed'
			AND status = 'resolved'`, tk.ID).Scan(&n)
	}); err != nil || n != 0 {
		t.Fatalf("price alert suppressed: %d %v", n, err)
	}
}

// A subscription ignored by mistake and made active again gets its expiry to-do back (finding 5).
func TestPromoReactivatedReopensTask(t *testing.T) {
	for _, st := range []Status{StatusIgnored, StatusCancelled} {
		t.Run(string(st), func(t *testing.T) { promoReactivated(t, st) })
	}
}

func promoReactivated(t *testing.T, off Status) {
	f, _, _ := promoSetup(t)
	ctx := context.Background()
	A := f.hh.A
	f.refresh(t, A)
	tk := f.subID(t, A, "Telekom")
	active, ignored := StatusActive, off
	if _, err := f.svc.Update(ctx, A, tk.ID, Patch{Status: &active}); err != nil {
		t.Fatal(err)
	}
	f.clock.Set(time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC))
	f.refresh(t, A)
	ps, _ := f.svc.Promos(ctx, A, tk.ID)
	if len(ps) != 1 {
		t.Fatalf("promos %+v", ps)
	}
	first := promoKey(ps[0].ID, d("2027-02-28"))
	if _, ok := f.tasks.tasks[first]; !ok {
		t.Fatalf("no expiry to-do: %v", f.tasks.tasks)
	}
	if _, err := f.svc.Update(ctx, A, tk.ID, Patch{Status: &ignored}); err != nil {
		t.Fatal(err)
	}
	f.refresh(t, A)
	if !slices.Contains(f.tasks.closed, first) {
		t.Fatalf("expiry to-do not closed: %v", f.tasks.closed)
	}
	if _, err := f.svc.Update(ctx, A, tk.ID, Patch{Status: &active}); err != nil {
		t.Fatal(err)
	}
	f.refresh(t, A)
	open := func() []string {
		var out []string
		for k := range f.tasks.tasks {
			if strings.HasPrefix(k, "subscriptions.promo:") && !slices.Contains(f.tasks.closed, k) {
				out = append(out, k)
			}
		}
		return out
	}
	if o := open(); len(o) != 1 {
		t.Fatalf("open expiry to-dos after reactivation %v (closed %v)", o, f.tasks.closed)
	}
	f.refresh(t, A)
	if o := open(); len(o) != 1 {
		t.Errorf("second run: %v", o)
	}
}

// Merging reads: a length counted from each mail's own day takes the earliest end (a later mail
// must not push it on), a stated end beats a guessed one, and the narrowest visibility wins
// (findings 3 and 4).
func TestMergePromoFacts(t *testing.T) {
	sub := Subscription{}
	read := func(received string, months int) promoFacts {
		r := d(received)
		f := promoFacts{months: months, vis: scope.Private, received: r}
		f.resolve(sub, &r)
		return f
	}
	got := mergePromoFacts([]promoFacts{read("2026-10-01", 6), read("2026-10-20", 6), read("2026-11-20", 6)})
	if got.until == nil || got.until.Format(time.DateOnly) != "2027-03-31" {
		t.Fatalf("guessed ends merged to %v", got.until)
	}
	stated := promoFacts{until: ptr(d("2027-04-30")), vis: scope.Private, received: d("2026-09-01")}
	got = mergePromoFacts([]promoFacts{stated, read("2026-10-01", 6)})
	if got.until.Format(time.DateOnly) != "2027-04-30" {
		t.Fatalf("stated end lost to a guess: %v", got.until)
	}
	priv := promoFacts{vis: scope.Private, until: ptr(d("2027-01-31")), bonus: ptr(dec("150")), bonusOn: ptr(d("2027-06-01")),
		regular: ptr(dec("50")), received: d("2026-09-01")}
	shared := promoFacts{vis: scope.Household, until: ptr(d("2027-01-31")), received: d("2026-10-01")}
	if got := mergePromoFacts([]promoFacts{priv, shared}); got.vis != scope.Private {
		t.Fatalf("a private document's facts merged into a shared promo: %+v", got)
	}
	if got := mergePromoFacts([]promoFacts{shared}); got.vis != scope.Household {
		t.Fatalf("shared alone: %+v", got)
	}
}

type bonusRecorder struct {
	got []struct {
		sc scope.Scope
		b  BonusClaim
	}
}

func (r *bonusRecorder) ProposeBonus(_ context.Context, s scope.Scope, b BonusClaim) error {
	r.got = append(r.got, struct {
		sc scope.Scope
		b  BonusClaim
	}{s, b})
	return nil
}

// With the receivables module wired, the owner's run proposes an unpaid bonus as a receivable
// (the spouse's run does not: the receivable would be theirs); a paid bonus is proposed no more.
func TestPromoBonusHandedToReceivables(t *testing.T) {
	f, h, _ := promoSetup(t)
	rec := &bonusRecorder{}
	f.svc.WithBonusReceivables(rec)
	ctx := context.Background()
	A, B := f.hh.A, f.hh.B
	f.refresh(t, A)
	vf := f.subID(t, A, "Vodafone")
	until, bonusOn := d("2027-06-30"), d("2026-12-15")
	v, err := f.svc.SetPromo(ctx, B, vf.ID, PromoInput{Until: &until, PromoPrice: ptr(dec("39.99")), RegularPrice: ptr(dec("49.99")),
		BonusAmount: ptr(dec("100")), BonusExpected: &bonusOn})
	if err != nil {
		t.Fatal(err)
	}
	rec.got = nil
	f.refresh(t, A)
	if len(rec.got) != 0 {
		t.Fatalf("the spouse's run proposed %+v", rec.got)
	}
	f.refresh(t, B)
	if len(rec.got) != 1 {
		t.Fatalf("owner's run proposed %+v", rec.got)
	}
	g := rec.got[0]
	if g.sc.UserID != B.UserID || g.b.PromoID != v.ID || g.b.SubscriptionID != vf.ID || !g.b.Amount.Equal(dec("100")) ||
		!g.b.ExpectedOn.Equal(bonusOn) || g.b.Visibility != scope.Household || g.b.Company == "" {
		t.Errorf("proposal %+v", g)
	}
	f.bk.add(finport.Booking{ID: uuid.New(), OwnerID: A.UserID, AccountID: h.joint, Shared: true, BookingDate: d("2026-12-12"),
		Amount: dec("100.00"), Currency: "EUR", Name: "Vodafone GmbH", Purpose: "Neukundenbonus"})
	f.clock.Set(time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC))
	f.refresh(t, B)
	rec.got = nil
	f.refresh(t, B)
	if len(rec.got) != 0 {
		t.Errorf("a paid bonus proposed again %+v", rec.got)
	}
}
