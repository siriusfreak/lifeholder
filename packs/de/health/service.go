package health

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/shopspring/decimal"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	payport "github.com/siriusfreak/lifeholder/internal/payroll/port"
	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// DB runs work in the caller's scope.
type DB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
}

// ModuleDB adds the system path for the daily fan-out.
type ModuleDB interface {
	DB
	AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error
}

// Inserter enqueues a job inside a transaction.
type Inserter interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// JobClient enqueues single jobs and fan-out batches.
type JobClient interface {
	Inserter
	InsertManyTx(ctx context.Context, tx pgx.Tx, params []river.InsertManyParams) ([]*rivertype.JobInsertResult, error)
}

// CalendarSource lists the caller's own calendar events of [from, to) (server adapts calendar).
type CalendarSource interface {
	CalendarEvents(ctx context.Context, s scope.Scope, from, to time.Time) ([]CalendarEvent, error)
}

// Tasks creates and closes the module's to-dos (tasks/port).
type Tasks interface {
	tasksport.Creator
	tasksport.Closer
}

// Event kinds and subjects.
const (
	KindBonusPaid = "health.bonus_paid"
	KindUpdated   = "health.updated"

	SubjectBonusYear = "health_bonus_year"
	SubjectPerson    = "health_person"
)

// KindSpecs declares the module's events (all private).
func KindSpecs() []events.KindSpec {
	return []events.KindSpec{
		{Kind: KindBonusPaid, SubjectKind: SubjectBonusYear,
			Description: "the Krankenkasse paid the bonus programme of a year (private; payload year)"},
		{Kind: KindUpdated, SubjectKind: SubjectPerson,
			Description: "the person's Krankenkasse data changed (private; subject is the person)"},
	}
}

// Errors.
var (
	ErrNotFound = errors.New("health: not found")
	ErrInvalid  = errors.New("health: invalid input")
)

// Service holds the use cases.
type Service struct {
	db        ModuleDB
	publisher events.Publisher
	jobs      JobClient
	kv        payport.KVContributions
	calendar  CalendarSource
	bookings  finport.Bookings
	tasks     Tasks
	clock     clock.Clock
	loc       *time.Location
	logger    *slog.Logger
}

// today is the household day as a UTC date.
func (s *Service) today() time.Time { return civil(s.clock.Now().In(s.loc)) }

func (s *Service) publish(ctx context.Context, tx pgx.Tx, sc scope.Scope, kind, subject string, id uuid.UUID, payload any, origin string) error {
	var raw json.RawMessage
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		raw = b
	}
	return s.publisher.Publish(ctx, tx, events.Event{Kind: kind, SubjectKind: subject, SubjectID: id, OwnerID: sc.UserID,
		HouseholdID: sc.HouseholdID, Visibility: scope.Private, Payload: raw, Origin: origin})
}

// Overview is everything the page shows for one year.
type Overview struct {
	Year    int
	Profile Profile
	Zusatz  ZusatzStatus
	// Entries are the year's bonus activities; Bonus the year's hand-in and payout state.
	Entries []Entry
	Bonus   BonusYear
	// Deadline is the year's hand-in deadline (in the following year).
	Deadline time.Time
	// DentistOn is the year's first recorded dentist visit (nil: none).
	DentistOn *time.Time
	Params    []YearParams
}

// Overview reads the year's state in the caller's scope.
func (s *Service) Overview(ctx context.Context, sc scope.Scope, year int) (Overview, error) {
	if year < 2000 || year > 2100 {
		return Overview{}, fmt.Errorf("%w: year", ErrInvalid)
	}
	out := Overview{Year: year, Params: yearParams}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if out.Profile, err = getProfile(ctx, tx); err != nil {
			return err
		}
		if out.Entries, err = listEntries(ctx, tx, jan1(year), jan1(year+1)); err != nil {
			return err
		}
		out.Bonus, err = getYear(ctx, tx, year)
		return err
	})
	if err != nil {
		return Overview{}, err
	}
	out.Deadline = out.Profile.deadline(year)
	for _, e := range out.Entries {
		if e.counts() && e.Kind == KindDentist {
			d := e.DoneOn
			out.DentistOn = &d
			break
		}
	}
	if s.kv != nil {
		cs, err := s.contributions(ctx, sc, year-1, year)
		if err != nil {
			return Overview{}, err
		}
		out.Zusatz = zusatzStatus(cs)
	}
	return out, nil
}

