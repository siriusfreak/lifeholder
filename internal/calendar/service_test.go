package calendar

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/actions"
	"github.com/siriusfreak/lifeholder/sdk/dbtest"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var tueThu = []time.Weekday{time.Tuesday, time.Thursday}

func TestSettings(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	st, err := f.svc.Settings(ctx, f.hh.A)
	if err != nil || st.Configured || st.Connection != ConnectionConnected || len(st.OfficeDays) != 0 {
		t.Fatalf("defaults = %+v %v", st, err)
	}
	st, err = f.svc.SaveSettings(ctx, f.hh.A, SettingsInput{Enabled: true, OfficeDays: []time.Weekday{time.Thursday, time.Tuesday, time.Thursday},
		CommuteKm: decimal.RequireFromString("14.04")})
	if err != nil || !st.Configured || !slices.Equal(st.OfficeDays, tueThu) || st.CommuteKm.String() != "14" {
		t.Fatalf("saved = %+v %v", st, err)
	}
	if len(f.jobs.syncJobs()) != 1 {
		t.Errorf("sync jobs = %v", f.jobs.syncJobs())
	}
	if got := f.eventKinds(t, f.hh.A); !slices.Equal(got, []string{KindSettingsUpdated}) {
		t.Errorf("events = %v", got)
	}
	if got := f.eventKinds(t, f.hh.B); len(got) != 0 {
		t.Errorf("spouse sees events %v", got)
	}
	for _, in := range []SettingsInput{
		{CommuteKm: decimal.NewFromInt(-1)},
		{CommuteKm: decimal.NewFromInt(1001)},
		{OfficeDays: []time.Weekday{9}},
	} {
		if _, err := f.svc.SaveSettings(ctx, f.hh.A, in); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: %v", in, err)
		}
	}
	f.tokens.err = ErrNeedsReauth
	if st, err := f.svc.Settings(ctx, f.hh.A); err != nil || st.Connection != ConnectionNeedsReauth {
		t.Errorf("needs reauth: %+v %v", st, err)
	}
	if err := f.svc.RequestSync(ctx, f.hh.B); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("spouse sync = %v", err)
	}
}

func TestSyncIncrementalAndExpiredToken(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.SaveSettings(ctx, f.hh.A, SettingsInput{Enabled: true, OfficeDays: tueThu}); err != nil {
		t.Fatal(err)
	}
	c := f.cal
	c.add(allDayEvent("ho1", "Homeoffice", "2026-11-17", "2026-11-18"))
	c.add(allDayEvent("vac", "Urlaub", "2026-11-09", "2026-11-14"))
	c.add(allDayEvent("ancient", "Urlaub", "2020-01-06", "2020-01-08")) // outside the window
	c.add(map[string]any{"id": "wl", "status": "confirmed", "eventType": "workingLocation",
		"workingLocationProperties": map[string]any{"type": "officeLocation"},
		"start":                     map[string]any{"date": "2026-11-20"}, "end": map[string]any{"date": "2026-11-21"}})
	c.add(map[string]any{"id": "mtg", "status": "confirmed", "summary": "1:1", "eventType": "default",
		"start": map[string]any{"dateTime": "2026-11-19T10:00:00+01:00"}, "end": map[string]any{"dateTime": "2026-11-19T10:30:00+01:00"}})

	res, err := f.svc.Sync(ctx, f.hh.A)
	if err != nil || !res.Full || res.Status != StatusOK {
		t.Fatalf("full sync = %+v %v", res, err)
	}
	got := f.storedEvents(t, f.hh.A)
	if len(got) != 4 || got["ho1"] != "Homeoffice" || got["ancient"] != "" {
		t.Fatalf("stored = %v", got)
	}
	if len(f.storedEvents(t, f.hh.B)) != 0 {
		t.Error("spouse sees calendar events")
	}

	// Incremental: an edit and a cancellation, resumed from the stored token.
	token := c.token()
	c.add(allDayEvent("ho1", "Büro", "2026-11-17", "2026-11-18"))
	c.add(cancelled("vac"))
	res, err = f.svc.Sync(ctx, f.hh.A)
	if err != nil || res.Full || res.Changed != 2 {
		t.Fatalf("incremental = %+v %v", res, err)
	}
	if c.tokensSeen[len(c.tokensSeen)-1] != token {
		t.Errorf("did not resume from %q: %v", token, c.tokensSeen)
	}
	got = f.storedEvents(t, f.hh.A)
	if got["ho1"] != "Büro" || got["vac"] != "" || len(got) != 3 {
		t.Fatalf("after incremental = %v", got)
	}
	if kinds := f.eventKinds(t, f.hh.A); kinds[len(kinds)-1] != KindSynced {
		t.Errorf("events = %v", kinds)
	}

	// The token expires (410): local events are rebuilt from a full sync.
	c.expired[c.token()] = true
	c.add(allDayEvent("trip", "Dienstreise", "2026-11-23", "2026-11-25"))
	res, err = f.svc.Sync(ctx, f.hh.A)
	if err != nil || !res.Full {
		t.Fatalf("after 410 = %+v %v", res, err)
	}
	got = f.storedEvents(t, f.hh.A)
	if got["trip"] != "Dienstreise" || got["vac"] != "" || got["ho1"] != "Büro" {
		t.Fatalf("after full resync = %v", got)
	}
}

