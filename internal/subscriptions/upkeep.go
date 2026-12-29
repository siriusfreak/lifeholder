package subscriptions

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// upkeep walks the caller's own subscriptions: anomalies of running ones, missing charges that
// arrived after all, and cancellation deadlines with their reminders.
//
// Alerts, to-dos and reminders name a subscription the way the household tells it apart from its
// siblings (two creators on Patreon: «Patreon · 4,50 € в месяц»), without what only the caller's
// mail says (labelSubs, neutral): a shared subscription's to-do is the spouse's to read too.
func (r *run) upkeep(ctx context.Context) error {
	subs, err := listSubs(ctx, r.tx, false)
	if err != nil {
		return err
	}
	labelSubs(subs, r.locale, true)
	sibs := siblingCharges(subs, r.sc.UserID)
	var closeKeys []string
	for _, x := range subs {
		if x.OwnerID != r.sc.UserID {
			continue
		}
		x.Name = x.Display
		if !x.Status.Counts() {
			keys, err := resolveOpenEvents(ctx, r.tx, x.ID)
			if err != nil {
				return err
			}
			closeKeys = append(closeKeys, keys...)
			if err := r.withdrawCalendar(ctx, x); err != nil {
				return err
			}
			if x.CancelSentOn != nil || x.CancelChasedFor != nil {
				// A cancelled contract still charged after its end: money to claim back; a chase
				// to-do left from before is done.
				var charges []Charge
				if x.Status == StatusCancelled && x.CancelSentOn != nil {
					if charges, err = listHouseholdCharges(ctx, r.tx, x.ID); err != nil {
						return err
					}
				}
				if keys, err = r.cancellation(ctx, x, charges); err != nil {
					return err
				}
				closeKeys = append(closeKeys, keys...)
			}
			continue
		}
		charges, err := listHouseholdCharges(ctx, r.tx, x.ID)
		if err != nil {
			return err
		}
		keys, err := r.resolveMissing(ctx, x, charges)
		if err != nil {
			return err
		}
		closeKeys = append(closeKeys, keys...)
		// The merchant still charges under a sibling series (a usage bill split by amount band, a
		// mail series that moved to the bank): this one's missing charge is no alarm.
		siblingAlive := false
		if last, ok := sibs.latest(x); ok {
			siblingAlive = !day(last).Before(r.today.AddDate(0, 0, -int(x.Cadence.days())-x.Cadence.Grace()))
		}
		if siblingAlive {
			if keys, err = resolveAllMissing(ctx, r.tx, x.ID); err != nil {
				return err
			}
			closeKeys = append(closeKeys, keys...)
		}
		if x.Status == StatusActive && len(charges) > 0 {
			pts := make([]Point, len(charges))
			for i, c := range charges {
				pts[i] = Point{ID: c.ID, Date: day(c.ChargedOn), Amount: c.Amount}
			}
			var next time.Time
			if x.NextCharge != nil {
				next = day(*x.NextCharge)
			}
			var rises []time.Time
			for _, a := range Anomalies(AnomalyInput{Points: pts, Cadence: x.Cadence, Variable: x.Variable, Next: next}, r.today) {
				if a.Kind == EvChargeMissing && siblingAlive {
					continue
				}
				if a.Kind == EvPriceChanged {
					// A utility contract's price changes are the utilities' (its bank alarms are withdrawn below).
					if !raisesPrice(x.Category) || r.utilityContract(ctx, x.ID) {
						continue
					}
					rises = append(rises, a.On)
				}
				if err := r.raise(ctx, x.ID, x.Visibility, x.Name, a, "bank"); err != nil {
					return err
				}
			}
			keys, err := withdrawPriceAlarms(ctx, r.tx, x.ID, rises)
			if err != nil {
				return err
			}
			closeKeys = append(closeKeys, keys...)
		}
		keys, err = r.deadline(ctx, x)
		if err != nil {
			return err
		}
		closeKeys = append(closeKeys, keys...)
		if keys, err = r.cancellation(ctx, x, charges); err != nil {
			return err
		}
		closeKeys = append(closeKeys, keys...)
	}
	if len(closeKeys) > 0 {
		r.s.closeTasks(ctx, r.sc, closeKeys)
	}
	return nil
}

// raisesPrice: a price rise of this kind of contract is the subscriptions' to tell. Rent belongs
// to the rent module (§9.41: Mieterhöhung with its own rules, no Sonderkündigungsrecht of a
// subscription) and a loan's instalment is no price.
func raisesPrice(c Category) bool { return c != "rent" && c != "loan" }

