package health

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// CheckResult says what one run did.
type CheckResult struct {
	ZusatzTask bool
	Proposed   int
	Dropped    int
	SubmitTask bool
	Paid       int
	Bonusheft  bool
}

// Check is one person's run (job health.check, in their scope): calendar proposals, the
// Zusatzbeitrag to-do, the bonus hand-in to-do, the payout match and the Bonusheft to-do. Idempotent:
// to-dos are created by dedupe key (a deleted one is never created again, §9.16).
func (s *Service) Check(ctx context.Context, sc scope.Scope) (CheckResult, error) {
	var res CheckResult
	today := s.today()
	var p Profile
	var locale string
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if p, err = getProfile(ctx, tx); err != nil {
			return err
		}
		locale, err = userLocale(ctx, tx)
		return err
	})
	if err != nil {
		return res, err
	}
	if res.Proposed, res.Dropped, err = s.proposeFromCalendar(ctx, sc, today); err != nil {
		return res, fmt.Errorf("calendar proposals: %w", err)
	}
	if p.WatchZusatz && s.kv != nil {
		if res.ZusatzTask, err = s.zusatzCheck(ctx, sc, today, locale); err != nil {
			return res, fmt.Errorf("zusatzbeitrag: %w", err)
		}
	}
	var entries []Entry
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		entries, err = listEntries(ctx, tx, jan1(today.Year()-2), jan1(today.Year()+1))
		return err
	}); err != nil {
		return res, err
	}
	if p.BonusProgramme {
		if res.Paid, err = s.payoutCheck(ctx, sc, p, entries, today); err != nil {
			return res, fmt.Errorf("bonus payout: %w", err)
		}
		if res.SubmitTask, err = s.submitCheck(ctx, sc, p, entries, today, locale); err != nil {
			return res, fmt.Errorf("bonus hand-in: %w", err)
		}
	}
	if p.Bonusheft {
		if res.Bonusheft, err = s.bonusheftCheck(ctx, sc, p, entries, today, locale); err != nil {
			return res, fmt.Errorf("bonusheft: %w", err)
		}
	}
	if res.Proposed > 0 || res.Dropped > 0 || res.Paid > 0 {
		err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			return s.publish(ctx, tx, sc, KindUpdated, SubjectPerson, sc.UserID, nil, "system")
		})
	}
	return res, err
}

// proposeFromCalendar proposes entries for past calendar events of this and last year that name a
// dentist, check-up, vaccination or screening, and drops proposals whose event is gone.
func (s *Service) proposeFromCalendar(ctx context.Context, sc scope.Scope, today time.Time) (proposed, dropped int, err error) {
	if s.calendar == nil {
		return 0, 0, nil
	}
	from, to := jan1(today.Year()-1), today.AddDate(0, 0, 1)
	evs, err := s.calendar.CalendarEvents(ctx, sc, from, to)
	if err != nil {
		return 0, 0, err
	}
	keep := []string{}
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		for _, e := range evs {
			day := civil(e.Day)
			if day.After(today) || day.Before(from) {
				continue
			}
			kind, ok := classify(e.Summary)
			if !ok {
				continue
			}
			ref := calendarRef(CalendarEvent{Ref: e.Ref, Day: day})
			keep = append(keep, ref)
			_, created, err := insertEntry(ctx, tx, sc, Entry{Kind: kind, DoneOn: day, Title: truncate(e.Summary, 200),
				Source: SourceCalendar, Status: StatusProposed}, ref)
			if err != nil {
				return err
			}
			if created {
				proposed++
			}
		}
		n, err := dropStaleProposals(ctx, tx, from, to, keep)
		dropped = int(n)
		return err
	})
	return proposed, dropped, err
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func (s *Service) zusatzCheck(ctx context.Context, sc scope.Scope, today time.Time, locale string) (bool, error) {
	cs, err := s.contributions(ctx, sc, today.Year()-1, today.Year())
	if err != nil {
		return false, err
	}
	key, title, notes, due, ok := zusatzTask(zusatzStatus(cs), today, locale)
	if !ok || s.tasks == nil {
		return false, nil
	}
	_, created, err := s.tasks.CreateTask(ctx, sc, tasksport.NewTask{Title: title, Notes: notes, Due: due, DedupeKey: key,
		Visibility: scope.Private})
	return created, err
}

