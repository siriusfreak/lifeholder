package payroll

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/internal/payroll/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SubjectSalary is the subject kind of a salary match row.
const SubjectSalary = "salary_match"

// KindSalaryChecked: a payslip's salary match changed (matched, differs, missing, ...), or an extra
// employer credit appeared or went. Subject = the match row.
const KindSalaryChecked = "payroll.salary_checked"

// salaryHistoryYears bounds how far back a run looks at payslips.
const salaryHistoryYears = 3

var _ port.Salary = (*Service)(nil)

// SalaryRun says what a matching run did.
type SalaryRun struct {
	Payslips int
	Matched  int
	Problems int // differs + missing
	Extra    int
	Changed  int
}

// SalaryAction is the owner's decision on a payslip's salary match.
type SalaryAction string

const (
	SalaryLink    SalaryAction = "link"    // this credit is the salary
	SalaryDismiss SalaryAction = "dismiss" // the difference (or the missing credit) is fine
	SalaryAuto    SalaryAction = "auto"    // forget the decision, let the matcher decide again
)

// RequestSalaryCheck queues a matching run for the caller.
func (s *Service) RequestSalaryCheck(ctx context.Context, sc scope.Scope) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		return queueSalaryMatch(ctx, s.jobs, tx, sc, nil)
	})
}

