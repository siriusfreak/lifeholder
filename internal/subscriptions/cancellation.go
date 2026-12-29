package subscriptions

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The Kündigung itself: a person records that it was sent (by letter, e-mail, fax or the
// «Verträge hier kündigen» button of §312k BGB) and to which end it takes effect, then that the
// company confirmed it. While a sent Kündigung waits, the deadline reminders stop; without a
// confirmation after confirmWaitDays a to-do asks to chase it; a confirmed one turns the
// subscription cancelled on its end; a charge after the end raises «charged_after_cancel».

// Ways a Kündigung was sent.
var cancelVias = map[string]bool{"letter": true, "email": true, "fax": true, "button": true, "other": true}

// confirmWaitDays: a company confirms a Kündigung within days (§312k Abs. 4 BGB: at once for the
// button); after two weeks without one, it is time to ask.
const confirmWaitDays = 14

// afterCancelGrace: a bank charge this many days after the end can still be the last period's.
const afterCancelGrace = 5

// finalBillGrace: telecom bills the last month in arrears (debited mid next month) and an energy
// or water supplier's Schlussrechnung comes within six weeks of the end (§40c Abs. 2 EnWG) and is
// debited after it, so for them only a charge later than this is money to claim back.
const finalBillGrace = 75

// chargedAfterGrace is how long after a contract's end a bank charge is still its last bill.
func chargedAfterGrace(c Category) int {
	if c == "telecom" || c == "utilities" {
		return finalBillGrace
	}
	return afterCancelGrace
}

// CancellationInput records a sent Kündigung.
type CancellationInput struct {
	SentOn time.Time
	Via    string
	// Effective is the end the Kündigung named; nil: computed from the terms as of SentOn (none
	// without terms).
	Effective *time.Time
}

// MarkCancellationSent records a sent Kündigung. Both members may record it on a shared
// subscription; the owner's next detection run stops the reminders.
func (s *Service) MarkCancellationSent(ctx context.Context, sc scope.Scope, id uuid.UUID, in CancellationInput) (Subscription, error) {
	sent := day(in.SentOn)
	if !cancelVias[in.Via] || in.SentOn.IsZero() || sent.After(s.today().AddDate(0, 0, 1)) ||
		(in.Effective != nil && day(*in.Effective).Before(sent)) {
		return Subscription{}, fmt.Errorf("%w: cancellation", ErrInvalid)
	}
	var out Subscription
	var closeKeys []string
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		cur, err := lockEditable(ctx, tx, sc, id)
		if err != nil {
			return err
		}
		effective := in.Effective
		if effective == nil && cur.Terms.Set() {
			if dl, ok := ComputeDeadline(withCategory(cur.Terms, cur.Category), sent, s.contractLaw(ctx, sc)); ok {
				e := dl.TermEnd
				effective = &e
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE subscriptions SET cancel_sent_on = $2, cancel_sent_via = $3, cancel_effective = $4,
				cancel_confirmed_on = NULL WHERE id = $1`, id, sent, in.Via, nullDate(effective)); err != nil {
			return err
		}
		if closeKeys, err = resolveDeadlineEvents(ctx, tx, id); err != nil {
			return err
		}
		if out, err = getSub(ctx, tx, id, false); err != nil {
			return err
		}
		return s.publish(ctx, tx, KindUpdated, SubjectSubscription, id, sc, out.Visibility, "user",
			map[string]string{"change": "cancellation_sent"})
	})
	if err != nil {
		return Subscription{}, err
	}
	s.closeTasks(ctx, sc, closeKeys)
	return out, s.RequestRefresh(ctx, scope.Scope{UserID: out.OwnerID, HouseholdID: out.HouseholdID})
}

// ConfirmationInput records the company's confirmation.
type ConfirmationInput struct {
	ConfirmedOn time.Time
	// Effective corrects the end to the one the company confirmed; nil keeps the sent one.
	Effective *time.Time
	// DocumentID links the confirmation letter (role cancellation).
	DocumentID *uuid.UUID
}

// ConfirmCancellation records that the company confirmed the Kündigung. When its end has passed,
// the subscription is cancelled at once (otherwise the detection run cancels it on that day).
func (s *Service) ConfirmCancellation(ctx context.Context, sc scope.Scope, id uuid.UUID, in ConfirmationInput) (Subscription, error) {
	if in.ConfirmedOn.IsZero() || day(in.ConfirmedOn).After(s.today().AddDate(0, 0, 1)) {
		return Subscription{}, fmt.Errorf("%w: confirmation", ErrInvalid)
	}
	var out Subscription
	var closeKeys []string
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		cur, err := lockEditable(ctx, tx, sc, id)
		if err != nil {
			return err
		}
		if cur.CancelSentOn == nil {
			return fmt.Errorf("%w: no Kündigung was sent", ErrConflict)
		}
		effective := cur.CancelEffective
		if in.Effective != nil {
			e := day(*in.Effective)
			effective = &e
		}
		if _, err := tx.Exec(ctx, `UPDATE subscriptions SET cancel_confirmed_on = $2, cancel_effective = $3 WHERE id = $1`,
			id, day(in.ConfirmedOn), nullDate(effective)); err != nil {
			return err
		}
		if in.DocumentID != nil {
			if _, err := putDocLink(ctx, tx, sc, id, *in.DocumentID, RoleCancellation, true, 1); err != nil {
				return err
			}
		}
		if effective != nil && !effective.After(s.today()) && cur.Status.Counts() {
			if _, err := tx.Exec(ctx, `UPDATE subscriptions SET status = 'cancelled', cancelled_on = $2 WHERE id = $1`,
				id, *effective); err != nil {
				return err
			}
			if cur.OwnerID == sc.UserID {
				if closeKeys, err = resolveOpenEvents(ctx, tx, id); err != nil {
					return err
				}
			}
		}
		closeKeys = append(closeKeys, confirmKey(id, *cur.CancelSentOn))
		if out, err = getSub(ctx, tx, id, false); err != nil {
			return err
		}
		return s.publish(ctx, tx, KindUpdated, SubjectSubscription, id, sc, out.Visibility, "user",
			map[string]string{"change": "cancellation_confirmed"})
	})
	if err != nil {
		return Subscription{}, err
	}
	s.closeTasks(ctx, sc, closeKeys)
	return out, s.RequestRefresh(ctx, scope.Scope{UserID: out.OwnerID, HouseholdID: out.HouseholdID})
}

// UndoCancellation forgets a recorded Kündigung (sent by mistake, withdrawn): the reminders come
// back with the next detection run.
func (s *Service) UndoCancellation(ctx context.Context, sc scope.Scope, id uuid.UUID) (Subscription, error) {
	var out Subscription
	var key string
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		cur, err := lockEditable(ctx, tx, sc, id)
		if err != nil {
			return err
		}
		if cur.CancelSentOn == nil {
			out = cur
			return nil
		}
		key = confirmKey(id, *cur.CancelSentOn)
		if _, err := tx.Exec(ctx, `UPDATE subscriptions SET cancel_sent_on = NULL, cancel_sent_via = NULL, cancel_effective = NULL,
				cancel_confirmed_on = NULL WHERE id = $1`, id); err != nil {
			return err
		}
		if out, err = getSub(ctx, tx, id, false); err != nil {
			return err
		}
		return s.publish(ctx, tx, KindUpdated, SubjectSubscription, id, sc, out.Visibility, "user",
			map[string]string{"change": "cancellation_undone"})
	})
	if err != nil {
		return Subscription{}, err
	}
	if key != "" {
		s.closeTasks(ctx, sc, []string{key})
	}
	return out, s.RequestRefresh(ctx, scope.Scope{UserID: out.OwnerID, HouseholdID: out.HouseholdID})
}

// lockEditable locks a subscription the caller may edit (own, or shared).
func lockEditable(ctx context.Context, tx pgx.Tx, sc scope.Scope, id uuid.UUID) (Subscription, error) {
	cur, err := getSub(ctx, tx, id, true)
	if err != nil {
		return Subscription{}, err
	}
	if cur.OwnerID != sc.UserID && cur.Visibility != scope.Household {
		return Subscription{}, ErrNotFound
	}
	return cur, nil
}

// resolveDeadlineEvents resolves the caller's open cancellation_due events of a subscription and
// returns their to-do keys.
func resolveDeadlineEvents(ctx context.Context, tx pgx.Tx, id uuid.UUID) ([]string, error) {
	rows, err := tx.Query(ctx, `UPDATE subscription_events SET status = 'resolved'
		WHERE subscription_id = $1 AND owner_id = lh_user_id() AND kind = 'cancellation_due' AND status = 'open'
		RETURNING COALESCE(task_key, '')`, id)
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

func confirmKey(id uuid.UUID, sent time.Time) string {
	return fmt.Sprintf("subscriptions.cancel_confirm:%s:%s", id, sent.Format(time.DateOnly))
}

// cancellation is the upkeep of a sent Kündigung (the owner's run): chase a missing confirmation,
// cancel a confirmed one on its end, and warn about charges after it. It returns to-do keys to
// close. charges are nil for a subscription no longer running unless it was cancelled.
func (r *run) cancellation(ctx context.Context, x Subscription, charges []Charge) ([]string, error) {
	var closeKeys []string
	waiting := x.CancelSentOn != nil && x.CancelConfirmedOn == nil && x.Status.Counts()
	// The chase to-do of a Kündigung that no longer waits (confirmed, re-dated, undone, cancelled by
	// hand — perhaps by the other member, whose closing cannot reach this owner's to-do) is done.
	if x.CancelChasedFor != nil && (!waiting || !day(*x.CancelChasedFor).Equal(day(*x.CancelSentOn))) {
		closeKeys = append(closeKeys, confirmKey(x.ID, day(*x.CancelChasedFor)))
		if _, err := r.tx.Exec(ctx, `UPDATE subscriptions SET cancel_chased_for = NULL WHERE id = $1`, x.ID); err != nil {
			return nil, err
		}
	}
	if x.CancelSentOn == nil {
		return closeKeys, nil
	}
	sent := day(*x.CancelSentOn)
	if waiting && !r.today.Before(sent.AddDate(0, 0, confirmWaitDays)) {
		title, notes := r.confirmText(x, sent)
		due := r.today
		if err := r.task(ctx, tasksport.NewTask{Title: title, Notes: notes, Due: &due, SourceKind: SubjectSubscription,
			SourceID: x.ID, DedupeKey: confirmKey(x.ID, sent), Visibility: x.Visibility}); err != nil {
			return nil, err
		}
		if _, err := r.tx.Exec(ctx, `UPDATE subscriptions SET cancel_chased_for = $2 WHERE id = $1`, x.ID, sent); err != nil {
			return nil, err
		}
	}
	if x.CancelEffective == nil {
		return closeKeys, nil
	}
	end := day(*x.CancelEffective)
	if x.CancelConfirmedOn != nil && x.Status.Counts() && !end.After(r.today) {
		if _, err := r.tx.Exec(ctx, `UPDATE subscriptions SET status = 'cancelled', cancelled_on = $2 WHERE id = $1`, x.ID, end); err != nil {
			return nil, err
		}
		keys, err := resolveOpenEvents(ctx, r.tx, x.ID)
		if err != nil {
			return nil, err
		}
		closeKeys = append(closeKeys, keys...)
		if err := r.withdrawCalendar(ctx, x); err != nil {
			return nil, err
		}
		r.res.Updated++
	}
	grace := chargedAfterGrace(x.Category)
	// A utility contract with a supply end raises its own alert (utilities.debit_after_end, §9.71): its
	// last supply day, not the 75-day grace, decides, and one alert is enough.
	if _, ok := r.utilitySupplyEnd(ctx, x.ID); ok {
		charges = nil
	}
	for _, c := range charges {
		// Only money that left an account: an invoice mail after the end (a final bill, a
		// reminder) is no charge to claim back.
		if c.Source != "bank" || !day(c.ChargedOn).After(end.AddDate(0, 0, grace)) {
			continue
		}
		amount := c.Amount
		if err := r.raise(ctx, x.ID, x.Visibility, x.Name, Anomaly{Kind: EvChargedAfterCancel, On: day(c.ChargedOn),
			New: &amount}, "bank"); err != nil {
			return nil, err
		}
	}
	return closeKeys, nil
}

func (r *run) confirmText(x Subscription, sent time.Time) (string, string) {
	if r.locale != "ru" {
		return fmt.Sprintf("No confirmation of the cancellation from %s", x.Name),
			fmt.Sprintf("The cancellation went out on %s. Ask for a written confirmation of it and of the end date; "+
				"keep the proof of sending.", sent.Format("2 Jan 2006"))
	}
	return fmt.Sprintf("Нет подтверждения Kündigung от %s", x.Name),
		fmt.Sprintf("Kündigung отправлена %s. Попросите письменное подтверждение получения и даты окончания договора; "+
			"сохраните подтверждение отправки.", sent.Format("02.01.2006"))
}