func (s *Service) contributions(ctx context.Context, sc scope.Scope, years ...int) ([]payport.KVContribution, error) {
	var out []payport.KVContribution
	for _, y := range years {
		cs, err := s.kv.KVContributions(ctx, sc, y)
		if err != nil {
			return nil, err
		}
		out = append(out, cs...)
	}
	return out, nil
}

func jan1(y int) time.Time { return time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC) }

// SaveProfile stores the person's settings and queues a check.
func (s *Service) SaveProfile(ctx context.Context, sc scope.Scope, p Profile) (Profile, error) {
	p.InsurerName = strings.TrimSpace(p.InsurerName)
	p.InsurerIBAN = normIBAN(p.InsurerIBAN)
	p.MemberNo = compact(p.MemberNo)
	if utf8.RuneCountInString(p.InsurerName) > 120 || p.BonusDeadlineMonth < 1 || p.BonusDeadlineMonth > 12 ||
		p.BonusDeadlineDay < 1 || p.BonusDeadlineDay > 31 || !validIBAN(p.InsurerIBAN) ||
		!memberNoRe.MatchString(p.MemberNo) {
		return Profile{}, fmt.Errorf("%w: profile", ErrInvalid)
	}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := saveProfile(ctx, tx, sc, p); err != nil {
			return err
		}
		if err := s.publish(ctx, tx, sc, KindUpdated, SubjectPerson, sc.UserID, nil, "user"); err != nil {
			return err
		}
		return queueCheck(ctx, s.jobs, tx, sc, nil)
	})
	p.Saved = true
	return p, err
}

// memberNoRe is the unchanging part of the Krankenversichertennummer (or empty).
var memberNoRe = regexp.MustCompile(`^([A-Z][0-9]{9})?$`)

func validIBAN(s string) bool {
	if s == "" {
		return true
	}
	if len(s) < 15 || len(s) > 34 {
		return false
	}
	for i, r := range s {
		if i < 2 && (r < 'A' || r > 'Z') || i >= 2 && !(r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

// EntryInput is a manual entry or an edit.
type EntryInput struct {
	Kind   Kind
	DoneOn time.Time
	Title  string
}

func (in EntryInput) validate(today time.Time) error {
	if !in.Kind.Valid() || in.DoneOn.IsZero() || in.DoneOn.Year() < 2000 || in.DoneOn.After(today.AddDate(1, 0, 0)) ||
		utf8.RuneCountInString(in.Title) > 200 {
		return fmt.Errorf("%w: entry", ErrInvalid)
	}
	return nil
}

// AddEntry records an activity by hand.
func (s *Service) AddEntry(ctx context.Context, sc scope.Scope, in EntryInput) (Entry, error) {
	in.Title = strings.TrimSpace(in.Title)
	in.DoneOn = civil(in.DoneOn)
	if err := in.validate(s.today()); err != nil {
		return Entry{}, err
	}
	var out Entry
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		if out, _, err = insertEntry(ctx, tx, sc, Entry{Kind: in.Kind, DoneOn: in.DoneOn, Title: in.Title, Source: SourceManual,
			Status: StatusConfirmed}, ""); err != nil {
			return err
		}
		return s.changed(ctx, tx, sc)
	})
	return out, err
}

// EntryPatch changes an entry; nil fields stay.
type EntryPatch struct {
	Kind   *Kind
	DoneOn *time.Time
	Title  *string
	Status *string
}

// UpdateEntry edits an entry or confirms / dismisses a proposal.
func (s *Service) UpdateEntry(ctx context.Context, sc scope.Scope, id uuid.UUID, p EntryPatch) (Entry, error) {
	var out Entry
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		e, err := getEntry(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if p.Kind != nil {
			e.Kind = *p.Kind
		}
		if p.DoneOn != nil {
			e.DoneOn = civil(*p.DoneOn)
		}
		if p.Title != nil {
			e.Title = strings.TrimSpace(*p.Title)
		}
		if p.Status != nil {
			if *p.Status != StatusConfirmed && *p.Status != StatusDismissed && *p.Status != StatusProposed {
				return fmt.Errorf("%w: status", ErrInvalid)
			}
			e.Status = *p.Status
		}
		if err := (EntryInput{Kind: e.Kind, DoneOn: e.DoneOn, Title: e.Title}).validate(s.today()); err != nil {
			return err
		}
		if err := updateEntry(ctx, tx, e); err != nil {
			return err
		}
		out = e
		return s.changed(ctx, tx, sc)
	})
	return out, err
}

