package utilities

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	recvport "github.com/siriusfreak/lifeholder/internal/receivables/port"
	subsport "github.com/siriusfreak/lifeholder/internal/subscriptions/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/i18n"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// basicLaw is the shared law text of a basic-supply price change (as subscriptions' price-right wording).
func basicLaw(locale string) string {
	return texts.Message("an_energy_supplier_s_price_increase").Pick(i18n.Locale(locale))
}

// openState says a step wants a to-do.
func openState(st string) bool { return st == StepDue || st == StepOverdue }

// syncSwitchTasks keeps the switch to-dos of the caller's own switches and contracts (§9.71): a to-do per due
// or overdue step, closed when the step is done or gone; the alerts of their contracts; the refund and bonus
// receivables; and debits after the end on the caller's own bookings (to the payer, who reclaims them).
func (s *Service) syncSwitchTasks(ctx context.Context, sc scope.Scope, today time.Time) (int, error) {
	var w world
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		w, err = readWorld(ctx, tx, sc.UserID)
		return err
	}); err != nil {
		return 0, err
	}
	w.law = s.legal(ctx, sc)
	recv, promos := s.receivableState(ctx, sc, w)
	n := 0
	create := func(st Step, kind string, src uuid.UUID, vis scope.Visibility) error {
		due := st.Due
		_, created, err := s.tasks.CreateTask(ctx, sc, tasksport.NewTask{Title: st.Title, Notes: st.Notes, Due: due, SourceKind: kind,
			SourceID: src, DedupeKey: st.TaskKey, Visibility: vis})
		if created {
			n++
		}
		return err
	}
	law := basicLaw(w.locale)
	// The debit_after_end to-dos this member has as the payer on the other member's contracts: kept per payer (the
	// owner's switch_task_keys never hold them, and the owner cannot close the payer's to-do).
	var payerWanted []string
	for _, c := range w.contracts {
		in := s.alertInput(c, w, today)
		in.BasicLaw = law
		var wanted []string
		for _, a := range contractAlerts(in) {
			if a.Name == "debit_after_end" {
				// The payer's to-do: the booking is theirs.
				if !slices.ContainsFunc(c.LateDebits, func(d LateDebit) bool {
					return d.Payer == sc.UserID && strings.HasSuffix(a.TaskKey, d.Booking.String())
				}) {
					continue
				}
			} else if c.OwnerID != sc.UserID {
				continue
			}
			if openState(a.State) {
				if err := create(a, SubjectContract, c.ID, c.Visibility); err != nil {
					return n, err
				}
				wanted = append(wanted, a.TaskKey)
			} else if a.State == StepWaiting {
				wanted = append(wanted, a.TaskKey) // keep it, nothing to open yet
			}
		}
		if c.OwnerID != sc.UserID {
			payerWanted = append(payerWanted, wanted...)
		}
		if c.OwnerID == sc.UserID {
			if err := s.proposeReceivables(ctx, sc, c, promos, today); err != nil {
				s.logger.WarnContext(ctx, "utilities: proposing a receivable", "err", err)
			}
		}
		if c.OwnerID != sc.UserID {
			continue
		}
		for _, k := range c.SwitchTaskKeys {
			if !slices.Contains(wanted, k) {
				s.closeTask(ctx, sc, k)
			}
		}
		if !slices.Equal(wanted, c.SwitchTaskKeys) {
			if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
				_, err := tx.Exec(ctx, `UPDATE utility_contracts SET switch_task_keys = $2 WHERE id = $1 AND owner_id = lh_user_id()`,
					c.ID, nonNil(wanted))
				return err
			}); err != nil {
				return n, err
			}
		}
	}
	if err := s.syncPayerDebitKeys(ctx, sc, payerWanted); err != nil {
		return n, err
	}
	for _, sw := range w.switches {
		if sw.OwnerID != sc.UserID || sw.Suggested || (sw.ClosedAt != nil && sw.SuggestedBy != nil && len(sw.TaskKeys) == 0) {
			continue
		}
		in := s.switchInput(sw, w, recv, promos, today)
		steps := switchSteps(in)
		state := switchState(in, steps)
		var wanted []string
		if sw.ClosedAt == nil {
			for _, st := range steps {
				if st.TaskKey == "" {
					continue
				}
				if openState(st.State) {
					if err := create(st, SubjectSwitch, sw.ID, sw.Visibility); err != nil {
						return n, err
					}
					wanted = append(wanted, st.TaskKey)
				} else if st.State == StepWaiting {
					wanted = append(wanted, st.TaskKey)
				}
			}
		}
		for _, k := range sw.TaskKeys {
			if !slices.Contains(wanted, k) {
				s.closeTask(ctx, sc, k)
			}
		}
		closeNow := sw.ClosedAt == nil && (state == SwitchDone || state == SwitchCancelled)
		if !slices.Equal(wanted, sw.TaskKeys) || closeNow {
			if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
				_, err := tx.Exec(ctx, `UPDATE utility_switches SET task_keys = $2,
					closed_at = CASE WHEN $3 THEN now() ELSE closed_at END WHERE id = $1`, sw.ID, nonNil(wanted), closeNow)
				return err
			}); err != nil {
				return n, err
			}
		}
	}
	return n, nil
}