// submitCheck: from 1 February until the deadline, a to-do to hand in last year's activities; closed
// once the person marks it handed in or the payout arrived.
func (s *Service) submitCheck(ctx context.Context, sc scope.Scope, p Profile, entries []Entry, today time.Time, locale string) (bool, error) {
	if s.tasks == nil {
		return false, nil
	}
	year := today.Year() - 1
	key := fmt.Sprintf("health.bonus_submit:%d", year)
	var y BonusYear
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		y, err = getYear(ctx, tx, year)
		return err
	}); err != nil {
		return false, err
	}
	if y.SubmittedOn != nil || y.PayoutAmount != nil {
		_, err := s.tasks.CloseTask(ctx, sc, key)
		return false, err
	}
	n := countYear(entries, year)
	deadline := p.deadline(year)
	if today.Month() < time.February || today.After(deadline) || n == 0 {
		return false, nil
	}
	title, notes := bonusSubmitText(p, year, n, locale)
	_, created, err := s.tasks.CreateTask(ctx, sc, tasksport.NewTask{Title: title, Notes: notes, Due: &deadline, DedupeKey: key,
		Visibility: scope.Private})
	return created, err
}

// payoutCheck matches the payouts of the last two programme years (not set by hand) from the person's
// own bookings and publishes health.bonus_paid for a new one.
func (s *Service) payoutCheck(ctx context.Context, sc scope.Scope, p Profile, entries []Entry, today time.Time) (int, error) {
	if s.bookings == nil || p.InsurerIBAN == "" && len(insurerWords(p.InsurerName)) == 0 {
		return 0, nil
	}
	// Not OwnOnly: that keeps the bookings on accounts the caller owns, so a payout to a joint account
	// the spouse owns would never be seen; insured.owns decides whose a booking is.
	bookings, err := s.bookings.Bookings(ctx, sc, finport.BookingFilter{Since: jan1(today.Year() - 1)})
	if err != nil {
		return 0, err
	}
	in := insured{userID: sc.UserID, memberNo: p.MemberNo}
	if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		in.givenName, err = userGivenName(ctx, tx)
		return err
	}); err != nil {
		return 0, err
	}
	paid := 0
	for _, year := range []int{today.Year() - 2, today.Year() - 1} {
		err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			y, err := getYear(ctx, tx, year)
			if err != nil || y.PayoutManual {
				return err
			}
			if y.SubmittedOn == nil && countYear(entries, year) == 0 && y.PayoutAmount == nil {
				return nil
			}
			found := matchPayout(bookings, p, in, year)
			amount, paidOn, ids := sumPayout(found)
			// A found payout is never taken back by a later run (bookings re-categorised or out of the
			// window): health.bonus_paid is published once per year, when the payout is first found.
			if len(found) == 0 || sameIDs(ids, y.PayoutTxIDs) {
				return nil
			}
			wasPaid := y.PayoutAmount != nil
			y.PayoutAmount, y.PaidOn, y.PayoutTxIDs = amount, paidOn, ids
			id, err := saveYear(ctx, tx, sc, y)
			if err != nil {
				return err
			}
			if !wasPaid && amount != nil {
				paid++
				return s.publish(ctx, tx, sc, KindBonusPaid, SubjectBonusYear, id, map[string]int{"year": year}, "system")
			}
			return nil
		})
		if err != nil {
			return paid, err
		}
	}
	return paid, nil
}

func sumPayout(bs []finport.Booking) (*decimal.Decimal, *time.Time, []uuid.UUID) {
	if len(bs) == 0 {
		return nil, nil, nil
	}
	sum := decimal.Zero
	var last time.Time
	ids := make([]uuid.UUID, 0, len(bs))
	for _, b := range bs {
		sum = sum.Add(b.Amount)
		if d := civil(b.BookingDate); d.After(last) {
			last = d
		}
		ids = append(ids, b.ID)
	}
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return compareUUID(a, b) })
	return &sum, &last, ids
}

func compareUUID(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) }

func sameIDs(a, b []uuid.UUID) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.SortFunc(a, compareUUID)
	slices.SortFunc(b, compareUUID)
	return slices.Equal(a, b)
}

// bonusheftCheck: from 1 October, a to-do when no dentist visit of the year is recorded; closed when
// one is.
func (s *Service) bonusheftCheck(ctx context.Context, sc scope.Scope, p Profile, entries []Entry, today time.Time, locale string) (bool, error) {
	if s.tasks == nil {
		return false, nil
	}
	year := today.Year()
	key := fmt.Sprintf("health.bonusheft:%d", year)
	// Done this year, or nothing says the person keeps a Bonusheft: no profile saved and no
	// dentist visit in the last two years (audit 2026-11: a reminder for members with no data).
	if hasDentist(entries, year) || !p.Saved && !hasDentist(entries, year-1) && !hasDentist(entries, year-2) {
		_, err := s.tasks.CloseTask(ctx, sc, key)
		return false, err
	}
	if today.Month() < time.October {
		return false, nil
	}
	title, notes := bonusheftText(year, locale)
	due := time.Date(year, 12, 31, 0, 0, 0, 0, time.UTC)
	_, created, err := s.tasks.CreateTask(ctx, sc, tasksport.NewTask{Title: title, Notes: notes, Due: &due, DedupeKey: key,
		Visibility: scope.Private})
	return created, err
}
