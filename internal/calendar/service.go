package calendar

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/internal/calendar/port"
	"github.com/siriusfreak/lifeholder/sdk/clock"
	"github.com/siriusfreak/lifeholder/sdk/events"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/vocab"
)

// DB is the part of db.DB the use cases need: scoped transactions only.
type DB interface {
	InScope(ctx context.Context, s scope.Scope, fn func(pgx.Tx) error) error
}

// Inserter enqueues jobs inside a transaction (River client or jobs.Deferred).
type Inserter interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// Event kinds this module publishes.
const (
	KindSettingsUpdated = "calendar.settings_updated"
	KindSynced          = "calendar.synced"
	KindWorkdayUpdated  = "calendar.workday_updated"
)

// KindSpecs declares the kinds for the event catalog.
func KindSpecs() []events.KindSpec {
	return []events.KindSpec{
		{Kind: KindSettingsUpdated, SubjectKind: SettingsSubjectKind, Description: "calendar settings or sync state changed"},
		{Kind: KindSynced, SubjectKind: SettingsSubjectKind, Description: "calendar events changed after a sync"},
		{Kind: KindWorkdayUpdated, SubjectKind: WorkdaySubjectKind, Description: "the person corrected how a day is classified"},
		{Kind: KindWorkdaysImported, SubjectKind: SourcesSubjectKind, Description: "imported mail or HiBob evidence changed the classified days"},
	}
}

// Service holds the calendar use cases.
type Service struct {
	db        DB
	publisher events.Publisher
	jobs      Inserter
	tokens    TokenProvider
	clients   ClientFactory
	clock     clock.Clock
	logger    *slog.Logger
	evidence  EvidenceDeps
	// sessionLimiter bounds the pasted-session time-off syncs per person (timeoff_session.go).
	sessionLimiter sessionLimiter
	// counters are the caller's payslip vacation counters (list_workdays, §9.80); nil = none.
	counters VacationCounters
	// vocab checks the sources and origins a write stores (ADR 0002 §3; Module.UseVocabulary).
	vocab *vocab.Holder
}

var _ port.Workdays = (*Service)(nil)

// NewService builds the service.
func NewService(db DB, pub events.Publisher, ins Inserter, tokens TokenProvider, clients ClientFactory, c clock.Clock, logger *slog.Logger) *Service {
	return &Service{db: db, publisher: pub, jobs: ins, tokens: tokens, clients: clients, clock: c, logger: logger,
		vocab: newVocab()}
}

func (s *Service) connection(ctx context.Context, sc scope.Scope) (Connection, error) {
	_, err := s.tokens.TokenSource(ctx, sc)
	switch {
	case err == nil:
		return ConnectionConnected, nil
	case errors.Is(err, ErrNeedsReauth):
		return ConnectionNeedsReauth, nil
	case errors.Is(err, ErrNotConnected):
		return ConnectionNotConnected, nil
	}
	return "", err
}

// Settings returns the caller's settings, or defaults when never saved.
func (s *Service) Settings(ctx context.Context, sc scope.Scope) (Settings, error) {
	conn, err := s.connection(ctx, sc)
	if err != nil {
		return Settings{}, err
	}
	out := Settings{OfficeDays: []time.Weekday{}, Status: StatusPending, Connection: conn}
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		r, err := getSettings(ctx, tx, false)
		if errors.Is(err, ErrNotConfigured) {
			return nil
		}
		if err == nil {
			out = toSettings(r, conn)
		}
		return err
	})
	return out, err
}

func toSettings(r settingsRow, conn Connection) Settings {
	out := Settings{Configured: true, Enabled: r.Enabled, OfficeDays: r.OfficeDays, CommuteKm: r.CommuteKm,
		OfficeAddress: r.OfficeAddress, NoOtherWorkplace: r.NoOtherWorkplace, Status: r.Status,
		LastSyncAt: r.LastSyncAt, LifeholderCalendar: r.LifeholderCalendar != nil, Connection: conn}
	if r.LastError != nil {
		out.LastError = *r.LastError
	}
	return out
}

