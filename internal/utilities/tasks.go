package utilities

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/i18n"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// guaranteeLead is how long before the Preisgarantie ends its to-do is due (six weeks: time to compare
// tariffs and to give notice before the new prices apply).
const guaranteeLead = 42

// readingsKey starts the dedupe key of the member's monthly reading reminder, one per month
// ("utilities.readings:2026-04"): a month the member dismissed stays dismissed, and switching the
// reminders off on every own contract (or deleting them) closes the open one and makes no more.
const readingsKey = "utilities.readings"

// readingsWindow is the last day of a month its reminder is still made (no stale reminder for a
// month mostly gone, e.g. a contract added on the 20th starts with the next month).
const readingsWindow = 15

func readingsMonthKey(m time.Time) string { return readingsKey + ":" + m.Format("2006-01") }

func guaranteeKey(c Contract) string {
	return "utilities.guarantee:" + c.ID.String() + ":" + c.GuaranteeUntil.Format(time.DateOnly)
}

func gapKey(c Contract, p Projection) string {
	dir := "guthaben"
	if p.Balance.IsNegative() {
		dir = "nachzahlung"
	}
	return "utilities.gap:" + c.ID.String() + ":" + p.PeriodFrom.Format(time.DateOnly) + ":" + dir
}

func (s *Service) closeTask(ctx context.Context, sc scope.Scope, key string) {
	if key == "" || s.tasks == nil {
		return
	}
	if _, err := s.tasks.CloseTask(ctx, sc, key); err != nil {
		s.logger.WarnContext(ctx, "utilities: closing a to-do failed", "err", err)
	}
}

// syncTasks keeps the to-dos of the caller's own contracts: the Preisgarantie deadline, the Abschlag gap
// and the monthly reading reminder. Tasks are created per owner (dedupe keys), never for the spouse's
// contracts, and a key the owner already closed or dismissed is never opened again.
func (s *Service) syncTasks(ctx context.Context, sc scope.Scope, today time.Time) (int, error) {
	if s.tasks == nil {
		return 0, nil
	}
	var cs []Contract
	var readings map[uuid.UUID][]Reading
	var paid map[uuid.UUID][]MonthPaid
	var prices map[uuid.UUID][]Price
	locale := "en"
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if locale, err = userLocale(ctx, tx); err != nil {
			return err
		}
		if cs, err = listContracts(ctx, tx); err != nil {
			return err
		}
		if readings, err = listReadings(ctx, tx); err != nil {
			return err
		}
		if prices, err = listPrices(ctx, tx); err != nil {
			return err
		}
		paid, err = listPayments(ctx, tx, sc.UserID)
		return err
	}); err != nil {
		return 0, err
	}
	n := 0
	remind, remindShared := false, false
	for _, c := range cs {
		if c.OwnerID != sc.UserID {
			continue
		}
		if c.Reminders {
			remind = true
			remindShared = remindShared || c.Visibility == scope.Household
		}
		gk, ck := "", ""
		// Preisgarantie: six weeks before it ends, while that day is still ahead or recent (and the contract runs).
		if st := c.Status(today); c.GuaranteeUntil != nil && !dayOf(*c.GuaranteeUntil).Before(today) && st != StatusEnded &&
			st != StatusWithdrawn {
			gk = guaranteeKey(c)
			due := dayOf(*c.GuaranteeUntil).AddDate(0, 0, -guaranteeLead)
			title, notes := guaranteeText(locale, c)
			_, created, err := s.tasks.CreateTask(ctx, sc, tasksport.NewTask{Title: title, Notes: notes, Due: &due,
				SourceKind: SubjectContract, SourceID: c.ID, DedupeKey: gk, Visibility: c.Visibility})
			if err != nil {
				return n, err
			}
			if created {
				n++
			}
		}
		if p, why := ProjectSteps(c, prices[c.ID], readings[c.MeterID], mergeMonths(paid[c.ID]), today); why == "" && p.OverThreshold() &&
			c.Status(today) == StatusActive {
			ck = gapKey(c, p)
			title, notes := gapText(locale, c, p)
			_, created, err := s.tasks.CreateTask(ctx, sc, tasksport.NewTask{Title: title, Notes: notes,
				SourceKind: SubjectContract, SourceID: c.ID, DedupeKey: ck, Visibility: c.Visibility})
			if err != nil {
				return n, err
			}
			if created {
				n++
			}
		}
		if c.GuaranteeTaskKey != "" && c.GuaranteeTaskKey != gk {
			s.closeTask(ctx, sc, c.GuaranteeTaskKey)
		}
		if c.GapTaskKey != "" && c.GapTaskKey != ck {
			s.closeTask(ctx, sc, c.GapTaskKey)
		}
		if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `UPDATE utility_contracts SET guarantee_task_key = $2, gap_task_key = $3, checked_at = now()
				WHERE id = $1 AND owner_id = lh_user_id()`, c.ID, gk, ck)
			return err
		}); err != nil {
			return n, err
		}
	}
	k, err := s.syncSwitchTasks(ctx, sc, today)
	n += k
	if err != nil {
		return n, err
	}
	month := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC)
	prev := month.AddDate(0, -1, 0)
	if !remind {
		s.closeTask(ctx, sc, readingsMonthKey(month))
		s.closeTask(ctx, sc, readingsMonthKey(prev))
	} else if today.Day() <= readingsWindow {
		due := month
		vis := scope.Private
		if remindShared {
			vis = scope.Household
		}
		title, notes := readingsText(locale)
		_, created, err := s.tasks.CreateTask(ctx, sc, tasksport.NewTask{Title: title, Notes: notes, Due: &due,
			DedupeKey: readingsMonthKey(month), Visibility: vis})
		if err != nil {
			return n, err
		}
		if created {
			n++
			s.closeTask(ctx, sc, readingsMonthKey(prev))
		}
	}
	return n, nil
}

func money(d interface{ StringFixed(int32) string }) string { return d.StringFixed(2) }

func guaranteeText(locale string, c Contract) (string, string) {
	end := c.GuaranteeUntil.Format("02.01.2006")
	loc := i18n.Locale(locale)
	return texts.Message("preisgarantie_of_s_ends_s").Sprintf(c.Provider, end).Pick(loc),
		texts.Message("the_price_guarantee_usually_covers").Sprintf(end).Pick(loc)
}

func gapText(locale string, c Contract, p Projection) (string, string) {
	amt := money(p.Balance.Abs())
	sug := p.SuggestedAbschlag.StringFixed(0)
	loc := i18n.Locale(locale)
	if p.Balance.IsNegative() {
		return texts.Message("s_nachzahlung_of_about_s").Sprintf(c.Provider, amt).Pick(loc),
			texts.Message("from_the_meter_readings_nachzahlung").Sprintf(money(p.Cost), money(p.Abschlaege), sug).Pick(loc)
	}
	return texts.Message("s_guthaben_of_about_s").Sprintf(c.Provider, amt).Pick(loc),
		texts.Message("from_the_meter_readings_guthaben").Sprintf(money(p.Cost), money(p.Abschlaege), sug).Pick(loc)
}

func readingsText(locale string) (string, string) {
	loc := i18n.Locale(locale)
	return texts.Message("read_the_meters").Pick(loc), texts.Message("take_a_photo_of_each_meter").Pick(loc)
}
