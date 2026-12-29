package budget

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	budgetport "github.com/siriusfreak/lifeholder/internal/budget/port"
	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Alert sources (the dedupe key's second part).
const (
	sourceEnvelope  = "envelope"
	sourceAllowance = "allowance"
)

// CheckResult says what one run did.
type CheckResult struct {
	Learned      bool
	AlertsOpened int
	AlertsClosed int
	ShareChanged bool
}

// alertKey is the dedupe key of an alert to-do: one per source, period and level.
func alertKey(source string, id uuid.UUID, p Period, level int) string {
	return fmt.Sprintf("%s%s:%s:%s:%d", budgetport.TaskKeyPrefix, source, id, p.Start.Format(time.DateOnly), level)
}

// Check is one member's run in their scope: learn the pay day (when they are the payday person),
// open or close the alert to-dos of their envelopes and allowance, and refresh the allowance total
// they share.
func (s *Service) Check(ctx context.Context, sc scope.Scope) (CheckResult, error) {
	var res CheckResult
	if err := s.learnPayday(ctx, sc, &res); err != nil {
		return res, err
	}
	o, err := s.Overview(ctx, sc, nil)
	if err != nil {
		return res, err
	}
	var locale string
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		locale, err = userLocale(ctx, tx)
		return err
	}); err != nil {
		return res, err
	}
	keep := map[string]bool{}
	for _, e := range o.Envelopes {
		// The envelope's owner runs its alerts: a household envelope gets one household to-do, not
		// one per member.
		if e.OwnerID != sc.UserID {
			continue
		}
		name := e.CategoryKey
		if s.names != nil {
			name = s.names(e.CategoryKey, locale)
		}
		if err := s.alert(ctx, sc, &res, keep, sourceEnvelope, e.ID, e.Visibility, o.Period, e.Percent, e.Spent, e.Limit,
			envelopeTitle(locale, name), locale); err != nil {
			return res, err
		}
	}
	if a := o.Allowance; a != nil {
		if err := s.alert(ctx, sc, &res, keep, sourceAllowance, sc.UserID, scope.Private, o.Period, a.Percent, a.Spent, a.Amount,
			allowanceTitle(locale), locale); err != nil {
			return res, err
		}
	}
	if err := s.sweepAlerts(ctx, sc, &res, keep); err != nil {
		return res, err
	}
	if res.ShareChanged, err = s.writeShare(ctx, sc, o); err != nil {
		return res, err
	}
	return res, nil
}

// learnPayday stores the pay day the caller's salary credits show while they are the payday person.
// It reads payroll's salary matches (payroll/port), whose fields are generic: the credit's booking
// day of the regular months, for any country's payslips (ADR 0007 §4).
func (s *Service) learnPayday(ctx context.Context, sc scope.Scope, res *CheckResult) error {
	if s.salary == nil {
		return nil
	}
	var set Settings
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		set, err = getSettings(ctx, tx)
		return err
	}); err != nil {
		return err
	}
	if set.Mode != ModePayday || set.PaydayPerson == nil || *set.PaydayPerson != sc.UserID {
		return nil
	}
	today := s.today()
	var matches []payport.SalaryMatch
	for _, y := range []int{today.Year() - 1, today.Year()} {
		ms, err := s.salary.SalaryMatches(ctx, sc, y)
		if err != nil {
			return err
		}
		matches = append(matches, ms...)
	}
	day, ok := LearnPayday(s.calendar(ctx, sc), matches, sc.UserID)
	if !ok {
		return nil
	}
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		changed, err := setLearnedAnchor(ctx, tx, sc.UserID, day, today)
		if err != nil || !changed {
			return err
		}
		res.Learned = true
		return s.publish(ctx, tx, sc, KindUpdated, sc.HouseholdID, scope.Household, map[string]string{"what": "settings"}, "system")
	})
}