func TestSyncStatuses(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want Status
	}{
		{"not connected", ErrNotConnected, StatusNotConnected},
		{"revoked", ErrNeedsReauth, StatusNeedsReauth},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			ctx := context.Background()
			if _, err := f.svc.SaveSettings(ctx, f.hh.A, SettingsInput{Enabled: true}); err != nil {
				t.Fatal(err)
			}
			f.tokens.err = tc.err
			if res, err := f.svc.Sync(ctx, f.hh.A); err != nil || res.Status != tc.want {
				t.Fatalf("sync = %+v %v", res, err)
			}
			f.tokens.err = nil
			if st, _ := f.svc.Settings(ctx, f.hh.A); st.Status != tc.want {
				t.Errorf("status = %s", st.Status)
			}
		})
	}
}

func TestWorkdays(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.SaveSettings(ctx, f.hh.A, SettingsInput{Enabled: true, OfficeDays: tueThu,
		CommuteKm: decimal.RequireFromString("14")}); err != nil {
		t.Fatal(err)
	}
	f.cal.add(allDayEvent("ho", "HO", "2026-11-17", "2026-11-18"))       // Tue → home office
	f.cal.add(allDayEvent("vac", "Urlaub", "2026-11-02", "2026-11-07"))  // Mon–Fri vacation
	f.cal.add(allDayEvent("office", "Büro", "2026-11-13", "2026-11-14")) // Fri → office
	f.cal.add(allDayEvent("future", "Büro", "2026-11-27", "2026-11-28")) // after "today"
	f.cal.add(allDayEvent("last", "Urlaub", "2025-12-29", "2025-12-31")) // previous year
	if _, err := f.svc.Sync(ctx, f.hh.A); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SetDay(ctx, f.hh.A, Date(2026, 11, 19), ptr(KindSick)); err != nil {
		t.Fatal(err)
	}

	days, configured, err := f.svc.Days(ctx, f.hh.A, Date(2026, 11, 1), Date(2026, 12, 1))
	if err != nil || !configured || len(days) != 30 {
		t.Fatalf("days = %d %v %v", len(days), configured, err)
	}
	byDate := map[int]Day{}
	for _, d := range days {
		byDate[d.Date.Day()] = d
	}
	checks := map[int]Kind{2: KindVacation, 6: KindVacation, 7: KindWeekend, 10: KindOffice, 13: KindOffice, 16: KindHomeOffice,
		17: KindHomeOffice, 19: KindSick, 24: KindOffice, 27: KindOffice}
	for day, want := range checks {
		if byDate[day].Kind != want {
			t.Errorf("Nov %d = %+v, want %s", day, byDate[day], want)
		}
	}
	if byDate[19].Source != SourceUser || byDate[17].Reason != "HO" {
		t.Errorf("sources: %+v %+v", byDate[19], byDate[17])
	}

	stats, months, err := f.svc.Workdays(ctx, f.hh.A, 2026)
	if err != nil || !stats.Configured || !stats.Through.Equal(Date(2026, 11, 20)) {
		t.Fatalf("stats = %+v %v", stats, err)
	}
	nov := months[10]
	// 2026 holidays on weekdays up to 20 Nov: 1 Jan, 3 + 6 Apr, 1 + 14 + 25 May (8 Mar and 3 Oct are weekends).
	// November 1–20: 15 weekdays; vacation 2–6 (5), sick 19, office Tue 10, Thu 12, Fri 13; home the rest.
	if nov.Vacation != 5 || nov.Sick != 1 || nov.Office != 3 || nov.HomeOffice != 6 || months[11].CountedThrough {
		t.Errorf("november = %+v, december counted = %v", nov, months[11].CountedThrough)
	}
	total := stats.OfficeDays + stats.HomeOfficeDays + stats.VacationDays + stats.SickDays + stats.HolidayDays
	weekdays := 0
	for d := Date(2026, 1, 1); !d.After(stats.Through); d = d.AddDate(0, 0, 1) {
		if d.Weekday() != time.Saturday && d.Weekday() != time.Sunday {
			weekdays++
		}
	}
	if total != weekdays || stats.HolidayDays != 6 {
		t.Errorf("total %d of %d weekdays, holidays %d", total, weekdays, stats.HolidayDays)
	}
	if !stats.CommuteKm.Equal(stats.DistanceKm.Mul(decimal.NewFromInt(int64(stats.OfficeDays)))) || stats.DistanceKm.String() != "14" {
		t.Errorf("commute = %s × %s", stats.DistanceKm, stats.CommuteKm)
	}
	// Through the port: the same numbers.
	if ps, err := f.svc.WorkdayStats(ctx, f.hh.A, 2026); err != nil || ps.OfficeDays != stats.OfficeDays ||
		ps.HomeOfficeDays != stats.HomeOfficeDays || !ps.CommuteKm.Equal(stats.CommuteKm) {
		t.Errorf("port = %+v %v", ps, err)
	}
	// Counting never needs Google: the tax module reads stats while the connection is down.
	f.tokens.err = errors.New("google down")
	if _, err := f.svc.WorkdayStats(ctx, f.hh.A, 2026); err != nil {
		t.Errorf("stats without Google = %v", err)
	}
	f.tokens.err = nil
	// A past year is counted to 31 December.
	if ps, err := f.svc.WorkdayStats(ctx, f.hh.A, 2025); err != nil || !ps.Through.Equal(Date(2025, 12, 31)) || ps.VacationDays != 2 {
		t.Errorf("2025 = %+v %v", ps, err)
	}
	// The spouse has nothing configured and sees none of it.
	if ps, err := f.svc.WorkdayStats(ctx, f.hh.B, 2026); err != nil || ps.Configured || ps.VacationDays != 0 || ps.SickDays != 0 {
		t.Errorf("spouse = %+v %v", ps, err)
	}
	if _, err := f.svc.WorkdayStats(ctx, f.hh.A, 2030); !errors.Is(err, ErrInvalid) {
		t.Errorf("far future = %v", err)
	}

	// Removing the correction brings the calendar back.
	d, err := f.svc.SetDay(ctx, f.hh.A, Date(2026, 11, 19), nil)
	if err != nil || d.Kind != KindOffice || d.Source != SourceDefault {
		t.Errorf("reset = %+v %v", d, err)
	}
	if _, err := f.svc.SetDay(ctx, f.hh.A, Date(2026, 11, 19), ptr(Kind("party"))); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad kind = %v", err)
	}
	if kinds := f.eventKinds(t, f.hh.A); countOf(kinds, KindWorkdayUpdated) != 2 {
		t.Errorf("events = %v", kinds)
	}
}