// MaxOfficeAddress bounds the office address.
const MaxOfficeAddress = 300

// MaxCommuteKm bounds the one-way distance.
var MaxCommuteKm = decimal.NewFromInt(1000)

// SaveSettings stores the caller's settings and queues a sync when on and connected.
func (s *Service) SaveSettings(ctx context.Context, sc scope.Scope, in SettingsInput) (Settings, error) {
	if in.CommuteKm.IsNegative() || in.CommuteKm.GreaterThan(MaxCommuteKm) {
		return Settings{}, fmt.Errorf("%w: commute distance", ErrInvalid)
	}
	in.CommuteKm = in.CommuteKm.Round(1)
	in.OfficeAddress = strings.Join(strings.Fields(in.OfficeAddress), " ")
	if len([]rune(in.OfficeAddress)) > MaxOfficeAddress {
		return Settings{}, fmt.Errorf("%w: office address", ErrInvalid)
	}
	if !ValidOfficeAddress(in.OfficeAddress) {
		return Settings{}, fmt.Errorf("%w: office address needs a street and house number", ErrInvalid)
	}
	days := slices.Clone(in.OfficeDays)
	for _, d := range days {
		if d < time.Sunday || d > time.Saturday {
			return Settings{}, fmt.Errorf("%w: weekday", ErrInvalid)
		}
	}
	// Monday first, as the week is shown.
	slices.SortFunc(days, func(a, b time.Weekday) int { return int((a+6)%7) - int((b+6)%7) })
	in.OfficeDays = slices.Compact(days)
	conn, err := s.connection(ctx, sc)
	if err != nil {
		return Settings{}, err
	}
	var out Settings
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		r, err := upsertSettings(ctx, tx, sc, in)
		if err != nil {
			return err
		}
		out = toSettings(r, conn)
		// Office days and address change how every day reads: rewrite the log.
		if err := s.fillLog(ctx, tx, sc, true); err != nil {
			return err
		}
		if err := s.publishSettings(ctx, tx, r, KindSettingsUpdated, "user"); err != nil {
			return err
		}
		if r.Enabled && conn == ConnectionConnected {
			_, err = s.jobs.InsertTx(ctx, tx, SyncArgs{ScopedArgs: jobs.Scoped(sc)}, nil)
		}
		return err
	})
	return out, err
}

// RequestSync queues a sync now.
func (s *Service) RequestSync(ctx context.Context, sc scope.Scope) error {
	return s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		r, err := getSettings(ctx, tx, false)
		if err != nil {
			return err
		}
		if !r.Enabled {
			return fmt.Errorf("%w: calendar sync is switched off", ErrInvalid)
		}
		_, err = s.jobs.InsertTx(ctx, tx, SyncArgs{ScopedArgs: jobs.Scoped(sc)}, nil)
		return err
	})
}

// SyncResult reports one sync.
type SyncResult struct {
	Changed int
	Status  Status
	Full    bool
}

// window is the range of days whose events are kept: two full years back (tax returns are filed
// late) and a bit more than a year ahead.
func (s *Service) window() (time.Time, time.Time) {
	today := DayOf(s.clock.Now())
	return Date(today.Year()-2, time.January, 1), today.AddDate(0, 0, 400)
}