// alert opens the to-do of the level reached (80 or 100 %), records it and keeps it open; the sweep
// closes every other one (the other level, below 80 %, an earlier period).
func (s *Service) alert(ctx context.Context, sc scope.Scope, res *CheckResult, keep map[string]bool, source string, id uuid.UUID,
	vis scope.Visibility, p Period, pct int, spent, limit decimal.Decimal, title func(int) string, locale string) error {
	if s.tasks == nil {
		return nil
	}
	level := 0
	switch {
	case pct >= 100:
		level = 100
	case pct >= WarnPercent:
		level = WarnPercent
	}
	if level == 0 {
		return nil
	}
	key := alertKey(source, id, p, level)
	keep[key] = true
	last := p.End.AddDate(0, 0, -1)
	_, created, err := s.tasks.CreateTask(ctx, sc, tasksport.NewTask{Title: title(level),
		Notes: alertNotes(locale, spent, limit, last), Due: &last, DedupeKey: key, Visibility: vis})
	if err != nil {
		return err
	}
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := rememberAlert(ctx, tx, sc, key); err != nil || !created {
			return err
		}
		res.AlertsOpened++
		return s.publish(ctx, tx, sc, KindAlert, id, vis, map[string]any{"level": level, "source": source}, "system")
	})
}

// sweepAlerts closes the caller's recorded alert to-dos that are no longer current — the other level,
// usage back below 80 %, a period that is over or was cut differently since (the period rule or the
// learnt pay day changed), an envelope that is gone — and forgets them.
func (s *Service) sweepAlerts(ctx context.Context, sc scope.Scope, res *CheckResult, keep map[string]bool) error {
	if s.tasks == nil {
		return nil
	}
	var keys []string
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		keys, err = alertKeys(ctx, tx)
		return err
	}); err != nil {
		return err
	}
	for _, k := range keys {
		if keep[k] {
			continue
		}
		closed, err := s.tasks.CloseTask(ctx, sc, k)
		if err != nil {
			return err
		}
		if closed {
			res.AlertsClosed++
		}
		if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return forgetAlert(ctx, tx, k) }); err != nil {
			return err
		}
	}
	return nil
}

// closeLevels closes both alert to-dos of a period (the previous one, once it is over).
func (s *Service) closeLevels(ctx context.Context, sc scope.Scope, res *CheckResult, source string, id uuid.UUID, p Period) error {
	if s.tasks == nil {
		return nil
	}
	for _, l := range []int{WarnPercent, 100} {
		closed, err := s.tasks.CloseTask(ctx, sc, alertKey(source, id, p, l))
		if err != nil {
			return err
		}
		if closed {
			res.AlertsClosed++
		}
	}
	return nil
}

// closeAlerts closes the caller's alert to-dos of a source in the period (the source went away).
func (s *Service) closeAlerts(ctx context.Context, sc scope.Scope, source string, id uuid.UUID, p Period) error {
	var res CheckResult
	return s.closeLevels(ctx, sc, &res, source, id, p)
}

func envelopeTitle(locale, name string) func(int) string {
	return func(level int) string {
		if level >= 100 {
			if locale != "ru" {
				return fmt.Sprintf("Budget «%s» used up", name)
			}
			return fmt.Sprintf("Бюджет «%s» исчерпан", name)
		}
		if locale != "ru" {
			return fmt.Sprintf("Budget «%s»: %d %% spent", name, level)
		}
		return fmt.Sprintf("Бюджет «%s»: потрачено %d %%", name, level)
	}
}

func allowanceTitle(locale string) func(int) string {
	return func(level int) string {
		if level >= 100 {
			if locale != "ru" {
				return "Allowance used up"
			}
			return "Карманные деньги закончились"
		}
		if locale != "ru" {
			return fmt.Sprintf("Allowance: %d %% spent", level)
		}
		return fmt.Sprintf("Карманные деньги: потрачено %d %%", level)
	}
}

func alertNotes(locale string, spent, limit decimal.Decimal, last time.Time) string {
	if locale != "ru" {
		return fmt.Sprintf("Spent %s € of %s € in this budget period (until %s).", spent.StringFixed(2), limit.StringFixed(2),
			last.Format("02.01.2006"))
	}
	return fmt.Sprintf("Потрачено %s € из %s € в этом бюджетном периоде (до %s).", spent.StringFixed(2), limit.StringFixed(2),
		last.Format("02.01.2006"))
}
