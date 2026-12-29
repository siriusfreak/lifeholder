package calendar

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// SQL over a scoped transaction; every table is private, so rows read here are the caller's.

type settingsRow struct {
	ID                 uuid.UUID
	OwnerID            uuid.UUID
	HouseholdID        uuid.UUID
	Enabled            bool
	OfficeDays         []time.Weekday
	CommuteKm          decimal.Decimal
	OfficeAddress      string
	NoOtherWorkplace   bool
	SyncToken          *string
	LifeholderCalendar *string
	Status             Status
	LastSyncAt         *time.Time
	LastError          *string
}

const settingsColumns = `id, owner_id, household_id, enabled, office_days, commute_km::text, office_address,
	no_other_workplace, sync_token, lifeholder_calendar_id, status, last_sync_at, last_error`

func scanSettings(row pgx.Row) (settingsRow, error) {
	var r settingsRow
	var days []int16
	var km, status string
	err := row.Scan(&r.ID, &r.OwnerID, &r.HouseholdID, &r.Enabled, &days, &km, &r.OfficeAddress, &r.NoOtherWorkplace,
		&r.SyncToken, &r.LifeholderCalendar,
		&status, &r.LastSyncAt, &r.LastError)
	if errors.Is(err, pgx.ErrNoRows) {
		return settingsRow{}, ErrNotConfigured
	}
	if err != nil {
		return settingsRow{}, err
	}
	r.OfficeDays = fromISO(days)
	r.CommuteKm, err = decimal.NewFromString(km)
	r.Status = Status(status)
	return r, err
}

// ISO weekday numbers (1 = Monday ... 7 = Sunday) are what the API and the column use.
func fromISO(days []int16) []time.Weekday {
	out := make([]time.Weekday, 0, len(days))
	for _, d := range days {
		out = append(out, time.Weekday(d%7))
	}
	return out
}

func toISO(days []time.Weekday) []int16 {
	out := make([]int16, 0, len(days))
	for _, d := range days {
		n := int16(d)
		if n == 0 {
			n = 7
		}
		out = append(out, n)
	}
	return out
}

func getSettings(ctx context.Context, tx pgx.Tx, lock bool) (settingsRow, error) {
	q := `SELECT ` + settingsColumns + ` FROM calendar_settings WHERE owner_id = lh_user_id()`
	if lock {
		q += ` FOR UPDATE`
	}
	return scanSettings(tx.QueryRow(ctx, q))
}

func upsertSettings(ctx context.Context, tx pgx.Tx, sc scope.Scope, in SettingsInput) (settingsRow, error) {
	return scanSettings(tx.QueryRow(ctx, `INSERT INTO calendar_settings (owner_id, household_id, enabled, office_days, commute_km,
			office_address, no_other_workplace)
		VALUES ($1, $2, $3, $4, $5::numeric, $6, $7)
		ON CONFLICT (owner_id) DO UPDATE SET enabled = EXCLUDED.enabled, office_days = EXCLUDED.office_days,
			commute_km = EXCLUDED.commute_km, office_address = EXCLUDED.office_address,
			no_other_workplace = EXCLUDED.no_other_workplace
		RETURNING `+settingsColumns,
		sc.UserID, sc.HouseholdID, in.Enabled, toISO(in.OfficeDays), in.CommuteKm.String(), in.OfficeAddress, in.NoOtherWorkplace))
}

// ensureSettings returns the caller's row, creating a switched-off one (the action needs a place
// to keep the Lifeholder calendar id even if the person never opened the settings).
func ensureSettings(ctx context.Context, tx pgx.Tx, sc scope.Scope) (settingsRow, error) {
	if _, err := tx.Exec(ctx, `INSERT INTO calendar_settings (owner_id, household_id, enabled) VALUES ($1, $2, false)
		ON CONFLICT (owner_id) DO NOTHING`, sc.UserID, sc.HouseholdID); err != nil {
		return settingsRow{}, err
	}
	return getSettings(ctx, tx, true)
}