// Sync reads the primary calendar's changes since the stored sync token (or everything on the first
// run or after the token expired) into calendar_events.
func (s *Service) Sync(ctx context.Context, sc scope.Scope) (SyncResult, error) {
	var r settingsRow
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		r, err = getSettings(ctx, tx, false)
		return err
	})
	if err != nil || !r.Enabled {
		return SyncResult{}, err
	}
	ts, err := s.tokens.TokenSource(ctx, sc)
	if err != nil {
		return s.finishWith(ctx, sc, r, err)
	}
	client, err := s.clients.Client(ctx, ts)
	if err != nil {
		return SyncResult{}, err
	}
	token := ""
	if r.SyncToken != nil {
		token = *r.SyncToken
	}
	res, next, err := s.readChanges(ctx, sc, client, r, token)
	if errors.Is(err, ErrSyncTokenExpired) {
		s.logger.InfoContext(ctx, "calendar: sync token expired, full sync", "settings_id", r.ID)
		if err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			if err := clearSyncToken(ctx, tx, r.ID); err != nil {
				return err
			}
			return deleteAllEvents(ctx, tx, PrimaryCalendar)
		}); err == nil {
			res, next, err = s.readChanges(ctx, sc, client, r, "")
		}
	}
	if err != nil {
		return s.finishWith(ctx, sc, r, err)
	}
	res.Status = StatusOK
	err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := storeSyncResult(ctx, tx, r.ID, &next, StatusOK, nil, s.clock.Now()); err != nil {
			return err
		}
		if err := s.fillLog(ctx, tx, sc, res.Changed > 0 || res.Full); err != nil {
			return err
		}
		switch {
		case res.Changed > 0:
			return s.publishSettings(ctx, tx, r, KindSynced, "ingest")
		case r.Status != StatusOK:
			return s.publishSettings(ctx, tx, r, KindSettingsUpdated, "ingest")
		}
		return nil
	})
	return res, err
}

// readChanges pages through the event list; each page is stored in its own transaction, the new
// sync token only after the last page (an interrupted sync repeats, which upserts are fine with).
func (s *Service) readChanges(ctx context.Context, sc scope.Scope, c Client, r settingsRow, token string) (SyncResult, string, error) {
	res := SyncResult{Full: token == ""}
	from, to := s.window()
	page := ""
	for range 10_000 {
		p, err := c.Events(ctx, PrimaryCalendar, token, page)
		if err != nil {
			return SyncResult{}, "", err
		}
		err = s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			for _, e := range p.Events {
				var err error
				if e.Status == "cancelled" || e.EndDate.Compare(from) <= 0 || !e.StartDate.Before(to) {
					err = deleteEvent(ctx, tx, PrimaryCalendar, e.ID)
				} else {
					err = upsertEvent(ctx, tx, r, PrimaryCalendar, e)
				}
				if err != nil {
					return err
				}
				res.Changed++
			}
			return nil
		})
		if err != nil {
			return SyncResult{}, "", err
		}
		if p.NextPageToken == "" {
			if p.NextSyncToken == "" {
				return SyncResult{}, "", errors.New("calendar: event list ended without a sync token")
			}
			return res, p.NextSyncToken, nil
		}
		page = p.NextPageToken
	}
	return SyncResult{}, "", errors.New("calendar: event list did not end")
}

func (s *Service) finishWith(ctx context.Context, sc scope.Scope, r settingsRow, cause error) (SyncResult, error) {
	var st Status
	var rl *jobs.RateLimitError
	switch {
	case errors.Is(cause, ErrNotConnected):
		st = StatusNotConnected
	case errors.Is(cause, ErrNeedsReauth):
		st = StatusNeedsReauth
	case errors.As(cause, &rl):
		return SyncResult{}, cause
	default:
		st = StatusError
	}
	var msg *string
	if st == StatusError {
		m := truncate(jobs.Redact(cause).Error(), 300)
		msg = &m
	}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		if err := storeSyncResult(ctx, tx, r.ID, nil, st, msg, s.clock.Now()); err != nil {
			return err
		}
		if st != r.Status {
			return s.publishSettings(ctx, tx, r, KindSettingsUpdated, "ingest")
		}
		return nil
	})
	if st == StatusError {
		return SyncResult{Status: st}, errors.Join(cause, err)
	}
	return SyncResult{Status: st}, err
}

