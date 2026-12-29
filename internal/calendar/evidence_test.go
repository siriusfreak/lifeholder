package calendar

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/xuri/excelize/v2"

	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
	"github.com/siriusfreak/lifeholder/sdk/crypto"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

const sampleICS = "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//test//EN\r\n" +
	"BEGIN:VEVENT\r\nUID:leave-1@test\r\nSUMMARY:Holiday\r\nDTSTART;VALUE=DATE:20250303\r\nDTEND;VALUE=DATE:20250308\r\nEND:VEVENT\r\n" +
	"BEGIN:VEVENT\r\nUID:leave-2@test\r\nSUMMARY:Sick leave\r\nDTSTART;VALUE=DATE:20250312\r\nDTEND;VALUE=DATE:20250313\r\nEND:VEVENT\r\n" +
	"BEGIN:VEVENT\r\nUID:leave-3@test\r\nSUMMARY:Holiday (Half day\\, AM)\r\nDTSTART;TZID=Europe/Berlin:20250314T090000\r\n" +
	"DTEND;TZID=Europe/Berlin:20250314T130000\r\nEND:VEVENT\r\n" +
	"BEGIN:VEVENT\r\nUID:leave-4@test\r\nSUMMARY:Holiday\r\nSTATUS:CANCELLED\r\nDTSTART;VALUE=DATE:20250317\r\nDTEND;VALUE=DATE:20250318\r\nEND:VEVENT\r\n" +
	"BEGIN:VEVENT\r\nUID:leave-5@test\r\nSUMMARY:Public holiday\r\nDTSTART;VALUE=DATE:20250418\r\nDTEND;VALUE=DATE:20250419\r\nEND:VEVENT\r\n" +
	"BEGIN:VEVENT\r\nUID:leave-6@test\r\nSUMMARY:Business trip\r\n  to Copenhagen\r\nDTSTART;VALUE=DATE:20250210\r\nDTEND;VALUE=DATE:20250213\r\nEND:VEVENT\r\n" +
	"END:VCALENDAR\r\n"

func TestParseICS(t *testing.T) {
	got, err := ParseICS([]byte(sampleICS))
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]Leave{}
	for _, l := range got {
		by[l.Ref] = l
	}
	if len(got) != 4 {
		t.Fatalf("leaves = %+v", got)
	}
	if l := by["leave-1@test"]; l.Kind != KindVacation || !l.From.Equal(Date(2025, 3, 3)) || !l.To.Equal(Date(2025, 3, 7)) || l.HalfDay {
		t.Errorf("vacation = %+v", l)
	}
	if l := by["leave-2@test"]; l.Kind != KindSick || !l.From.Equal(l.To) {
		t.Errorf("sick = %+v", l)
	}
	if l := by["leave-3@test"]; !l.HalfDay || !l.From.Equal(Date(2025, 3, 14)) || l.Label != "Holiday (Half day, AM)" {
		t.Errorf("half day = %+v", l)
	}
	if l := by["leave-6@test"]; l.Kind != KindBusinessTrip || l.Label != "Business trip to Copenhagen" || !l.To.Equal(Date(2025, 2, 12)) {
		t.Errorf("trip = %+v", l)
	}
	if _, err := ParseICS([]byte("<html>login</html>")); err == nil {
		t.Error("a login page parsed as a feed")
	}
}

const sampleCSV = "Employee;Policy type;Start date;End date;Duration;Status\n" +
	"A;Holiday;03/03/2025;07/03/2025;5 days;Approved\n" +
	"A;Sick;12.03.2025;12.03.2025;1 day;Approved\n" +
	"A;Holiday;14/03/2025;14/03/2025;0.5 days;Approved\n" +
	"A;Holiday;21/03/2025;21/03/2025;1 day;Pending\n" +
	"A;Holiday;2025-04-01;2025-04-02;2 days;Canceled\n"