// syncPayerDebitKeys closes the member's debit_after_end to-dos on the other member's contracts that are no longer
// wanted (the debit was given back, is the stated Nachzahlung, or the contract is no longer visible) and remembers
// the open ones (utility_member_state.debit_task_keys).
func (s *Service) syncPayerDebitKeys(ctx context.Context, sc scope.Scope, wanted []string) error {
	var had []string
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT debit_task_keys FROM utility_member_state WHERE owner_id = lh_user_id()`).Scan(&had)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	}); err != nil {
		return err
	}
	for _, k := range had {
		if !slices.Contains(wanted, k) {
			s.closeTask(ctx, sc, k)
		}
	}
	slices.Sort(had)
	wanted = slices.Compact(slices.Sorted(slices.Values(wanted)))
	if slices.Equal(had, wanted) {
		return nil
	}
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO utility_member_state (owner_id, household_id, debit_task_keys) VALUES ($1, $2, $3)
			ON CONFLICT (owner_id) DO UPDATE SET debit_task_keys = EXCLUDED.debit_task_keys`, sc.UserID, sc.HouseholdID, nonNil(wanted))
		return err
	})
}

func nonNil(xs []string) []string {
	if xs == nil {
		return []string{}
	}
	return xs
}

// proposeReceivables proposes the refund of a final bill with a positive balance and an unpaid bonus (unless the
// contract's subscription has a promo with a bonus: that one is the receivable, §9.71 double bonus). Without an
// energy-supply law there is no refund deadline (no refund is proposed) and a bonus has no limitation day.
func (s *Service) proposeReceivables(ctx context.Context, sc scope.Scope, c Contract, promos []subsport.BonusPromo, today time.Time) error {
	if s.recv == nil {
		return nil
	}
	law := s.legal(ctx, sc)
	if b := c.FinalBill.Balance; b != nil && b.IsPositive() && law.ok() {
		on := today
		if c.FinalBill.On != nil {
			on = dayOf(*c.FinalBill.On)
		}
		exp, claim := law.RefundDue(on), law.ClaimDeadline(on)
		amount := *b
		if _, _, err := s.recv.ProposeReceivable(ctx, sc, recvport.NewReceivable{Kind: recvport.KindRefund,
			Title: "Guthaben Schlussrechnung " + c.Provider, Counterparty: c.Provider, Reference: c.CustomerNumber, Amount: &amount,
			ExpectedBy: &exp, ClaimDeadline: &claim, SourceKind: SubjectContract, SourceID: c.ID,
			SourceKey: "utilities.refund:" + c.ID.String(), Visibility: c.Visibility}); err != nil {
			return err
		}
	}
	if c.Bonus.Amount != nil && c.Bonus.PaidOn == nil && promoOf(&c, promos) == nil && c.WithdrawnOn == nil {
		if due := bonusDue(c); due != nil && !due.Before(today.AddDate(-1, 0, 0)) {
			var claim *time.Time
			if law.ok() {
				d := law.ClaimDeadline(*due)
				claim = &d
			}
			amount := *c.Bonus.Amount
			if _, _, err := s.recv.ProposeReceivable(ctx, sc, recvport.NewReceivable{Kind: recvport.KindBonus,
				Title: "Bonus " + c.Provider, Counterparty: c.Provider, Reference: c.CustomerNumber, Amount: &amount, ExpectedBy: due,
				ClaimDeadline: claim, SourceKind: SubjectContract, SourceID: c.ID, SourceKey: "utilities.bonus:" + c.ID.String(),
				Visibility: c.Visibility}); err != nil {
				return err
			}
		}
	}
	return nil
}

var _ = pgx.ErrNoRows