func setLifeholderCalendar(ctx context.Context, tx pgx.Tx, id uuid.UUID, calendarID string) error {
	_, err := tx.Exec(ctx, `UPDATE calendar_settings SET lifeholder_calendar_id = $2 WHERE id = $1`, id, calendarID)
	return err
}

func storeSyncResult(ctx context.Context, tx pgx.Tx, id uuid.UUID, token *string, st Status, lastError *string, at time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE calendar_settings SET sync_token = COALESCE($2, sync_token), status = $3, last_error = $4,
		last_sync_at = $5 WHERE id = $1`, id, token, string(st), lastError, at)
	return err
}

func clearSyncToken(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE calendar_settings SET sync_token = NULL WHERE id = $1`, id)
	return err
}

func upsertEvent(ctx context.Context, tx pgx.Tx, s settingsRow, calendarID string, e Event) error {
	var wl *string
	if e.WorkingLocation == "homeOffice" || e.WorkingLocation == "officeLocation" || e.WorkingLocation == "customLocation" {
		wl = &e.WorkingLocation
	}
	_, err := tx.Exec(ctx, `INSERT INTO calendar_events (owner_id, household_id, calendar_id, event_id, summary, location,
			event_type, working_location, all_day, start_date, end_date, start_at, end_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
		ON CONFLICT (owner_id, calendar_id, event_id) DO UPDATE SET summary = EXCLUDED.summary, location = EXCLUDED.location,
			event_type = EXCLUDED.event_type, working_location = EXCLUDED.working_location, all_day = EXCLUDED.all_day,
			start_date = EXCLUDED.start_date, end_date = EXCLUDED.end_date, start_at = EXCLUDED.start_at, end_at = EXCLUDED.end_at`,
		s.OwnerID, s.HouseholdID, calendarID, e.ID, truncate(e.Summary, 500), truncate(e.Location, 500),
		truncate(e.EventType, 40), wl, e.AllDay, e.StartDate, e.EndDate, e.StartAt, e.EndAt)
	return err
}

func deleteEvent(ctx context.Context, tx pgx.Tx, calendarID, eventID string) error {
	_, err := tx.Exec(ctx, `DELETE FROM calendar_events WHERE owner_id = lh_user_id() AND calendar_id = $1 AND event_id = $2`,
		calendarID, eventID)
	return err
}

func deleteAllEvents(ctx context.Context, tx pgx.Tx, calendarID string) error {
	_, err := tx.Exec(ctx, `DELETE FROM calendar_events WHERE owner_id = lh_user_id() AND calendar_id = $1`, calendarID)
	return err
}

// eventsBetween returns the caller's events overlapping [from, to).
func eventsBetween(ctx context.Context, tx pgx.Tx, from, to time.Time) ([]Event, error) {
	rows, err := tx.Query(ctx, `SELECT event_id, summary, location, event_type, COALESCE(working_location, ''), all_day,
			start_date, end_date, start_at, end_at
		FROM calendar_events WHERE owner_id = lh_user_id() AND start_date < $2 AND end_date > $1
		ORDER BY start_date, event_id`, from, to)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Event, error) {
		e := Event{Status: "confirmed"}
		err := r.Scan(&e.ID, &e.Summary, &e.Location, &e.EventType, &e.WorkingLocation, &e.AllDay, &e.StartDate, &e.EndDate,
			&e.StartAt, &e.EndAt)
		e.StartDate, e.EndDate = civil(e.StartDate), civil(e.EndDate)
		return e, err
	})
}

// civil normalises a scanned date to midnight UTC.
func civil(t time.Time) time.Time { return Date(t.Year(), t.Month(), t.Day()) }