func (s *Service) publishSettings(ctx context.Context, tx pgx.Tx, r settingsRow, kind, origin string) error {
	return s.publisher.Publish(ctx, tx, events.Event{Kind: kind, SubjectKind: SettingsSubjectKind, SubjectID: r.ID,
		OwnerID: r.OwnerID, HouseholdID: r.HouseholdID, Visibility: scope.Private, Origin: origin})
}

// Days classifies the caller's days in [from, to).
func (s *Service) Days(ctx context.Context, sc scope.Scope, from, to time.Time) ([]Day, bool, error) {
	from, to = civil(from), civil(to)
	if !from.Before(to) || to.Sub(from) > 400*24*time.Hour {
		return nil, false, fmt.Errorf("%w: date range", ErrInvalid)
	}
	var out []Day
	configured := false
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, configured, err = classifyRange(ctx, tx, from, to)
		return err
	})
	return out, configured, err
}

// classifyRange classifies [from, to) inside tx with the caller's settings, events and corrections.
func classifyRange(ctx context.Context, tx pgx.Tx, from, to time.Time) ([]Day, bool, error) {
	c := NewClassifier(nil)
	configured := false
	r, err := getSettings(ctx, tx, false)
	switch {
	case err == nil:
		c.OfficeDays, c.OfficeAddress, c.NoOtherWorkplace, configured = r.OfficeDays, r.OfficeAddress, r.NoOtherWorkplace, true
	case !errors.Is(err, ErrNotConfigured):
		return nil, false, err
	}
	evs, err := eventsBetween(ctx, tx, from, to)
	if err != nil {
		return nil, false, err
	}
	imported, err := evidenceBetween(ctx, tx, from, to)
	if err != nil {
		return nil, false, err
	}
	if len(imported) > 0 {
		evs = append(evs, imported...)
		slices.SortStableFunc(evs, func(a, b Event) int { return a.StartDate.Compare(b.StartDate) })
	}
	overrides, err := overridesBetween(ctx, tx, from, to)
	if err != nil {
		return nil, false, err
	}
	out := make([]Day, 0, int(to.Sub(from).Hours()/24))
	for d := from; d.Before(to); d = d.AddDate(0, 0, 1) {
		var o *Kind
		if k, ok := overrides[d]; ok {
			o = &k
		}
		out = append(out, c.Classify(d, overlapping(evs, d), o))
	}
	return out, configured, nil
}

// logTail is how far back an ordinary sync rewrites the log: recent days whose default may have
// turned into a counted day, and new days since the last run.
const logTail = 14

// fillLog writes the classified days into workday_log (roadmap #5): the whole event window up to
// today when full (after a change in the calendar or the settings, or when the log is still empty),
// else the last two weeks (or from the last filled day, when the syncs stalled for longer). The person's corrections stay untouched.
func (s *Service) fillLog(ctx context.Context, tx pgx.Tx, sc scope.Scope, full bool) error {
	today := DayOf(s.clock.Now())
	start, _ := s.window()
	end := today.AddDate(0, 0, 1)
	from := today.AddDate(0, 0, -logTail)
	if !full {
		// Start after the last derived day when the syncs stalled for longer than the tail.
		var last *time.Time
		if err := tx.QueryRow(ctx, `SELECT max(day) FROM workday_log WHERE owner_id = lh_user_id() AND source <> 'user'`).
			Scan(&last); err != nil {
			return err
		}
		if last == nil {
			full = true
		} else if next := civil(*last).AddDate(0, 0, 1); next.Before(from) {
			from = next
		}
	}
	if full {
		from = start
	}
	// Classify in chunks the size Days allows; one transaction keeps the log consistent.
	for chunkFrom := from; chunkFrom.Before(end); chunkFrom = chunkFrom.AddDate(0, 0, 366) {
		chunkTo := chunkFrom.AddDate(0, 0, 366)
		if chunkTo.After(end) {
			chunkTo = end
		}
		days, _, err := classifyRange(ctx, tx, chunkFrom, chunkTo)
		if err != nil {
			return err
		}
		if err := s.checkDays(days, storedEvidenceSource(ctx, tx)); err != nil {
			return err
		}
		if err := replaceDerived(ctx, tx, sc, chunkFrom, chunkTo, days); err != nil {
			return err
		}
	}
	return nil
}