func TestParseExportCSV(t *testing.T) {
	fi, err := ParseExport("time-off.csv", []byte(sampleCSV))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Rows != 5 || len(fi.Leaves) != 3 || fi.Skipped != 2 || len(fi.Gone) != 2 {
		t.Fatalf("import = %+v", fi)
	}
	if l := fi.Leaves[0]; l.Kind != KindVacation || !l.From.Equal(Date(2025, 3, 3)) || !l.To.Equal(Date(2025, 3, 7)) {
		t.Errorf("holiday = %+v", l)
	}
	if l := fi.Leaves[1]; l.Kind != KindSick {
		t.Errorf("sick = %+v", l)
	}
	if l := fi.Leaves[2]; !l.HalfDay {
		t.Errorf("half day = %+v", l)
	}
	if _, err := ParseExport("x.csv", []byte("a,b\n1,2\n")); err == nil {
		t.Error("a CSV without the columns parsed")
	}
}

func TestParseExportXLSX(t *testing.T) {
	f := excelize.NewFile()
	rows := [][]any{{"Abwesenheitsart", "Startdatum", "Enddatum", "Dauer", "Status"},
		{"Urlaub", "2025-08-04", "2025-08-15", "10", "Genehmigt"},
		{"Krankheit", "2025-09-01", "2025-09-02", "2", "Genehmigt"}}
	for i, r := range rows {
		cell, _ := excelize.CoordinatesToCellName(1, i+1)
		if err := f.SetSheetRow("Sheet1", cell, &r); err != nil {
			t.Fatal(err)
		}
	}
	// A real date cell (serial number) as the third row's start.
	if err := f.SetCellValue("Sheet1", "B3", time.Date(2025, 9, 1, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := f.Write(&buf); err != nil {
		t.Fatal(err)
	}
	fi, err := ParseExport("export.xlsx", buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if len(fi.Leaves) != 2 || fi.Leaves[0].Kind != KindVacation || !fi.Leaves[0].To.Equal(Date(2025, 8, 15)) ||
		fi.Leaves[1].Kind != KindSick || !fi.Leaves[1].From.Equal(Date(2025, 9, 1)) {
		t.Fatalf("xlsx = %+v", fi)
	}
}

// A request cancelled and filed again unchanged lists two rows with one ref: the approved row stays,
// in either order, also through the import (which deletes Gone refs).
func TestParseExportCancelledAndRefiled(t *testing.T) {
	hdr := "Employee;Policy type;Start date;End date;Duration;Status\n"
	approved := "A;Holiday;03/03/2025;07/03/2025;5 days;Approved\n"
	cancelled := "A;Holiday;03/03/2025;07/03/2025;5 days;Cancelled\n"
	other := "A;Holiday;2025-04-01;2025-04-02;2 days;Canceled\n"
	for _, csv := range []string{hdr + cancelled + approved + other, hdr + approved + cancelled + other} {
		fi, err := ParseExport("t.csv", []byte(csv))
		if err != nil {
			t.Fatal(err)
		}
		if len(fi.Leaves) != 1 || len(fi.Gone) != 1 || fi.Gone[0] == fi.Leaves[0].Ref {
			t.Fatalf("import = %+v", fi)
		}
	}
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.ImportHiBobFile(ctx, f.hh.A, "t.csv", []byte(hdr+approved)); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		res, err := f.svc.ImportHiBobFile(ctx, f.hh.A, "t.csv", []byte(hdr+approved+cancelled))
		if err != nil || res.Removed != 0 {
			t.Fatalf("import = %+v %v", res, err)
		}
		if d := f.dayAt(t, f.hh.A, Date(2025, 3, 5)); d.Kind != KindVacation || d.Source != SourceHiBob {
			t.Errorf("refiled vacation lost: %+v", d)
		}
	}
}

// An HR notice's approval goes when a revoke sent at or after it covers its days; one filed again
// after the revoke stays; travel bookings and office days are not revoked.
func TestMailEvidenceRevoke(t *testing.T) {
	at := func(d int) time.Time { return time.Date(2025, 2, d, 9, 0, 0, 0, time.UTC) }
	appr, again, trip, desk := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	sigs := []mailport.WorkdaySignal{
		{EmailID: appr, Kind: mailport.WorkdayVacation, From: Date(2025, 3, 3), To: Date(2025, 3, 7), Method: "rule", At: at(1)},
		{EmailID: trip, Kind: mailport.WorkdayBusinessTrip, From: Date(2025, 3, 4), To: Date(2025, 3, 5), Method: "llm", At: at(1)},
		{EmailID: desk, Kind: mailport.WorkdayOffice, From: Date(2025, 3, 6), To: Date(2025, 3, 6), Method: "rule", At: at(1)},
		{EmailID: uuid.New(), Kind: mailport.WorkdayRevoke, From: Date(2025, 3, 3), To: Date(2025, 3, 7), Method: "rule", At: at(2)},
	}
	ids := func(es []Evidence) map[string]bool {
		m := map[string]bool{}
		for _, e := range es {
			m[e.Ref] = true
		}
		return m
	}
	got := ids(mailEvidence(sigs, ""))
	if got[appr.String()] || !got[trip.String()] || !got[desk.String()] || len(got) != 2 {
		t.Errorf("after revoke = %v", got)
	}
	sigs = append(sigs, mailport.WorkdaySignal{EmailID: again, Kind: mailport.WorkdayVacation, From: Date(2025, 3, 3),
		To: Date(2025, 3, 7), Method: "rule", At: at(3)})
	if got := ids(mailEvidence(sigs, "")); !got[again.String()] || got[appr.String()] {
		t.Errorf("refiled = %v", got)
	}
	// A revoke of fewer days does not drop a longer approval.
	sigs[3].From = Date(2025, 3, 4)
	if got := ids(mailEvidence(sigs[:4], "")); !got[appr.String()] {
		t.Errorf("partial revoke dropped the approval: %v", got)
	}
}

// Precedence: the person's correction > imported evidence (ranked like calendar markers) > the
// default weekdays; a half day off is no marker; a business trip from mail beats an office day.
func TestEvidencePrecedence(t *testing.T) {
	c := NewClassifier([]time.Weekday{time.Tuesday})
	tue := Date(2025, 3, 4)
	ev := func(k Kind, src Source) Event {
		return Event{ID: "e", Status: "confirmed", AllDay: true, StartDate: tue, EndDate: tue.AddDate(0, 0, 1), Kind: k, Source: src,
			EventType: "evidence", Location: "Copenhagen"}
	}
	calOffice := Event{ID: "c", Status: "confirmed", Summary: "Büro", AllDay: true, StartDate: tue, EndDate: tue.AddDate(0, 0, 1)}
	calVacation := Event{ID: "v", Status: "confirmed", Summary: "Urlaub", AllDay: true, StartDate: tue, EndDate: tue.AddDate(0, 0, 1)}
	home := KindHomeOffice
	cases := []struct {
		name   string
		evs    []Event
		over   *Kind
		kind   Kind
		source Source
	}{
		{"default", nil, nil, KindOffice, SourceDefault},
		{"mail office over default", []Event{ev(KindOffice, SourceMail)}, nil, KindOffice, SourceMail},
		{"hibob vacation over default office", []Event{ev(KindVacation, SourceHiBob)}, nil, KindVacation, SourceHiBob},
		{"mail trip over calendar office", []Event{calOffice, ev(KindBusinessTrip, SourceMail)}, nil, KindBusinessTrip, SourceMail},
		{"calendar vacation over mail office", []Event{ev(KindOffice, SourceMail), calVacation}, nil, KindVacation, SourceCalendar},
		{"tie: the calendar names the day", []Event{ev(KindOffice, SourceMail), calOffice}, nil, KindOffice, SourceCalendar},
		{"correction wins", []Event{ev(KindVacation, SourceHiBob)}, &home, KindHomeOffice, SourceUser},
	}
	for _, tc := range cases {
		d := c.Classify(tue, tc.evs, tc.over)
		if d.Kind != tc.kind || d.Source != tc.source {
			t.Errorf("%s: %s/%s, want %s/%s", tc.name, d.Kind, d.Source, tc.kind, tc.source)
		}
	}
	if d := c.Classify(tue, []Event{ev(KindBusinessTrip, SourceMail)}, nil); !d.Away || d.Location != "Copenhagen" {
		t.Errorf("mail trip day = %+v", d)
	}
}

type fakeMailDays struct {
	mu   sync.Mutex
	sigs map[uuid.UUID][]mailport.WorkdaySignal
}

func (f *fakeMailDays) WorkdaySignals(_ context.Context, s scope.Scope, _, _ time.Time) ([]mailport.WorkdaySignal, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sigs[s.UserID], nil
}

func testSealer(t *testing.T) *crypto.Sealer {
	t.Helper()
	s, err := crypto.NewSealer(map[string][]byte{"k1": bytes.Repeat([]byte{7}, 32)}, "k1")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (f *fixture) dayAt(t *testing.T, s scope.Scope, d time.Time) Day {
	t.Helper()
	days, _, err := f.svc.Days(context.Background(), s, d, d.AddDate(0, 0, 1))
	if err != nil {
		t.Fatal(err)
	}
	return days[0]
}

func (f *fixture) logSource(t *testing.T, s scope.Scope, d time.Time) string {
	t.Helper()
	var src string
	if err := f.db.InScope(context.Background(), s, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT source FROM workday_log WHERE day = $1`, d).Scan(&src)
	}); err != nil {
		t.Fatal(err)
	}
	return src
}

// Mail evidence: refreshed from mail's port into the log, an office desk day in another city than the
// office is a trip there, and the spouse never sees it.
func TestRefreshMailEvidence(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	mail := &fakeMailDays{sigs: map[uuid.UUID][]mailport.WorkdaySignal{}}
	f.svc.UseEvidence(EvidenceDeps{Mail: mail})
	if _, err := f.svc.SaveSettings(ctx, f.hh.A, SettingsInput{Enabled: false, OfficeAddress: "Example Str. 1, 10117 Berlin"}); err != nil {
		t.Fatal(err)
	}
	office, trip := uuid.New(), uuid.New()
	mail.sigs[f.hh.A.UserID] = []mailport.WorkdaySignal{
		{EmailID: office, Kind: mailport.WorkdayOffice, From: Date(2026, 3, 3), To: Date(2026, 3, 3), Place: "Berlin", Provider: "desk.example.com"},
		{EmailID: trip, Kind: mailport.WorkdayOffice, From: Date(2026, 3, 10), To: Date(2026, 3, 10), Place: "Copenhagen", Provider: "desk.example.com"},
	}
	res, err := f.svc.RefreshEvidence(ctx, f.hh.A)
	if err != nil || !res.Changed {
		t.Fatalf("refresh = %+v %v", res, err)
	}
	if d := f.dayAt(t, f.hh.A, Date(2026, 3, 3)); d.Kind != KindOffice || d.Source != SourceMail {
		t.Errorf("office day = %+v", d)
	}
	if d := f.dayAt(t, f.hh.A, Date(2026, 3, 10)); d.Kind != KindBusinessTrip || d.Source != SourceMail || d.Location != "Copenhagen" {
		t.Errorf("office desk abroad = %+v", d)
	}
	if src := f.logSource(t, f.hh.A, Date(2026, 3, 3)); src != "mail" {
		t.Errorf("log source = %s", src)
	}
	if !contains(f.eventKinds(t, f.hh.A), KindWorkdaysImported) {
		t.Error("no calendar.workdays_imported event")
	}
	// Idempotent: the same signals change nothing.
	if res, err := f.svc.RefreshEvidence(ctx, f.hh.A); err != nil || res.Changed {
		t.Fatalf("second refresh = %+v %v", res, err)
	}
	// Privacy: the spouse's days and sources show nothing of it.
	if d := f.dayAt(t, f.hh.B, Date(2026, 3, 3)); d.Source == SourceMail {
		t.Errorf("spouse sees a mail day: %+v", d)
	}
	srcB, err := f.svc.Sources(ctx, f.hh.B)
	if err != nil || len(srcB.Evidence) != 0 {
		t.Fatalf("spouse sources = %+v %v", srcB, err)
	}
	var n int
	if err := f.db.InScope(ctx, f.hh.B, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM workday_evidence`).Scan(&n)
	}); err != nil || n != 0 {
		t.Errorf("spouse reads %d evidence rows (%v)", n, err)
	}
	// A signal gone from mail (the mail was deleted) drops its day.
	mail.sigs[f.hh.A.UserID] = mail.sigs[f.hh.A.UserID][:1]
	if res, err := f.svc.RefreshEvidence(ctx, f.hh.A); err != nil || !res.Changed {
		t.Fatalf("refresh after delete = %+v %v", res, err)
	}
	if d := f.dayAt(t, f.hh.A, Date(2026, 3, 10)); d.Source == SourceMail {
		t.Errorf("deleted mail still marks the day: %+v", d)
	}
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

// The export import is idempotent; a row cancelled later removes its days.
func TestImportHiBobFileIdempotent(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	res, err := f.svc.ImportHiBobFile(ctx, f.hh.A, "time-off.csv", []byte(sampleCSV))
	if err != nil || res.Imported != 3 || res.Skipped != 2 {
		t.Fatalf("import = %+v %v", res, err)
	}
	if d := f.dayAt(t, f.hh.A, Date(2025, 3, 5)); d.Kind != KindVacation || d.Source != SourceHiBob {
		t.Errorf("vacation day = %+v", d)
	}
	if d := f.dayAt(t, f.hh.A, Date(2025, 3, 14)); d.Kind == KindVacation {
		t.Errorf("half day marks the day: %+v", d)
	}
	before := len(f.eventKinds(t, f.hh.A))
	if res, err := f.svc.ImportHiBobFile(ctx, f.hh.A, "time-off.csv", []byte(sampleCSV)); err != nil || res.Removed != 0 {
		t.Fatalf("re-import = %+v %v", res, err)
	}
	if after := len(f.eventKinds(t, f.hh.A)); after != before {
		t.Errorf("a re-import published %d events", after-before)
	}
	src, err := f.svc.Sources(ctx, f.hh.A)
	if err != nil || len(src.Evidence) != 3 || src.FileName != "time-off.csv" {
		t.Fatalf("sources = %+v %v", src, err)
	}
	cancelled := strings.Replace(sampleCSV, "A;Sick;12.03.2025;12.03.2025;1 day;Approved", "A;Sick;12.03.2025;12.03.2025;1 day;Cancelled", 1)
	if res, err := f.svc.ImportHiBobFile(ctx, f.hh.A, "time-off.csv", []byte(cancelled)); err != nil || res.Removed != 1 {
		t.Fatalf("cancel import = %+v %v", res, err)
	}
	if d := f.dayAt(t, f.hh.A, Date(2025, 3, 12)); d.Kind == KindSick {
		t.Errorf("cancelled sick day stays: %+v", d)
	}
	if d := f.dayAt(t, f.hh.B, Date(2025, 3, 5)); d.Source == SourceHiBob {
		t.Errorf("spouse sees the import: %+v", d)
	}
}

// The feed URL is sealed, fetched in the refresh, never in an error; a feed snapshot drops what it
// no longer lists.
func TestHiBobFeed(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	var mu sync.Mutex
	body, status := sampleICS, http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Query().Get("token") != "s3cret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	f.svc.UseEvidence(EvidenceDeps{Sealer: testSealer(t), HTTP: srv.Client(), FeedHosts: []string{"127.0.0.1"}, AllowHTTP: true})
	if _, err := f.svc.SetHiBobFeed(ctx, f.hh.A, "ftp://127.0.0.1/x"); err == nil {
		t.Error("an ftp URL was accepted")
	}
	if _, err := f.svc.SetHiBobFeed(ctx, f.hh.A, "https://evil.example/feed.ics"); err == nil {
		t.Error("a foreign host was accepted")
	}
	if _, err := f.svc.SetHiBobFeed(ctx, f.hh.A, "https://x.hibob.com:22/feed.ics"); err == nil {
		t.Error("a feed URL with a port was accepted")
	}
	feedURL := srv.URL + "/feed.ics?token=s3cret"
	src, err := f.svc.SetHiBobFeed(ctx, f.hh.A, feedURL)
	if err != nil || !src.FeedConfigured || src.FeedStatus != FeedPending {
		t.Fatalf("set feed = %+v %v", src, err)
	}
	var sealed string
	if err := f.db.InScope(ctx, f.hh.A, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT hibob_feed_sealed FROM workday_sources`).Scan(&sealed)
	}); err != nil || strings.Contains(sealed, "s3cret") {
		t.Fatalf("feed stored in clear: %v", err)
	}
	if res, err := f.svc.RefreshEvidence(ctx, f.hh.A); err != nil || !res.Changed || res.FeedStatus != FeedOK {
		t.Fatalf("refresh = %+v %v", res, err)
	}
	if d := f.dayAt(t, f.hh.A, Date(2025, 3, 4)); d.Kind != KindVacation || d.Source != SourceHiBob {
		t.Errorf("feed vacation = %+v", d)
	}
	if d := f.dayAt(t, f.hh.A, Date(2025, 2, 11)); d.Kind != KindBusinessTrip || !d.Away {
		t.Errorf("feed trip = %+v", d)
	}
	// The sick day disappears from the feed: gone after the next read.
	mu.Lock()
	body = strings.Replace(sampleICS, "UID:leave-2@test", "UID:leave-2-moved@test\r\nX-NOTE:x", 1)
	body = strings.Replace(body, "DTSTART;VALUE=DATE:20250312\r\nDTEND;VALUE=DATE:20250313", "DTSTART;VALUE=DATE:20250320\r\nDTEND;VALUE=DATE:20250321", 1)
	mu.Unlock()
	if _, err := f.svc.RefreshEvidence(ctx, f.hh.A); err != nil {
		t.Fatal(err)
	}
	if d := f.dayAt(t, f.hh.A, Date(2025, 3, 12)); d.Kind == KindSick {
		t.Errorf("removed leave stays: %+v", d)
	}
	if d := f.dayAt(t, f.hh.A, Date(2025, 3, 20)); d.Kind != KindSick {
		t.Errorf("moved leave missing: %+v", d)
	}
	// A rejected feed stores a class, never the URL; the days stay.
	mu.Lock()
	status = http.StatusForbidden
	mu.Unlock()
	if res, err := f.svc.RefreshEvidence(ctx, f.hh.A); err != nil || res.FeedStatus != FeedError {
		t.Fatalf("refresh rejected = %+v %v", res, err)
	}
	src, _ = f.svc.Sources(ctx, f.hh.A)
	if src.FeedError == "" || strings.Contains(src.FeedError, "s3cret") || strings.Contains(src.FeedError, "127.0.0.1") {
		t.Errorf("feed error = %q", src.FeedError)
	}
	if d := f.dayAt(t, f.hh.A, Date(2025, 3, 4)); d.Kind != KindVacation {
		t.Errorf("a failed read dropped the days: %+v", d)
	}
	// Removing the feed drops its days.
	if _, err := f.svc.SetHiBobFeed(ctx, f.hh.A, ""); err != nil {
		t.Fatal(err)
	}
	if d := f.dayAt(t, f.hh.A, Date(2025, 3, 4)); d.Source == SourceHiBob {
		t.Errorf("feed removed, day stays: %+v", d)
	}
}

// An allowed host that resolves to an internal address is refused at dial time: the default feed
// client and the wired one (observability.PublicHTTPClient) only dial public addresses.
func TestHiBobFeedRefusesInternalAddress(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.svc.UseEvidence(EvidenceDeps{Sealer: testSealer(t), FeedHosts: []string{"localhost"}})
	if _, err := f.svc.SetHiBobFeed(ctx, f.hh.A, "https://localhost/feed.ics"); err != nil {
		t.Fatal(err)
	}
	res, err := f.svc.RefreshEvidence(ctx, f.hh.A)
	if err != nil || res.FeedStatus != FeedError {
		t.Fatalf("refresh = %+v %v", res, err)
	}
	src, err := f.svc.Sources(ctx, f.hh.A)
	if err != nil || src.FeedError != "blocked_address" {
		t.Fatalf("sources = %+v %v", src, err)
	}
}
