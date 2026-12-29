package calendar

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/siriusfreak/lifeholder/internal/calendar/api"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// fakeSession is a time-off session adapter answering from a script: a pasted text starting with
// "session " is a session, anything else is refused.
type fakeSession struct {
	mu    sync.Mutex
	sync  TimeOffSync
	err   error
	reads int
}

func (f *fakeSession) Parse(text string) (SessionReader, error) {
	if !strings.HasPrefix(text, "session ") {
		return nil, fmt.Errorf("%w: not a session", ErrInvalid)
	}
	return fakeReader{f: f}, nil
}

func (f *fakeSession) set(s TimeOffSync, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sync, f.err = s, err
}

type fakeReader struct{ f *fakeSession }

func (r fakeReader) Read(context.Context, time.Time) (TimeOffSync, error) {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	r.f.reads++
	return r.f.sync, r.f.err
}

// leave is one approved request as an adapter returns it: keyed like the export's row of the policy.
func leave(policy string, from, to time.Time) Leave {
	kind, _ := HiBobKind(policy)
	return Leave{Ref: HiBobRef(policy, from, to, false, ""), Kind: kind, From: from, To: to, Label: policy}
}

func (f *fixture) evidenceRows(t *testing.T, day time.Time) int {
	t.Helper()
	var n int
	if err := f.db.InScope(context.Background(), f.hh.A, func(tx pgx.Tx) error {
		return tx.QueryRow(context.Background(), `SELECT count(*) FROM workday_evidence WHERE start_date <= $1 AND end_date >= $1`, day).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

func (f *fixture) fileRows(t *testing.T) map[string]Evidence {
	t.Helper()
	var have map[string]Evidence
	if err := f.db.InScope(context.Background(), f.hh.A, func(tx pgx.Tx) error {
		var err error
		have, err = listEvidence(context.Background(), tx, OriginFile)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return have
}

// Without an adapter (the public build) the import answers not_configured and Sources says there is
// none, so the web hides it.
func TestImportSessionWithoutAdapter(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.svc.ImportSession(ctx, f.hh.A, "session x"); !errors.Is(err, ErrSessionSyncOff) {
		t.Fatalf("err = %v", err)
	}
	pr, ok := problem(ErrSessionSyncOff)
	if !ok || pr.status != http.StatusServiceUnavailable || pr.body.Code == nil || *pr.body.Code != "not_configured" {
		t.Errorf("problem = %+v", pr)
	}
	src, err := f.svc.Sources(ctx, f.hh.A)
	if err != nil || src.SessionSync {
		t.Fatalf("sources = %+v %v", src, err)
	}
	f.svc.UseEvidence(EvidenceDeps{Session: &fakeSession{}})
	if src, err := f.svc.Sources(ctx, f.hh.A); err != nil || !src.SessionSync || !sourcesToAPI(src).SessionSync ||
		!sourcesToProto(src).GetSessionSync() {
		t.Fatalf("sources with an adapter = %+v %v", src, err)
	}
}

// A sync is stored like an export: onto the export's row of the same request (under the alias the
// export wrote, keeping its label), a cancelled request removes the export's row, a re-sync of the
// same answer changes nothing, and the person's spouse sees none of it.
func TestImportSessionStoresLikeAnExport(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	sess := &fakeSession{}
	f.svc.UseEvidence(EvidenceDeps{Session: sess})
	csv := "Policy type;Start date;End date;Duration;Status\n" +
		"Holiday;28/09/2026;01/10/2026;4 days;Approved\n" +
		"Holiday;08/10/2026;09/10/2026;2 days;Approved\n"
	if _, err := f.svc.ImportHiBobFile(ctx, f.hh.A, "time-off.csv", []byte(csv)); err != nil {
		t.Fatal(err)
	}
	afterExport := f.fileRows(t)
	if len(afterExport) != 2 {
		t.Fatalf("export rows = %+v", afterExport)
	}
	// The adapter keys a request by the policy's display name, with the name the export used as the
	// alias; it sees the second request cancelled and a half day the export does not have.
	primary, alias := leave("Vacation", Date(2026, 9, 28), Date(2026, 10, 1)), leave("Holiday", Date(2026, 9, 28), Date(2026, 10, 1))
	half := leave("Vacation", Date(2026, 5, 15), Date(2026, 5, 15))
	half.Ref, half.HalfDay = HiBobRef("Vacation", half.From, half.To, true, "afternoon"), true
	got := TimeOffSync{Leaves: []Leave{primary, half}, Alias: map[string]Leave{primary.Ref: alias},
		Gone: []string{HiBobRef("Holiday", Date(2026, 10, 8), Date(2026, 10, 9), false, "")}, Pages: 3, Requests: 3, Skipped: 0,
		Policies: []string{"Holiday", "Sick"}}
	sess.set(got, nil)
	events0 := len(f.eventKinds(t, f.hh.A))
	res, err := f.svc.ImportSession(ctx, f.hh.A, "session one")
	if err != nil {
		t.Fatal(err)
	}
	if res.Pages != 3 || res.Requests != 3 || res.Imported != 2 || res.Removed != 1 || !slices.Equal(res.Years, []int{2026}) ||
		!slices.Equal(res.Policies, []string{"Holiday", "Sick"}) || res.From == nil || !res.From.Equal(Date(2026, 5, 15)) ||
		res.To == nil || !res.To.Equal(Date(2026, 10, 1)) {
		t.Fatalf("result = %+v", res)
	}
	rows := f.fileRows(t)
	if len(rows) != 2 {
		t.Fatalf("rows after the sync = %+v", rows)
	}
	if r, ok := rows[alias.Ref]; !ok || r.Label != "Holiday" || r.Kind != KindVacation {
		t.Errorf("the export's row = %+v (%v)", r, ok)
	}
	if _, dup := rows[primary.Ref]; dup {
		t.Error("the sync wrote a second row of the exported request")
	}
	for _, d := range []time.Time{Date(2026, 9, 28), Date(2026, 5, 15)} {
		if n := f.evidenceRows(t, d); n != 1 {
			t.Errorf("%s counted %d times", d.Format(time.DateOnly), n)
		}
	}
	if n := f.evidenceRows(t, Date(2026, 10, 8)); n != 0 {
		t.Errorf("the cancelled request stays (%d)", n)
	}
	if d := f.dayAt(t, f.hh.A, Date(2026, 9, 29)); d.Kind != KindVacation || d.Source != SourceHiBob {
		t.Errorf("vacation = %+v", d)
	}
	if !contains(f.eventKinds(t, f.hh.A)[events0:], KindWorkdaysImported) {
		t.Error("no calendar.workdays_imported (tax would not re-evaluate)")
	}
	src, err := f.svc.Sources(ctx, f.hh.A)
	if err != nil || src.APISyncedAt == nil || !src.SessionSync {
		t.Fatalf("sources = %+v %v", src, err)
	}
	if d := f.dayAt(t, f.hh.B, Date(2026, 9, 29)); d.Source == SourceHiBob {
		t.Errorf("the spouse sees the sync: %+v", d)
	}

	// Too soon: rate limited, without asking the adapter; a text that is no session is refused
	// before the limit and does not use it up.
	reads := sess.reads
	if _, err := f.svc.ImportSession(ctx, f.hh.A, "session two"); !errors.Is(err, ErrRateLimited) || sess.reads != reads {
		t.Fatalf("second sync at once = %v (%d reads)", err, sess.reads-reads)
	}
	f.clock.Advance(time.Minute)
	if _, err := f.svc.ImportSession(ctx, f.hh.A, "hello"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("not a session = %v", err)
	}
	// The same answer again changes nothing and publishes nothing.
	before := len(f.eventKinds(t, f.hh.A))
	if res, err := f.svc.ImportSession(ctx, f.hh.A, "session three"); err != nil || res.Removed != 0 {
		t.Fatalf("re-sync = %+v %v", res, err)
	}
	if after := len(f.eventKinds(t, f.hh.A)); after != before {
		t.Errorf("an unchanged re-sync published %d events", after-before)
	}

	// The adapter's failure is its fixed code, through REST's problem as well.
	sess.set(TimeOffSync{}, &HiBobError{Code: HiBobSessionExpired})
	f.clock.Advance(time.Minute)
	_, err = f.svc.ImportSession(ctx, f.hh.A, "session four")
	var he *HiBobError
	if !errors.As(err, &he) || he.Code != HiBobSessionExpired || !strings.Contains(err.Error(), "copy a fresh request") {
		t.Fatalf("expired = %v", err)
	}
	if pr, ok := problem(err); !ok || pr.status != http.StatusUnprocessableEntity || *pr.body.Code != "hibob_session_expired" {
		t.Errorf("problem = %+v", pr)
	}
	if pr, ok := problem(&HiBobError{Code: HiBobUnreachable}); !ok || pr.status != http.StatusBadGateway ||
		*pr.body.Code != "hibob_unreachable" {
		t.Errorf("unreachable problem = %+v", pr)
	}
	if n := f.evidenceRows(t, Date(2026, 9, 28)); n != 1 {
		t.Errorf("a failed sync changed the rows (%d)", n)
	}
}

// A sync first writes its own refs; an export keyed the other way then adds a second row of the same
// request, and the next sync keeps the export's row and drops its own (not counted as removed).
func TestImportSessionThenExportKeyedByName(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	sess := &fakeSession{}
	f.svc.UseEvidence(EvidenceDeps{Session: sess})
	primary, alias := leave("Vacation", Date(2026, 9, 28), Date(2026, 10, 1)), leave("Holiday", Date(2026, 9, 28), Date(2026, 10, 1))
	sess.set(TimeOffSync{Leaves: []Leave{primary}, Alias: map[string]Leave{primary.Ref: alias}, Requests: 1}, nil)
	if _, err := f.svc.ImportSession(ctx, f.hh.A, "session one"); err != nil {
		t.Fatal(err)
	}
	csv := "Policy type;Start date;End date;Duration;Status\nHoliday;28/09/2026;01/10/2026;4 days;Approved\n"
	if _, err := f.svc.ImportHiBobFile(ctx, f.hh.A, "time-off.csv", []byte(csv)); err != nil {
		t.Fatal(err)
	}
	if n := f.evidenceRows(t, Date(2026, 9, 28)); n != 2 {
		t.Fatalf("rows before the re-sync = %d", n)
	}
	f.clock.Advance(time.Minute)
	if res, err := f.svc.ImportSession(ctx, f.hh.A, "session two"); err != nil || res.Removed != 0 {
		t.Fatalf("re-sync = %+v %v", res, err)
	}
	if rows := f.fileRows(t); len(rows) != 1 || rows[alias.Ref].Label != "Holiday" {
		t.Errorf("rows after the re-sync = %+v", rows)
	}
}

// The session result goes out through REST with empty lists, not nulls.
func TestImportSessionRESTShape(t *testing.T) {
	f := newFixture(t)
	f.svc.UseEvidence(EvidenceDeps{Session: &fakeSession{}})
	srv := NewServer(f.svc)
	resp, err := srv.ImportHiBobCurl(scope.With(context.Background(), f.hh.A),
		api.ImportHiBobCurlRequestObject{Body: &api.ImportHiBobCurlJSONRequestBody{Curl: "session one"}})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(resp)
	if !strings.Contains(string(b), `"policies":[]`) || !strings.Contains(string(b), `"years":[]`) {
		t.Errorf("response = %s", b)
	}
}