func TestCreateEventAction(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := NewCreateEventAction(f.db, f.tokens, f.factory())
	reg, err := actions.NewRegistry(a)
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.ValidateParams(ActionCreateEvent, json.RawMessage(`{"title":"Verlustbescheinigung anfordern","date":"2026-12-15"}`)); err != nil {
		t.Fatal(err)
	}
	if err := reg.ValidateParams(ActionCreateEvent, json.RawMessage(`{"title":"x","date":"15.12.2026"}`)); err == nil {
		t.Error("bad date accepted")
	}
	run := func(id uuid.UUID, params string) (json.RawMessage, error) {
		var out json.RawMessage
		err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
			var err error
			out, err = a.Execute(ctx, actions.Run{ProposalID: id, Scope: f.hh.A, Params: json.RawMessage(params), Tx: tx})
			return err
		})
		return out, err
	}
	p1 := uuid.New()
	res, err := run(p1, `{"title":"Verlustbescheinigung anfordern","date":"2026-12-15"}`)
	if err != nil {
		t.Fatal(err)
	}
	var r CreateEventResult
	if err := json.Unmarshal(res, &r); err != nil || r.CalendarID == "" || r.EventID == "" {
		t.Fatalf("result = %s %v", res, err)
	}
	ev := f.cal.calendars[r.CalendarID][r.EventID]
	if ev["summary"] != "Verlustbescheinigung anfordern" || ev["start"].(map[string]any)["date"] != "2026-12-15" ||
		ev["end"].(map[string]any)["date"] != "2026-12-16" {
		t.Errorf("event = %v", ev)
	}
	// Retry of the same proposal: found, not inserted again.
	if res2, err := run(p1, `{"title":"Verlustbescheinigung anfordern","date":"2026-12-15"}`); err != nil || string(res2) != string(res) || f.cal.inserts != 1 {
		t.Errorf("retry = %s %v inserts=%d", res2, err, f.cal.inserts)
	}
	// A second proposal reuses the Lifeholder calendar.
	if _, err := run(uuid.New(), `{"title":"Steuererklärung","date":"2026-07-31","end_date":"2026-08-02"}`); err != nil || f.cal.created != 1 {
		t.Errorf("second = %v created=%d", err, f.cal.created)
	}
	if st, _ := f.svc.Settings(ctx, f.hh.A); !st.LifeholderCalendar || st.Enabled {
		t.Errorf("settings after action = %+v", st)
	}
	// A failed insert after the calendar was created keeps the calendar id (no second calendar).
	f.cal.failInserts = true
	if _, err := run(uuid.New(), `{"title":"x","date":"2026-12-01"}`); err == nil {
		t.Error("insert failure not reported")
	}
	f.cal.failInserts = false
	if f.cal.created != 1 {
		t.Errorf("calendars created = %d", f.cal.created)
	}
	if _, err := run(uuid.New(), `{"title":"x","date":"2026-12-05","end_date":"2026-12-01"}`); !errors.Is(err, ErrInvalid) {
		t.Errorf("end before start = %v", err)
	}

	// Revert deletes the entry; reverting again is fine.
	err = f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		if err := a.Revert(ctx, actions.Run{ProposalID: p1, Scope: f.hh.A, Tx: tx}, res); err != nil {
			return err
		}
		return a.Revert(ctx, actions.Run{ProposalID: p1, Scope: f.hh.A, Tx: tx}, res)
	})
	if _, ok := f.cal.calendars[r.CalendarID][r.EventID]; err != nil || ok {
		t.Errorf("revert: %v still there=%v", err, ok)
	}
	// A failure the card can say in words: the class stored for the failed decision names it.
	for sentinel, class := range map[error]string{ErrNotConnected: "calendar_not_connected", ErrNeedsReauth: "calendar_needs_reauth"} {
		f.tokens.err = errors.Join(sentinel, errors.New("oauth2: token expired for anna@example.org"))
		_, err := run(uuid.New(), `{"title":"x","date":"2026-12-01"}`)
		if !errors.Is(err, sentinel) || jobs.Redact(err).Error() != class {
			t.Errorf("%v: %v → %q", sentinel, err, jobs.Redact(err))
		}
	}
}

