package forecast

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/forecast/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// alertHorizon is how far ahead a shortfall becomes a to-do (the page warns over the whole
// horizon).
const alertHorizon = 21

// AlertRun is what one check did.
type AlertRun struct {
	Accounts int
	Opened   int
	Closed   int
}

// CheckAlerts opens the caller's private to-do «мало денег на счёте» when an account they own is
// projected to fall below their threshold within three weeks, once per episode, and closes it when
// the shortfall is gone. Each member gets their own to-do (their own view and thresholds), so
// nothing of one member's private items reaches the other.
func (s *Service) CheckAlerts(ctx context.Context, sc scope.Scope) (AlertRun, error) {
	var run AlertRun
	if s.tasks == nil {
		return run, nil
	}
	in, err := s.inputs(ctx, sc, s.today())
	if err != nil {
		return run, err
	}
	in.Scope, in.Horizon = ListAll, alertHorizon
	f := Compute(in)
	warn := map[uuid.UUID]Warning{}
	for _, w := range f.Warnings {
		warn[w.AccountID] = w
	}
	var states map[uuid.UUID]alertState
	var locale string
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if states, err = alertStates(ctx, tx); err != nil {
			return err
		}
		locale, err = userLocale(ctx, tx)
		return err
	}); err != nil {
		return run, err
	}
	inView := map[uuid.UUID]bool{}
	for _, a := range f.Accounts {
		inView[a.ID] = true
	}
	// An open to-do of an account that left the view (deleted, made private by its owner, no
	// balance any more) closes too: nothing will ever settle it otherwise.
	for id, st := range states {
		if !st.Open || inView[id] {
			continue
		}
		if _, err := s.tasks.CloseTask(ctx, sc, alertKey(id, st.Seq)); err != nil {
			return run, err
		}
		st.Open, st.On = false, nil
		run.Closed++
		if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return saveAlert(ctx, tx, sc, id, st) }); err != nil {
			return run, err
		}
	}
	for _, a := range f.Accounts {
		run.Accounts++
		st := states[a.ID]
		// A stale or drifting feed says nothing either way: an open to-do stays, none is opened.
		if a.FeedHealth != "" {
			continue
		}
		w, low := warn[a.ID]
		switch {
		case low && !st.Open:
			st.Seq++
			title, notes := alertText(locale, a, w)
			due := w.Date
			if _, _, err := s.tasks.CreateTask(ctx, sc, tasksport.NewTask{Title: title, Notes: notes, Due: &due,
				DedupeKey: alertKey(a.ID, st.Seq), Visibility: scope.Private}); err != nil {
				return run, err
			}
			st.Open, st.On = true, &due
			run.Opened++
		case !low && st.Open:
			if _, err := s.tasks.CloseTask(ctx, sc, alertKey(a.ID, st.Seq)); err != nil {
				return run, err
			}
			st.Open, st.On = false, nil
			run.Closed++
		default:
			continue
		}
		if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return saveAlert(ctx, tx, sc, a.ID, st) }); err != nil {
			return run, err
		}
	}
	return run, nil
}

func alertKey(account uuid.UUID, seq int) string {
	return fmt.Sprintf("%s%s:%d", port.TaskKeyPrefix, account, seq)
}

func alertText(locale string, a AccountForecast, w Warning) (string, string) {
	name := strings.TrimSpace(a.Name)
	if a.IBANTail != "" && !strings.Contains(name, a.IBANTail) {
		name += " ·" + a.IBANTail
	}
	if len([]rune(name)) > 120 {
		name = string([]rune(name)[:120])
	}
	date := w.Date.Format("02.01.2006")
	if locale != "ru" {
		return fmt.Sprintf("Low balance on %s by %s", name, date),
			fmt.Sprintf("The forecast puts the balance at %s EUR on %s (lowest %s EUR on %s), below %s EUR. Money → Forecast.",
				w.Balance.StringFixed(2), date, w.Min.StringFixed(2), w.MinOn.Format("02.01.2006"), w.Threshold.StringFixed(2))
	}
	return fmt.Sprintf("Мало денег на счёте %s к %s", name, date),
		fmt.Sprintf("По прогнозу остаток %s EUR на %s (минимум %s EUR на %s), ниже порога %s EUR. Деньги → Прогноз.",
			ruAmount(w.Balance), date, ruAmount(w.Min), w.MinOn.Format("02.01.2006"), ruAmount(w.Threshold))
}

// ruAmount writes a decimal comma: «-12,50».
func ruAmount(d decimal.Decimal) string { return strings.Replace(d.StringFixed(2), ".", ",", 1) }