// overridesBetween returns the person's corrections (source 'user'); derived rows are ignored.
func overridesBetween(ctx context.Context, tx pgx.Tx, from, to time.Time) (map[time.Time]Kind, error) {
	rows, err := tx.Query(ctx, `SELECT day, kind FROM workday_log
		WHERE owner_id = lh_user_id() AND source = 'user' AND day >= $1 AND day < $2`, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[time.Time]Kind{}
	for rows.Next() {
		var d time.Time
		var k string
		if err := rows.Scan(&d, &k); err != nil {
			return nil, err
		}
		out[civil(d)] = Kind(k)
	}
	return out, rows.Err()
}

func setOverride(ctx context.Context, tx pgx.Tx, sc scope.Scope, day time.Time, k Kind) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `INSERT INTO workday_log (owner_id, household_id, day, kind, source, home_office)
		VALUES ($1, $2, $3, $4, 'user', $4 = 'home_office')
		ON CONFLICT (owner_id, day) DO UPDATE SET kind = EXCLUDED.kind, source = 'user', reason = '', conflict = NULL,
			home_office = EXCLUDED.home_office
		RETURNING id`,
		sc.UserID, sc.HouseholdID, day, string(k)).Scan(&id)
	return id, err
}

func deleteOverride(ctx context.Context, tx pgx.Tx, day time.Time) (uuid.UUID, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `DELETE FROM workday_log WHERE owner_id = lh_user_id() AND source = 'user' AND day = $1 RETURNING id`,
		day).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, nil
	}
	return id, err
}

// replaceDerived rewrites the derived rows of [from, to) with days (weekends left out); the person's
// corrections are kept as they are.
func replaceDerived(ctx context.Context, tx pgx.Tx, sc scope.Scope, from, to time.Time, days []Day) error {
	if _, err := tx.Exec(ctx, `DELETE FROM workday_log WHERE owner_id = lh_user_id() AND source <> 'user' AND day >= $1 AND day < $2`,
		from, to); err != nil {
		return err
	}
	var (
		dates          []time.Time
		kinds, sources []string
		reasons        []string
		conflicts      []*string
		homes          []bool
	)
	for _, d := range days {
		if d.Source == SourceUser || d.Kind == KindWeekend {
			continue
		}
		dates = append(dates, d.Date)
		kinds = append(kinds, string(d.Kind))
		sources = append(sources, string(d.Source))
		reasons = append(reasons, truncate(d.Reason, 200))
		var c *string
		if d.Conflict != "" {
			c = &d.Conflict
		}
		conflicts = append(conflicts, c)
		homes = append(homes, d.HomeOffice)
	}
	if len(dates) == 0 {
		return nil
	}
	_, err := tx.Exec(ctx, `INSERT INTO workday_log (owner_id, household_id, day, kind, source, reason, conflict, home_office)
		SELECT $1, $2, d, k, s, r, c, h FROM unnest($3::date[], $4::text[], $5::text[], $6::text[], $7::text[], $8::bool[])
			AS t(d, k, s, r, c, h)
		ON CONFLICT (owner_id, day) DO NOTHING`,
		sc.UserID, sc.HouseholdID, dates, kinds, sources, reasons, conflicts, homes)
	return err
}

// LogEntry is one row of the filled workday log.
type LogEntry struct {
	Day        time.Time
	Kind       Kind
	Source     Source
	HomeOffice bool
	Conflict   string
}

// logBetween reads the caller's workday log of [from, to).
func logBetween(ctx context.Context, tx pgx.Tx, from, to time.Time) ([]LogEntry, error) {
	rows, err := tx.Query(ctx, `SELECT day, kind, source, home_office, COALESCE(conflict, '') FROM workday_log
		WHERE owner_id = lh_user_id() AND day >= $1 AND day < $2 ORDER BY day`, from, to)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (LogEntry, error) {
		var e LogEntry
		var k, src string
		err := r.Scan(&e.Day, &k, &src, &e.HomeOffice, &e.Conflict)
		e.Day, e.Kind, e.Source = civil(e.Day), Kind(k), Source(src)
		return e, err
	})
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