// withdrawPriceAlarms removes the bank price alarms of a subscription that its charges no longer
// show (rises lists the ones they do): steps an older detector raised on a charge that moves by
// cents every month, and rent's. Their open to-dos close. A person's dismissal stays, and a
// promo's agreed step (no to-do key) is not an alarm. Idempotent; the daily upkeep is the backfill.
func withdrawPriceAlarms(ctx context.Context, tx pgx.Tx, subID uuid.UUID, rises []time.Time) ([]string, error) {
	days := make([]string, len(rises))
	for i, d := range rises {
		days[i] = d.Format(time.DateOnly)
	}
	rows, err := tx.Query(ctx, `DELETE FROM subscription_events WHERE subscription_id = $1 AND owner_id = lh_user_id()
		AND kind = 'price_changed' AND source = 'bank' AND task_key IS NOT NULL AND status <> 'dismissed'
		AND NOT (on_date = ANY($2::date[])) RETURNING CASE WHEN status = 'open' THEN task_key ELSE '' END`, subID, days)
	if err != nil {
		return nil, err
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
	out := keys[:0]
	for _, k := range keys {
		if k != "" {
			out = append(out, k)
		}
	}
	return out, err
}

// siblings indexes the caller's counting subscriptions by who charges: the detect key without its
// amount band («@2199») and its source prefix (mail:, m:, n: name the same merchant), and the
// merchant's name. latest is the newest charge of another subscription of the same merchant.
type siblings struct {
	subs  []Subscription
	byKey map[string][]int
}

func siblingKeys(x Subscription) []string {
	var out []string
	k, _, _ := strings.Cut(x.DetectKey, "@")
	if strings.HasPrefix(k, "via:") && strings.Count(k, ":") == 1 {
		return nil // «PayPal» alone: many merchants, no sibling
	}
	if k != "" {
		for _, p := range []string{"mail:", "m:", "n:"} {
			if rest, ok := strings.CutPrefix(k, p); ok {
				k = "name:" + rest
				break
			}
		}
		out = append(out, "key:"+k)
	}
	if n := normalizeName(x.Merchant); n != "" {
		out = append(out, "name:"+n)
	}
	return out
}

func siblingCharges(subs []Subscription, owner uuid.UUID) siblings {
	s := siblings{byKey: map[string][]int{}}
	for _, x := range subs {
		if x.OwnerID != owner || !x.Status.Counts() || x.MergedInto != nil {
			continue
		}
		s.subs = append(s.subs, x)
		for _, k := range siblingKeys(x) {
			s.byKey[k] = append(s.byKey[k], len(s.subs)-1)
		}
	}
	return s
}

func (s siblings) latest(x Subscription) (time.Time, bool) {
	var best time.Time
	for _, k := range siblingKeys(x) {
		for _, i := range s.byKey[k] {
			o := s.subs[i]
			if o.ID != x.ID && o.LastCharge != nil && o.LastCharge.After(best) && takesOver(x, o) {
				best = *o.LastCharge
			}
		}
	}
	return best, !best.IsZero()
}

// takesOver: o charges in x's stead — it began about when x stopped (a mail series that moved to
// the bank, a bill under a new amount band), or it is the same charge seen twice (same price). Two
// products of one merchant charged side by side (iCloud and Apple Music) are not: one of them
// stopping is news.
func takesOver(x, o Subscription) bool {
	if x.Cadence != o.Cadence {
		return false
	}
	if x.Amount.Sign() > 0 && relDiff(x.Amount, o.Amount) <= 0.2 {
		return true
	}
	if x.LastCharge == nil || o.FirstCharge == nil {
		return false
	}
	return !o.FirstCharge.Before(x.LastCharge.AddDate(0, 0, -int(x.Cadence.days())))
}

// resolveAllMissing closes every open «charge missing» of a subscription (its merchant charges
// under a sibling series).
func resolveAllMissing(ctx context.Context, tx pgx.Tx, subID uuid.UUID) ([]string, error) {
	rows, err := tx.Query(ctx, `UPDATE subscription_events SET status = 'resolved'
		WHERE subscription_id = $1 AND owner_id = lh_user_id() AND kind = 'charge_missing' AND status = 'open'
		RETURNING COALESCE(task_key, '')`, subID)
	if err != nil {
		return nil, err
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
	out := keys[:0]
	for _, k := range keys {
		if k != "" {
			out = append(out, k)
		}
	}
	return out, err
}

// resolveMissing closes a «charge missing» once a charge on or after the expected day (minus the
// grace) has arrived.
func (r *run) resolveMissing(ctx context.Context, x Subscription, charges []Charge) ([]string, error) {
	if len(charges) == 0 {
		return nil, nil
	}
	last := day(charges[len(charges)-1].ChargedOn)
	rows, err := r.tx.Query(ctx, `UPDATE subscription_events SET status = 'resolved'
		WHERE subscription_id = $1 AND owner_id = lh_user_id() AND kind = 'charge_missing' AND status = 'open'
		  AND on_date - $3::int <= $2::date RETURNING COALESCE(task_key, '')`, x.ID, last, x.Cadence.Grace())
	if err != nil {
		return nil, err
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
	out := keys[:0]
	for _, k := range keys {
		if k != "" {
			out = append(out, k)
		}
	}
	return out, err
}

// raise records an anomaly once (per subscription, kind and day). A new one that is recent is an
// open alarm with an event and a to-do; an old one found late is history.
func (r *run) raise(ctx context.Context, subID uuid.UUID, vis scope.Visibility, name string, a Anomaly, source string) error {
	known := a.On
	if a.Seen.After(known) {
		known = a.Seen // a rise confirmed by a later charge is news as of that charge
	}
	recent := !known.Before(r.today.AddDate(0, 0, -recentDays)) || a.Kind == EvChargeMissing
	status := "resolved"
	if recent {
		status = "open"
	}
	var old, nw any
	if a.Old != nil {
		old = a.Old.StringFixed(2)
	}
	if a.New != nil {
		nw = a.New.StringFixed(2)
	}
	key := fmt.Sprintf("subscriptions.%s:%s:%s", a.Kind, subID, a.On.Format(time.DateOnly))
	var id uuid.UUID
	err := r.tx.QueryRow(ctx, `INSERT INTO subscription_events (owner_id, household_id, visibility, subscription_id, kind, on_date,
			old_amount, new_amount, source, status, task_key)
		VALUES ($1, $2, $3, $4, $5, $6, $7::numeric, $8::numeric, $9, $10, $11)
		ON CONFLICT (owner_id, subscription_id, kind, on_date) DO NOTHING RETURNING id`,
		r.sc.UserID, r.sc.HouseholdID, string(vis), subID, a.Kind, a.On, old, nw, source, status, key).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // known
	}
	if err != nil {
		return err
	}
	r.res.Events++
	if !recent {
		return nil
	}
	kind := map[string]string{EvPriceChanged: KindPriceChanged, EvChargeMissing: KindChargeMissing, EvChargedTwice: KindChargedTwice,
		EvChargedAfterCancel: KindChargedAfterCancel}[a.Kind]
	payload := map[string]any{"on": a.On.Format(time.DateOnly), "source": source}
	switch a.Kind {
	case EvPriceChanged:
		payload["old_amount"], payload["new_amount"] = old, nw
	case EvChargeMissing:
		payload = map[string]any{"expected_on": a.On.Format(time.DateOnly)}
	case EvChargedTwice, EvChargedAfterCancel:
		payload["amount"] = nw
	}
	if err := r.s.publish(ctx, r.tx, kind, SubjectSubscription, subID, r.sc, vis, "ingest", payload); err != nil {
		return err
	}
	title, notes := r.anomalyText(name, a)
	if a.Kind == EvPriceChanged {
		var x Subscription
		if err := r.tx.QueryRow(ctx, `SELECT category, name, merchant FROM subscriptions WHERE id = $1`, subID).Scan(&x.Category,
			&x.Name, &x.Merchant); err != nil {
			return err
		}
		if n := r.priceRightText(x); n != "" {
			notes = n
		}
	}
	return r.task(ctx, tasksport.NewTask{Title: title, Notes: notes, SourceKind: SubjectSubscription, SourceID: subID,
		DedupeKey: key, Visibility: vis})
}

func (r *run) anomalyText(name string, a Anomaly) (string, string) {
	money := func(d *decimal.Decimal) string {
		if d == nil {
			return "?"
		}
		if r.locale != "ru" {
			return "€" + d.StringFixed(2)
		}
		// Russian writes a decimal comma: «13,99 €».
		return strings.Replace(d.StringFixed(2), ".", ",", 1) + " €"
	}
	date := a.On.Format("02.01.2006")
	if r.locale != "ru" {
		date = a.On.Format("2 Jan 2006")
		switch a.Kind {
		case EvPriceChanged:
			return fmt.Sprintf("%s got more expensive: %s → %s", name, money(a.Old), money(a.New)),
				"Check whether the plan is still worth it; a price increase usually allows an extraordinary cancellation."
		case EvChargeMissing:
			return fmt.Sprintf("No charge from %s since %s", name, date),
				"The expected payment did not arrive. Was it cancelled, or did the payment fail?"
		case EvChargedAfterCancel:
			return fmt.Sprintf("%s charged %s after the cancellation (%s)", name, money(a.New), date),
				"The contract has ended: ask for the money back, or have the bank return the direct debit (8 weeks for a SEPA debit)."
		default:
			return fmt.Sprintf("%s charged twice (%s)", name, date), "Two charges in one period: ask for a refund if one is wrong."
		}
	}
	switch a.Kind {
	case EvPriceChanged:
		return fmt.Sprintf("%s подорожала: %s → %s", name, money(a.Old), money(a.New)),
			"Проверьте, стоит ли продолжать; при повышении цены обычно можно расторгнуть договор досрочно (Sonderkündigungsrecht)."
	case EvChargeMissing:
		return fmt.Sprintf("Нет списания %s с %s", name, date),
			"Ожидаемый платёж не пришёл. Подписка отменена или платёж не прошёл?"
	case EvChargedAfterCancel:
		return fmt.Sprintf("%s списала %s после расторжения (%s)", name, money(a.New), date),
			"Договор закончился: потребуйте деньги назад или отзовите списание в банке (SEPA-Lastschrift — 8 недель)."
	}
	return fmt.Sprintf("%s списала дважды (%s)", name, date), "Два списания за один период: если одно лишнее, потребуйте возврат."
}

// priceRightText is the extraordinary cancellation right a price increase gives by the kind of
// contract under the household's law ("" = the general hint, or no law).
func (r *run) priceRightText(x Subscription) string {
	if r.law == nil {
		return ""
	}
	return r.law.PriceRight(string(x.Category), isEnergy(x), r.locale)
}

// task creates a to-do (after the run's own writes; dedupe makes it idempotent).
func (r *run) task(ctx context.Context, t tasksport.NewTask) error {
	if r.s.tasks == nil {
		return nil
	}
	t.Title = truncateRunes(t.Title, 200)
	_, _, err := r.s.tasks.CreateTask(ctx, r.sc, t)
	return err
}

// deadline recomputes a subscription's cancellation deadline and, inside the reminder window,
// raises cancellation_due with a to-do due on the last day; the calendar reminder is proposed as
// soon as a deadline is known (dated reminder_days before it). Reminders of an earlier deadline
// (the terms changed, were cleared, or the contract is now cancellable any time) are closed: their
// open cancellation_due events are resolved (the keys of their to-dos are returned for closing)
// and a still pending calendar proposal is withdrawn.
func (r *run) deadline(ctx context.Context, x Subscription) ([]string, error) {
	var dl Deadline
	ok := x.Terms.Set()
	if ok {
		dl, ok = ComputeDeadline(withCategory(x.Terms, x.Category), r.today, r.law)
	}
	// A sent Kündigung needs no more reminders of the deadline.
	current := ok && !dl.AnyTime && x.CancelSentOn == nil
	var keep any // the cancel-by day whose reminders stay; nil: none
	if current {
		keep = dl.CancelBy
	}
	rows, err := r.tx.Query(ctx, `UPDATE subscription_events SET status = 'resolved'
		WHERE subscription_id = $1 AND owner_id = lh_user_id() AND kind = 'cancellation_due' AND status = 'open'
		  AND ($2::date IS NULL OR on_date <> $2::date) RETURNING COALESCE(task_key, '')`, x.ID, keep)
	if err != nil {
		return nil, err
	}
	stale, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	stale = slices.DeleteFunc(stale, func(k string) bool { return k == "" })
	if x.CalendarFor != nil && (!current || !sameDay(x.CalendarFor, dl.CancelBy)) {
		if err := r.withdrawCalendar(ctx, x); err != nil {
			return nil, err
		}
		x.CalendarFor = nil
	}
	if !ok {
		return stale, nil
	}
	if !sameDay(x.CancelBy, dl.CancelBy) || !sameDay(x.TermEnd, dl.TermEnd) || x.AnyTime != dl.AnyTime {
		if _, err := r.tx.Exec(ctx, `UPDATE subscriptions SET cancel_by = $2, term_end = $3, cancel_anytime = $4 WHERE id = $1`,
			x.ID, dl.CancelBy, dl.TermEnd, dl.AnyTime); err != nil {
			return nil, err
		}
	}
	if dl.AnyTime || x.CancelSentOn != nil {
		return stale, nil
	}
	return stale, r.remind(ctx, x, dl)
}

// withdrawCalendar withdraws the subscription's pending calendar proposal (if any) and forgets it.
func (r *run) withdrawCalendar(ctx context.Context, x Subscription) error {
	if x.CalendarFor == nil && x.CalendarProposal == nil {
		return nil
	}
	if x.CalendarProposal != nil && r.s.calendar != nil {
		if err := r.s.calendar.WithdrawCalendarEvent(ctx, r.sc, *x.CalendarProposal); err != nil {
			r.s.logger.WarnContext(ctx, "subscriptions: calendar reminder not withdrawn", "error", err)
		}
	}
	_, err := r.tx.Exec(ctx, `UPDATE subscriptions SET calendar_proposed_for = NULL, calendar_proposal_id = NULL WHERE id = $1`, x.ID)
	return err
}

// remind proposes the calendar reminder and, inside the window, raises cancellation_due.
func (r *run) remind(ctx context.Context, x Subscription, dl Deadline) error {
	remindOn := dl.CancelBy.AddDate(0, 0, -x.ReminderDays)
	if x.CalendarReminder && r.s.calendar != nil && !sameDay(x.CalendarFor, dl.CancelBy) && !dl.CancelBy.Before(r.today) &&
		dl.CancelBy.Before(r.today.AddDate(1, 0, 0)) {
		on := remindOn
		if on.Before(r.today) {
			on = r.today
		}
		title, desc := r.deadlineText(x.Name, dl)
		if pid, err := r.s.calendar.ProposeCalendarEvent(ctx, r.sc, CalendarEvent{Title: truncateRunes(title, 200), Date: on,
			Description: desc}); err != nil {
			r.s.logger.WarnContext(ctx, "subscriptions: calendar reminder not proposed", "error", err)
		} else if _, err := r.tx.Exec(ctx, `UPDATE subscriptions SET calendar_proposed_for = $2, calendar_proposal_id = $3 WHERE id = $1`,
			x.ID, dl.CancelBy, nullUUID(pid)); err != nil {
			return err
		}
	}
	if r.today.Before(remindOn) || r.today.After(dl.CancelBy) || sameDay(x.RemindedFor, dl.CancelBy) {
		return nil
	}
	if _, err := r.tx.Exec(ctx, `UPDATE subscriptions SET reminded_for = $2 WHERE id = $1`, x.ID, dl.CancelBy); err != nil {
		return err
	}
	key := fmt.Sprintf("subscriptions.cancel:%s:%s", x.ID, dl.CancelBy.Format(time.DateOnly))
	if _, err := r.tx.Exec(ctx, `INSERT INTO subscription_events (owner_id, household_id, visibility, subscription_id, kind, on_date,
			source, status, task_key) VALUES ($1, $2, $3, $4, 'cancellation_due', $5, 'terms', 'open', $6)
		ON CONFLICT (owner_id, subscription_id, kind, on_date) DO NOTHING`,
		r.sc.UserID, r.sc.HouseholdID, string(x.Visibility), x.ID, dl.CancelBy, key); err != nil {
		return err
	}
	r.res.Events++
	days := int(dl.CancelBy.Sub(r.today).Hours() / 24)
	if err := r.s.publish(ctx, r.tx, KindCancellationDue, SubjectSubscription, x.ID, r.sc, x.Visibility, "ingest",
		map[string]any{"cancel_by": dl.CancelBy.Format(time.DateOnly), "days_left": days}); err != nil {
		return err
	}
	title, notes := r.deadlineText(x.Name, dl)
	due := dl.CancelBy
	return r.task(ctx, tasksport.NewTask{Title: title, Notes: notes, Due: &due, SourceKind: SubjectSubscription, SourceID: x.ID,
		DedupeKey: key, Visibility: x.Visibility})
}

func (r *run) deadlineText(name string, dl Deadline) (string, string) {
	if r.locale != "ru" {
		return fmt.Sprintf("Cancel %s by %s if not needed", name, dl.CancelBy.Format("2 Jan 2006")),
			fmt.Sprintf("Last day for the cancellation to arrive. Otherwise the contract runs on past %s.", dl.TermEnd.Format("2 Jan 2006"))
	}
	return fmt.Sprintf("Расторгнуть %s до %s, если не нужна", name, dl.CancelBy.Format("02.01.2006")),
		fmt.Sprintf("Последний день, когда Kündigung должна дойти. Иначе договор продлится после %s.", dl.TermEnd.Format("02.01.2006"))
}

func sameDay(a *time.Time, b time.Time) bool { return a != nil && day(*a).Equal(day(b)) }