// DeleteEntry removes a manual entry; a calendar entry is dismissed instead (it would be proposed
// again otherwise).
func (s *Service) DeleteEntry(ctx context.Context, sc scope.Scope, id uuid.UUID) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		e, err := getEntry(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if e.Source == SourceCalendar {
			e.Status = StatusDismissed
			err = updateEntry(ctx, tx, e)
		} else {
			err = deleteEntry(ctx, tx, id)
		}
		if err != nil {
			return err
		}
		return s.changed(ctx, tx, sc)
	})
}

// YearInput is the person's hand-in date and, optionally, the payout they enter by hand
// (ManualPayout: Amount and PaidOn replace what the matcher found; both nil clears a manual payout).
type YearInput struct {
	SubmittedOn  *time.Time
	ManualPayout bool
	Amount       *decimal.Decimal
	PaidOn       *time.Time
}

// SaveYear records the hand-in or a manual payout of a programme year.
func (s *Service) SaveYear(ctx context.Context, sc scope.Scope, year int, in YearInput) (BonusYear, error) {
	if year < 2000 || year > 2100 || in.ManualPayout && (in.Amount == nil) != (in.PaidOn == nil) ||
		in.Amount != nil && (!in.Amount.IsPositive() || in.Amount.GreaterThan(decimal.NewFromInt(100000))) {
		return BonusYear{}, fmt.Errorf("%w: year", ErrInvalid)
	}
	var out BonusYear
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		y, err := getYear(ctx, tx, year)
		if err != nil {
			return err
		}
		y.SubmittedOn = civilPtr(in.SubmittedOn)
		paidBefore := y.PayoutAmount != nil
		if in.ManualPayout {
			y.PayoutAmount, y.PaidOn, y.PayoutTxIDs = in.Amount, civilPtr(in.PaidOn), nil
			y.PayoutManual = in.Amount != nil
		}
		id, err := saveYear(ctx, tx, sc, y)
		if err != nil {
			return err
		}
		if !paidBefore && y.PayoutAmount != nil {
			if err := s.publish(ctx, tx, sc, KindBonusPaid, SubjectBonusYear, id, map[string]int{"year": year}, "user"); err != nil {
				return err
			}
		}
		out = y
		return s.changed(ctx, tx, sc)
	})
	return out, err
}

// changed publishes health.updated and queues the person's check (to-dos follow the change).
func (s *Service) changed(ctx context.Context, tx pgx.Tx, sc scope.Scope) error {
	if err := s.publish(ctx, tx, sc, KindUpdated, SubjectPerson, sc.UserID, nil, "user"); err != nil {
		return err
	}
	return queueCheck(ctx, s.jobs, tx, sc, nil)
}

// RequestCheck queues the person's check («check now»).
func (s *Service) RequestCheck(ctx context.Context, sc scope.Scope) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error { return queueCheck(ctx, s.jobs, tx, sc, nil) })
}