// MatchSalaries matches the caller's payslips to the salary credits they can see and stores the
// verdicts, the evidence links, the events and the «Зарплата не совпадает» to-dos.
func (s *Service) MatchSalaries(ctx context.Context, sc scope.Scope) (SalaryRun, error) {
	var run SalaryRun
	if s.bookings == nil {
		return run, nil
	}
	now := s.clock.Now()
	since := time.Date(now.Year()-salaryHistoryYears, 1, 1, 0, 0, 0, 0, time.UTC)
	var slips []Payslip
	var prev []storedMatch
	reserved := map[uuid.UUID]bool{}
	locale := "en"
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if slips, err = listOwnPayslipsSince(ctx, tx, since); err != nil {
			return err
		}
		if prev, err = ownMatches(ctx, tx); err != nil {
			return err
		}
		if reserved, err = othersSalaryCredits(ctx, tx); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT locale FROM users WHERE id = lh_user_id()`).Scan(&locale)
	})
	if err != nil || (len(slips) == 0 && len(prev) == 0) {
		return run, err
	}
	var bookings []finport.Booking
	if len(slips) > 0 {
		earliest := slips[0].Period
		for _, p := range slips {
			if p.Period.Before(earliest) {
				earliest = p.Period
			}
		}
		// A credit linked by hand may lie up to two months before its payslip's month (findCredit).
		if bookings, err = s.bookings.Bookings(ctx, sc, finport.BookingFilter{Since: earliest.AddDate(0, -2, 0)}); err != nil {
			return run, err
		}
	}
	bookingByID := make(map[uuid.UUID]finport.Booking, len(bookings))
	for _, b := range bookings {
		bookingByID[b.ID] = b
	}
	slipVis := map[uuid.UUID]scope.Visibility{}
	for _, p := range slips {
		slipVis[p.ID] = p.Visibility
	}
	prevBySlip := map[uuid.UUID]storedMatch{}
	prevExtra := map[uuid.UUID]storedMatch{}
	manual := map[uuid.UUID]uuid.UUID{}
	var refreshed []matchRow // the owner's decisions whose credit changed visibility or went away
	for _, m := range prev {
		if m.PayslipID == uuid.Nil {
			prevExtra[m.TransactionID] = m
			continue
		}
		prevBySlip[m.PayslipID] = m
		if !m.Manual {
			continue
		}
		vis, known := slipVis[m.PayslipID]
		if !known {
			continue // the payslip is gone (its row goes with it)
		}
		if row, keep := refreshManual(m, vis, bookingByID); keep {
			manual[m.PayslipID] = row.TransactionID
			if row.Visibility != m.Visibility || row.BookingShared != m.BookingShared || row.TransactionID != m.TransactionID {
				refreshed = append(refreshed, row)
			}
		}
		// A linked credit that is gone or hidden: the decision lapses and the matcher decides again.
	}
	results := matchSalaries(matchInput{Owner: sc.UserID, Slips: slips, Bookings: bookings, Manual: manual,
		Reserved: reserved, Now: now})
	run.Payslips = len(slips)

	rows := make([]matchRow, len(results))
	for i, r := range results {
		rows[i] = resultRow(r, slipVis[r.PayslipID])
	}
	// To-dos first: their keys are fixed per episode, so a run that fails after this repeats them
	// harmlessly, and the stored episode only moves on once its to-do exists.
	if err := s.salaryTasks(ctx, sc, results, rows, prevBySlip, locale); err != nil {
		return run, err
	}

	var repays []repayLink
	for _, r := range results {
		if r.Repaid == nil {
			continue
		}
		vis := scope.Private
		if slipVis[r.PayslipID] == scope.Household && r.Repaid.Shared {
			vis = scope.Household
		}
		repays = append(repays, repayLink{PayslipID: r.PayslipID, TransactionID: r.Repaid.ID, Visibility: vis,
			Confidence: r.RepaidConfidence})
	}

	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		// The paybacks first: a payslip whose payback link changed publishes its row below even when
		// the row itself did not change (finance's stories run categorises the debit by the link).
		repayChanged, err := syncRepayLinks(ctx, tx, sc, repays)
		if err != nil {
			return err
		}
		for _, row := range refreshed {
			id, err := upsertMatch(ctx, tx, sc, row)
			if err != nil {
				return err
			}
			run.Changed++
			if err := s.publishFrom(ctx, tx, KindSalaryChecked, SubjectSalary, id, sc, row.Visibility, "ingest"); err != nil {
				return err
			}
		}
		keptExtra := map[uuid.UUID]bool{}
		for i, r := range results {
			row := rows[i]
			old, had := prevBySlip[r.PayslipID]
			if r.PayslipID == uuid.Nil {
				keptExtra[row.TransactionID] = true
				old, had = prevExtra[row.TransactionID]
			}
			id, err := upsertMatch(ctx, tx, sc, row)
			if err != nil {
				return err
			}
			switch r.Status {
			case port.SalaryMatched:
				run.Matched++
			case port.SalaryDiffers, port.SalaryMissing:
				run.Problems++
			case port.SalaryExtra:
				run.Extra++
			}
			if had && old.Status == row.Status && old.TransactionID == row.TransactionID && old.Visibility == row.Visibility &&
				!old.Manual && !repayChanged[r.PayslipID] {
				continue
			}
			run.Changed++
			if err := s.publishFrom(ctx, tx, KindSalaryChecked, SubjectSalary, id, sc, row.Visibility, "ingest"); err != nil {
				return err
			}
		}
		for txID, m := range prevExtra {
			if keptExtra[txID] {
				continue
			}
			if err := deleteMatch(ctx, tx, m.ID); err != nil {
				return err
			}
			run.Changed++
			if err := s.publishFrom(ctx, tx, KindSalaryChecked, SubjectSalary, m.ID, sc, m.Visibility, "ingest"); err != nil {
				return err
			}
		}
		return syncSalaryLinks(ctx, tx, sc)
	})
	return run, err
}

// refreshManual re-checks a decision the owner made by hand against the bookings the owner sees
// now: the decision stays, but a match is household only while the payslip and the credit are both
// shared (a link with a private end is private, §9.11), so a credit moved to a private account (or
// gone) cannot keep a household row. keep=false: the linked credit is gone or no longer visible and
// the decision lapses; a dismissal stays, without the credit.
func refreshManual(m storedMatch, slipVis scope.Visibility, bookings map[uuid.UUID]finport.Booking) (matchRow, bool) {
	row := m.row()
	if m.TransactionID == uuid.Nil {
		row.Visibility = scope.Private
		return row, true
	}
	b, ok := bookings[m.TransactionID]
	if !ok || !b.Amount.IsPositive() {
		if m.Status != port.SalaryDismissed {
			return matchRow{}, false
		}
		row.TransactionID, row.BookingShared, row.Received, row.BookingDate, row.Visibility = uuid.Nil, false, nil, nil,
			scope.Private
		return row, true
	}
	row.BookingShared = b.Shared
	row.Visibility = scope.Private
	if slipVis == scope.Household && b.Shared {
		row.Visibility = scope.Household
	}
	return row, true
}

// resultRow turns a verdict into the row to store. A row is household only when the payslip and the
// booking are both shared; without a booking (missing, pending, ...) it is an inference over every
// account the owner sees and stays private, like every extra credit.
func resultRow(r salaryResult, slipVis scope.Visibility) matchRow {
	row := matchRow{PayslipID: r.PayslipID, Status: r.Status, Employer: r.Employer, Expected: r.Expected,
		Confidence: r.Confidence, Bonus: r.Bonus, Visibility: scope.Private}
	if b := r.Booking; b != nil {
		amount, date := b.Amount, day(b.BookingDate)
		row.TransactionID, row.BookingShared, row.Received, row.BookingDate = b.ID, b.Shared, &amount, &date
		if r.PayslipID != uuid.Nil && slipVis == scope.Household && b.Shared {
			row.Visibility = scope.Household
		}
	}
	return row
}

// salaryTaskKey is the dedupe key of a payslip's «Зарплата не совпадает» to-do for one episode of
// trouble: a payslip that is fine again and later goes wrong again (or turns from missing into
// differs) gets a new to-do, while a run repeating the same episode never duplicates one.
func salaryTaskKey(payslipID uuid.UUID, seq int) string {
	return fmt.Sprintf("payroll.salary:%s:%d", payslipID, seq)
}

// salaryTaskSig names what a to-do is about: the status and the credit it quotes.
func salaryTaskSig(r salaryResult) string {
	if r.Booking == nil {
		return r.Status
	}
	return r.Status + ":" + r.Booking.ID.String()
}

// salaryTasks opens a to-do for every payslip whose salary differs or is missing and closes the
// to-do of one that is now fine (or whose problem changed: a new one says what is wrong now). It
// sets the rows' task episode, which the caller stores.
func (s *Service) salaryTasks(ctx context.Context, sc scope.Scope, results []salaryResult, rows []matchRow,
	prev map[uuid.UUID]storedMatch, locale string) error {
	for i, r := range results {
		if r.PayslipID == uuid.Nil {
			continue
		}
		old := prev[r.PayslipID]
		rows[i].TaskSeq, rows[i].TaskSig = old.TaskSeq, old.TaskSig
		problem := r.Status == port.SalaryDiffers || r.Status == port.SalaryMissing
		sig := ""
		if problem {
			sig = salaryTaskSig(r)
		}
		if sig == old.TaskSig {
			continue // the same episode: its to-do exists (or the owner already dealt with it)
		}
		if s.tasks == nil {
			continue
		}
		if old.TaskSig != "" {
			if err := s.closeSalaryTask(ctx, sc, salaryTaskKey(r.PayslipID, old.TaskSeq)); err != nil {
				return err
			}
		}
		rows[i].TaskSig = sig
		if !problem {
			continue
		}
		rows[i].TaskSeq = old.TaskSeq + 1
		title, notes := salaryTaskText(r, locale)
		if _, _, err := s.tasks.CreateTask(ctx, sc, tasksport.NewTask{Title: title, Notes: notes, SourceKind: SubjectPayslip,
			SourceID: r.PayslipID, DedupeKey: salaryTaskKey(r.PayslipID, rows[i].TaskSeq), Visibility: scope.Private}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) closeSalaryTask(ctx context.Context, sc scope.Scope, key string) error {
	closer, ok := s.tasks.(tasksport.Closer)
	if !ok {
		return nil
	}
	_, err := closer.CloseTask(ctx, sc, key)
	return err
}

var ruMonths = [...]string{"январь", "февраль", "март", "апрель", "май", "июнь", "июль", "август", "сентябрь", "октябрь",
	"ноябрь", "декабрь"}

// salaryTaskText is the to-do in the owner's locale (§9.8).
func salaryTaskText(r salaryResult, locale string) (string, string) {
	employer := r.Employer
	expected := ""
	if r.Expected != nil {
		expected = eur(*r.Expected, locale)
	}
	to := r.Due
	if locale != "ru" {
		if employer == "" {
			employer = "employer"
		}
		title := fmt.Sprintf("Salary does not match: %s, %s", employer, r.Period.Format("January 2006"))
		if r.Status == port.SalaryMissing {
			return title, fmt.Sprintf("The payslip says %s is paid out, but no credit from the employer arrived by %s. "+
				"Check the account or ask payroll.", expected, to.AddDate(0, 0, -1).Format("2 Jan 2006"))
		}
		return title, fmt.Sprintf("The payslip says %s is paid out; %s arrived on %s. Compare the Auszahlungsbetrag "+
			"with the credit, or mark it as fine on the payslip.", expected, eur(r.Booking.Amount, locale),
			r.Booking.BookingDate.Format("2 Jan 2006"))
	}
	if employer == "" {
		employer = "работодатель"
	}
	title := fmt.Sprintf("Зарплата не совпадает: %s, %s %d", employer, ruMonths[r.Period.Month()-1], r.Period.Year())
	if r.Status == port.SalaryMissing {
		return title, fmt.Sprintf("По расчётному листу к выплате %s, но поступления от работодателя до %s нет. "+
			"Проверьте счёт или спросите бухгалтерию.", expected, to.AddDate(0, 0, -1).Format("02.01.2006"))
	}
	return title, fmt.Sprintf("По расчётному листу к выплате %s, на счёт пришло %s (%s). Сверьте Auszahlungsbetrag "+
		"с поступлением или отметьте в расчётном листе, что всё верно.", expected, eur(r.Booking.Amount, locale),
		r.Booking.BookingDate.Format("02.01.2006"))
}

// eur formats an amount for a to-do: 1.234,56 € (ru, German style) or €1,234.56 (en).
func eur(d decimal.Decimal, locale string) string {
	s := d.StringFixed(2)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	intPart, frac, _ := strings.Cut(s, ".")
	sep, dot := ".", ","
	if locale != "ru" {
		sep, dot = ",", "."
	}
	var b strings.Builder
	for i, r := range intPart {
		if i > 0 && (len(intPart)-i)%3 == 0 {
			b.WriteString(sep)
		}
		b.WriteRune(r)
	}
	out := b.String() + dot + frac
	if locale != "ru" {
		out = "€" + out
	} else {
		out += " €"
	}
	if neg {
		out = "-" + out
	}
	return out
}

// SetSalary records the owner's decision on one of their payslips and runs the matcher again.
func (s *Service) SetSalary(ctx context.Context, sc scope.Scope, payslipID uuid.UUID, action SalaryAction,
	transactionID uuid.UUID) error {
	var slip Payslip
	var prev []storedMatch
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if slip, err = ownPayslip(ctx, tx, payslipID); err != nil {
			return err
		}
		prev, err = ownMatches(ctx, tx)
		return err
	})
	if err != nil {
		return err
	}
	var old storedMatch
	for _, m := range prev {
		if m.PayslipID == payslipID {
			old = m
		}
	}
	var row *matchRow
	switch action {
	case SalaryLink:
		if s.bookings == nil || transactionID == uuid.Nil {
			return fmt.Errorf("%w: transaction", ErrInvalid)
		}
		b, err := s.findCredit(ctx, sc, transactionID, slip.Period)
		if err != nil {
			return err
		}
		r := salaryResult{PayslipID: slip.ID, Employer: slip.Employer, Period: slip.Period, Expected: slip.Payout,
			Booking: &b, Confidence: 1, Status: port.SalaryDiffers, Bonus: slip.OneOff != nil && slip.OneOff.IsPositive()}
		if positive(slip.Payout) && b.Amount.Sub(*slip.Payout).Abs().LessThanOrEqual(near) {
			r.Status = port.SalaryMatched
		}
		rr := resultRow(r, slip.Visibility)
		rr.Manual = true
		row = &rr
	case SalaryDismiss:
		rr := matchRow{PayslipID: slip.ID, Status: port.SalaryDismissed, Manual: true, Employer: slip.Employer,
			Expected: slip.Payout, Visibility: scope.Private}
		if old.TransactionID != uuid.Nil && s.bookings != nil {
			if b, err := s.findCredit(ctx, sc, old.TransactionID, slip.Period); err == nil {
				r := resultRow(salaryResult{PayslipID: slip.ID, Booking: &b}, slip.Visibility)
				rr.TransactionID, rr.BookingShared, rr.Received, rr.BookingDate, rr.Visibility, rr.Confidence =
					r.TransactionID, r.BookingShared, r.Received, r.BookingDate, r.Visibility, 1
			}
		}
		row = &rr
	case SalaryAuto:
	default:
		return fmt.Errorf("%w: action", ErrInvalid)
	}
	if row != nil {
		// The owner settled it: the episode's to-do closes, and a later problem (after «auto») opens
		// a new one.
		row.TaskSeq = old.TaskSeq
		if old.TaskSig != "" {
			if err := s.closeSalaryTask(ctx, sc, salaryTaskKey(payslipID, old.TaskSeq)); err != nil {
				return err
			}
		}
	}
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if row == nil {
			if old.ID == uuid.Nil {
				return nil
			}
			_, err := tx.Exec(ctx, `UPDATE payslip_salary_matches SET manual = false WHERE id = $1 AND owner_id = lh_user_id()`, old.ID)
			return err
		}
		id, err := upsertMatch(ctx, tx, sc, *row)
		if err != nil {
			return err
		}
		if err := syncSalaryLinks(ctx, tx, sc); err != nil {
			return err
		}
		return s.publishFrom(ctx, tx, KindSalaryChecked, SubjectSalary, id, sc, row.Visibility, "user")
	})
	if err != nil {
		return err
	}
	_, err = s.MatchSalaries(ctx, sc)
	return err
}

// findCredit returns a credit the caller can see, booked around the payslip's month.
func (s *Service) findCredit(ctx context.Context, sc scope.Scope, id uuid.UUID, period time.Time) (finport.Booking, error) {
	bs, err := s.bookings.Bookings(ctx, sc, finport.BookingFilter{Since: period.AddDate(0, -2, 0)})
	if err != nil {
		return finport.Booking{}, err
	}
	for _, b := range bs {
		if b.ID == id {
			if !b.Amount.IsPositive() {
				return finport.Booking{}, fmt.Errorf("%w: not a credit", ErrInvalid)
			}
			return b, nil
		}
	}
	return finport.Booking{}, ErrNotFound
}

// SalaryMatches implements port.Salary.
func (s *Service) SalaryMatches(ctx context.Context, sc scope.Scope, year int) ([]port.SalaryMatch, error) {
	if year < 2000 || year > 2100 {
		return nil, fmt.Errorf("%w: year", ErrInvalid)
	}
	var vs []matchView
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		vs, err = listMatches(ctx, tx, year)
		return err
	})
	return views(vs), err
}

// SalaryForTransactions implements port.Salary.
func (s *Service) SalaryForTransactions(ctx context.Context, sc scope.Scope, ids []uuid.UUID) ([]port.SalaryMatch, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if len(ids) > 500 {
		return nil, fmt.Errorf("%w: too many transactions", ErrInvalid)
	}
	var vs []matchView
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		vs, err = matchesForTransactions(ctx, tx, ids)
		return err
	})
	return views(vs), err
}

func views(vs []matchView) []port.SalaryMatch {
	out := make([]port.SalaryMatch, len(vs))
	for i, v := range vs {
		out[i] = v.SalaryMatch
	}
	return out
}

// queueSalaryMatch queues the member's matching run (see subscriptions' queueDetect for the rerun slot).
func queueSalaryMatch(ctx context.Context, ins Inserter, tx pgx.Tx, sc scope.Scope, at *time.Time) error {
	opts := SalaryArgs{}.InsertOpts()
	if at != nil {
		opts.ScheduledAt = *at
	}
	res, err := ins.InsertTx(ctx, tx, SalaryArgs{ScopedArgs: jobs.Scoped(sc)}, &opts)
	if err != nil || !runningDuplicate(res) {
		return err
	}
	_, err = ins.InsertTx(ctx, tx, SalaryArgs{ScopedArgs: jobs.Scoped(sc), Rerun: true}, &opts)
	return err
}