// Log returns the caller's filled workday log of [from, to).
func (s *Service) Log(ctx context.Context, sc scope.Scope, from, to time.Time) ([]LogEntry, error) {
	var out []LogEntry
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		var err error
		out, err = logBetween(ctx, tx, civil(from), civil(to))
		return err
	})
	return out, err
}

// overlapping keeps the events covering day (evs is sorted by start date).
func overlapping(evs []Event, day time.Time) []Event {
	var out []Event
	for _, e := range evs {
		if e.StartDate.After(day) {
			break
		}
		if e.EndDate.After(day) {
			out = append(out, e)
		}
	}
	return out
}

// MonthStats is one month's counts.
type MonthStats struct {
	Month          time.Month
	Office         int
	HomeOffice     int
	BusinessTrip   int
	Vacation       int
	Sick           int
	Holiday        int
	Off            int
	Conflicts      int  // days with both a trip and home office
	CountedThrough bool // false for months after the last counted day
}

// Workdays returns the year's stats and their monthly breakdown.
func (s *Service) Workdays(ctx context.Context, sc scope.Scope, year int) (port.WorkdayStats, []MonthStats, error) {
	today := DayOf(s.clock.Now())
	if year < 2000 || year > today.Year()+1 {
		return port.WorkdayStats{}, nil, fmt.Errorf("%w: year", ErrInvalid)
	}
	from, end := Date(year, time.January, 1), Date(year+1, time.January, 1)
	through := end.AddDate(0, 0, -1)
	if today.Before(through) {
		through = today
	}
	stats := port.WorkdayStats{Year: year, Through: through, DistanceKm: decimal.Zero, CommuteKm: decimal.Zero}
	months := make([]MonthStats, 12)
	for i := range months {
		months[i].Month = time.Month(i + 1)
	}
	if through.Before(from) {
		return stats, months, nil
	}
	days, configured, err := s.Days(ctx, sc, from, through.AddDate(0, 0, 1))
	if err != nil {
		return port.WorkdayStats{}, nil, err
	}
	stats.Configured = configured
	var trip *port.Trip
	overnight := false // the previous day's trip went on into this day
	for _, d := range days {
		m := &months[d.Date.Month()-1]
		m.CountedThrough = true
		if d.HomeOffice {
			stats.HomeOfficeDays++
			m.HomeOffice++
		}
		if d.Conflict != "" {
			stats.ConflictDays++
			m.Conflicts++
		}
		// A trip is a run of away days joined by overnight stays; appointments on consecutive
		// days without one are separate one-day trips (§9 Abs. 4a Satz 3 EStG).
		switch {
		case !d.Away:
			trip = nil
		case trip != nil && overnight && trip.To.AddDate(0, 0, 1).Equal(d.Date):
			trip.To = d.Date
		default:
			stats.Trips = append(stats.Trips, port.Trip{From: d.Date, To: d.Date})
			trip = &stats.Trips[len(stats.Trips)-1]
		}
		if trip != nil && d.Away && d.Kind == KindBusinessTrip {
			if trip.Summary == "" {
				trip.Summary = d.Reason
			}
			if trip.Location == "" {
				trip.Location = d.Location
			}
		}
		overnight = d.Away && d.Continues
		switch d.Kind {
		case KindOffice:
			stats.OfficeDays++
			m.Office++
		case KindBusinessTrip:
			stats.BusinessTripDays++
			m.BusinessTrip++
		case KindVacation:
			stats.VacationDays++
			m.Vacation++
		case KindSick:
			stats.SickDays++
			m.Sick++
		case KindHoliday:
			stats.HolidayDays++
			m.Holiday++
		case KindOff:
			stats.OffDays++
			m.Off++
		}
	}
	if trip != nil && overnight && trip.To.Equal(end.AddDate(0, 0, -1)) {
		trip.Continues = true
	}
	if configured {
		var r settingsRow
		if err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
			var err error
			r, err = getSettings(ctx, tx, false)
			return err
		}); err != nil {
			return port.WorkdayStats{}, nil, err
		}
		stats.DistanceKm = r.CommuteKm
		stats.CommuteKm = r.CommuteKm.Mul(decimal.NewFromInt(int64(stats.OfficeDays)))
		stats.NoOtherWorkplace = r.NoOtherWorkplace
	}
	return stats, months, nil
}