func TestIsolation(t *testing.T) {
	d := dbtest.New(t)
	count := func(table string) dbtest.ReadFunc {
		return func(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
			var n int
			err := tx.QueryRow(ctx, `SELECT count(*) FROM `+table+` WHERE id = $1`, id).Scan(&n)
			return n == 1, err
		}
	}
	inserts := map[string]dbtest.InsertFunc{
		"calendar_settings": func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			var id uuid.UUID
			err := tx.QueryRow(ctx, `INSERT INTO calendar_settings (owner_id, household_id, visibility) VALUES ($1, $2, $3)
				RETURNING id`, s.UserID, s.HouseholdID, string(v)).Scan(&id)
			return id, err
		},
		"calendar_events": func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			var id uuid.UUID
			err := tx.QueryRow(ctx, `INSERT INTO calendar_events (owner_id, household_id, visibility, calendar_id, event_id,
					all_day, start_date, end_date) VALUES ($1, $2, $3, 'primary', $4, true, '2026-11-20', '2026-11-21') RETURNING id`,
				s.UserID, s.HouseholdID, string(v), uuid.NewString()).Scan(&id)
			return id, err
		},
		"workday_log": func(ctx context.Context, tx pgx.Tx, s scope.Scope, v scope.Visibility) (uuid.UUID, error) {
			var id uuid.UUID
			err := tx.QueryRow(ctx, `INSERT INTO workday_log (owner_id, household_id, visibility, day, kind)
				VALUES ($1, $2, $3, '2026-11-20', 'sick') RETURNING id`, s.UserID, s.HouseholdID, string(v)).Scan(&id)
			return id, err
		},
	}
	for table, insert := range inserts {
		t.Run(table, func(t *testing.T) { dbtest.AssertIsolation(t, d, insert, count(table), dbtest.PrivateOnly()) })
	}
}

func ptr[T any](v T) *T { return &v }

func countOf(s []string, v string) int {
	n := 0
	for _, x := range s {
		if x == v {
			n++
		}
	}
	return n
}