// WorkdayStats implements port.Workdays for the tax module.
func (s *Service) WorkdayStats(ctx context.Context, sc scope.Scope, year int) (port.WorkdayStats, error) {
	st, months, err := s.Workdays(ctx, sc, year)
	for _, m := range months {
		st.Months[m.Month-1] = port.MonthDays{Office: m.Office, HomeOffice: m.HomeOffice, BusinessTrip: m.BusinessTrip,
			Vacation: m.Vacation, Sick: m.Sick}
	}
	return st, err
}

// SetDay records the caller's correction of one day; nil removes it.
func (s *Service) SetDay(ctx context.Context, sc scope.Scope, day time.Time, kind *Kind) (Day, error) {
	day = civil(day)
	if err := s.checkDay(day, kind); err != nil {
		return Day{}, err
	}
	err := s.db.InScope(ctx, sc, func(tx pgx.Tx) error {
		_, err := s.setDayTx(ctx, tx, sc, day, kind, "user")
		return err
	})
	if err != nil {
		return Day{}, err
	}
	days, _, err := s.Days(ctx, sc, day, day.AddDate(0, 0, 1))
	if err != nil {
		return Day{}, err
	}
	return days[0], nil
}

// checkDay validates a correction: a known kind, a day from 2000 up to a year ahead.
func (s *Service) checkDay(day time.Time, kind *Kind) error {
	if kind != nil && !kind.Valid() {
		return fmt.Errorf("%w: kind", ErrInvalid)
	}
	if day.Year() < 2000 || day.After(DayOf(s.clock.Now()).AddDate(1, 0, 0)) {
		return fmt.Errorf("%w: day", ErrInvalid)
	}
	return nil
}

// setDayTx writes (kind nil: removes) the caller's correction of day inside tx, rewrites the day's
// derived row and publishes calendar.workday_updated; changed is false when there was nothing to
// remove. The SetDay endpoint and the calendar.workdays_set action (plan_workdays, §9.80) share it.
func (s *Service) setDayTx(ctx context.Context, tx pgx.Tx, sc scope.Scope, day time.Time, kind *Kind, origin string) (bool, error) {
	var subject uuid.UUID
	var err error
	if kind != nil {
		subject, err = setOverride(ctx, tx, sc, day, *kind)
	} else {
		subject, err = deleteOverride(ctx, tx, day)
	}
	if err != nil || subject == uuid.Nil {
		return false, err
	}
	if !day.After(DayOf(s.clock.Now())) {
		// The day follows the calendar again (or stops doing so): rewrite its derived row.
		days, _, err := classifyRange(ctx, tx, day, day.AddDate(0, 0, 1))
		if err != nil {
			return false, err
		}
		if err := s.checkDays(days, storedEvidenceSource(ctx, tx)); err != nil {
			return false, err
		}
		if err := replaceDerived(ctx, tx, sc, day, day.AddDate(0, 0, 1), days); err != nil {
			return false, err
		}
	}
	return true, s.publisher.Publish(ctx, tx, events.Event{Kind: KindWorkdayUpdated, SubjectKind: WorkdaySubjectKind,
		SubjectID: subject, OwnerID: sc.UserID, HouseholdID: sc.HouseholdID, Visibility: scope.Private, Origin: origin})
}
